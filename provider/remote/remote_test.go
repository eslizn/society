package remote_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/eslizn/society/core/capability"
	"github.com/eslizn/society/core/domain"
	"github.com/eslizn/society/core/seam/provider"
	"github.com/eslizn/society/provider/remote"
	"github.com/eslizn/society/testing/societytest"
)

// -----------------------------------------------------------------------------
// Fake zero-dep Dispatcher for provider/remote unit tests
// -----------------------------------------------------------------------------

type dispatchRecord struct {
	nodeID      string
	accountID   string
	method      string
	payloadJSON string
	timeout     time.Duration
}

type fakeDispatcher struct {
	mu       sync.RWMutex
	online   map[string]bool
	handlers map[string]func(ctx context.Context, rec dispatchRecord) (string, error)
	calls    []dispatchRecord
	subs     map[string][]chan domain.EventEnvelope
}

func newFakeDispatcher() *fakeDispatcher {
	return &fakeDispatcher{
		online:   make(map[string]bool),
		handlers: make(map[string]func(ctx context.Context, rec dispatchRecord) (string, error)),
		subs:     make(map[string][]chan domain.EventEnvelope),
	}
}

func (d *fakeDispatcher) SetOnline(nodeID string, on bool) {
	d.mu.Lock()
	d.online[nodeID] = on
	d.mu.Unlock()
}

func (d *fakeDispatcher) Handle(method string, fn func(ctx context.Context, rec dispatchRecord) (string, error)) {
	d.mu.Lock()
	d.handlers[method] = fn
	d.mu.Unlock()
}

func (d *fakeDispatcher) Dispatch(ctx context.Context, nodeID, accountID, method, payloadJSON string, timeout time.Duration) (string, error) {
	rec := dispatchRecord{
		nodeID:      nodeID,
		accountID:   accountID,
		method:      method,
		payloadJSON: payloadJSON,
		timeout:     timeout,
	}
	d.mu.Lock()
	d.calls = append(d.calls, rec)
	fn := d.handlers[method]
	d.mu.Unlock()

	if fn == nil {
		return "", domain.WrapError(domain.ErrUnsupportedCapability, "unhandled method "+method)
	}
	return fn(ctx, rec)
}

func (d *fakeDispatcher) IsNodeOnline(nodeID string) bool {
	d.mu.RLock()
	defer d.mu.RUnlock()
	return d.online[nodeID]
}

func (d *fakeDispatcher) SubscribeNodeEvents(nodeID string) (<-chan domain.EventEnvelope, func()) {
	ch := make(chan domain.EventEnvelope, 32)
	d.mu.Lock()
	d.subs[nodeID] = append(d.subs[nodeID], ch)
	d.mu.Unlock()

	var once sync.Once
	unsub := func() {
		once.Do(func() {
			d.mu.Lock()
			list := d.subs[nodeID]
			for i, c := range list {
				if c == ch {
					d.subs[nodeID] = append(list[:i], list[i+1:]...)
					break
				}
			}
			d.mu.Unlock()
			close(ch)
		})
	}
	return ch, unsub
}

func (d *fakeDispatcher) Emit(nodeID string, ev domain.EventEnvelope) {
	d.mu.RLock()
	list := append([]chan domain.EventEnvelope(nil), d.subs[nodeID]...)
	d.mu.RUnlock()
	for _, ch := range list {
		ch <- ev
	}
}

func mustJSON(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("json.Marshal: %v", err)
	}
	return string(b)
}

// -----------------------------------------------------------------------------
// Factory & Lifecycle Tests
// -----------------------------------------------------------------------------

func TestRemoteFactoryValidationAndDefaults(t *testing.T) {
	t.Parallel()
	disp := newFakeDispatcher()

	if _, err := remote.NewFactory(provider.ProviderDescriptor{Type: "xhs.rpa", NodeID: "n1"}, nil); !errors.Is(err, domain.ErrInvalidArgument) {
		t.Fatalf("nil dispatcher err=%v, want ErrInvalidArgument", err)
	}
	if _, err := remote.NewFactory(provider.ProviderDescriptor{Type: "invalid", NodeID: "n1"}, disp); !errors.Is(err, domain.ErrInvalidArgument) {
		t.Fatalf("invalid type err=%v, want ErrInvalidArgument", err)
	}
	if _, err := remote.NewFactory(provider.ProviderDescriptor{Type: "xhs.rpa"}, disp); !errors.Is(err, domain.ErrInvalidArgument) {
		t.Fatalf("empty node_id err=%v, want ErrInvalidArgument", err)
	}
	if _, err := remote.NewFactory(provider.ProviderDescriptor{Type: "xhs.rpa", Platform: "wechat", NodeID: "n1"}, disp); !errors.Is(err, domain.ErrInvalidArgument) {
		t.Fatalf("mismatched platform err=%v, want ErrInvalidArgument", err)
	}

	f, err := remote.NewFactory(provider.ProviderDescriptor{
		Type:       "xhs.rpa",
		NodeID:     "worker-xhs-1",
		StaticCaps: capability.NewSet(capability.PublishText, capability.MessagingSend),
		Extras: domain.Extras{
			"remote.webhook_spec": map[string]any{
				"methods":       []string{"GET", "POST"},
				"verify_header": "X-XHS-Sig",
			},
		},
	}, disp, remote.WithDefaultTimeout(5*time.Second))
	if err != nil {
		t.Fatalf("NewFactory: %v", err)
	}

	desc := f.Descriptor()
	if desc.Platform != "xhs" || !desc.Remote || desc.DisplayName != "xhs.rpa" {
		t.Fatalf("unexpected descriptor defaults: %+v", desc)
	}
	if !desc.StaticCaps.Has(capability.RuntimeRemoteBridge) {
		t.Fatalf("expected RuntimeRemoteBridge in StaticCaps: %v", desc.StaticCaps.Strings())
	}

	drv, err := f.NewDriver(context.Background(), provider.AccountConfig{AccountID: "acc-1"}, provider.HostServices{})
	if err != nil {
		t.Fatalf("NewDriver: %v", err)
	}
	wh, ok := provider.As[provider.WebhookInboundPort](drv)
	if !ok {
		t.Fatalf("expected RemoteDriver to implement WebhookInboundPort")
	}
	spec := wh.WebhookSpec()
	if spec.VerifyHeader != "X-XHS-Sig" || len(spec.Methods) != 2 {
		t.Fatalf("unexpected webhook spec: %+v", spec)
	}
}

func TestRemoteDriverOnlineOfflineCapabilityDegradation(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	disp := newFakeDispatcher()
	disp.SetOnline("node-xhs", true)

	f, err := remote.NewFactory(provider.ProviderDescriptor{
		Type:        "xhs.rpa",
		DisplayName: "Xiaohongshu RPA",
		NodeID:      "node-xhs",
		StaticCaps:  capability.NewSet(capability.MessagingSend, capability.PublishText),
	}, disp)
	if err != nil {
		t.Fatalf("NewFactory: %v", err)
	}

	drv, err := f.NewDriver(ctx, provider.AccountConfig{AccountID: "acc-xhs-1"}, provider.HostServices{})
	if err != nil {
		t.Fatalf("NewDriver: %v", err)
	}
	rdrv := drv.(*remote.RemoteDriver)

	// Before Start: stopped.
	if h := rdrv.Health(ctx); h.Status != domain.AccountStatusStopped {
		t.Fatalf("Health before Start = %q, want stopped", h.Status)
	}
	if rep := rdrv.ResolveCapabilities(ctx); rep.ActiveCaps.Len() != 0 {
		t.Fatalf("expected empty ActiveCaps before Start, got %v", rep.ActiveCaps.Strings())
	}

	// Start (idempotent).
	if err := rdrv.Start(ctx); err != nil {
		t.Fatalf("Start: %v", err)
	}
	if err := rdrv.Start(ctx); err != nil {
		t.Fatalf("second Start: %v", err)
	}
	if h := rdrv.Health(ctx); h.Status != domain.AccountStatusOnline {
		t.Fatalf("Health after Start = %q, want online", h.Status)
	}

	// Online capability report: declared caps active, undeclared caps explained.
	repOnline := rdrv.ResolveCapabilities(ctx)
	if !repOnline.Has(capability.MessagingSend) || !repOnline.Has(capability.PublishText) || !repOnline.Has(capability.RuntimeRemoteBridge) {
		t.Fatalf("expected declared caps active when online, got %v", repOnline.ActiveCaps.Strings())
	}
	if repOnline.Has(capability.AnalyticsAccount) {
		t.Fatalf("undeclared capability AnalyticsAccount should not be active")
	}
	if reason, ok := repOnline.Reason(capability.AnalyticsAccount); !ok || reason.IsZero() {
		t.Fatalf("expected DisabledReasons entry for undeclared capability AnalyticsAccount")
	}

	// Calling undeclared port returns ErrUnsupportedCapability with Remediation.
	_, err = rdrv.GetAccountMetrics(ctx, provider.GetAccountMetricsRequest{})
	if !errors.Is(err, domain.ErrUnsupportedCapability) {
		t.Fatalf("undeclared AnalyticsPort err=%v, want ErrUnsupportedCapability", err)
	}
	if de, ok := domain.AsDomainError(err); !ok || strings.TrimSpace(de.Remediation) == "" {
		t.Fatalf("ErrUnsupportedCapability must include Remediation, got %+v", de)
	}

	// Take node offline -> ALL runtime caps disabled with ErrRemoteNodeOffline reason & warning chip!
	disp.SetOnline("node-xhs", false)

	if h := rdrv.Health(ctx); h.Status != domain.AccountStatusDegraded {
		t.Fatalf("Health when offline = %q, want degraded", h.Status)
	}
	repOffline := rdrv.ResolveCapabilities(ctx)
	if repOffline.ActiveCaps.Len() != 0 {
		t.Fatalf("expected all ActiveCaps disabled when node offline, got %v", repOffline.ActiveCaps.Strings())
	}
	for _, c := range repOffline.StaticCaps.Slice() {
		reason, ok := repOffline.Reason(c)
		if !ok || !strings.Contains(reason.Resolve(nil, "en-US"), domain.ErrRemoteNodeOffline.Error()) {
			t.Errorf("offline cap %q missing ErrRemoteNodeOffline reason: %+v", c, reason)
		}
	}
	foundWarningChip := false
	for _, chip := range repOffline.SummaryChips {
		if chip.Key == "remote.node_offline" && !chip.Enabled && chip.Tone == "warning" {
			foundWarningChip = true
		}
	}
	if !foundWarningChip {
		t.Fatalf("expected remote.node_offline warning chip in %+v", repOffline.SummaryChips)
	}

	// Calling a declared capability while offline returns ErrRemoteNodeOffline (retryable + remediation).
	_, err = rdrv.SendMessage(ctx, provider.SendMessageRequest{
		TargetID: "user-1",
		Kind:     domain.MessageKindText,
		Text:     "hello",
	})
	if !errors.Is(err, domain.ErrRemoteNodeOffline) {
		t.Fatalf("SendMessage while offline err=%v, want ErrRemoteNodeOffline", err)
	}
	if de, ok := domain.AsDomainError(err); !ok || !de.Retryable || de.Remediation == "" {
		t.Fatalf("ErrRemoteNodeOffline should carry retryable+remediation, got %+v", de)
	}

	// Stop (idempotent).
	if err := rdrv.Stop(ctx); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	if err := rdrv.Stop(ctx); err != nil {
		t.Fatalf("second Stop: %v", err)
	}
	if h := rdrv.Health(ctx); h.Status != domain.AccountStatusStopped {
		t.Fatalf("Health after Stop = %q, want stopped", h.Status)
	}

	// Starting while node is offline must fail with ErrRemoteNodeOffline.
	if err := rdrv.Start(ctx); !errors.Is(err, domain.ErrRemoteNodeOffline) {
		t.Fatalf("Start while offline err=%v, want ErrRemoteNodeOffline", err)
	}
}

// -----------------------------------------------------------------------------
// All 9 Optional Ports Dispatch Tests
// -----------------------------------------------------------------------------

func TestRemoteDriverAll9PortsDispatchAndEvents(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	disp := newFakeDispatcher()
	disp.SetOnline("node-all", true)

	// Wire fake remote handlers for all 9 ports.
	disp.Handle(remote.MethodAccountStart, func(_ context.Context, _ dispatchRecord) (string, error) { return `{}`, nil })
	disp.Handle(remote.MethodAccountStop, func(_ context.Context, _ dispatchRecord) (string, error) { return `{}`, nil })

	// 1. AuthPort
	disp.Handle(remote.MethodAuthStart, func(_ context.Context, _ dispatchRecord) (string, error) {
		return mustJSON(t, domain.AuthChallenge{SessionID: "sess-1", Kind: domain.AuthStepKindQRCode, QRCodeURL: "https://qr.test/1"}), nil
	})
	disp.Handle(remote.MethodAuthSubmit, func(_ context.Context, _ dispatchRecord) (string, error) {
		return mustJSON(t, domain.AuthChallenge{SessionID: "sess-1", Kind: domain.AuthStepKindCompleted}), nil
	})
	disp.Handle(remote.MethodAuthWatch, func(_ context.Context, _ dispatchRecord) (string, error) {
		return mustJSON(t, domain.AuthChallenge{SessionID: "sess-1", Kind: domain.AuthStepKindQRCode}), nil
	})
	disp.Handle(remote.MethodAuthLogout, func(_ context.Context, _ dispatchRecord) (string, error) { return `{}`, nil })

	// 2. MessagingPort
	disp.Handle(remote.MethodMessagingSend, func(_ context.Context, rec dispatchRecord) (string, error) {
		var req provider.SendMessageRequest
		_ = json.Unmarshal([]byte(rec.payloadJSON), &req)
		return mustJSON(t, domain.Message{MessageID: "m-1", Text: req.Text, Kind: req.Kind, IsOutgoing: true}), nil
	})
	disp.Handle(remote.MethodMessagingReply, func(_ context.Context, rec dispatchRecord) (string, error) {
		var req provider.ReplyMessageRequest
		_ = json.Unmarshal([]byte(rec.payloadJSON), &req)
		return mustJSON(t, domain.Message{MessageID: "m-2", ReplyToMessageID: req.ReplyToMessageID, Text: req.Text}), nil
	})
	disp.Handle(remote.MethodMessagingRecall, func(_ context.Context, _ dispatchRecord) (string, error) { return `{}`, nil })
	disp.Handle(remote.MethodMessagingEdit, func(_ context.Context, rec dispatchRecord) (string, error) {
		var req provider.EditMessageRequest
		_ = json.Unmarshal([]byte(rec.payloadJSON), &req)
		return mustJSON(t, domain.Message{MessageID: req.MessageID, Text: req.Text, IsEdited: true}), nil
	})
	disp.Handle(remote.MethodMessagingForward, func(_ context.Context, _ dispatchRecord) (string, error) {
		return mustJSON(t, []domain.Message{{MessageID: "m-fwd-1", TargetID: "u-2"}}), nil
	})
	disp.Handle(remote.MethodMessagingList, func(_ context.Context, _ dispatchRecord) (string, error) {
		return mustJSON(t, provider.ListMessagesResult{Messages: []domain.Message{{MessageID: "m-1"}}}), nil
	})
	disp.Handle(remote.MethodMessagingMarkRead, func(_ context.Context, _ dispatchRecord) (string, error) { return `{}`, nil })

	// 3. DirectoryPort
	disp.Handle(remote.MethodDirectoryListTargets, func(_ context.Context, _ dispatchRecord) (string, error) {
		return mustJSON(t, provider.ListTargetsResult{Targets: []domain.Target{{TargetID: "t-1", Kind: domain.TargetKindUser}}}), nil
	})
	disp.Handle(remote.MethodDirectoryGetContact, func(_ context.Context, _ dispatchRecord) (string, error) {
		return mustJSON(t, domain.Contact{ContactID: "c-1", Name: "Alice"}), nil
	})
	disp.Handle(remote.MethodDirectorySearchContacts, func(_ context.Context, _ dispatchRecord) (string, error) {
		return mustJSON(t, provider.SearchContactsResult{Contacts: []domain.Contact{{ContactID: "c-1"}}}), nil
	})
	disp.Handle(remote.MethodDirectorySetContactAlias, func(_ context.Context, rec dispatchRecord) (string, error) {
		var req remote.SetContactAliasRequest
		_ = json.Unmarshal([]byte(rec.payloadJSON), &req)
		return mustJSON(t, domain.Contact{ContactID: req.ContactID, Alias: req.Alias}), nil
	})
	disp.Handle(remote.MethodDirectorySync, func(_ context.Context, _ dispatchRecord) (string, error) {
		return mustJSON(t, provider.SyncDirectoryResult{ContactsSynced: 5, TargetsSynced: 3}), nil
	})
	disp.Handle(remote.MethodDirectoryHandleFriendship, func(_ context.Context, _ dispatchRecord) (string, error) {
		return mustJSON(t, provider.HandleFriendshipResult{Handled: true}), nil
	})

	// 4. RoomModerationPort
	disp.Handle(remote.MethodRoomGet, func(_ context.Context, _ dispatchRecord) (string, error) {
		return mustJSON(t, domain.Room{RoomID: "r-1", Topic: "Dev"}), nil
	})
	disp.Handle(remote.MethodRoomListMembers, func(_ context.Context, _ dispatchRecord) (string, error) {
		return mustJSON(t, provider.ListRoomMembersResult{Members: []domain.RoomMember{{MemberID: "u-1"}}}), nil
	})
	disp.Handle(remote.MethodRoomAddMembers, func(_ context.Context, _ dispatchRecord) (string, error) {
		return mustJSON(t, provider.RoomMembersMutationResult{SucceededIDs: []string{"u-2"}}), nil
	})
	disp.Handle(remote.MethodRoomRemoveMembers, func(_ context.Context, _ dispatchRecord) (string, error) {
		return mustJSON(t, provider.RoomMembersMutationResult{SucceededIDs: []string{"u-2"}}), nil
	})
	disp.Handle(remote.MethodRoomSetTopic, func(_ context.Context, rec dispatchRecord) (string, error) {
		var req remote.SetRoomTopicRequest
		_ = json.Unmarshal([]byte(rec.payloadJSON), &req)
		return mustJSON(t, domain.Room{RoomID: req.RoomID, Topic: req.Topic}), nil
	})
	disp.Handle(remote.MethodRoomSetAnnounce, func(_ context.Context, rec dispatchRecord) (string, error) {
		var req remote.SetRoomAnnounceRequest
		_ = json.Unmarshal([]byte(rec.payloadJSON), &req)
		return mustJSON(t, domain.Room{RoomID: req.RoomID, Announcement: req.Announcement}), nil
	})
	disp.Handle(remote.MethodRoomRestrictMember, func(_ context.Context, _ dispatchRecord) (string, error) {
		return mustJSON(t, provider.RestrictMemberResult{Applied: true}), nil
	})
	disp.Handle(remote.MethodRoomPinMessage, func(_ context.Context, _ dispatchRecord) (string, error) {
		return mustJSON(t, remote.PinMessageResponse{Pinned: true}), nil
	})

	// 5. PublishingPort
	disp.Handle(remote.MethodPublishContent, func(_ context.Context, rec dispatchRecord) (string, error) {
		var req provider.PublishContentRequest
		_ = json.Unmarshal([]byte(rec.payloadJSON), &req)
		return mustJSON(t, domain.Publication{PublicationID: "pub-1", Kind: req.Kind, Status: domain.PublishStatusPublished, Title: req.Title}), nil
	})
	disp.Handle(remote.MethodPublishSaveDraft, func(_ context.Context, _ dispatchRecord) (string, error) {
		return mustJSON(t, domain.ContentDraft{DraftID: "draft-1", Title: "Draft"}), nil
	})
	disp.Handle(remote.MethodPublishSchedule, func(_ context.Context, _ dispatchRecord) (string, error) {
		return mustJSON(t, domain.Publication{PublicationID: "pub-2", Status: domain.PublishStatusScheduled}), nil
	})
	disp.Handle(remote.MethodPublishGetStatus, func(_ context.Context, _ dispatchRecord) (string, error) {
		return mustJSON(t, domain.Publication{PublicationID: "pub-1", Status: domain.PublishStatusPublished}), nil
	})
	disp.Handle(remote.MethodPublishDelete, func(_ context.Context, _ dispatchRecord) (string, error) { return `{}`, nil })

	// 6. EngagementPort
	disp.Handle(remote.MethodEngageListComments, func(_ context.Context, _ dispatchRecord) (string, error) {
		return mustJSON(t, provider.ListCommentsResult{Comments: []domain.Comment{{CommentID: "cm-1", Text: "nice"}}}), nil
	})
	disp.Handle(remote.MethodEngageReplyComment, func(_ context.Context, _ dispatchRecord) (string, error) {
		return mustJSON(t, domain.Comment{CommentID: "cm-2", Text: "thanks"}), nil
	})
	disp.Handle(remote.MethodEngageDeleteComment, func(_ context.Context, _ dispatchRecord) (string, error) { return `{}`, nil })
	disp.Handle(remote.MethodEngagePinComment, func(_ context.Context, _ dispatchRecord) (string, error) {
		return mustJSON(t, domain.Comment{CommentID: "cm-1", Pinned: true}), nil
	})
	disp.Handle(remote.MethodEngageSetReaction, func(_ context.Context, _ dispatchRecord) (string, error) {
		return mustJSON(t, remote.SetReactionResponse{Active: true}), nil
	})

	// 7. MediaPort
	disp.Handle(remote.MethodMediaUpload, func(_ context.Context, _ dispatchRecord) (string, error) {
		return mustJSON(t, domain.MediaRef{RemoteURL: "https://cdn.test/img.png", MimeType: "image/png"}), nil
	})
	disp.Handle(remote.MethodMediaDownload, func(_ context.Context, rec dispatchRecord) (string, error) {
		var ref domain.MediaRef
		_ = json.Unmarshal([]byte(rec.payloadJSON), &ref)
		if ref.BlobSHA256 != "" {
			return mustJSON(t, remote.DownloadMediaResponse{BlobSHA256: ref.BlobSHA256}), nil
		}
		return mustJSON(t, remote.DownloadMediaResponse{
			Meta: domain.BlobMeta{MimeType: "text/plain", Filename: "a.txt"},
			Data: []byte("hello-bytes"),
		}), nil
	})
	disp.Handle(remote.MethodMediaResolveRef, func(_ context.Context, _ dispatchRecord) (string, error) {
		return mustJSON(t, domain.MediaRef{RemoteURL: "https://cdn.test/resolved.png"}), nil
	})

	// 8. AnalyticsPort
	disp.Handle(remote.MethodAnalyticsAccount, func(_ context.Context, _ dispatchRecord) (string, error) {
		return mustJSON(t, domain.MetricSnapshot{SubjectID: "acc-1", Counters: map[string]float64{"followers": 4200}}), nil
	})
	disp.Handle(remote.MethodAnalyticsContent, func(_ context.Context, _ dispatchRecord) (string, error) {
		return mustJSON(t, domain.MetricSnapshot{SubjectID: "pub-1", Counters: map[string]float64{"likes": 99}}), nil
	})

	// 9. WebhookInboundPort
	disp.Handle(remote.MethodWebhookHandle, func(_ context.Context, _ dispatchRecord) (string, error) {
		return mustJSON(t, provider.WebhookResponse{StatusCode: http.StatusOK, Body: []byte("accepted")}), nil
	})

	f, err := remote.NewFactory(provider.ProviderDescriptor{
		Type:       "wechat.personal",
		NodeID:     "node-all",
		StaticCaps: capability.NewSet(capability.AllCaps()...),
	}, disp)
	if err != nil {
		t.Fatalf("NewFactory: %v", err)
	}

	drv, err := f.NewDriver(ctx, provider.AccountConfig{AccountID: "acc-1"}, provider.HostServices{
		ResolveBlob: func(_ context.Context, sha string) ([]byte, domain.BlobMeta, error) {
			return []byte("blob-from-hub"), domain.BlobMeta{BlobSHA256: sha, SizeBytes: 13}, nil
		},
	})
	if err != nil {
		t.Fatalf("NewDriver: %v", err)
	}
	rdrv := drv.(*remote.RemoteDriver)
	if err := rdrv.Start(ctx); err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer rdrv.Stop(ctx)

	// 1. AuthPort
	ch, err := rdrv.StartAuth(ctx, provider.StartAuthRequest{Method: "qr"})
	if err != nil || ch.SessionID != "sess-1" || ch.AccountID != "acc-1" {
		t.Fatalf("StartAuth: ch=%+v err=%v", ch, err)
	}
	watchCtx, watchCancel := context.WithCancel(ctx)
	defer watchCancel()
	authStream, err := rdrv.WatchAuth(watchCtx, "sess-1")
	if err != nil {
		t.Fatalf("WatchAuth: %v", err)
	}
	first := <-authStream
	if first.Kind != domain.AuthStepKindQRCode {
		t.Fatalf("first WatchAuth frame = %+v", first)
	}
	disp.Emit("node-all", domain.EventEnvelope{
		Topic:       "event.auth.challenge",
		AccountID:   "acc-1",
		PayloadJSON: mustJSON(t, domain.AuthChallenge{SessionID: "sess-1", Kind: domain.AuthStepKindCompleted}),
	})
	second := <-authStream
	if second.Kind != domain.AuthStepKindCompleted {
		t.Fatalf("second WatchAuth frame = %+v", second)
	}
	if _, err := rdrv.SubmitAuth(ctx, domain.AuthSubmission{SessionID: "sess-1", Code: "1234"}); err != nil {
		t.Fatalf("SubmitAuth: %v", err)
	}
	if err := rdrv.Logout(ctx); err != nil {
		t.Fatalf("Logout: %v", err)
	}

	// 2. MessagingPort
	msg, err := rdrv.SendMessage(ctx, provider.SendMessageRequest{TargetID: "u-1", Kind: domain.MessageKindText, Text: "hi"})
	if err != nil || msg.MessageID != "m-1" || msg.AccountID != "acc-1" || msg.Platform != "wechat" {
		t.Fatalf("SendMessage: msg=%+v err=%v", msg, err)
	}
	if _, err := rdrv.ReplyMessage(ctx, provider.ReplyMessageRequest{TargetID: "u-1", ReplyToMessageID: "m-1", Text: "re"}); err != nil {
		t.Fatalf("ReplyMessage: %v", err)
	}
	if err := rdrv.RecallMessage(ctx, provider.RecallMessageRequest{TargetID: "u-1", MessageID: "m-1"}); err != nil {
		t.Fatalf("RecallMessage: %v", err)
	}
	if _, err := rdrv.EditMessage(ctx, provider.EditMessageRequest{TargetID: "u-1", MessageID: "m-1", Text: "edited"}); err != nil {
		t.Fatalf("EditMessage: %v", err)
	}
	if fwds, err := rdrv.ForwardMessage(ctx, provider.ForwardMessageRequest{MessageID: "m-1", DestinationTargetIDs: []string{"u-2"}}); err != nil || len(fwds) != 1 {
		t.Fatalf("ForwardMessage: fwds=%+v err=%v", fwds, err)
	}
	if list, err := rdrv.ListMessages(ctx, provider.ListMessagesRequest{TargetID: "u-1"}); err != nil || len(list.Messages) != 1 {
		t.Fatalf("ListMessages: list=%+v err=%v", list, err)
	}
	if err := rdrv.MarkRead(ctx, provider.MarkReadRequest{TargetID: "u-1", UpToMessageID: "m-1"}); err != nil {
		t.Fatalf("MarkRead: %v", err)
	}

	// 3. DirectoryPort
	if res, err := rdrv.ListTargets(ctx, provider.ListTargetsRequest{}); err != nil || len(res.Targets) != 1 {
		t.Fatalf("ListTargets: %+v %v", res, err)
	}
	if c, err := rdrv.GetContact(ctx, "c-1"); err != nil || c.Name != "Alice" {
		t.Fatalf("GetContact: %+v %v", c, err)
	}
	if res, err := rdrv.SearchContacts(ctx, provider.SearchContactsRequest{Query: "Al"}); err != nil || len(res.Contacts) != 1 {
		t.Fatalf("SearchContacts: %+v %v", res, err)
	}
	if c, err := rdrv.SetContactAlias(ctx, "c-1", "Ali"); err != nil || c.Alias != "Ali" {
		t.Fatalf("SetContactAlias: %+v %v", c, err)
	}
	if res, err := rdrv.SyncDirectory(ctx, provider.SyncDirectoryRequest{IncludeContacts: true}); err != nil || res.ContactsSynced != 5 {
		t.Fatalf("SyncDirectory: %+v %v", res, err)
	}
	if res, err := rdrv.HandleFriendship(ctx, provider.HandleFriendshipRequest{Action: domain.FriendshipActionAccept}); err != nil || !res.Handled {
		t.Fatalf("HandleFriendship: %+v %v", res, err)
	}

	// 4. RoomModerationPort
	if r, err := rdrv.GetRoom(ctx, "r-1"); err != nil || r.Topic != "Dev" {
		t.Fatalf("GetRoom: %+v %v", r, err)
	}
	if m, err := rdrv.ListRoomMembers(ctx, provider.ListRoomMembersRequest{RoomID: "r-1"}); err != nil || len(m.Members) != 1 {
		t.Fatalf("ListRoomMembers: %+v %v", m, err)
	}
	if m, err := rdrv.AddRoomMembers(ctx, provider.AddRoomMembersRequest{RoomID: "r-1", MemberIDs: []string{"u-2"}}); err != nil || len(m.SucceededIDs) != 1 {
		t.Fatalf("AddRoomMembers: %+v %v", m, err)
	}
	if m, err := rdrv.RemoveRoomMembers(ctx, provider.RemoveRoomMembersRequest{RoomID: "r-1", MemberIDs: []string{"u-2"}}); err != nil || len(m.SucceededIDs) != 1 {
		t.Fatalf("RemoveRoomMembers: %+v %v", m, err)
	}
	if r, err := rdrv.SetRoomTopic(ctx, "r-1", "New"); err != nil || r.Topic != "New" {
		t.Fatalf("SetRoomTopic: %+v %v", r, err)
	}
	if r, err := rdrv.SetRoomAnnounce(ctx, "r-1", "Notice"); err != nil || r.Announcement != "Notice" {
		t.Fatalf("SetRoomAnnounce: %+v %v", r, err)
	}
	if res, err := rdrv.RestrictMember(ctx, provider.RestrictMemberRequest{RoomID: "r-1", MemberID: "u-2", Restriction: domain.MemberRestrictionKindMute}); err != nil || !res.Applied {
		t.Fatalf("RestrictMember: %+v %v", res, err)
	}
	if pinned, err := rdrv.PinMessage(ctx, provider.PinMessageRequest{TargetID: "r-1", MessageID: "m-1", Pinned: true}); err != nil || !pinned {
		t.Fatalf("PinMessage: %v %v", pinned, err)
	}

	// 5. PublishingPort
	if pub, err := rdrv.PublishContent(ctx, provider.PublishContentRequest{Kind: domain.ContentKindPost, Title: "Hello"}); err != nil || pub.PublicationID != "pub-1" {
		t.Fatalf("PublishContent: %+v %v", pub, err)
	}
	if draft, err := rdrv.SaveDraft(ctx, provider.SaveDraftRequest{Kind: domain.ContentKindPost, Title: "Draft"}); err != nil || draft.DraftID != "draft-1" {
		t.Fatalf("SaveDraft: %+v %v", draft, err)
	}
	if pub, err := rdrv.SchedulePublish(ctx, provider.SchedulePublishRequest{Kind: domain.ContentKindPost, ScheduledAt: time.Now().Add(time.Hour)}); err != nil || pub.Status != domain.PublishStatusScheduled {
		t.Fatalf("SchedulePublish: %+v %v", pub, err)
	}
	if pub, err := rdrv.GetPublishStatus(ctx, "pub-1"); err != nil || pub.Status != domain.PublishStatusPublished {
		t.Fatalf("GetPublishStatus: %+v %v", pub, err)
	}
	if err := rdrv.DeletePublication(ctx, provider.DeletePublicationRequest{PublicationID: "pub-1"}); err != nil {
		t.Fatalf("DeletePublication: %v", err)
	}

	// 6. EngagementPort
	if res, err := rdrv.ListComments(ctx, provider.ListCommentsRequest{ContentID: "pub-1"}); err != nil || len(res.Comments) != 1 {
		t.Fatalf("ListComments: %+v %v", res, err)
	}
	if cm, err := rdrv.ReplyComment(ctx, provider.ReplyCommentRequest{ContentID: "pub-1", Text: "thanks"}); err != nil || cm.CommentID != "cm-2" {
		t.Fatalf("ReplyComment: %+v %v", cm, err)
	}
	if err := rdrv.DeleteComment(ctx, provider.DeleteCommentRequest{ContentID: "pub-1", CommentID: "cm-1"}); err != nil {
		t.Fatalf("DeleteComment: %v", err)
	}
	if cm, err := rdrv.PinComment(ctx, provider.PinCommentRequest{ContentID: "pub-1", CommentID: "cm-1", Pinned: true}); err != nil || !cm.Pinned {
		t.Fatalf("PinComment: %+v %v", cm, err)
	}
	if active, err := rdrv.SetReaction(ctx, provider.SetReactionRequest{SubjectID: "pub-1", SubjectKind: "content", Reaction: "like", Active: true}); err != nil || !active {
		t.Fatalf("SetReaction: %v %v", active, err)
	}

	// 7. MediaPort (inline data + BlobStore fallback)
	if ref, err := rdrv.UploadMedia(ctx, provider.UploadMediaRequest{Ref: domain.MediaRef{InlineBytes: []byte("img")}}); err != nil || ref.RemoteURL == "" {
		t.Fatalf("UploadMedia: %+v %v", ref, err)
	}
	rc, meta, err := rdrv.DownloadMedia(ctx, domain.MediaRef{RemoteURL: "https://cdn.test/a.txt"})
	if err != nil {
		t.Fatalf("DownloadMedia inline: %v", err)
	}
	gotBytes, _ := io.ReadAll(rc)
	_ = rc.Close()
	if string(gotBytes) != "hello-bytes" || meta.Filename != "a.txt" {
		t.Fatalf("DownloadMedia inline got %q meta=%+v", string(gotBytes), meta)
	}
	rc2, meta2, err := rdrv.DownloadMedia(ctx, domain.MediaRef{BlobSHA256: "deadbeef"})
	if err != nil {
		t.Fatalf("DownloadMedia blob: %v", err)
	}
	gotBlob, _ := io.ReadAll(rc2)
	_ = rc2.Close()
	if string(gotBlob) != "blob-from-hub" || meta2.BlobSHA256 != "deadbeef" {
		t.Fatalf("DownloadMedia blob got %q meta=%+v", string(gotBlob), meta2)
	}
	if ref, err := rdrv.ResolveMediaRef(ctx, domain.MediaRef{RemoteURL: "https://cdn.test/raw.png"}); err != nil || ref.RemoteURL != "https://cdn.test/resolved.png" {
		t.Fatalf("ResolveMediaRef: %+v %v", ref, err)
	}

	// 8. AnalyticsPort
	if snap, err := rdrv.GetAccountMetrics(ctx, provider.GetAccountMetricsRequest{}); err != nil || snap.Counters["followers"] != 4200 {
		t.Fatalf("GetAccountMetrics: %+v %v", snap, err)
	}
	if snap, err := rdrv.GetContentMetrics(ctx, provider.GetContentMetricsRequest{ContentID: "pub-1"}); err != nil || snap.Counters["likes"] != 99 {
		t.Fatalf("GetContentMetrics: %+v %v", snap, err)
	}

	// 9. WebhookInboundPort
	if wresp, err := rdrv.HandleWebhook(ctx, provider.WebhookRequest{Method: "POST", Path: "/webhooks/wechat.personal/acc-1"}); err != nil || wresp.StatusCode != http.StatusOK {
		t.Fatalf("HandleWebhook: %+v %v", wresp, err)
	}

	// Inbound event filtering by account ID.
	disp.Emit("node-all", domain.EventEnvelope{EventID: "ev-other", AccountID: "acc-other", Topic: "event.inbound.message"})
	disp.Emit("node-all", domain.EventEnvelope{EventID: "ev-mine", AccountID: "acc-1", Topic: "event.inbound.message"})
	select {
	case ev := <-rdrv.Events():
		if ev.EventID != "ev-mine" {
			// Skip the earlier auth.challenge event if still queued.
			if ev.Topic == "event.auth.challenge" {
				ev = <-rdrv.Events()
			}
		}
		if ev.EventID != "ev-mine" {
			t.Fatalf("expected ev-mine, got %+v", ev)
		}
	case <-time.After(2 * time.Second):
		t.Fatalf("timed out waiting for forwarded event")
	}
}

func TestRemoteDriverErrorNormalizationAndNoGoroutineLeaks(t *testing.T) {
	ctx := context.Background()
	disp := newFakeDispatcher()
	disp.SetOnline("node-err", true)
	disp.Handle(remote.MethodMessagingSend, func(_ context.Context, _ dispatchRecord) (string, error) {
		return "", errors.New("raw tcp reset")
	})

	f, err := remote.NewFactory(provider.ProviderDescriptor{
		Type:       "tiktok.rpa",
		NodeID:     "node-err",
		StaticCaps: capability.NewSet(capability.MessagingSend),
	}, disp)
	if err != nil {
		t.Fatalf("NewFactory: %v", err)
	}

	// Warmup before goroutine baseline.
	drv0, _ := f.NewDriver(ctx, provider.AccountConfig{AccountID: "acc-0"}, provider.HostServices{})
	_ = drv0.Start(ctx)
	_ = drv0.Stop(ctx)
	runtime.GC()
	time.Sleep(10 * time.Millisecond)
	baseline := runtime.NumGoroutine()

	drv, err := f.NewDriver(ctx, provider.AccountConfig{AccountID: "acc-err"}, provider.HostServices{})
	if err != nil {
		t.Fatalf("NewDriver: %v", err)
	}
	rdrv := drv.(*remote.RemoteDriver)
	if err := rdrv.Start(ctx); err != nil {
		t.Fatalf("Start: %v", err)
	}
	_, err = rdrv.SendMessage(ctx, provider.SendMessageRequest{TargetID: "u-1", Kind: domain.MessageKindText, Text: "x"})
	if !errors.Is(err, domain.ErrUpstreamTemporary) {
		t.Fatalf("expected raw transport error normalized to ErrUpstreamTemporary, got %v", err)
	}
	if err := rdrv.Stop(ctx); err != nil {
		t.Fatalf("Stop: %v", err)
	}

	deadline := time.Now().Add(500 * time.Millisecond)
	for time.Now().Before(deadline) {
		runtime.Gosched()
		if runtime.NumGoroutine() <= baseline {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	if after := runtime.NumGoroutine(); after > baseline+1 {
		t.Fatalf("goroutine leak detected: baseline=%d after=%d", baseline, after)
	}
}

// -----------------------------------------------------------------------------
// TCK Conformance Suite (AGENTS.md Iron Rule 5: CoreSuite + all 9 PortSuites)
// -----------------------------------------------------------------------------

func TestRemoteProviderTCK(t *testing.T) {
	now := time.Date(2026, 12, 24, 10, 0, 0, 0, time.UTC)
	disp := newStatefulTCKDispatcher(t, "node-tck", now)

	factory, err := remote.NewFactory(provider.ProviderDescriptor{
		Type:        "xhs.rpa",
		Platform:    "xhs",
		DisplayName: "Xiaohongshu RPA Remote",
		Description: "Stateful mock-dispatched RemoteFactory for societytest TCK",
		Version:     "1.0.0",
		NodeID:      "node-tck",
		StaticCaps:  capability.NewSet(capability.AllCaps()...),
		ConfigSchema: json.RawMessage(`{
			"$schema": "https://json-schema.org/draft/2020-12/schema",
			"type": "object",
			"properties": {
				"cookie": {"type": "string", "secret": true}
			}
		}`),
	}, disp)
	if err != nil {
		t.Fatalf("remote.NewFactory: %v", err)
	}

	societytest.RunProviderTCK(t, societytest.TCKOptions{
		Factory:            factory,
		Now:                func() time.Time { return now },
		TargetID:           "target-alice",
		SecondTargetID:     "target-bob",
		ContactID:          "contact-alice",
		RoomID:             "room-general",
		ExpectWebhookEvent: true,
	})
}

func newStatefulTCKDispatcher(t *testing.T, nodeID string, now time.Time) *fakeDispatcher {
	t.Helper()
	disp := newFakeDispatcher()
	disp.SetOnline(nodeID, true)

	var (
		mu       sync.Mutex
		seq      int
		messages = make(map[string][]domain.Message)
		contacts = map[string]domain.Contact{
			"contact-alice": {ContactID: "contact-alice", Name: "Alice", IsFriend: true},
		}
		rooms = map[string]domain.Room{
			"room-general": {RoomID: "room-general", Topic: "General", MemberCount: 2},
		}
		roomMembers = map[string][]domain.RoomMember{
			"room-general": {{MemberID: "member-1", RoomID: "room-general", Name: "Alice"}},
		}
		pubs     = make(map[string]domain.Publication)
		comments = make(map[string][]domain.Comment)
		mediaMap = make(map[string][]byte)
	)
	nextID := func(prefix string) string {
		seq++
		return fmt.Sprintf("%s-%d", prefix, seq)
	}

	disp.Handle(remote.MethodAccountStart, func(_ context.Context, _ dispatchRecord) (string, error) { return `{}`, nil })
	disp.Handle(remote.MethodAccountStop, func(_ context.Context, _ dispatchRecord) (string, error) { return `{}`, nil })

	// 1. AuthPort
	disp.Handle(remote.MethodAuthStart, func(_ context.Context, rec dispatchRecord) (string, error) {
		mu.Lock()
		sid := nextID("auth")
		mu.Unlock()
		return mustJSON(t, domain.AuthChallenge{
			SessionID: sid,
			AccountID: rec.accountID,
			Kind:      domain.AuthStepKindQRCode,
			QRCodeURL: "https://qr.example.test/" + sid,
		}), nil
	})
	disp.Handle(remote.MethodAuthWatch, func(_ context.Context, rec dispatchRecord) (string, error) {
		var req remote.WatchAuthRequest
		_ = json.Unmarshal([]byte(rec.payloadJSON), &req)
		return mustJSON(t, domain.AuthChallenge{
			SessionID: req.SessionID,
			AccountID: rec.accountID,
			Kind:      domain.AuthStepKindQRCode,
		}), nil
	})
	disp.Handle(remote.MethodAuthSubmit, func(_ context.Context, rec dispatchRecord) (string, error) {
		var sub domain.AuthSubmission
		_ = json.Unmarshal([]byte(rec.payloadJSON), &sub)
		return mustJSON(t, domain.AuthChallenge{
			SessionID: sub.SessionID,
			AccountID: rec.accountID,
			Kind:      domain.AuthStepKindCompleted,
		}), nil
	})
	disp.Handle(remote.MethodAuthLogout, func(_ context.Context, _ dispatchRecord) (string, error) { return `{}`, nil })

	// 2. MessagingPort
	disp.Handle(remote.MethodMessagingSend, func(_ context.Context, rec dispatchRecord) (string, error) {
		var req provider.SendMessageRequest
		_ = json.Unmarshal([]byte(rec.payloadJSON), &req)
		mu.Lock()
		msg := domain.Message{
			MessageID:  nextID("msg"),
			AccountID:  rec.accountID,
			TargetID:   req.TargetID,
			TargetKind: req.TargetKind,
			Kind:       req.Kind,
			Text:       req.Text,
			IsOutgoing: true,
			Timestamp:  now,
		}
		messages[req.TargetID] = append(messages[req.TargetID], msg)
		mu.Unlock()
		return mustJSON(t, msg), nil
	})
	disp.Handle(remote.MethodMessagingReply, func(_ context.Context, rec dispatchRecord) (string, error) {
		var req provider.ReplyMessageRequest
		_ = json.Unmarshal([]byte(rec.payloadJSON), &req)
		mu.Lock()
		msg := domain.Message{
			MessageID:        nextID("msg"),
			AccountID:        rec.accountID,
			TargetID:         req.TargetID,
			ReplyToMessageID: req.ReplyToMessageID,
			Kind:             req.Kind,
			Text:             req.Text,
			IsOutgoing:       true,
			Timestamp:        now,
		}
		messages[req.TargetID] = append(messages[req.TargetID], msg)
		mu.Unlock()
		return mustJSON(t, msg), nil
	})
	disp.Handle(remote.MethodMessagingEdit, func(_ context.Context, rec dispatchRecord) (string, error) {
		var req provider.EditMessageRequest
		_ = json.Unmarshal([]byte(rec.payloadJSON), &req)
		return mustJSON(t, domain.Message{
			MessageID: req.MessageID,
			AccountID: rec.accountID,
			TargetID:  req.TargetID,
			Text:      req.Text,
			IsEdited:  true,
			EditedAt:  now,
		}), nil
	})
	disp.Handle(remote.MethodMessagingList, func(_ context.Context, rec dispatchRecord) (string, error) {
		var req provider.ListMessagesRequest
		_ = json.Unmarshal([]byte(rec.payloadJSON), &req)
		mu.Lock()
		list := append([]domain.Message(nil), messages[req.TargetID]...)
		mu.Unlock()
		return mustJSON(t, provider.ListMessagesResult{Messages: list}), nil
	})
	disp.Handle(remote.MethodMessagingMarkRead, func(_ context.Context, _ dispatchRecord) (string, error) { return `{}`, nil })
	disp.Handle(remote.MethodMessagingForward, func(_ context.Context, rec dispatchRecord) (string, error) {
		var req provider.ForwardMessageRequest
		_ = json.Unmarshal([]byte(rec.payloadJSON), &req)
		mu.Lock()
		out := make([]domain.Message, 0, len(req.DestinationTargetIDs))
		for _, dst := range req.DestinationTargetIDs {
			out = append(out, domain.Message{
				MessageID:  nextID("msg"),
				AccountID:  rec.accountID,
				TargetID:   dst,
				Kind:       domain.MessageKindText,
				Text:       req.Comment,
				IsOutgoing: true,
				Timestamp:  now,
			})
		}
		mu.Unlock()
		return mustJSON(t, out), nil
	})
	disp.Handle(remote.MethodMessagingRecall, func(_ context.Context, _ dispatchRecord) (string, error) { return `{}`, nil })

	// 3. DirectoryPort
	disp.Handle(remote.MethodDirectoryListTargets, func(_ context.Context, rec dispatchRecord) (string, error) {
		var req provider.ListTargetsRequest
		_ = json.Unmarshal([]byte(rec.payloadJSON), &req)
		all := []domain.Target{
			{TargetID: "target-alice", AccountID: rec.accountID, Kind: domain.TargetKindUser, Name: "Alice"},
			{TargetID: "target-bob", AccountID: rec.accountID, Kind: domain.TargetKindUser, Name: "Bob"},
			{TargetID: "room-general", AccountID: rec.accountID, Kind: domain.TargetKindRoom, Name: "General"},
		}
		var out []domain.Target
		for _, tgt := range all {
			if req.Kind == "" || tgt.Kind == req.Kind {
				out = append(out, tgt)
			}
		}
		return mustJSON(t, provider.ListTargetsResult{Targets: out}), nil
	})
	disp.Handle(remote.MethodDirectorySearchContacts, func(_ context.Context, _ dispatchRecord) (string, error) {
		mu.Lock()
		out := make([]domain.Contact, 0, len(contacts))
		for _, c := range contacts {
			out = append(out, c)
		}
		mu.Unlock()
		return mustJSON(t, provider.SearchContactsResult{Contacts: out}), nil
	})
	disp.Handle(remote.MethodDirectoryGetContact, func(_ context.Context, rec dispatchRecord) (string, error) {
		var req remote.GetContactRequest
		_ = json.Unmarshal([]byte(rec.payloadJSON), &req)
		mu.Lock()
		c, ok := contacts[req.ContactID]
		mu.Unlock()
		if !ok {
			return "", domain.WrapError(domain.ErrNotFound, "contact not found")
		}
		return mustJSON(t, c), nil
	})
	disp.Handle(remote.MethodDirectorySetContactAlias, func(_ context.Context, rec dispatchRecord) (string, error) {
		var req remote.SetContactAliasRequest
		_ = json.Unmarshal([]byte(rec.payloadJSON), &req)
		mu.Lock()
		c, ok := contacts[req.ContactID]
		if !ok {
			mu.Unlock()
			return "", domain.WrapError(domain.ErrNotFound, "contact not found")
		}
		c.Alias = req.Alias
		contacts[req.ContactID] = c
		mu.Unlock()
		return mustJSON(t, c), nil
	})
	disp.Handle(remote.MethodDirectorySync, func(_ context.Context, _ dispatchRecord) (string, error) {
		return mustJSON(t, provider.SyncDirectoryResult{ContactsSynced: 1, TargetsSynced: 3, SyncedAt: now}), nil
	})
	disp.Handle(remote.MethodDirectoryHandleFriendship, func(_ context.Context, _ dispatchRecord) (string, error) {
		return mustJSON(t, provider.HandleFriendshipResult{Handled: true}), nil
	})

	// 4. RoomModerationPort
	disp.Handle(remote.MethodRoomGet, func(_ context.Context, rec dispatchRecord) (string, error) {
		var req remote.GetRoomRequest
		_ = json.Unmarshal([]byte(rec.payloadJSON), &req)
		mu.Lock()
		r, ok := rooms[req.RoomID]
		mu.Unlock()
		if !ok {
			return "", domain.WrapError(domain.ErrNotFound, "room not found")
		}
		return mustJSON(t, r), nil
	})
	disp.Handle(remote.MethodRoomListMembers, func(_ context.Context, rec dispatchRecord) (string, error) {
		var req provider.ListRoomMembersRequest
		_ = json.Unmarshal([]byte(rec.payloadJSON), &req)
		mu.Lock()
		m := append([]domain.RoomMember(nil), roomMembers[req.RoomID]...)
		mu.Unlock()
		return mustJSON(t, provider.ListRoomMembersResult{Members: m}), nil
	})
	disp.Handle(remote.MethodRoomSetTopic, func(_ context.Context, rec dispatchRecord) (string, error) {
		var req remote.SetRoomTopicRequest
		_ = json.Unmarshal([]byte(rec.payloadJSON), &req)
		mu.Lock()
		r := rooms[req.RoomID]
		r.RoomID = req.RoomID
		r.Topic = req.Topic
		rooms[req.RoomID] = r
		mu.Unlock()
		return mustJSON(t, r), nil
	})
	disp.Handle(remote.MethodRoomSetAnnounce, func(_ context.Context, rec dispatchRecord) (string, error) {
		var req remote.SetRoomAnnounceRequest
		_ = json.Unmarshal([]byte(rec.payloadJSON), &req)
		mu.Lock()
		r := rooms[req.RoomID]
		r.RoomID = req.RoomID
		r.Announcement = req.Announcement
		rooms[req.RoomID] = r
		mu.Unlock()
		return mustJSON(t, r), nil
	})
	disp.Handle(remote.MethodRoomAddMembers, func(_ context.Context, rec dispatchRecord) (string, error) {
		var req provider.AddRoomMembersRequest
		_ = json.Unmarshal([]byte(rec.payloadJSON), &req)
		return mustJSON(t, provider.RoomMembersMutationResult{SucceededIDs: req.MemberIDs}), nil
	})
	disp.Handle(remote.MethodRoomRemoveMembers, func(_ context.Context, rec dispatchRecord) (string, error) {
		var req provider.RemoveRoomMembersRequest
		_ = json.Unmarshal([]byte(rec.payloadJSON), &req)
		return mustJSON(t, provider.RoomMembersMutationResult{SucceededIDs: req.MemberIDs}), nil
	})
	disp.Handle(remote.MethodRoomRestrictMember, func(_ context.Context, _ dispatchRecord) (string, error) {
		return mustJSON(t, provider.RestrictMemberResult{Applied: true}), nil
	})
	disp.Handle(remote.MethodRoomPinMessage, func(_ context.Context, rec dispatchRecord) (string, error) {
		var req provider.PinMessageRequest
		_ = json.Unmarshal([]byte(rec.payloadJSON), &req)
		return mustJSON(t, remote.PinMessageResponse{Pinned: req.Pinned}), nil
	})

	// 5. PublishingPort
	disp.Handle(remote.MethodPublishSaveDraft, func(_ context.Context, rec dispatchRecord) (string, error) {
		var req provider.SaveDraftRequest
		_ = json.Unmarshal([]byte(rec.payloadJSON), &req)
		mu.Lock()
		id := nextID("draft")
		mu.Unlock()
		return mustJSON(t, domain.ContentDraft{DraftID: id, AccountID: rec.accountID, Kind: req.Kind, Title: req.Title, Body: req.Body}), nil
	})
	disp.Handle(remote.MethodPublishContent, func(_ context.Context, rec dispatchRecord) (string, error) {
		var req provider.PublishContentRequest
		_ = json.Unmarshal([]byte(rec.payloadJSON), &req)
		mu.Lock()
		p := domain.Publication{
			PublicationID: nextID("pub"),
			DraftID:       req.DraftID,
			AccountID:     rec.accountID,
			Kind:          req.Kind,
			Status:        domain.PublishStatusPublished,
			Title:         req.Title,
			Body:          req.Body,
			PublishedAt:   now,
		}
		pubs[p.PublicationID] = p
		mu.Unlock()
		return mustJSON(t, p), nil
	})
	disp.Handle(remote.MethodPublishGetStatus, func(_ context.Context, rec dispatchRecord) (string, error) {
		var req remote.GetPublishStatusRequest
		_ = json.Unmarshal([]byte(rec.payloadJSON), &req)
		mu.Lock()
		p, ok := pubs[req.PublicationID]
		mu.Unlock()
		if !ok {
			return "", domain.WrapError(domain.ErrNotFound, "publication not found")
		}
		return mustJSON(t, p), nil
	})
	disp.Handle(remote.MethodPublishSchedule, func(_ context.Context, rec dispatchRecord) (string, error) {
		var req provider.SchedulePublishRequest
		_ = json.Unmarshal([]byte(rec.payloadJSON), &req)
		mu.Lock()
		p := domain.Publication{
			PublicationID: nextID("sched"),
			AccountID:     rec.accountID,
			Kind:          req.Kind,
			Status:        domain.PublishStatusScheduled,
			Title:         req.Title,
			Body:          req.Body,
			ScheduledAt:   req.ScheduledAt,
		}
		pubs[p.PublicationID] = p
		mu.Unlock()
		return mustJSON(t, p), nil
	})
	disp.Handle(remote.MethodPublishDelete, func(_ context.Context, rec dispatchRecord) (string, error) {
		var req provider.DeletePublicationRequest
		_ = json.Unmarshal([]byte(rec.payloadJSON), &req)
		mu.Lock()
		delete(pubs, req.PublicationID)
		mu.Unlock()
		return `{}`, nil
	})

	// 6. EngagementPort
	disp.Handle(remote.MethodEngageReplyComment, func(_ context.Context, rec dispatchRecord) (string, error) {
		var req provider.ReplyCommentRequest
		_ = json.Unmarshal([]byte(rec.payloadJSON), &req)
		mu.Lock()
		c := domain.Comment{
			CommentID: nextID("cmt"),
			AccountID: rec.accountID,
			ContentID: req.ContentID,
			Text:      req.Text,
			CreatedAt: now,
		}
		comments[req.ContentID] = append(comments[req.ContentID], c)
		mu.Unlock()
		return mustJSON(t, c), nil
	})
	disp.Handle(remote.MethodEngageListComments, func(_ context.Context, rec dispatchRecord) (string, error) {
		var req provider.ListCommentsRequest
		_ = json.Unmarshal([]byte(rec.payloadJSON), &req)
		mu.Lock()
		list := append([]domain.Comment(nil), comments[req.ContentID]...)
		mu.Unlock()
		return mustJSON(t, provider.ListCommentsResult{Comments: list}), nil
	})
	disp.Handle(remote.MethodEngagePinComment, func(_ context.Context, rec dispatchRecord) (string, error) {
		var req provider.PinCommentRequest
		_ = json.Unmarshal([]byte(rec.payloadJSON), &req)
		return mustJSON(t, domain.Comment{CommentID: req.CommentID, ContentID: req.ContentID, Pinned: req.Pinned}), nil
	})
	disp.Handle(remote.MethodEngageSetReaction, func(_ context.Context, rec dispatchRecord) (string, error) {
		var req provider.SetReactionRequest
		_ = json.Unmarshal([]byte(rec.payloadJSON), &req)
		return mustJSON(t, remote.SetReactionResponse{Active: req.Active}), nil
	})
	disp.Handle(remote.MethodEngageDeleteComment, func(_ context.Context, _ dispatchRecord) (string, error) { return `{}`, nil })

	// 7. MediaPort
	disp.Handle(remote.MethodMediaUpload, func(_ context.Context, rec dispatchRecord) (string, error) {
		var req provider.UploadMediaRequest
		_ = json.Unmarshal([]byte(rec.payloadJSON), &req)
		mu.Lock()
		url := "https://cdn.tck.test/" + nextID("media")
		mediaMap[url] = append([]byte(nil), req.Ref.InlineBytes...)
		mu.Unlock()
		return mustJSON(t, domain.MediaRef{
			RemoteURL: url,
			MimeType:  req.Ref.MimeType,
			Filename:  req.Ref.Filename,
			SizeBytes: int64(len(req.Ref.InlineBytes)),
		}), nil
	})
	disp.Handle(remote.MethodMediaResolveRef, func(_ context.Context, rec dispatchRecord) (string, error) {
		var ref domain.MediaRef
		_ = json.Unmarshal([]byte(rec.payloadJSON), &ref)
		return mustJSON(t, ref), nil
	})
	disp.Handle(remote.MethodMediaDownload, func(_ context.Context, rec dispatchRecord) (string, error) {
		var ref domain.MediaRef
		_ = json.Unmarshal([]byte(rec.payloadJSON), &ref)
		mu.Lock()
		data := append([]byte(nil), mediaMap[ref.RemoteURL]...)
		mu.Unlock()
		return mustJSON(t, remote.DownloadMediaResponse{
			Meta: domain.BlobMeta{MimeType: ref.MimeType, Filename: ref.Filename, SizeBytes: int64(len(data))},
			Data: data,
		}), nil
	})

	// 8. AnalyticsPort
	disp.Handle(remote.MethodAnalyticsAccount, func(_ context.Context, rec dispatchRecord) (string, error) {
		return mustJSON(t, domain.MetricSnapshot{
			SubjectID:  rec.accountID,
			AccountID:  rec.accountID,
			CapturedAt: now,
			Counters:   map[string]float64{"followers": 1024},
		}), nil
	})
	disp.Handle(remote.MethodAnalyticsContent, func(_ context.Context, rec dispatchRecord) (string, error) {
		var req provider.GetContentMetricsRequest
		_ = json.Unmarshal([]byte(rec.payloadJSON), &req)
		return mustJSON(t, domain.MetricSnapshot{
			SubjectID:  req.ContentID,
			AccountID:  rec.accountID,
			CapturedAt: now,
			Counters:   map[string]float64{"views": 500},
		}), nil
	})

	// 9. WebhookInboundPort
	disp.Handle(remote.MethodWebhookHandle, func(_ context.Context, rec dispatchRecord) (string, error) {
		disp.Emit(nodeID, domain.EventEnvelope{
			EventID:   "wh-ev-1",
			Topic:     "event.inbound.message",
			AccountID: rec.accountID,
			Platform:  "xhs",
			Timestamp: now,
		})
		return mustJSON(t, provider.WebhookResponse{
			StatusCode:  http.StatusOK,
			ContentType: "application/json",
			Body:        []byte(`{"ok":true}`),
		}), nil
	})

	return disp
}

