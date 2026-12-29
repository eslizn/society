package sdk_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/eslizn/society/core/capability"
	"github.com/eslizn/society/core/domain"
	"github.com/eslizn/society/core/engine"
	"github.com/eslizn/society/core/seam/provider"
	"github.com/eslizn/society/core/seam/storage"
	"github.com/eslizn/society/core/security"
	"github.com/eslizn/society/core/storage/memory"
	"github.com/eslizn/society/sdk"
)

// Minimal chat-only provider (no Publishing, no Engagement) to test capability gating.
type chatOnlyFactory struct{}

func (chatOnlyFactory) Descriptor() provider.ProviderDescriptor {
	return provider.ProviderDescriptor{
		Type:        "chat.only",
		Platform:    "chat",
		DisplayName: "Chat Only",
		StaticCaps: capability.NewSet(
			capability.MessagingSend, capability.MessagingHistory,
			capability.DirectoryTargets, capability.DirectoryContacts,
			capability.RoomRead, capability.RoomTopic,
			capability.MediaUpload, capability.MediaDownload,
			capability.AnalyticsAccount,
			capability.AuthQR,
		),
	}
}

func (f chatOnlyFactory) NewDriver(_ context.Context, cfg provider.AccountConfig, host provider.HostServices) (provider.AccountDriver, error) {
	return &chatOnlyDriver{desc: f.Descriptor(), accountID: cfg.AccountID, host: host, events: make(chan domain.EventEnvelope, 8)}, nil
}

type chatOnlyDriver struct {
	desc      provider.ProviderDescriptor
	accountID string
	host      provider.HostServices
	events    chan domain.EventEnvelope
	mu        sync.Mutex
	seq       int
	msgs      []domain.Message
}

func (d *chatOnlyDriver) Descriptor() provider.ProviderDescriptor { return d.desc }
func (d *chatOnlyDriver) Start(_ context.Context) error           { return nil }
func (d *chatOnlyDriver) Stop(_ context.Context) error            { return nil }
func (d *chatOnlyDriver) Health(_ context.Context) provider.HealthReport {
	return provider.HealthReport{Status: domain.AccountStatusOnline}
}
func (d *chatOnlyDriver) ResolveCapabilities(_ context.Context) capability.Report {
	return capability.NewReport(d.desc.StaticCaps.Slice()...)
}
func (d *chatOnlyDriver) Events() <-chan domain.EventEnvelope { return d.events }

func (d *chatOnlyDriver) SendMessage(_ context.Context, req provider.SendMessageRequest) (domain.Message, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.seq++
	m := domain.Message{
		MessageID:  fmt.Sprintf("m-%d", d.seq),
		AccountID:  d.accountID,
		TargetID:   req.TargetID,
		Kind:       req.Kind,
		Text:       req.Text,
		IsOutgoing: true,
		Timestamp:  d.host.Now(),
	}
	d.msgs = append(d.msgs, m)
	return m, nil
}
func (d *chatOnlyDriver) ReplyMessage(ctx context.Context, req provider.ReplyMessageRequest) (domain.Message, error) {
	return d.SendMessage(ctx, provider.SendMessageRequest{TargetID: req.TargetID, Kind: req.Kind, Text: req.Text})
}
func (d *chatOnlyDriver) RecallMessage(_ context.Context, _ provider.RecallMessageRequest) error {
	return nil
}
func (d *chatOnlyDriver) EditMessage(_ context.Context, req provider.EditMessageRequest) (domain.Message, error) {
	return domain.Message{MessageID: req.MessageID, Text: req.Text, IsEdited: true}, nil
}
func (d *chatOnlyDriver) ForwardMessage(_ context.Context, _ provider.ForwardMessageRequest) ([]domain.Message, error) {
	return nil, nil
}
func (d *chatOnlyDriver) ListMessages(_ context.Context, _ provider.ListMessagesRequest) (provider.ListMessagesResult, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return provider.ListMessagesResult{Messages: slices.Clone(d.msgs)}, nil
}
func (d *chatOnlyDriver) MarkRead(_ context.Context, _ provider.MarkReadRequest) error { return nil }

func (d *chatOnlyDriver) ListTargets(_ context.Context, _ provider.ListTargetsRequest) (provider.ListTargetsResult, error) {
	return provider.ListTargetsResult{Targets: []domain.Target{{TargetID: "u-1", Name: "Alice", Kind: domain.TargetKindUser}}}, nil
}
func (d *chatOnlyDriver) GetContact(_ context.Context, id string) (domain.Contact, error) {
	return domain.Contact{ContactID: id, Name: "Alice"}, nil
}
func (d *chatOnlyDriver) SearchContacts(_ context.Context, _ provider.SearchContactsRequest) (provider.SearchContactsResult, error) {
	return provider.SearchContactsResult{Contacts: []domain.Contact{{ContactID: "u-1", Name: "Alice"}}}, nil
}
func (d *chatOnlyDriver) SetContactAlias(_ context.Context, id, alias string) (domain.Contact, error) {
	return domain.Contact{ContactID: id, Alias: alias}, nil
}
func (d *chatOnlyDriver) SyncDirectory(_ context.Context, _ provider.SyncDirectoryRequest) (provider.SyncDirectoryResult, error) {
	return provider.SyncDirectoryResult{ContactsSynced: 1, TargetsSynced: 1, SyncedAt: d.host.Now()}, nil
}
func (d *chatOnlyDriver) HandleFriendship(_ context.Context, _ provider.HandleFriendshipRequest) (provider.HandleFriendshipResult, error) {
	return provider.HandleFriendshipResult{Handled: true}, nil
}

func (d *chatOnlyDriver) GetRoom(_ context.Context, id string) (domain.Room, error) {
	return domain.Room{RoomID: id, Topic: "General"}, nil
}
func (d *chatOnlyDriver) ListRoomMembers(_ context.Context, _ provider.ListRoomMembersRequest) (provider.ListRoomMembersResult, error) {
	return provider.ListRoomMembersResult{}, nil
}
func (d *chatOnlyDriver) AddRoomMembers(_ context.Context, _ provider.AddRoomMembersRequest) (provider.RoomMembersMutationResult, error) {
	return provider.RoomMembersMutationResult{}, nil
}
func (d *chatOnlyDriver) RemoveRoomMembers(_ context.Context, _ provider.RemoveRoomMembersRequest) (provider.RoomMembersMutationResult, error) {
	return provider.RoomMembersMutationResult{}, nil
}
func (d *chatOnlyDriver) SetRoomTopic(_ context.Context, id, topic string) (domain.Room, error) {
	return domain.Room{RoomID: id, Topic: topic}, nil
}
func (d *chatOnlyDriver) SetRoomAnnounce(_ context.Context, id, ann string) (domain.Room, error) {
	return domain.Room{RoomID: id, Announcement: ann}, nil
}
func (d *chatOnlyDriver) RestrictMember(_ context.Context, _ provider.RestrictMemberRequest) (provider.RestrictMemberResult, error) {
	return provider.RestrictMemberResult{Applied: true}, nil
}
func (d *chatOnlyDriver) PinMessage(_ context.Context, req provider.PinMessageRequest) (bool, error) {
	return req.Pinned, nil
}

func (d *chatOnlyDriver) GetAccountMetrics(_ context.Context, _ provider.GetAccountMetricsRequest) (domain.MetricSnapshot, error) {
	return domain.MetricSnapshot{AccountID: d.accountID, Counters: map[string]float64{"messages": 42}}, nil
}
func (d *chatOnlyDriver) GetContentMetrics(_ context.Context, _ provider.GetContentMetricsRequest) (domain.MetricSnapshot, error) {
	return domain.MetricSnapshot{}, domain.ErrUnsupportedCapability
}

func (d *chatOnlyDriver) StartAuth(_ context.Context, _ provider.StartAuthRequest) (domain.AuthChallenge, error) {
	return domain.AuthChallenge{SessionID: "s1", Kind: domain.AuthStepKindQRCode}, nil
}
func (d *chatOnlyDriver) SubmitAuth(_ context.Context, sub domain.AuthSubmission) (domain.AuthChallenge, error) {
	return domain.AuthChallenge{SessionID: sub.SessionID, Kind: domain.AuthStepKindCompleted}, nil
}
func (d *chatOnlyDriver) WatchAuth(_ context.Context, sid string) (<-chan domain.AuthChallenge, error) {
	ch := make(chan domain.AuthChallenge, 1)
	ch <- domain.AuthChallenge{SessionID: sid, Kind: domain.AuthStepKindCompleted}
	close(ch)
	return ch, nil
}
func (d *chatOnlyDriver) Logout(_ context.Context) error { return nil }

func (d *chatOnlyDriver) UploadMedia(_ context.Context, req provider.UploadMediaRequest) (domain.MediaRef, error) {
	return domain.MediaRef{
		RemoteURL: "https://cdn.chat.test/uploaded/" + req.Ref.Filename,
		MimeType:  req.Ref.MimeType,
		Filename:  req.Ref.Filename,
		SizeBytes: int64(len(req.Ref.InlineBytes)),
	}, nil
}
func (d *chatOnlyDriver) DownloadMedia(_ context.Context, ref domain.MediaRef) (io.ReadCloser, domain.BlobMeta, error) {
	return io.NopCloser(strings.NewReader("remote-media:" + ref.RemoteURL)), domain.BlobMeta{
		AccountID: d.accountID,
		MimeType:  ref.MimeType,
		Filename:  ref.Filename,
	}, nil
}
func (d *chatOnlyDriver) ResolveMediaRef(_ context.Context, ref domain.MediaRef) (domain.MediaRef, error) {
	if err := ref.Validate(); err != nil {
		return domain.MediaRef{}, err
	}
	return ref, nil
}

// -----------------------------------------------------------------------------
// Unit Tests
// -----------------------------------------------------------------------------

func TestSDKLocalFluentAndCapabilityGating(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	store := memory.New()
	eng, err := engine.New(engine.Options{SecretBox: security.NewPlaintextBox(),
		Store:   store,
		BaseURL: "https://local.test",
	})
	if err != nil {
		t.Fatalf("engine.New: %v", err)
	}
	defer eng.Shutdown(ctx)

	if _, err := eng.RegisterProvider(nil, chatOnlyFactory{}); err != nil {
		t.Fatalf("RegisterProvider: %v", err)
	}

	cli := sdk.NewLocal(eng)
	defer cli.Close(ctx)

	// Providers
	provs, err := cli.Providers().List(ctx, engine.ProviderFilter{})
	if err != nil || len(provs) != 1 || provs[0].Type != "chat.only" {
		t.Fatalf("Providers().List: %+v err=%v", provs, err)
	}

	// Create stopped, read-only account
	_, err = cli.Accounts().Create(ctx, engine.CreateAccountRequest{
		AccountID:    "a1",
		ProviderID:   "chat.only",
		DisplayName:  "Alice Bot",
		WriteEnabled: false,
	})
	if err != nil {
		t.Fatalf("CreateAccount: %v", err)
	}

	// While stopped, no active capability ports are available
	handle, err := cli.Account(ctx, "a1")
	if err != nil {
		t.Fatalf("Account: %v", err)
	}
	if _, ok := handle.Messaging(); ok {
		t.Fatal("expected Messaging() false while account is stopped")
	}

	// Start while write_enabled=false -> Messaging() available (MessagingHistory), Publishing()/Engagement() unavailable
	if err := handle.Start(ctx); err != nil {
		t.Fatalf("handle.Start: %v", err)
	}
	if _, ok := handle.Publishing(); ok {
		t.Fatal("expected Publishing() false on chat-only provider")
	}
	if _, ok := handle.Engagement(); ok {
		t.Fatal("expected Engagement() false on chat-only provider")
	}
	msgClient, ok := handle.Messaging()
	if !ok {
		t.Fatal("expected Messaging() true because MessagingHistory is active")
	}
	if _, err := msgClient.SendText(ctx, "u-1", "blocked"); !errors.Is(err, domain.ErrWriteDisabled) {
		t.Fatalf("expected ErrWriteDisabled, got %v", err)
	}

	// Enable writes -> SendText succeeds + idempotency works
	if err := handle.SetWriteEnabled(ctx, true, "enabled for test"); err != nil {
		t.Fatalf("SetWriteEnabled: %v", err)
	}
	m1, err := msgClient.SendText(ctx, "u-1", "hello society", "idem-k1")
	if err != nil || m1.Text != "hello society" {
		t.Fatalf("SendText: %+v err=%v", m1, err)
	}
	m1Replay, err := msgClient.SendText(ctx, "u-1", "hello society", "idem-k1")
	if err != nil || m1Replay.MessageID != m1.MessageID {
		t.Fatalf("expected idempotent replay %s, got %+v err=%v", m1.MessageID, m1Replay, err)
	}

	// Directory, RoomModeration, Analytics, Media, Auth handles
	dir, ok := handle.Directory()
	if !ok {
		t.Fatal("expected Directory() true")
	}
	targets, err := dir.ListTargets(ctx, provider.ListTargetsRequest{})
	if err != nil || len(targets.Targets) != 1 {
		t.Fatalf("ListTargets: %+v err=%v", targets, err)
	}
	rooms, ok := handle.RoomModeration()
	if !ok {
		t.Fatal("expected RoomModeration() true")
	}
	updatedRoom, err := rooms.SetRoomTopic(ctx, "r1", "New Topic")
	if err != nil || updatedRoom.Topic != "New Topic" {
		t.Fatalf("SetRoomTopic: %+v err=%v", updatedRoom, err)
	}
	analytics, ok := handle.Analytics()
	if !ok {
		t.Fatal("expected Analytics() true")
	}
	snap, err := analytics.GetAccountMetrics(ctx, provider.GetAccountMetricsRequest{})
	if err != nil || snap.Counters["messages"] != 42 {
		t.Fatalf("GetAccountMetrics: %+v err=%v", snap, err)
	}
	authCli, ok := handle.Auth()
	if !ok {
		t.Fatal("expected Auth() true")
	}
	ch, err := authCli.StartAuth(ctx, provider.StartAuthRequest{})
	if err != nil || ch.Kind != domain.AuthStepKindQRCode {
		t.Fatalf("StartAuth: %+v err=%v", ch, err)
	}
	mediaCli, ok := handle.Media()
	if !ok {
		t.Fatal("expected Media() true")
	}

	// Hub Blobs via AccountMediaClient & top-level Client
	blobData := []byte("hello-sdk-blob")
	meta, dedup, err := mediaCli.UploadBlob(ctx, domain.BlobMeta{Filename: "hi.txt", MimeType: "text/plain"}, bytes.NewReader(blobData))
	if err != nil || dedup || meta.AccountID != "a1" {
		t.Fatalf("UploadBlob: meta=%+v dedup=%v err=%v", meta, dedup, err)
	}
	rc, dlMeta, err := cli.DownloadBlob(ctx, meta.BlobSHA256)
	if err != nil {
		t.Fatalf("DownloadBlob: %v", err)
	}
	gotBlob, _ := io.ReadAll(rc)
	_ = rc.Close()
	if dlMeta.Filename != "hi.txt" || !bytes.Equal(gotBlob, blobData) {
		t.Fatalf("DownloadBlob mismatch: meta=%+v data=%q", dlMeta, gotBlob)
	}
	signedURL, _, err := cli.CreateSignedURL(ctx, meta.BlobSHA256, time.Minute)
	if err != nil || !strings.HasPrefix(signedURL, "https://local.test/media/signed/") {
		t.Fatalf("CreateSignedURL: %q err=%v", signedURL, err)
	}

	// Provider MediaPort via AccountMediaClient
	upRef, err := mediaCli.UploadMedia(ctx, provider.UploadMediaRequest{
		Ref:     domain.MediaRef{InlineBytes: []byte("img"), Filename: "pic.png", MimeType: "image/png"},
		Purpose: "message",
	})
	if err != nil || !strings.HasSuffix(upRef.RemoteURL, "/pic.png") {
		t.Fatalf("UploadMedia: %+v err=%v", upRef, err)
	}
	resolvedRef, err := mediaCli.ResolveMediaRef(ctx, upRef)
	if err != nil || resolvedRef.RemoteURL != upRef.RemoteURL {
		t.Fatalf("ResolveMediaRef: %+v err=%v", resolvedRef, err)
	}
	mediaRC, mediaMeta, err := mediaCli.DownloadMedia(ctx, upRef)
	if err != nil {
		t.Fatalf("DownloadMedia: %v", err)
	}
	mediaBytes, _ := io.ReadAll(mediaRC)
	_ = mediaRC.Close()
	if !strings.Contains(string(mediaBytes), upRef.RemoteURL) || mediaMeta.AccountID != "a1" {
		t.Fatalf("DownloadMedia mismatch: meta=%+v data=%q", mediaMeta, mediaBytes)
	}

	// OnMessage live subscription
	gotMsgCh := make(chan domain.Message, 1)
	stopListener, err := cli.OnMessage(storage.EventFilter{AccountIDs: []string{"a1"}}, func(_ context.Context, msg domain.Message, _ domain.EventEnvelope) {
		gotMsgCh <- msg
	})
	if err != nil {
		t.Fatalf("OnMessage: %v", err)
	}
	defer stopListener()

	_, err = eng.IngestEvent(ctx, domain.EventEnvelope{
		AccountID: "a1",
		Platform:  "chat",
		Message: &domain.Message{
			MessageID: "in-1",
			AccountID: "a1",
			TargetID:  "u-1",
			Kind:      domain.MessageKindText,
			Text:      "ping!",
		},
	})
	if err != nil {
		t.Fatalf("IngestEvent: %v", err)
	}
	select {
	case m := <-gotMsgCh:
		if m.Text != "ping!" {
			t.Fatalf("unexpected OnMessage payload: %+v", m)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for OnMessage callback")
	}

	// OnPublication live subscription (ignores outbound TopicPublication by default)
	if _, err := cli.OnPublication(storage.EventFilter{}, nil); !errors.Is(err, domain.ErrInvalidArgument) {
		t.Fatalf("expected ErrInvalidArgument for nil OnPublication handler, got %v", err)
	}
	gotPubCh := make(chan domain.Publication, 2)
	stopPub, err := cli.OnPublication(storage.EventFilter{AccountIDs: []string{"a1"}}, func(_ context.Context, pub domain.Publication, _ domain.EventEnvelope) {
		gotPubCh <- pub
	})
	if err != nil {
		t.Fatalf("OnPublication: %v", err)
	}
	// Outbound TopicPublication must NOT trigger OnPublication default filter.
	if _, err := eng.IngestEvent(ctx, domain.EventEnvelope{
		Topic:       engine.TopicPublication.Name(),
		AccountID:   "a1",
		Platform:    "x",
		Publication: &domain.Publication{PublicationID: "out-1", Body: "self post"},
	}); err != nil {
		t.Fatalf("IngestEvent outbound: %v", err)
	}
	// Inbound TopicInboundPublication MUST trigger OnPublication.
	if _, err := eng.IngestEvent(ctx, domain.EventEnvelope{
		Topic:     engine.TopicInboundPublication.Name(),
		AccountID: "a1",
		Platform:  "x",
		Publication: &domain.Publication{
			PublicationID: "in-pub-1",
			AuthorHandle:  "@NASA",
			Body:          "hello orbit",
		},
	}); err != nil {
		t.Fatalf("IngestEvent inbound: %v", err)
	}
	select {
	case p := <-gotPubCh:
		if p.PublicationID != "in-pub-1" || p.AuthorHandle != "@NASA" {
			t.Fatalf("unexpected OnPublication payload: %+v", p)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for OnPublication callback")
	}
	stopPub()
}

type convOnlyFactory struct{}

func (convOnlyFactory) Descriptor() provider.ProviderDescriptor {
	return provider.ProviderDescriptor{
		Type:        "conv.only",
		Platform:    "chat",
		DisplayName: "Conv Only",
		StaticCaps: capability.NewSet(
			capability.RoomRead,
			capability.RoomQRCode,
			capability.DirectoryLabelsRead,
			capability.RoomFriendshipRead,
			capability.RoomCreate,
			capability.DirectoryContactManage,
		),
	}
}

func (f convOnlyFactory) NewDriver(_ context.Context, _ provider.AccountConfig, _ provider.HostServices) (provider.AccountDriver, error) {
	return &convOnlyDriver{desc: f.Descriptor(), events: make(chan domain.EventEnvelope, 4)}, nil
}

type convOnlyDriver struct {
	desc   provider.ProviderDescriptor
	events chan domain.EventEnvelope
}

func (d *convOnlyDriver) Descriptor() provider.ProviderDescriptor { return d.desc }
func (d *convOnlyDriver) Start(context.Context) error             { return nil }
func (d *convOnlyDriver) Stop(context.Context) error              { return nil }
func (d *convOnlyDriver) Health(context.Context) provider.HealthReport {
	return provider.HealthReport{Status: domain.AccountStatusOnline}
}
func (d *convOnlyDriver) ResolveCapabilities(context.Context) capability.Report {
	return capability.NewReport(d.desc.StaticCaps.Slice()...)
}
func (d *convOnlyDriver) Events() <-chan domain.EventEnvelope { return d.events }

func (d *convOnlyDriver) SearchMessages(context.Context, provider.SearchMessagesRequest) (provider.ListMessagesResult, error) {
	return provider.ListMessagesResult{}, nil
}
func (d *convOnlyDriver) TranslateMessage(context.Context, provider.TranslateMessageRequest) (domain.MessageTranslation, error) {
	return domain.MessageTranslation{}, domain.ErrUnsupportedCapability
}
func (d *convOnlyDriver) TranscribeMessage(context.Context, provider.TranscribeMessageRequest) (domain.MessageTranscript, error) {
	return domain.MessageTranscript{}, domain.ErrUnsupportedCapability
}
func (d *convOnlyDriver) SetTargetSettings(context.Context, provider.SetTargetSettingsRequest) (domain.Target, error) {
	return domain.Target{}, domain.ErrUnsupportedCapability
}
func (d *convOnlyDriver) CreateRoom(_ context.Context, req provider.CreateRoomRequest) (domain.Room, error) {
	return domain.Room{RoomID: "r-sdk-1", Topic: req.Topic}, nil
}
func (d *convOnlyDriver) LeaveRoom(context.Context, provider.LeaveRoomRequest) error {
	return nil
}
func (d *convOnlyDriver) UpdateRoomSettings(context.Context, provider.UpdateRoomSettingsRequest) (domain.Room, error) {
	return domain.Room{}, domain.ErrUnsupportedCapability
}
func (d *convOnlyDriver) GetRoomQRCode(_ context.Context, roomID string) (domain.RoomQRCode, error) {
	return domain.RoomQRCode{RoomID: roomID, QRCodeURL: "https://weixin.qq.com/g/" + roomID}, nil
}
func (d *convOnlyDriver) UpdateContact(context.Context, provider.UpdateContactRequest) (domain.Contact, error) {
	return domain.Contact{}, domain.ErrUnsupportedCapability
}
func (d *convOnlyDriver) ListContactLabels(context.Context) ([]domain.ContactLabel, error) {
	return []domain.ContactLabel{{LabelID: "1", Name: "VIP"}}, nil
}
func (d *convOnlyDriver) CreateContactLabel(_ context.Context, req provider.CreateContactLabelRequest) (domain.ContactLabel, error) {
	return domain.ContactLabel{LabelID: "1", Name: req.Name}, nil
}
func (d *convOnlyDriver) DeleteContactLabel(context.Context, provider.DeleteContactLabelRequest) error {
	return nil
}
func (d *convOnlyDriver) ListFriendRequests(context.Context, provider.ListFriendRequestsRequest) (provider.ListFriendRequestsResult, error) {
	return provider.ListFriendRequestsResult{}, nil
}

func TestSDKConversationRoomQRAndLabels(t *testing.T) {
	ctx := context.Background()
	eng, err := engine.New(engine.Options{
		SecretBox: security.NewPlaintextBox(),
		Store:     memory.New(),
	})
	if err != nil {
		t.Fatalf("engine.New: %v", err)
	}
	defer func() { _ = eng.Shutdown(ctx) }()

	if _, err := eng.RegisterProvider(eng.RootScope(), convOnlyFactory{}); err != nil {
		t.Fatalf("RegisterProvider: %v", err)
	}

	cli := sdk.NewLocal(eng)
	if _, err := cli.Accounts().Create(ctx, engine.CreateAccountRequest{
		AccountID:    "m-conv",
		ProviderID:   "conv.only",
		WriteEnabled: true,
	}); err != nil {
		t.Fatalf("Accounts.Create: %v", err)
	}
	acc, err := cli.Account(ctx, "m-conv")
	if err != nil {
		t.Fatalf("Account: %v", err)
	}
	if err := acc.Start(ctx); err != nil {
		t.Fatalf("Start: %v", err)
	}
	conv, ok := acc.Conversation()
	if !ok {
		t.Fatal("expected Conversation() sub-client on conv.only")
	}
	room, err := conv.CreateRoom(ctx, provider.CreateRoomRequest{Topic: "SDK Test Room"})
	if err != nil {
		t.Fatalf("CreateRoom: %v", err)
	}
	qr, err := conv.GetRoomQRCode(ctx, room.RoomID)
	if err != nil || qr.QRCodeURL != "https://weixin.qq.com/g/r-sdk-1" {
		t.Fatalf("GetRoomQRCode: qr=%+v err=%v", qr, err)
	}
	lbl, err := conv.CreateContactLabel(ctx, provider.CreateContactLabelRequest{Name: "SDK Label"})
	if err != nil || lbl.LabelID != "1" {
		t.Fatalf("CreateContactLabel: lbl=%+v err=%v", lbl, err)
	}
	if err := conv.DeleteContactLabel(ctx, provider.DeleteContactLabelRequest{LabelID: lbl.LabelID}); err != nil {
		t.Fatalf("DeleteContactLabel: %v", err)
	}
}

type pubAuthFactory struct{}

func (pubAuthFactory) Descriptor() provider.ProviderDescriptor {
	return provider.ProviderDescriptor{
		Type:        "pubauth.test",
		Platform:    "test",
		DisplayName: "Pub Auth Test",
		StaticCaps: capability.NewSet(
			capability.AuthCode,
			capability.PublishText,
			capability.RoomCreate,
		),
	}
}

func (f pubAuthFactory) NewDriver(_ context.Context, _ provider.AccountConfig, _ provider.HostServices) (provider.AccountDriver, error) {
	return &pubAuthDriver{desc: f.Descriptor(), events: make(chan domain.EventEnvelope, 2)}, nil
}

type pubAuthDriver struct {
	desc   provider.ProviderDescriptor
	events chan domain.EventEnvelope
	mu     sync.Mutex
	online bool
}

func (d *pubAuthDriver) Descriptor() provider.ProviderDescriptor { return d.desc }
func (d *pubAuthDriver) Start(context.Context) error             { return nil }
func (d *pubAuthDriver) Stop(context.Context) error              { return nil }
func (d *pubAuthDriver) Events() <-chan domain.EventEnvelope     { return d.events }
func (d *pubAuthDriver) Health(context.Context) provider.HealthReport {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.online {
		return provider.HealthReport{Status: domain.AccountStatusOnline}
	}
	return provider.HealthReport{Status: domain.AccountStatusAuthRequired}
}
func (d *pubAuthDriver) ResolveCapabilities(context.Context) capability.Report {
	return capability.NewReport(d.desc.StaticCaps.Slice()...)
}
func (d *pubAuthDriver) StartAuth(context.Context, provider.StartAuthRequest) (domain.AuthChallenge, error) {
	return domain.AuthChallenge{SessionID: "s1", Kind: domain.AuthStepKindSMSCode}, nil
}
func (d *pubAuthDriver) SubmitAuth(_ context.Context, sub domain.AuthSubmission) (domain.AuthChallenge, error) {
	d.mu.Lock()
	d.online = true
	d.mu.Unlock()
	return domain.AuthChallenge{SessionID: sub.SessionID, Kind: domain.AuthStepKindCompleted}, nil
}
func (d *pubAuthDriver) WatchAuth(context.Context, string) (<-chan domain.AuthChallenge, error) {
	ch := make(chan domain.AuthChallenge)
	close(ch)
	return ch, nil
}
func (d *pubAuthDriver) Logout(context.Context) error {
	d.mu.Lock()
	d.online = false
	d.mu.Unlock()
	return nil
}
func (d *pubAuthDriver) PublishContent(context.Context, provider.PublishContentRequest) (domain.Publication, error) {
	return domain.Publication{}, domain.ErrUnsupportedCapability
}
func (d *pubAuthDriver) SaveDraft(context.Context, provider.SaveDraftRequest) (domain.ContentDraft, error) {
	return domain.ContentDraft{}, domain.ErrUnsupportedCapability
}
func (d *pubAuthDriver) SchedulePublish(context.Context, provider.SchedulePublishRequest) (domain.Publication, error) {
	return domain.Publication{}, domain.ErrUnsupportedCapability
}
func (d *pubAuthDriver) GetPublishStatus(_ context.Context, id string) (domain.Publication, error) {
	return domain.Publication{PublicationID: id, Status: domain.PublishStatusPublished}, nil
}
func (d *pubAuthDriver) DeletePublication(context.Context, provider.DeletePublicationRequest) error {
	return domain.ErrUnsupportedCapability
}

func TestSDKReadSubClientsAccessibleWhenWriteDisabled(t *testing.T) {
	ctx := context.Background()
	eng, err := engine.New(engine.Options{SecretBox: security.NewPlaintextBox(), Store: memory.New()})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = eng.Shutdown(ctx) }()
	if _, err := eng.RegisterProvider(eng.RootScope(), pubAuthFactory{}); err != nil {
		t.Fatal(err)
	}
	cli := sdk.NewLocal(eng)
	if _, err := cli.Accounts().Create(ctx, engine.CreateAccountRequest{
		AccountID: "ro-acc", ProviderID: "pubauth.test", WriteEnabled: false,
	}); err != nil {
		t.Fatal(err)
	}
	acc, err := cli.Account(ctx, "ro-acc")
	if err != nil {
		t.Fatal(err)
	}
	if err := acc.Start(ctx); err != nil {
		t.Fatal(err)
	}
	auth, ok := acc.Auth()
	if !ok {
		t.Fatal("expected Auth() handle")
	}
	if _, err := auth.SubmitAuth(ctx, domain.AuthSubmission{SessionID: "s1", Code: "1234"}); err != nil {
		t.Fatal(err)
	}
	if acc.Info().Status != domain.AccountStatusOnline {
		t.Fatalf("expected Auth().SubmitAuth to refresh AccountHandle to online, got %s", acc.Info().Status)
	}
	pub, ok := acc.Publishing()
	if !ok {
		t.Fatal("expected Publishing() sub-client accessible when WriteEnabled=false")
	}
	if got, err := pub.GetPublishStatus(ctx, "pub-1"); err != nil || got.PublicationID != "pub-1" {
		t.Fatalf("Publishing().GetPublishStatus failed: %+v err=%v", got, err)
	}
	if _, ok := acc.Conversation(); !ok {
		t.Fatal("expected Conversation() sub-client accessible when WriteEnabled=false")
	}
}

type roConvOnlyFactory struct{}

func (roConvOnlyFactory) Descriptor() provider.ProviderDescriptor {
	return provider.ProviderDescriptor{
		Type:        "conv.rotest",
		Platform:    "wechat",
		DisplayName: "Read-Only Conv",
		StaticCaps: capability.NewSet(
			capability.RoomQRCode,
			capability.DirectoryLabelsRead,
			capability.RoomFriendshipRead,
		),
	}
}

func (f roConvOnlyFactory) NewDriver(_ context.Context, _ provider.AccountConfig, _ provider.HostServices) (provider.AccountDriver, error) {
	return &convOnlyDriver{desc: f.Descriptor(), events: make(chan domain.EventEnvelope, 2)}, nil
}

func TestSDKReadOnlyConversationPortCaps(t *testing.T) {
	ctx := context.Background()
	eng, err := engine.New(engine.Options{SecretBox: security.NewPlaintextBox(), Store: memory.New()})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = eng.Shutdown(ctx) }()
	if _, err := eng.RegisterProvider(eng.RootScope(), roConvOnlyFactory{}); err != nil {
		t.Fatal(err)
	}
	cli := sdk.NewLocal(eng)
	if _, err := cli.Accounts().Create(ctx, engine.CreateAccountRequest{
		AccountID: "ro-conv", ProviderID: "conv.rotest", WriteEnabled: false,
	}); err != nil {
		t.Fatal(err)
	}
	acc, err := cli.Account(ctx, "ro-conv")
	if err != nil {
		t.Fatal(err)
	}
	if err := acc.Start(ctx); err != nil {
		t.Fatal(err)
	}
	conv, ok := acc.Conversation()
	if !ok {
		t.Fatal("expected Conversation() accessible with only RoomQRCode/DirectoryLabelsRead/RoomFriendshipRead")
	}
	if qr, err := conv.GetRoomQRCode(ctx, "r1"); err != nil || qr.RoomID != "r1" {
		t.Fatalf("GetRoomQRCode failed: %+v err=%v", qr, err)
	}
	if labels, err := conv.ListContactLabels(ctx); err != nil || len(labels) != 1 {
		t.Fatalf("ListContactLabels failed: %+v err=%v", labels, err)
	}
	if _, err := conv.ListFriendRequests(ctx, provider.ListFriendRequestsRequest{PageSize: 5}); err != nil {
		t.Fatalf("ListFriendRequests failed: %v", err)
	}
}
