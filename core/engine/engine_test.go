package engine

import (
	"context"
	"errors"
	"io"
	"sync/atomic"
	"testing"
	"time"

	"github.com/eslizn/society/core/capability"
	"github.com/eslizn/society/core/domain"
	"github.com/eslizn/society/core/providerkit"
	"github.com/eslizn/society/core/seam/provider"
	"github.com/eslizn/society/core/security"
	"github.com/eslizn/society/core/storage/memory"
)

type fakeDriver struct {
	*providerkit.DriverBase
	providerkit.UnimplementedAuthPort
	providerkit.UnimplementedEntityPort
	providerkit.UnimplementedRelationPort
	providerkit.UnimplementedRoomPort
	providerkit.UnimplementedMessagingPort
	providerkit.UnimplementedContentPort
	providerkit.UnimplementedRemoteDraftPort
	providerkit.UnimplementedInteractionPort
	providerkit.UnimplementedCollectionPort
	providerkit.UnimplementedTaxonomyPort
	providerkit.UnimplementedMediaPort
	providerkit.UnimplementedInsightPort

	uploadCalls    atomic.Int32
	uploadPurposes []string
	sendCalls      atomic.Int32
	pubCalls       atomic.Int32
	pubErr         error
	feedItems      []domain.Publication
	mediaSeen      domain.MediaRef
	coverSeen      *domain.MediaRef
}

type fakeFactory struct {
	desc   provider.ProviderDescriptor
	onNew  func(*fakeDriver)
	driver *fakeDriver
}

func (f *fakeFactory) Descriptor() provider.ProviderDescriptor { return f.desc }

func (f *fakeFactory) NewDriver(_ context.Context, cfg provider.AccountConfig, host provider.HostServices) (provider.AccountDriver, error) {
	d := &fakeDriver{DriverBase: providerkit.NewDriverBase(cfg, host, f.desc, 32)}
	if f.onNew != nil {
		f.onNew(d)
	}
	f.driver = d
	return d, nil
}

func (d *fakeDriver) Start(context.Context) error {
	d.MarkStarted(domain.AccountStatusOnline, domain.SessionTierAuthenticated, "ok")
	return nil
}

func (d *fakeDriver) Stop(context.Context) error {
	d.MarkStopped("stopped")
	return nil
}

func (d *fakeDriver) ResolveCapabilities(context.Context) capability.Report {
	return d.BaseCapabilities()
}

func (d *fakeDriver) UploadMedia(_ context.Context, req provider.UploadMediaRequest) (domain.MediaRef, error) {
	n := d.uploadCalls.Add(1)
	d.uploadPurposes = append(d.uploadPurposes, req.Purpose)
	data, _ := io.ReadAll(req.Reader)
	return domain.MediaRef{ProviderMediaID: "pm-" + string(rune('0'+n)), SizeBytes: int64(len(data))}, nil
}

func (d *fakeDriver) SendMessage(_ context.Context, req provider.SendMessageRequest) (domain.Message, error) {
	d.sendCalls.Add(1)
	if len(req.Media) > 0 {
		d.mediaSeen = req.Media[0]
	}
	return domain.Message{
		Subject:   domain.MessageSubject(req.Target.ID, "m1"),
		MessageID: "m1",
		Target:    req.Target,
		Kind:      req.Kind,
		Text:      req.Text,
		Media:     req.Media,
	}, nil
}

func (d *fakeDriver) PublishContent(_ context.Context, req provider.PublishContentRequest) (domain.Publication, error) {
	d.pubCalls.Add(1)
	if d.pubErr != nil {
		return domain.Publication{}, d.pubErr
	}
	if len(req.Media) > 0 {
		d.mediaSeen = req.Media[0]
	}
	d.coverSeen = req.Cover
	return domain.Publication{
		Subject:       domain.PublicationSubject("p1", ""),
		PublicationID: "p1",
		Kind:          req.Kind,
		Status:        domain.PublishStatusPublished,
		Title:         req.Title,
		Body:          req.Body,
	}, nil
}

func (d *fakeDriver) ListContent(_ context.Context, _ provider.ListContentRequest) (provider.ListContentResult, error) {
	return provider.ListContentResult{Items: d.feedItems}, nil
}

func (d *fakeDriver) SaveRemoteDraft(_ context.Context, req provider.SaveRemoteDraftRequest) (domain.ContentDraft, error) {
	return domain.ContentDraft{DraftID: req.DraftID, RemoteDraftID: "remote-" + req.DraftID, Mode: domain.DraftModeRemote}, nil
}

func newTestEngine(t *testing.T, now func() time.Time, policy provider.MediaPolicy, factoryOut **fakeFactory) (*Engine, *fakeDriver) {
	t.Helper()
	store := memory.New(memory.WithClock(now))
	box, err := security.NewEphemeralSecretBox()
	if err != nil {
		t.Fatal(err)
	}
	eng, err := New(Options{
		Store:                       store,
		SecretBox:                   box,
		Now:                         now,
		DisableBackgroundSchedulers: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	fac := &fakeFactory{
		desc: provider.ProviderDescriptor{
			Type:          "fake.test",
			Platform:      "fake",
			AccessChannel: provider.AccessChannelMock,
			AccountKind:   provider.AccountKindMock,
			DisplayName:   "Fake Test",
			StaticCaps: capability.NewSet(
				capability.MessagingSend, capability.MessagingMarkRead,
				capability.PublishText, capability.PublishImage, capability.PublishVideo, capability.PublishRemoteDraft,
				capability.ContentRead, capability.MediaUpload,
			),
			MediaPolicy: policy,
			ExtraSchemas: []provider.ExtraSchema{
				{Key: "fake.tag", Scope: "message", Type: "string", Default: "auto-default"},
			},
		},
	}
	if factoryOut != nil {
		*factoryOut = fac
	}
	if _, err := eng.RegisterProvider(eng.RootScope(), fac); err != nil {
		t.Fatal(err)
	}
	if _, err := eng.CreateAccount(context.Background(), CreateAccountRequest{
		AccountID:    "a1",
		ProviderID:   "fake.test",
		WriteEnabled: true,
		BucketCooldowns: map[capability.CooldownBucket]time.Duration{
			capability.CooldownBucketPublic:      10 * time.Second,
			capability.CooldownBucketInteractive: 2 * time.Second,
		},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := eng.StartAccount(context.Background(), "a1"); err != nil {
		t.Fatal(err)
	}
	return eng, fac.driver
}

func TestEnginePipelineIdempotencyBeforeUploadAndHook(t *testing.T) {
	now := time.Date(2026, 12, 29, 12, 0, 0, 0, time.UTC)
	eng, drv := newTestEngine(t, func() time.Time { return now }, provider.MediaPolicy{
		AutoPreUpload:    true,
		ReusableMediaTTL: 0, // Single-use ticket: must NOT be cached across commands.
	}, nil)
	defer func() { _ = eng.Shutdown(context.Background()) }()

	var hookedTag string
	OnOutboundCommand(eng.RootScope(), eng.EventBus(), func(_ context.Context, _ string, req *provider.SendMessageRequest) error {
		hookedTag, _ = req.Extras["fake.tag"].(string)
		req.Text = req.Text + " [hooked]"
		return nil
	})

	req := provider.SendMessageRequest{
		IdempotencyKey: "k1",
		Target:         domain.ConversationSubject("c1"),
		Kind:           domain.MessageKindText,
		Text:           "hello",
		Media:          []domain.MediaRef{{InlineBytes: []byte("img-data"), MimeType: "image/png"}},
	}
	msg1, err := eng.SendMessage(context.Background(), "a1", req)
	if err != nil {
		t.Fatalf("first SendMessage: %v", err)
	}
	if hookedTag != "auto-default" || msg1.Text != "hello [hooked]" {
		t.Fatalf("expected default extra + hook mutation, got tag=%q text=%q", hookedTag, msg1.Text)
	}
	if drv.mediaSeen.State() != domain.MediaRefStateProviderID {
		t.Fatalf("expected pre-uploaded provider_id media, got %+v", drv.mediaSeen)
	}

	// Retry same idempotency key: must replay with ZERO additional upload or send calls, even during cooldown.
	msg2, err := eng.SendMessage(context.Background(), "a1", req)
	if err != nil || msg2.MessageID != msg1.MessageID {
		t.Fatalf("idempotent replay failed: msg2=%+v err=%v", msg2, err)
	}
	if drv.uploadCalls.Load() != 1 || drv.sendCalls.Load() != 1 {
		t.Fatalf("expected 1 upload / 1 send on replay, got %d / %d", drv.uploadCalls.Load(), drv.sendCalls.Load())
	}

	// Advance past interactive cooldown; new key with identical InlineBytes must re-upload because ReusableMediaTTL == 0.
	now = now.Add(3 * time.Second)
	req.IdempotencyKey = "k2"
	if _, err := eng.SendMessage(context.Background(), "a1", req); err != nil {
		t.Fatalf("second distinct SendMessage: %v", err)
	}
	if drv.uploadCalls.Load() != 2 {
		t.Fatalf("expected single-use media ticket re-upload (2 calls), got %d", drv.uploadCalls.Load())
	}
}

func TestEngineBucketedCooldownAndReusableMediaCache(t *testing.T) {
	now := time.Date(2026, 12, 29, 12, 0, 0, 0, time.UTC)
	eng, drv := newTestEngine(t, func() time.Time { return now }, provider.MediaPolicy{
		AutoPreUpload:    true,
		ReusableMediaTTL: time.Hour,
	}, nil)
	defer func() { _ = eng.Shutdown(context.Background()) }()

	// Public write triggers Public cooldown (10s), must NOT block Interactive write.
	if _, err := eng.PublishContent(context.Background(), "a1", provider.PublishContentRequest{
		Kind:  domain.ContentKindPost,
		Body:  "post1",
		Media: []domain.MediaRef{{InlineBytes: []byte("same"), MimeType: "image/png"}},
	}); err != nil {
		t.Fatalf("PublishContent: %v", err)
	}
	if _, err := eng.PublishContent(context.Background(), "a1", provider.PublishContentRequest{
		Kind: domain.ContentKindPost, Body: "post2",
	}); !errors.Is(err, domain.ErrCooldownActive) {
		t.Fatalf("expected public cooldown active, got %v", err)
	}
	// Interactive message succeeds immediately during public cooldown.
	if _, err := eng.SendMessage(context.Background(), "a1", provider.SendMessageRequest{
		Target: domain.ConversationSubject("c1"),
		Kind:   domain.MessageKindText,
		Text:   "hi",
	}); err != nil {
		t.Fatalf("interactive send blocked by public cooldown: %v", err)
	}
	// Reusable media cache hit when same bytes uploaded again for same purpose.
	now = now.Add(11 * time.Second)
	if _, err := eng.PublishContent(context.Background(), "a1", provider.PublishContentRequest{
		Kind:  domain.ContentKindPost,
		Body:  "post3",
		Media: []domain.MediaRef{{InlineBytes: []byte("same"), MimeType: "image/png"}},
	}); err != nil {
		t.Fatalf("post3: %v", err)
	}
	if drv.uploadCalls.Load() != 1 {
		t.Fatalf("expected ReusableMediaTTL cache hit (1 upload), got %d", drv.uploadCalls.Load())
	}
}

func TestEngineWatchSchedulerPinnedPostSafeAndWatchFeed(t *testing.T) {
	now := time.Date(2026, 12, 29, 12, 0, 0, 0, time.UTC)
	eng, drv := newTestEngine(t, func() time.Time { return now }, provider.MediaPolicy{}, nil)
	defer func() { _ = eng.Shutdown(context.Background()) }()

	// Local watch must work even when WriteEnabled == false.
	if _, err := eng.SetWriteEnabled(context.Background(), "a1", false, "read-only"); err != nil {
		t.Fatal(err)
	}
	if _, err := eng.AddWatch(context.Background(), "a1", AddWatchRequest{RuleID: "w1", Target: domain.UserSubject("u1")}); err != nil {
		t.Fatalf("AddWatch while read-only failed: %v", err)
	}

	// Page has an old pinned post at index 0!
	drv.feedItems = []domain.Publication{
		{PublicationID: "10", Subject: domain.PublicationSubject("10", ""), Pinned: true, PublishedAt: now.Add(-48 * time.Hour)},
		{PublicationID: "100", Subject: domain.PublicationSubject("100", ""), PublishedAt: now.Add(-time.Minute)},
	}
	if n, err := eng.PollWatchesNow(context.Background(), "a1"); err != nil || n != 0 {
		t.Fatalf("baseline seed should emit 0, got n=%d err=%v", n, err)
	}
	// New post "105" appears BELOW pinned post "10".
	drv.feedItems = []domain.Publication{
		{PublicationID: "10", Subject: domain.PublicationSubject("10", ""), Pinned: true, PublishedAt: now.Add(-48 * time.Hour)},
		{PublicationID: "105", Subject: domain.PublicationSubject("105", ""), PublishedAt: now},
		{PublicationID: "100", Subject: domain.PublicationSubject("100", ""), PublishedAt: now.Add(-time.Minute)},
	}
	if n, err := eng.PollWatchesNow(context.Background(), "a1"); err != nil || n != 1 {
		t.Fatalf("expected 1 new post emitted past pinned post, got n=%d err=%v", n, err)
	}

	// Native Engine FeedKind="watch" aggregation.
	feed, err := eng.ListContent(context.Background(), "a1", provider.ListContentRequest{Target: domain.FeedSubject("watch")})
	if err != nil || len(feed.Items) != 3 {
		t.Fatalf("watch feed unexpected: len=%d err=%v", len(feed.Items), err)
	}
}

func TestEngineDraftModeAndBoundedScheduleFailure(t *testing.T) {
	now := time.Date(2026, 12, 29, 12, 0, 0, 0, time.UTC)
	eng, drv := newTestEngine(t, func() time.Time { return now }, provider.MediaPolicy{}, nil)
	defer func() { _ = eng.Shutdown(context.Background()) }()

	// Explicit remote draft.
	rd, err := eng.SaveDraft(context.Background(), "a1", SaveDraftRequest{DraftID: "d-rem", Mode: domain.DraftModeRemote, Kind: domain.ContentKindPost, Body: "r"})
	if err != nil || rd.RemoteDraftID != "remote-d-rem" {
		t.Fatalf("remote draft unexpected: %+v err=%v", rd, err)
	}

	// Scheduled draft hitting permanent error transitions immediately to terminal DraftStateFailed.
	drv.pubErr = domain.WrapError(domain.ErrInvalidArgument, "bad payload")
	if _, err := eng.SaveDraft(context.Background(), "a1", SaveDraftRequest{
		DraftID: "d-fail", Mode: domain.DraftModeLocal, Kind: domain.ContentKindPost, Body: "x",
		ScheduledAt: now.Add(-time.Second),
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := eng.RunDueSchedules(context.Background(), "a1"); err != nil {
		t.Fatal(err)
	}
	got, err := eng.GetDraft(context.Background(), "a1", "d-fail")
	if err != nil || got.State != domain.DraftStateFailed || got.AttemptCount != 1 {
		t.Fatalf("expected terminal failed state after permanent error, got %+v err=%v", got, err)
	}

	// Transient error retries with backoff and succeeds on attempt 2 (not locked in IdempotencyUnknown).
	drv.pubErr = domain.WrapError(domain.ErrUpstreamTemporary, "temporary outage", domain.WithRetryable(true, 2*time.Second))
	if _, err := eng.SaveDraft(context.Background(), "a1", SaveDraftRequest{
		DraftID: "d-retry", Mode: domain.DraftModeLocal, Kind: domain.ContentKindPost, Body: "retry-me",
		ScheduledAt: now.Add(-time.Second),
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := eng.RunDueSchedules(context.Background(), "a1"); err != nil {
		t.Fatal(err)
	}
	retrying, err := eng.GetDraft(context.Background(), "a1", "d-retry")
	if err != nil || retrying.State != domain.DraftStateScheduled || retrying.AttemptCount != 1 {
		t.Fatalf("expected retry scheduled state after transient error, got %+v err=%v", retrying, err)
	}
	drv.pubErr = nil
	now = now.Add(10 * time.Second)
	if n, err := eng.RunDueSchedules(context.Background(), "a1"); err != nil || n != 1 {
		t.Fatalf("expected retry attempt 2 to publish, got n=%d err=%v", n, err)
	}
	doneDraft, err := eng.GetDraft(context.Background(), "a1", "d-retry")
	if err != nil || doneDraft.State != domain.DraftStatePublished || doneDraft.AttemptCount != 2 {
		t.Fatalf("expected published on attempt 2, got %+v err=%v", doneDraft, err)
	}
}

func TestPublishPreUploadPreservesMetadataAndSplitsCover(t *testing.T) {
	now := time.Date(2026, 12, 29, 12, 0, 0, 0, time.UTC)
	var fac *fakeFactory
	eng, drv := newTestEngine(t, func() time.Time { return now }, provider.MediaPolicy{AutoPreUpload: true}, &fac)
	defer func() { _ = eng.Shutdown(context.Background()) }()
	_ = fac
	if _, err := eng.PublishContent(context.Background(), "a1", provider.PublishContentRequest{
		Body: "video post",
		Media: []domain.MediaRef{{
			InlineBytes: []byte("fake-mp4"),
			Filename:    "clip.mp4",
			Width:       1920,
			Height:      1080,
			DurationMs:  5000,
			Extras:      domain.Extras{"fake.alt": "sample alt"},
		}},
		Cover: &domain.MediaRef{
			InlineBytes: []byte("fake-jpg"),
			Filename:    "cover.jpg",
			MimeType:    "image/jpeg",
		},
	}); err != nil {
		t.Fatalf("PublishContent: %v", err)
	}
	if len(drv.uploadPurposes) != 2 || drv.uploadPurposes[0] != "video" || drv.uploadPurposes[1] != "thumb" {
		t.Fatalf("unexpected upload purposes: %v", drv.uploadPurposes)
	}
	if alt, ok := drv.mediaSeen.Extras.GetString("fake.alt"); !ok || alt != "sample alt" {
		t.Fatalf("caller MediaRef.Extras lost: %+v", drv.mediaSeen.Extras)
	}
	if drv.mediaSeen.Width != 1920 || drv.mediaSeen.Height != 1080 || drv.mediaSeen.DurationMs != 5000 {
		t.Fatalf("caller MediaRef dimensions lost: %+v", drv.mediaSeen)
	}
	if drv.coverSeen == nil || drv.coverSeen.ProviderMediaID == "" {
		t.Fatalf("expected pre-uploaded cover, got %+v", drv.coverSeen)
	}
}
