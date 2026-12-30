package wechatpersonal

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"time"

	"github.com/eslizn/society/core/capability"
	"github.com/eslizn/society/core/domain"
	"github.com/eslizn/society/core/providerkit"
	"github.com/eslizn/society/core/seam/provider"
)

// Driver implements AccountDriver plus the 8 domain ports supported by the
// pure-Go native Linux PC WeChat protocol stack.
type Driver struct {
	*providerkit.DriverBase
	transport *NativeTransport

	mu              sync.RWMutex
	lastCursor      string
	lastAuthSession string
	pollInterval    time.Duration
	authMgr         *providerkit.AuthSessionManager

	pumpStop context.CancelFunc
	pumpWG   sync.WaitGroup
}

var (
	_ provider.AccountDriver   = (*Driver)(nil)
	_ provider.AuthPort        = (*Driver)(nil)
	_ provider.EntityPort      = (*Driver)(nil)
	_ provider.RelationPort    = (*Driver)(nil)
	_ provider.RoomPort        = (*Driver)(nil)
	_ provider.MessagingPort   = (*Driver)(nil)
	_ provider.InteractionPort = (*Driver)(nil)
	_ provider.TaxonomyPort    = (*Driver)(nil)
	_ provider.MediaPort       = (*Driver)(nil)
)

func newDriver(cfg provider.AccountConfig, host provider.HostServices, tr *NativeTransport, desc provider.ProviderDescriptor) *Driver {
	base := providerkit.NewDriverBase(cfg, host, desc, 128)
	return &Driver{
		DriverBase: base,
		transport:  tr,
		authMgr:    providerkit.NewAuthSessionManager(cfg.AccountID, base.Now),
	}
}

func (d *Driver) authPollInterval() time.Duration {
	d.mu.RLock()
	pi := d.pollInterval
	d.mu.RUnlock()
	if pi > 0 {
		return pi
	}
	return 2 * time.Second
}

func (d *Driver) markOnline() {
	d.SetState(domain.AccountStatusOnline, domain.SessionTierAuthenticated, "connected")
	d.ensureEventPump()
}

func (d *Driver) Start(ctx context.Context) error {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return mapNativeError(err)
		}
	}
	if _, started := d.MarkStarted(domain.AccountStatusStarting, domain.SessionTierAuthRequired, "starting"); !started {
		return nil
	}
	if err := d.transport.Start(ctx); err != nil {
		d.MarkStopped(err.Error())
		d.SetState(domain.AccountStatusError, domain.SessionTierAuthRequired, err.Error())
		return err
	}
	acc, err := d.transport.GetAccount(ctx)
	if err != nil {
		if errors.Is(err, domain.ErrAuthRequired) {
			d.SetState(domain.AccountStatusAuthRequired, domain.SessionTierAuthRequired, "authentication required")
			d.ensureEventPump()
			return nil
		}
		d.MarkStopped(err.Error())
		d.SetState(domain.AccountStatusError, domain.SessionTierAuthRequired, err.Error())
		return err
	}
	if acc.LoggedIn || strings.EqualFold(acc.Status, "online") {
		d.SetState(domain.AccountStatusOnline, domain.SessionTierAuthenticated, "connected")
	} else {
		msg := acc.StatusError
		if msg == "" {
			msg = "login required"
		}
		d.SetState(domain.AccountStatusAuthRequired, domain.SessionTierAuthRequired, msg)
	}
	d.ensureEventPump()
	return nil
}

func (d *Driver) ensureEventPump() {
	d.mu.Lock()
	if d.pumpStop != nil || d.Status() == domain.AccountStatusStopped {
		d.mu.Unlock()
		return
	}
	pumpCtx, cancel := context.WithCancel(context.Background())
	d.pumpStop = cancel
	d.pumpWG.Add(1)
	d.mu.Unlock()
	go d.runEventPump(pumpCtx)
}

func (d *Driver) Stop(ctx context.Context) error {
	d.authMgr.Reset()
	d.MarkStopped("stopped")
	d.mu.Lock()
	cancel := d.pumpStop
	d.pumpStop = nil
	d.mu.Unlock()

	if cancel != nil {
		cancel()
	}

	done := make(chan struct{})
	go func() {
		d.pumpWG.Wait()
		close(done)
	}()

	var waitErr error
	select {
	case <-done:
	case <-ctx.Done():
		waitErr = mapNativeError(ctx.Err())
	}
	if closeErr := d.transport.Close(); closeErr != nil && waitErr == nil {
		waitErr = closeErr
	}
	return waitErr
}

func (d *Driver) ResolveCapabilities(_ context.Context) capability.Report {
	return d.BaseCapabilities(capability.AuthQR)
}

func (d *Driver) runEventPump(ctx context.Context) {
	defer d.pumpWG.Done()

	backoff := 100 * time.Millisecond
	newest := true
	for {
		if ctx.Err() != nil {
			return
		}
		d.mu.RLock()
		cursor := d.lastCursor
		d.mu.RUnlock()

		ch, err := d.transport.OpenEventStream(ctx, cursor, newest && cursor == "")
		if err != nil {
			if errors.Is(err, domain.ErrCursorExpired) {
				d.mu.Lock()
				d.lastCursor = ""
				d.mu.Unlock()
				newest = true
				continue
			}
			select {
			case <-ctx.Done():
				return
			case <-time.After(backoff):
				if backoff < 5*time.Second {
					backoff *= 2
				}
				continue
			}
		}
		backoff = 100 * time.Millisecond
		newest = false

		for {
			select {
			case <-ctx.Done():
				return
			case ev, ok := <-ch:
				if !ok {
					goto reconnect
				}
				d.handleStreamEvent(ev)
			}
		}
	reconnect:
		select {
		case <-ctx.Done():
			return
		case <-time.After(backoff):
		}
	}
}

func (d *Driver) handleStreamEvent(ev StreamEvent) {
	if ev.Cursor != "" {
		d.mu.Lock()
		d.lastCursor = ev.Cursor
		d.mu.Unlock()
	}
	if ev.Kind == "session_error" {
		msg := "session expired or rejected; re-authentication required"
		if len(ev.Data) > 0 {
			var payload map[string]any
			if json.Unmarshal(ev.Data, &payload) == nil {
				if errText, _ := payload["error"].(string); strings.TrimSpace(errText) != "" {
					msg = errText
				}
			}
		}
		if d.Status() != domain.AccountStatusStopped {
			d.SetState(domain.AccountStatusAuthRequired, domain.SessionTierAuthRequired, msg)
			d.Emit(domain.EventEnvelope{
				Topic:     domain.EventTopicAccountStatus,
				AccountID: d.Config().AccountID,
				Platform:  Platform,
				Timestamp: parseRFC3339Or(ev.Timestamp, d.Now()),
				Account: &domain.Account{
					AccountID:     d.Config().AccountID,
					ProviderID:    ProviderType,
					Platform:      Platform,
					Status:        domain.AccountStatusAuthRequired,
					SessionTier:   domain.SessionTierAuthRequired,
					StatusMessage: msg,
				},
			})
		}
	}

	env := d.translateStreamEvent(ev)
	if env.Topic == "" {
		return
	}
	d.Emit(env)
}

func (d *Driver) translateStreamEvent(ev StreamEvent) domain.EventEnvelope {
	ts := parseRFC3339Or(ev.Timestamp, d.Now())
	env := domain.EventEnvelope{
		EventID:     ev.ID,
		AccountID:   d.Config().AccountID,
		Platform:    Platform,
		Timestamp:   ts,
		PayloadJSON: string(ev.Data),
	}
	if env.EventID == "" {
		env.EventID = ev.Cursor
	}
	if ev.ThreadID != "" {
		subj := domain.ConversationSubject(ev.ThreadID)
		env.Subject = &subj
	}
	switch ev.Kind {
	case "message.committed", "message.updated":
		env.Topic = domain.EventTopicInboundMessage
		var nm NativeMessage
		if len(ev.Data) > 0 && json.Unmarshal(ev.Data, &nm) == nil && nm.ID != "" {
			msg := d.toDomainMessage(nm)
			env.Message = &msg
			if env.Subject == nil {
				subj := msg.Target
				env.Subject = &subj
			}
		}
	case "thread.updated":
		env.Topic = "event.conversation.updated"
	case "thread.read-state":
		env.Topic = "event.conversation.read_state"
	case "operation.updated":
		env.Topic = "event.account.operation"
	case "send.updated":
		env.Topic = "event.messaging.send_updated"
	default:
		if ev.Kind == "" {
			return domain.EventEnvelope{}
		}
		env.Topic = "event.wechat." + ev.Kind
	}
	return env
}

func (d *Driver) requireOnline() error {
	return d.RequireAuthenticated()
}

func (d *Driver) maxMediaReadLimit() int64 {
	return int64(d.transport.maxFileSendLimit())
}

func (d *Driver) resolveMediaBytes(ctx context.Context, ref domain.MediaRef) ([]byte, string, string, error) {
	if err := ref.Validate(); err != nil {
		return nil, "", "", err
	}
	filename := ref.Filename
	mimeType := ref.MimeType
	switch ref.State() {
	case domain.MediaRefStateInline:
		return ref.InlineBytes, filename, mimeType, nil
	case domain.MediaRefStateBlob:
		openFn := d.Host().OpenMedia
		if openFn == nil {
			return nil, "", "", domain.WrapError(domain.ErrUnsupportedCapability, "host OpenMedia callback not configured")
		}
		rc, meta, err := openFn(ctx, ref)
		if err != nil {
			return nil, "", "", err
		}
		defer func() { _ = rc.Close() }()
		data, err := readBoundedBody(rc, d.maxMediaReadLimit())
		if err != nil {
			return nil, "", "", err
		}
		if filename == "" {
			filename = meta.Filename
		}
		if mimeType == "" {
			mimeType = meta.MimeType
		}
		return data, filename, mimeType, nil
	case domain.MediaRefStateRemoteURL:
		rc, mt, fn, _, err := d.transport.DownloadMedia(ctx, extractWeChatMediaID(ref))
		if err != nil {
			return nil, "", "", err
		}
		defer func() { _ = rc.Close() }()
		data, err := readBoundedBody(rc, d.maxMediaReadLimit())
		if err != nil {
			return nil, "", "", err
		}
		if filename == "" {
			filename = fn
		}
		if mimeType == "" {
			mimeType = mt
		}
		return data, filename, mimeType, nil
	default:
		return nil, "", "", domain.WrapError(domain.ErrInvalidArgument, "media reference is empty or provider-id only")
	}
}

func (d *Driver) mediaRefForID(id, rawURL, mimeType, filename string, sizeBytes int64) domain.MediaRef {
	remoteURL := strings.TrimSpace(rawURL)
	var extras domain.Extras
	if id != "" {
		extras = domain.Extras{"wechat.media_id": id}
		remoteURL = ""
	} else if !strings.HasPrefix(remoteURL, "http://") && !strings.HasPrefix(remoteURL, "https://") {
		remoteURL = ""
	}
	return domain.MediaRef{
		ProviderMediaID: id,
		RemoteURL:       remoteURL,
		MimeType:        mimeType,
		Filename:        filename,
		SizeBytes:       sizeBytes,
		Extras:          extras,
	}
}

func parseRFC3339Or(raw string, fallback time.Time) time.Time {
	if raw == "" {
		return fallback
	}
	if t, err := time.Parse(time.RFC3339Nano, raw); err == nil {
		return t
	}
	if t, err := time.Parse(time.RFC3339, raw); err == nil {
		return t
	}
	return fallback
}

func toDomainMessageKind(raw string) domain.MessageKind {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "text":
		return domain.MessageKindText
	case "image", "photo":
		return domain.MessageKindImage
	case "video":
		return domain.MessageKindVideo
	case "audio", "voice":
		return domain.MessageKindAudio
	case "file", "attachment":
		return domain.MessageKindFile
	case "location":
		return domain.MessageKindLocation
	case "link", "url", "article", "share":
		return domain.MessageKindLink
	case "sticker", "emoji":
		return domain.MessageKindSticker
	case "contact", "card", "contact_card":
		return domain.MessageKindContact
	case "system":
		return domain.MessageKindSystem
	case "recalled", "revoked":
		return domain.MessageKindRecalled
	case "pat", "tickle":
		return domain.MessageKindPat
	case "group_note", "solitaire":
		return domain.MessageKindGroupNote
	case "mini_program", "miniprogram":
		return domain.MessageKindMiniProgram
	case "chat_history", "forward_bundle":
		return domain.MessageKindChatHistory
	default:
		return domain.MessageKindCustom
	}
}

func toWireMessageKind(k domain.MessageKind) string {
	if k == domain.MessageKindUnspecified {
		return "text"
	}
	return string(k)
}

func wechatTypeToMessageKind(msgType int, appSubtype *int) domain.MessageKind {
	switch msgType {
	case 1:
		return domain.MessageKindText
	case 3:
		return domain.MessageKindImage
	case 34:
		return domain.MessageKindAudio
	case 42:
		return domain.MessageKindContact
	case 43:
		return domain.MessageKindVideo
	case 47:
		return domain.MessageKindSticker
	case 48:
		return domain.MessageKindLocation
	case 10000:
		return domain.MessageKindSystem
	case 49:
		if appSubtype != nil {
			switch *appSubtype {
			case 5:
				return domain.MessageKindLink
			case 6:
				return domain.MessageKindFile
			case 8:
				return domain.MessageKindSticker
			case 19:
				return domain.MessageKindChatHistory
			case 33, 36:
				return domain.MessageKindMiniProgram
			case 53:
				return domain.MessageKindGroupNote
			case 57:
				return domain.MessageKindText
			}
		}
		return domain.MessageKindLink
	default:
		return domain.MessageKindCustom
	}
}

func (d *Driver) toDomainMessage(nm NativeMessage) domain.Message {
	kind := domain.MessageKindCustom
	if nm.Kind != "" {
		kind = toDomainMessageKind(nm.Kind)
	} else if nm.Type != 0 {
		kind = wechatTypeToMessageKind(nm.Type, nm.AppMessageType)
	}
	text := nm.Text
	if text == "" && nm.Body != nil {
		text = *nm.Body
	}
	replyTo := nm.ReplyToMessageID
	if replyTo == "" && nm.Quote != nil {
		replyTo = firstNonEmpty(nm.Quote.MessageID, nm.Quote.ServerID)
	}
	var mentionIDs []string
	if len(nm.Mentions) > 0 {
		if json.Unmarshal(nm.Mentions, &mentionIDs) != nil {
			var obj struct {
				UserIDs []string `json:"userIds"`
			}
			if json.Unmarshal(nm.Mentions, &obj) == nil {
				mentionIDs = obj.UserIDs
			}
		}
	}
	isOutgoing := nm.IsOutgoing
	if !isOutgoing && nm.Direction != nil && strings.EqualFold(*nm.Direction, "outgoing") {
		isOutgoing = true
	}
	isRecalled := nm.Recalled || nm.Recall != nil
	if isRecalled && kind != domain.MessageKindRecalled {
		kind = domain.MessageKindRecalled
	}
	tsRaw := nm.Timestamp
	if tsRaw == "" && nm.CreatedAt != nil {
		tsRaw = *nm.CreatedAt
	}
	target := domain.ConversationSubject(nm.ThreadID)
	if strings.HasSuffix(nm.ThreadID, "@chatroom") || strings.EqualFold(nm.ThreadKind, "room") || strings.EqualFold(nm.ThreadKind, "group") {
		target = domain.RoomSubject(nm.ThreadID)
	}
	msg := domain.Message{
		Subject:          domain.MessageSubject(nm.ThreadID, nm.ID),
		MessageID:        nm.ID,
		AccountID:        d.Config().AccountID,
		Platform:         Platform,
		Target:           target,
		SenderID:         nm.SenderID,
		SenderName:       nm.SenderName,
		Kind:             kind,
		Text:             text,
		ReplyToMessageID: replyTo,
		MentionIDs:       mentionIDs,
		IsOutgoing:       isOutgoing,
		IsRecalled:       isRecalled,
		Timestamp:        parseRFC3339Or(tsRaw, d.Now()),
	}
	if nm.MediaURL != "" || nm.MediaID != "" {
		msg.Media = []domain.MediaRef{d.mediaRefForID(nm.MediaID, nm.MediaURL, nm.MimeType, nm.Filename, nm.SizeBytes)}
	}
	if len(nm.Extras) > 0 {
		extras := domain.Extras{}
		for k, v := range nm.Extras {
			if strings.Contains(k, ".") {
				extras[k] = v
			}
		}
		if len(extras) > 0 {
			msg.Extras = extras
		}
	}
	return msg
}

func (d *Driver) toSelfEntity(v OwnProfileView) domain.Entity {
	alias := ""
	if v.Alias != nil {
		alias = *v.Alias
	}
	avatarURL := ""
	if v.AvatarAvailable && v.Username != "" {
		avatarURL = "wechat://avatar/" + v.Username
	}
	return domain.Entity{
		Subject:   domain.SelfSubject(),
		AccountID: d.Config().AccountID,
		Platform:  Platform,
		Handle:    alias,
		Name:      firstNonEmpty(v.Nickname, v.Username, v.AccountID),
		AvatarURL: avatarURL,
		Bio:       v.Signature,
		Profile: &domain.ProfileFacet{
			Gender:    v.Gender,
			Country:   v.Region.Country,
			Province:  v.Region.Province,
			City:      v.Region.City,
			PatSuffix: v.PatSuffix,
		},
		Extras: domain.Extras{"wechat.wxid": v.Username},
	}
}

func (d *Driver) toConversationEntity(th NativeThread) domain.Entity {
	id := firstNonEmpty(th.ID, th.PeerID)
	kind := domain.SubjectConversation
	if strings.HasSuffix(id, "@chatroom") || strings.EqualFold(th.Kind, "room") || strings.EqualFold(th.Kind, "group") {
		kind = domain.SubjectRoom
	}
	extras := domain.Extras{}
	if th.Folded {
		extras["wechat.folded"] = true
	}
	if th.MarkedUnread {
		extras["wechat.marked_unread"] = true
	}
	if th.ReadStateVersion != "" {
		extras["wechat.read_state_version"] = th.ReadStateVersion
	}
	ent := domain.Entity{
		Subject:   domain.SubjectRef{Kind: kind, ID: id},
		AccountID: d.Config().AccountID,
		Platform:  Platform,
		Name:      th.DisplayName,
		Alias:     th.Remark,
		AvatarURL: th.AvatarURL,
		Conversation: &domain.ConversationFacet{
			Muted:          th.Muted,
			Pinned:         th.Pinned,
			UnreadCount:    th.UnreadCount,
			LastActivityAt: parseRFC3339Or(th.LastActivityAt, time.Time{}),
		},
		Extras: extras,
	}
	if kind == domain.SubjectRoom {
		ent.Room = &domain.RoomFacet{
			Topic:       th.DisplayName,
			MemberCount: th.MemberCount,
			Muted:       th.Muted,
		}
	}
	return ent
}

func (d *Driver) toUserEntity(c NativeContact) domain.Entity {
	id := firstNonEmpty(c.ID, c.Username)
	extras := domain.Extras{}
	if c.Description != "" {
		extras["wechat.description"] = c.Description
	}
	if ver := firstNonEmpty(c.PrivacyVersion, c.Version); ver != "" {
		extras["wechat.version"] = ver
	}
	isFriend := c.IsFriend || strings.EqualFold(c.Relation, "friend")
	return domain.Entity{
		Subject:   domain.UserSubject(id),
		AccountID: d.Config().AccountID,
		Platform:  Platform,
		Handle:    c.Alias,
		Name:      firstNonEmpty(c.Nickname, c.DisplayName),
		Alias:     c.Remark,
		AvatarURL: c.AvatarURL,
		Bio:       c.Signature,
		Tags:      []string(c.Labels),
		Relation: &domain.RelationFacet{
			IsFriend:  isFriend,
			IsBlocked: c.Blocked,
			IsStarred: c.Starred,
		},
		UpdatedAt: parseRFC3339Or(c.UpdatedAt, time.Time{}),
		Extras:    extras,
	}
}

func (d *Driver) toRoomEntity(g NativeGroup) domain.Entity {
	id := firstNonEmpty(g.ID, g.RoomID)
	extras := domain.Extras{}
	if g.JoinApproval {
		extras["wechat.join_approval"] = true
	}
	if g.MyDisplayName != "" {
		extras["wechat.my_display_name"] = g.MyDisplayName
	}
	if g.Remark != "" {
		extras["wechat.remark"] = g.Remark
	}
	if g.SavedToContacts {
		extras["wechat.saved_to_contacts"] = true
	}
	if len(g.AdminIDs) > 0 {
		extras["wechat.admin_ids"] = append([]string(nil), g.AdminIDs...)
	}
	if g.AnnouncementEditor != "" {
		extras["wechat.announcement_editor"] = g.AnnouncementEditor
	}
	if g.AnnouncementPublishedAt != "" {
		extras["wechat.announcement_published_at"] = g.AnnouncementPublishedAt
	}
	return domain.Entity{
		Subject:   domain.RoomSubject(id),
		AccountID: d.Config().AccountID,
		Platform:  Platform,
		Name:      firstNonEmpty(g.Name, g.Topic, g.DisplayName),
		AvatarURL: g.AvatarURL,
		Room: &domain.RoomFacet{
			Topic:        firstNonEmpty(g.Name, g.Topic, g.DisplayName),
			Announcement: g.Announcement,
			OwnerID:      g.OwnerID,
			MemberCount:  g.MemberCount,
		},
		CreatedAt: parseRFC3339Or(g.CreatedAt, time.Time{}),
		Extras:    extras,
	}
}
