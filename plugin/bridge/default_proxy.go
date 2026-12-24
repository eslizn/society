package bridge

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"slices"
	"sync"
	"time"

	"github.com/eslizn/society/core/capability"
	"github.com/eslizn/society/core/domain"
	"github.com/eslizn/society/core/i18n"
	"github.com/eslizn/society/core/seam/provider"
)

// defaultFactoryBuilder is used by Hub when no external FactoryBuilder (such as
// provider/remote.NewFactory wired by cmd/society) is injected. It keeps
// plugin/bridge decoupled from provider/* while remaining fully functional out
// of the box for all 9 ports and online/offline capability degradation.
func defaultFactoryBuilder(desc provider.ProviderDescriptor, disp Dispatcher) (provider.ProviderFactory, error) {
	if disp == nil {
		return nil, domain.WrapError(domain.ErrInvalidArgument, "dispatcher must not be nil")
	}
	if err := provider.ValidateProviderType(desc.Type); err != nil {
		return nil, err
	}
	desc.Remote = true
	if desc.StaticCaps == nil {
		desc.StaticCaps = capability.NewSet()
	} else {
		desc.StaticCaps = desc.StaticCaps.Clone()
	}
	desc.StaticCaps.Add(capability.RuntimeRemoteBridge)
	return &builtinRemoteFactory{desc: desc, disp: disp, timeout: defaultCommandTimeout}, nil
}

type builtinRemoteFactory struct {
	desc    provider.ProviderDescriptor
	disp    Dispatcher
	timeout time.Duration
}

var _ provider.ProviderFactory = (*builtinRemoteFactory)(nil)

func (f *builtinRemoteFactory) Descriptor() provider.ProviderDescriptor {
	out := f.desc
	out.StaticCaps = f.desc.StaticCaps.Clone()
	out.ConfigSchema = slices.Clone(f.desc.ConfigSchema)
	out.ExtraSchemas = slices.Clone(f.desc.ExtraSchemas)
	out.Extras = f.desc.Extras.Clone()
	return out
}

func (f *builtinRemoteFactory) NewDriver(_ context.Context, cfg provider.AccountConfig, host provider.HostServices) (provider.AccountDriver, error) {
	nowFn := host.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	if cfg.Platform == "" {
		cfg.Platform = f.desc.Platform
	}
	if cfg.ProviderType == "" {
		cfg.ProviderType = f.desc.Type
	}
	return &builtinRemoteDriver{
		desc:    f.Descriptor(),
		nodeID:  f.desc.NodeID,
		disp:    f.disp,
		timeout: f.timeout,
		cfg:     cfg,
		host:    host,
		now:     nowFn,
		events:  make(chan domain.EventEnvelope, 64),
	}, nil
}

type builtinRemoteDriver struct {
	mu           sync.RWMutex
	desc         provider.ProviderDescriptor
	nodeID       string
	disp         Dispatcher
	timeout      time.Duration
	cfg          provider.AccountConfig
	host         provider.HostServices
	now          func() time.Time
	started      bool
	events       chan domain.EventEnvelope
	eventsClosed bool
	stopCh       chan struct{}
	unsub        func()
	wg           sync.WaitGroup
}

var (
	_ provider.AccountDriver      = (*builtinRemoteDriver)(nil)
	_ provider.AuthPort           = (*builtinRemoteDriver)(nil)
	_ provider.MessagingPort      = (*builtinRemoteDriver)(nil)
	_ provider.DirectoryPort      = (*builtinRemoteDriver)(nil)
	_ provider.RoomModerationPort = (*builtinRemoteDriver)(nil)
	_ provider.PublishingPort     = (*builtinRemoteDriver)(nil)
	_ provider.EngagementPort     = (*builtinRemoteDriver)(nil)
	_ provider.MediaPort          = (*builtinRemoteDriver)(nil)
	_ provider.AnalyticsPort      = (*builtinRemoteDriver)(nil)
	_ provider.WebhookInboundPort = (*builtinRemoteDriver)(nil)
)

func (d *builtinRemoteDriver) Descriptor() provider.ProviderDescriptor {
	out := d.desc
	out.StaticCaps = d.desc.StaticCaps.Clone()
	return out
}

func (d *builtinRemoteDriver) Start(ctx context.Context) error {
	d.mu.Lock()
	if d.started {
		d.mu.Unlock()
		return nil
	}
	if !d.disp.IsNodeOnline(d.nodeID) {
		d.mu.Unlock()
		return d.offlineErr()
	}
	if d.eventsClosed {
		d.events = make(chan domain.EventEnvelope, 64)
		d.eventsClosed = false
	}
	stopCh := make(chan struct{})
	d.stopCh = stopCh
	ch, unsub := d.disp.SubscribeNodeEvents(d.nodeID)
	d.unsub = unsub
	d.started = true
	if ch != nil {
		d.wg.Add(1)
		go func() {
			defer d.wg.Done()
			for {
				select {
				case <-stopCh:
					return
				case ev, ok := <-ch:
					if !ok {
						return
					}
					if ev.Cursor > 0 {
						continue
					}
					if ev.AccountID != "" && ev.AccountID != d.cfg.AccountID {
						continue
					}
					select {
					case d.events <- ev:
					case <-stopCh:
						return
					default:
					}
				}
			}
		}()
	}
	d.mu.Unlock()

	if _, err := d.dispatch(ctx, "account.start", d.cfg); err != nil && !errors.Is(err, domain.ErrUnsupportedCapability) {
		_ = d.Stop(context.Background())
		return err
	}
	return nil
}

func (d *builtinRemoteDriver) Stop(ctx context.Context) error {
	d.mu.Lock()
	if !d.started {
		d.mu.Unlock()
		return nil
	}
	d.started = false
	stopCh := d.stopCh
	d.stopCh = nil
	unsub := d.unsub
	d.unsub = nil
	d.mu.Unlock()

	if stopCh != nil {
		close(stopCh)
	}
	if unsub != nil {
		unsub()
	}
	d.wg.Wait()

	if d.disp.IsNodeOnline(d.nodeID) {
		if ctx == nil {
			ctx = context.Background()
		}
		_, _ = d.dispatch(ctx, "account.stop", map[string]string{"account_id": d.cfg.AccountID})
	}

	d.mu.Lock()
	if !d.eventsClosed {
		close(d.events)
		d.eventsClosed = true
	}
	d.mu.Unlock()
	return nil
}

func (d *builtinRemoteDriver) Health(_ context.Context) provider.HealthReport {
	d.mu.RLock()
	started := d.started
	d.mu.RUnlock()
	now := d.now()
	if !started {
		return provider.HealthReport{Status: domain.AccountStatusStopped, Message: "stopped", CheckedAt: now}
	}
	if !d.disp.IsNodeOnline(d.nodeID) {
		return provider.HealthReport{
			Status:    domain.AccountStatusDegraded,
			Message:   fmt.Sprintf("remote bridge node %q is offline", d.nodeID),
			CheckedAt: now,
			Details:   map[string]any{"node_id": d.nodeID, "online": false, "error": domain.ErrRemoteNodeOffline.Error()},
		}
	}
	return provider.HealthReport{
		Status:    domain.AccountStatusOnline,
		Message:   "online",
		CheckedAt: now,
		Details:   map[string]any{"node_id": d.nodeID, "online": true},
	}
}

func (d *builtinRemoteDriver) ResolveCapabilities(_ context.Context) capability.Report {
	d.mu.RLock()
	started := d.started
	d.mu.RUnlock()

	st := d.desc.StaticCaps.Clone()
	rep := capability.Report{
		StaticCaps:      st,
		ActiveCaps:      capability.NewSet(),
		DisabledReasons: make(map[capability.Cap]i18n.Text),
	}
	if !started {
		reason := i18n.Text{Key: "capability.disabled.account_stopped", Literal: "Account is stopped"}
		for _, c := range st.Slice() {
			rep.Disable(c, reason)
		}
		return rep
	}
	if !d.disp.IsNodeOnline(d.nodeID) {
		reason := i18n.Text{
			Key:     "capability.disabled.remote_node_offline",
			Literal: "Remote bridge node {{node_id}} is offline ({{error}})",
			Args: map[string]any{
				"node_id": d.nodeID,
				"error":   domain.ErrRemoteNodeOffline.Error(),
			},
		}
		for _, c := range st.Slice() {
			rep.Disable(c, reason)
		}
		rep.Notes = append(rep.Notes, reason)
		rep.SummaryChips = append(rep.SummaryChips, capability.SummaryChip{
			Key:      "remote.node_offline",
			Label:    i18n.Text{Key: "capability.chip.remote_offline", Literal: "Remote Node Offline"},
			Enabled:  false,
			Tone:     "warning",
			Reason:   reason,
			Category: "runtime",
		})
		return rep
	}
	rep.ActiveCaps = st.Clone()
	rep.SummaryChips = append(rep.SummaryChips, capability.SummaryChip{
		Key:      "remote.node_online",
		Label:    i18n.Text{Key: "capability.chip.remote_online", Literal: "Remote Node Online"},
		Enabled:  true,
		Tone:     "success",
		Category: "runtime",
	})
	return rep
}

func (d *builtinRemoteDriver) Events() <-chan domain.EventEnvelope {
	d.mu.RLock()
	defer d.mu.RUnlock()
	return d.events
}

func (d *builtinRemoteDriver) offlineErr() error {
	return domain.WrapError(
		domain.ErrRemoteNodeOffline,
		fmt.Sprintf("remote bridge node %q is offline", d.nodeID),
		domain.WithRetryable(true, 5*time.Second),
		domain.WithRemediation("Reconnect remote bridge worker before retrying"),
		domain.WithDetail("node_id", d.nodeID),
	)
}

func (d *builtinRemoteDriver) check(port string, caps ...capability.Cap) error {
	if len(caps) > 0 && !d.desc.StaticCaps.HasAny(caps...) {
		return domain.WrapError(
			domain.ErrUnsupportedCapability,
			fmt.Sprintf("remote provider %q does not support %s", d.desc.Type, port),
			domain.WithRemediation("Declare required capabilities in RegisterNode"),
		)
	}
	if !d.disp.IsNodeOnline(d.nodeID) {
		return d.offlineErr()
	}
	return nil
}

func (d *builtinRemoteDriver) dispatch(ctx context.Context, method string, payload any) (string, error) {
	var body string
	if payload != nil {
		raw, err := json.Marshal(payload)
		if err != nil {
			return "", domain.WrapError(domain.ErrInvalidArgument, err.Error())
		}
		body = string(raw)
	}
	return d.disp.Dispatch(ctx, d.nodeID, d.cfg.AccountID, method, body, d.timeout)
}

func proxyCall[Req, Resp any](ctx context.Context, d *builtinRemoteDriver, method string, req Req) (Resp, error) {
	var out Resp
	raw, err := d.dispatch(ctx, method, req)
	if err != nil {
		return out, err
	}
	if raw == "" {
		return out, nil
	}
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		return out, domain.WrapError(domain.ErrUpstreamTemporary, "decode "+method+" response: "+err.Error())
	}
	return out, nil
}

// 1. AuthPort
func (d *builtinRemoteDriver) StartAuth(ctx context.Context, req provider.StartAuthRequest) (domain.AuthChallenge, error) {
	if err := d.check("AuthPort", capability.AuthQR, capability.AuthCode, capability.AuthOAuth); err != nil {
		return domain.AuthChallenge{}, err
	}
	return proxyCall[provider.StartAuthRequest, domain.AuthChallenge](ctx, d, "auth.start", req)
}
func (d *builtinRemoteDriver) SubmitAuth(ctx context.Context, sub domain.AuthSubmission) (domain.AuthChallenge, error) {
	if err := d.check("AuthPort", capability.AuthQR, capability.AuthCode, capability.AuthOAuth); err != nil {
		return domain.AuthChallenge{}, err
	}
	return proxyCall[domain.AuthSubmission, domain.AuthChallenge](ctx, d, "auth.submit", sub)
}
func (d *builtinRemoteDriver) WatchAuth(ctx context.Context, sessionID string) (<-chan domain.AuthChallenge, error) {
	if err := d.check("AuthPort", capability.AuthQR, capability.AuthCode, capability.AuthOAuth); err != nil {
		return nil, err
	}
	ch := make(chan domain.AuthChallenge, 1)
	if initial, err := proxyCall[map[string]string, domain.AuthChallenge](ctx, d, "auth.watch", map[string]string{"session_id": sessionID}); err == nil && initial.SessionID != "" {
		ch <- initial
	}
	close(ch)
	return ch, nil
}
func (d *builtinRemoteDriver) Logout(ctx context.Context) error {
	if err := d.check("AuthPort", capability.AuthQR, capability.AuthCode, capability.AuthOAuth); err != nil {
		return err
	}
	_, err := d.dispatch(ctx, "auth.logout", map[string]string{"account_id": d.cfg.AccountID})
	return err
}

// 2. MessagingPort
func (d *builtinRemoteDriver) SendMessage(ctx context.Context, req provider.SendMessageRequest) (domain.Message, error) {
	if err := d.check("MessagingPort", capability.MessagingSend); err != nil {
		return domain.Message{}, err
	}
	msg, err := proxyCall[provider.SendMessageRequest, domain.Message](ctx, d, "messaging.send", req)
	if err == nil {
		if msg.AccountID == "" {
			msg.AccountID = d.cfg.AccountID
		}
		if msg.Platform == "" {
			msg.Platform = d.cfg.Platform
		}
	}
	return msg, err
}
func (d *builtinRemoteDriver) ReplyMessage(ctx context.Context, req provider.ReplyMessageRequest) (domain.Message, error) {
	if err := d.check("MessagingPort", capability.MessagingReply); err != nil {
		return domain.Message{}, err
	}
	return proxyCall[provider.ReplyMessageRequest, domain.Message](ctx, d, "messaging.reply", req)
}
func (d *builtinRemoteDriver) RecallMessage(ctx context.Context, req provider.RecallMessageRequest) error {
	if err := d.check("MessagingPort", capability.MessagingRecall); err != nil {
		return err
	}
	_, err := d.dispatch(ctx, "messaging.recall", req)
	return err
}
func (d *builtinRemoteDriver) EditMessage(ctx context.Context, req provider.EditMessageRequest) (domain.Message, error) {
	if err := d.check("MessagingPort", capability.MessagingEdit); err != nil {
		return domain.Message{}, err
	}
	return proxyCall[provider.EditMessageRequest, domain.Message](ctx, d, "messaging.edit", req)
}
func (d *builtinRemoteDriver) ForwardMessage(ctx context.Context, req provider.ForwardMessageRequest) ([]domain.Message, error) {
	if err := d.check("MessagingPort", capability.MessagingForward); err != nil {
		return nil, err
	}
	return proxyCall[provider.ForwardMessageRequest, []domain.Message](ctx, d, "messaging.forward", req)
}
func (d *builtinRemoteDriver) ListMessages(ctx context.Context, req provider.ListMessagesRequest) (provider.ListMessagesResult, error) {
	if err := d.check("MessagingPort", capability.MessagingHistory); err != nil {
		return provider.ListMessagesResult{}, err
	}
	return proxyCall[provider.ListMessagesRequest, provider.ListMessagesResult](ctx, d, "messaging.list", req)
}
func (d *builtinRemoteDriver) MarkRead(ctx context.Context, req provider.MarkReadRequest) error {
	if err := d.check("MessagingPort", capability.MessagingMarkRead); err != nil {
		return err
	}
	_, err := d.dispatch(ctx, "messaging.mark_read", req)
	return err
}

// 3. DirectoryPort
func (d *builtinRemoteDriver) ListTargets(ctx context.Context, req provider.ListTargetsRequest) (provider.ListTargetsResult, error) {
	if err := d.check("DirectoryPort", capability.DirectoryTargets); err != nil {
		return provider.ListTargetsResult{}, err
	}
	return proxyCall[provider.ListTargetsRequest, provider.ListTargetsResult](ctx, d, "directory.list_targets", req)
}
func (d *builtinRemoteDriver) GetContact(ctx context.Context, contactID string) (domain.Contact, error) {
	if err := d.check("DirectoryPort", capability.DirectoryContacts); err != nil {
		return domain.Contact{}, err
	}
	return proxyCall[map[string]string, domain.Contact](ctx, d, "directory.get_contact", map[string]string{"contact_id": contactID})
}
func (d *builtinRemoteDriver) SearchContacts(ctx context.Context, req provider.SearchContactsRequest) (provider.SearchContactsResult, error) {
	if err := d.check("DirectoryPort", capability.DirectoryContacts); err != nil {
		return provider.SearchContactsResult{}, err
	}
	return proxyCall[provider.SearchContactsRequest, provider.SearchContactsResult](ctx, d, "directory.search_contacts", req)
}
func (d *builtinRemoteDriver) SetContactAlias(ctx context.Context, contactID, alias string) (domain.Contact, error) {
	if err := d.check("DirectoryPort", capability.DirectoryAlias); err != nil {
		return domain.Contact{}, err
	}
	return proxyCall[map[string]string, domain.Contact](ctx, d, "directory.set_contact_alias", map[string]string{"contact_id": contactID, "alias": alias})
}
func (d *builtinRemoteDriver) SyncDirectory(ctx context.Context, req provider.SyncDirectoryRequest) (provider.SyncDirectoryResult, error) {
	if err := d.check("DirectoryPort", capability.DirectorySync); err != nil {
		return provider.SyncDirectoryResult{}, err
	}
	return proxyCall[provider.SyncDirectoryRequest, provider.SyncDirectoryResult](ctx, d, "directory.sync", req)
}
func (d *builtinRemoteDriver) HandleFriendship(ctx context.Context, req provider.HandleFriendshipRequest) (provider.HandleFriendshipResult, error) {
	if err := d.check("DirectoryPort", capability.RoomFriendship); err != nil {
		return provider.HandleFriendshipResult{}, err
	}
	return proxyCall[provider.HandleFriendshipRequest, provider.HandleFriendshipResult](ctx, d, "directory.handle_friendship", req)
}

// 4. RoomModerationPort
func (d *builtinRemoteDriver) GetRoom(ctx context.Context, roomID string) (domain.Room, error) {
	if err := d.check("RoomModerationPort", capability.RoomRead); err != nil {
		return domain.Room{}, err
	}
	return proxyCall[map[string]string, domain.Room](ctx, d, "room.get", map[string]string{"room_id": roomID})
}
func (d *builtinRemoteDriver) ListRoomMembers(ctx context.Context, req provider.ListRoomMembersRequest) (provider.ListRoomMembersResult, error) {
	if err := d.check("RoomModerationPort", capability.RoomRead); err != nil {
		return provider.ListRoomMembersResult{}, err
	}
	return proxyCall[provider.ListRoomMembersRequest, provider.ListRoomMembersResult](ctx, d, "room.list_members", req)
}
func (d *builtinRemoteDriver) AddRoomMembers(ctx context.Context, req provider.AddRoomMembersRequest) (provider.RoomMembersMutationResult, error) {
	if err := d.check("RoomModerationPort", capability.RoomMembers); err != nil {
		return provider.RoomMembersMutationResult{}, err
	}
	return proxyCall[provider.AddRoomMembersRequest, provider.RoomMembersMutationResult](ctx, d, "room.add_members", req)
}
func (d *builtinRemoteDriver) RemoveRoomMembers(ctx context.Context, req provider.RemoveRoomMembersRequest) (provider.RoomMembersMutationResult, error) {
	if err := d.check("RoomModerationPort", capability.RoomMembers); err != nil {
		return provider.RoomMembersMutationResult{}, err
	}
	return proxyCall[provider.RemoveRoomMembersRequest, provider.RoomMembersMutationResult](ctx, d, "room.remove_members", req)
}
func (d *builtinRemoteDriver) SetRoomTopic(ctx context.Context, roomID, topic string) (domain.Room, error) {
	if err := d.check("RoomModerationPort", capability.RoomTopic); err != nil {
		return domain.Room{}, err
	}
	return proxyCall[map[string]string, domain.Room](ctx, d, "room.set_topic", map[string]string{"room_id": roomID, "topic": topic})
}
func (d *builtinRemoteDriver) SetRoomAnnounce(ctx context.Context, roomID, announcement string) (domain.Room, error) {
	if err := d.check("RoomModerationPort", capability.RoomAnnounce); err != nil {
		return domain.Room{}, err
	}
	return proxyCall[map[string]string, domain.Room](ctx, d, "room.set_announce", map[string]string{"room_id": roomID, "announcement": announcement})
}
func (d *builtinRemoteDriver) RestrictMember(ctx context.Context, req provider.RestrictMemberRequest) (provider.RestrictMemberResult, error) {
	if err := d.check("RoomModerationPort", capability.RoomModerate); err != nil {
		return provider.RestrictMemberResult{}, err
	}
	return proxyCall[provider.RestrictMemberRequest, provider.RestrictMemberResult](ctx, d, "room.restrict_member", req)
}
func (d *builtinRemoteDriver) PinMessage(ctx context.Context, req provider.PinMessageRequest) (bool, error) {
	if err := d.check("RoomModerationPort", capability.RoomPin); err != nil {
		return false, err
	}
	res, err := proxyCall[provider.PinMessageRequest, struct {
		Pinned bool `json:"pinned"`
	}](ctx, d, "room.pin_message", req)
	return res.Pinned, err
}

// 5. PublishingPort
func (d *builtinRemoteDriver) PublishContent(ctx context.Context, req provider.PublishContentRequest) (domain.Publication, error) {
	if err := d.check("PublishingPort", capability.PublishText, capability.PublishImage, capability.PublishGallery, capability.PublishVideo, capability.PublishArticleHTML); err != nil {
		return domain.Publication{}, err
	}
	pub, err := proxyCall[provider.PublishContentRequest, domain.Publication](ctx, d, "publishing.publish", req)
	if err == nil {
		if pub.AccountID == "" {
			pub.AccountID = d.cfg.AccountID
		}
		if pub.Platform == "" {
			pub.Platform = d.cfg.Platform
		}
	}
	return pub, err
}
func (d *builtinRemoteDriver) SaveDraft(ctx context.Context, req provider.SaveDraftRequest) (domain.ContentDraft, error) {
	if err := d.check("PublishingPort", capability.PublishDraft); err != nil {
		return domain.ContentDraft{}, err
	}
	return proxyCall[provider.SaveDraftRequest, domain.ContentDraft](ctx, d, "publishing.save_draft", req)
}
func (d *builtinRemoteDriver) SchedulePublish(ctx context.Context, req provider.SchedulePublishRequest) (domain.Publication, error) {
	if err := d.check("PublishingPort", capability.PublishSchedule); err != nil {
		return domain.Publication{}, err
	}
	return proxyCall[provider.SchedulePublishRequest, domain.Publication](ctx, d, "publishing.schedule", req)
}
func (d *builtinRemoteDriver) GetPublishStatus(ctx context.Context, publicationID string) (domain.Publication, error) {
	if err := d.check("PublishingPort", capability.PublishText, capability.PublishImage, capability.PublishGallery, capability.PublishVideo, capability.PublishArticleHTML, capability.PublishDraft, capability.PublishSchedule, capability.PublishDelete); err != nil {
		return domain.Publication{}, err
	}
	return proxyCall[map[string]string, domain.Publication](ctx, d, "publishing.get_status", map[string]string{"publication_id": publicationID})
}
func (d *builtinRemoteDriver) DeletePublication(ctx context.Context, req provider.DeletePublicationRequest) error {
	if err := d.check("PublishingPort", capability.PublishDelete); err != nil {
		return err
	}
	_, err := d.dispatch(ctx, "publishing.delete", req)
	return err
}

// 6. EngagementPort
func (d *builtinRemoteDriver) ListComments(ctx context.Context, req provider.ListCommentsRequest) (provider.ListCommentsResult, error) {
	if err := d.check("EngagementPort", capability.EngageCommentsRead); err != nil {
		return provider.ListCommentsResult{}, err
	}
	return proxyCall[provider.ListCommentsRequest, provider.ListCommentsResult](ctx, d, "engagement.list_comments", req)
}
func (d *builtinRemoteDriver) ReplyComment(ctx context.Context, req provider.ReplyCommentRequest) (domain.Comment, error) {
	if err := d.check("EngagementPort", capability.EngageCommentsReply); err != nil {
		return domain.Comment{}, err
	}
	return proxyCall[provider.ReplyCommentRequest, domain.Comment](ctx, d, "engagement.reply_comment", req)
}
func (d *builtinRemoteDriver) DeleteComment(ctx context.Context, req provider.DeleteCommentRequest) error {
	if err := d.check("EngagementPort", capability.EngageCommentsDelete); err != nil {
		return err
	}
	_, err := d.dispatch(ctx, "engagement.delete_comment", req)
	return err
}
func (d *builtinRemoteDriver) PinComment(ctx context.Context, req provider.PinCommentRequest) (domain.Comment, error) {
	if err := d.check("EngagementPort", capability.EngageCommentsPin); err != nil {
		return domain.Comment{}, err
	}
	return proxyCall[provider.PinCommentRequest, domain.Comment](ctx, d, "engagement.pin_comment", req)
}
func (d *builtinRemoteDriver) SetReaction(ctx context.Context, req provider.SetReactionRequest) (bool, error) {
	if err := d.check("EngagementPort", capability.EngageReaction); err != nil {
		return false, err
	}
	res, err := proxyCall[provider.SetReactionRequest, struct {
		Active bool `json:"active"`
	}](ctx, d, "engagement.set_reaction", req)
	return res.Active, err
}

// 7. MediaPort
func (d *builtinRemoteDriver) UploadMedia(ctx context.Context, req provider.UploadMediaRequest) (domain.MediaRef, error) {
	if err := d.check("MediaPort", capability.MediaUpload); err != nil {
		return domain.MediaRef{}, err
	}
	return proxyCall[provider.UploadMediaRequest, domain.MediaRef](ctx, d, "media.upload", req)
}
func (d *builtinRemoteDriver) DownloadMedia(ctx context.Context, ref domain.MediaRef) (io.ReadCloser, domain.BlobMeta, error) {
	if err := d.check("MediaPort", capability.MediaDownload); err != nil {
		return nil, domain.BlobMeta{}, err
	}
	res, err := proxyCall[domain.MediaRef, struct {
		Meta domain.BlobMeta `json:"meta"`
		Data []byte          `json:"data,omitempty"`
	}](ctx, d, "media.download", ref)
	if err != nil {
		return nil, domain.BlobMeta{}, err
	}
	return io.NopCloser(bytes.NewReader(res.Data)), res.Meta, nil
}
func (d *builtinRemoteDriver) ResolveMediaRef(ctx context.Context, ref domain.MediaRef) (domain.MediaRef, error) {
	if err := d.check("MediaPort", capability.MediaDownload); err != nil {
		return domain.MediaRef{}, err
	}
	return proxyCall[domain.MediaRef, domain.MediaRef](ctx, d, "media.resolve_ref", ref)
}

// 8. AnalyticsPort
func (d *builtinRemoteDriver) GetAccountMetrics(ctx context.Context, req provider.GetAccountMetricsRequest) (domain.MetricSnapshot, error) {
	if err := d.check("AnalyticsPort", capability.AnalyticsAccount); err != nil {
		return domain.MetricSnapshot{}, err
	}
	return proxyCall[provider.GetAccountMetricsRequest, domain.MetricSnapshot](ctx, d, "analytics.account", req)
}
func (d *builtinRemoteDriver) GetContentMetrics(ctx context.Context, req provider.GetContentMetricsRequest) (domain.MetricSnapshot, error) {
	if err := d.check("AnalyticsPort", capability.AnalyticsContent); err != nil {
		return domain.MetricSnapshot{}, err
	}
	return proxyCall[provider.GetContentMetricsRequest, domain.MetricSnapshot](ctx, d, "analytics.content", req)
}

// 9. WebhookInboundPort
func (d *builtinRemoteDriver) WebhookSpec() provider.WebhookSpec {
	return provider.WebhookSpec{Methods: []string{"POST"}, MaxBodyBytes: 4 << 20}
}
func (d *builtinRemoteDriver) HandleWebhook(ctx context.Context, req provider.WebhookRequest) (provider.WebhookResponse, error) {
	if err := d.check("WebhookInboundPort", capability.WebhookInbound); err != nil {
		return provider.WebhookResponse{}, err
	}
	return proxyCall[provider.WebhookRequest, provider.WebhookResponse](ctx, d, "webhook.handle", req)
}

// unused import guard for maps
var _ = maps.Clone[map[string]string]
