package engine

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/eslizn/society/core/capability"
	"github.com/eslizn/society/core/domain"
	"github.com/eslizn/society/core/event"
	"github.com/eslizn/society/core/scope"
	"github.com/eslizn/society/core/seam/provider"
	"github.com/eslizn/society/core/seam/storage"
	"github.com/eslizn/society/core/security"
	"github.com/eslizn/society/core/storage/memory"
)

// -----------------------------------------------------------------------------
// In-memory test double for storage.Store (keeps core/ 0 external deps)
// -----------------------------------------------------------------------------

type memStore struct {
	mu         sync.RWMutex
	writing    map[string]bool
	accounts   map[string]domain.Account
	events     []domain.EventEnvelope
	nextCursor int64
	blobs      map[string]blobItem
	storage.IdempotencyStore
	drafts map[string]domain.ContentDraft
}

type blobItem struct {
	meta domain.BlobMeta
	data []byte
}

func newMemStore() *memStore {
	return &memStore{
		accounts:         make(map[string]domain.Account),
		blobs:            make(map[string]blobItem),
		IdempotencyStore: memory.New(),
		drafts:           make(map[string]domain.ContentDraft),
	}
}

func (s *memStore) Ping(context.Context) error { return nil }
func (s *memStore) Close() error               { return nil }

func (s *memStore) CreateAccount(_ context.Context, acc domain.Account) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, exists := s.accounts[acc.AccountID]; exists {
		return domain.ErrAlreadyExists
	}
	s.accounts[acc.AccountID] = acc
	return nil
}

func (s *memStore) GetAccount(_ context.Context, id string) (domain.Account, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	acc, ok := s.accounts[id]
	if !ok {
		return domain.Account{}, domain.ErrNotFound
	}
	return acc, nil
}

func (s *memStore) UpdateAccount(_ context.Context, acc domain.Account) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.accounts[acc.AccountID]; !ok {
		return domain.ErrNotFound
	}
	s.accounts[acc.AccountID] = acc
	return nil
}

func (s *memStore) MutateAccount(ctx context.Context, id string, change func(*domain.Account) error) (domain.Account, error) {
	if change == nil {
		return domain.Account{}, domain.ErrInvalidArgument
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return domain.Account{}, err
	}
	a, ok := s.accounts[id]
	if !ok {
		return domain.Account{}, domain.ErrNotFound
	}
	a.Labels = maps.Clone(a.Labels)
	if err := change(&a); err != nil {
		return domain.Account{}, err
	}
	if a.AccountID != id {
		return domain.Account{}, domain.ErrInvalidArgument
	}
	s.accounts[id] = a
	return a, nil
}

func (s *memStore) TryLockWrite(ctx context.Context, id string) (func(), error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if _, ok := s.accounts[id]; !ok {
		return nil, domain.ErrNotFound
	}
	if s.writing[id] {
		return nil, domain.WrapError(domain.ErrCooldownActive, "another write is in progress", domain.WithRetryable(true, time.Second))
	}
	if s.writing == nil {
		s.writing = make(map[string]bool)
	}
	s.writing[id] = true
	return sync.OnceFunc(func() { s.mu.Lock(); delete(s.writing, id); s.mu.Unlock() }), nil
}

func (s *memStore) DeleteAccount(_ context.Context, id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.accounts[id]; !ok {
		return domain.ErrNotFound
	}
	delete(s.accounts, id)
	return nil
}

func (s *memStore) ListAccounts(_ context.Context, f storage.AccountFilter) ([]domain.Account, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var out []domain.Account
	for _, a := range s.accounts {
		if f.Platform != "" && a.Platform != f.Platform {
			continue
		}
		if f.ProviderID != "" && a.ProviderID != f.ProviderID {
			continue
		}
		if f.Status != "" && a.Status != f.Status {
			continue
		}
		out = append(out, a)
	}
	return out, nil
}

func (s *memStore) AppendEvent(_ context.Context, ev domain.EventEnvelope) (domain.EventEnvelope, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.nextCursor++
	ev.Cursor = s.nextCursor
	s.events = append(s.events, ev)
	return ev, nil
}

func (s *memStore) ListEventsAfter(_ context.Context, afterCursor int64, filter storage.EventFilter, limit int) ([]domain.EventEnvelope, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if len(s.events) == 0 {
		return nil, nil
	}
	earliest := s.events[0].Cursor
	if afterCursor > 0 && afterCursor < earliest-1 {
		return nil, domain.ErrCursorExpired
	}
	var out []domain.EventEnvelope
	for _, ev := range s.events {
		if ev.Cursor <= afterCursor {
			continue
		}
		if !filter.Matches(ev) {
			continue
		}
		out = append(out, ev)
		if limit > 0 && len(out) >= limit {
			break
		}
	}
	return out, nil
}

func (s *memStore) EarliestCursor(context.Context) (int64, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if len(s.events) == 0 {
		return 0, nil
	}
	return s.events[0].Cursor, nil
}

func (s *memStore) LatestCursor(context.Context) (int64, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.nextCursor, nil
}

func (s *memStore) PruneEventsBefore(_ context.Context, minCursor int64) (int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var pruned int64
	kept := s.events[:0]
	for _, ev := range s.events {
		if ev.Cursor < minCursor {
			pruned++
			continue
		}
		kept = append(kept, ev)
	}
	s.events = kept
	return pruned, nil
}

func (s *memStore) PutBlob(_ context.Context, meta domain.BlobMeta, data []byte) (domain.BlobMeta, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if existing, ok := s.blobs[meta.BlobSHA256]; ok {
		return existing.meta, true, nil
	}
	s.blobs[meta.BlobSHA256] = blobItem{meta: meta, data: slices.Clone(data)}
	return meta, false, nil
}

func (s *memStore) GetBlob(_ context.Context, digest string) (io.ReadCloser, domain.BlobMeta, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	it, ok := s.blobs[digest]
	if !ok {
		return nil, domain.BlobMeta{}, domain.ErrNotFound
	}
	return io.NopCloser(bytes.NewReader(it.data)), it.meta, nil
}

func (s *memStore) GetBlobMeta(_ context.Context, digest string) (domain.BlobMeta, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	it, ok := s.blobs[digest]
	if !ok {
		return domain.BlobMeta{}, domain.ErrNotFound
	}
	return it.meta, nil
}

func (s *memStore) DeleteBlob(_ context.Context, digest string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.blobs, digest)
	return nil
}

func (s *memStore) SaveDraft(_ context.Context, d domain.ContentDraft) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.drafts[d.AccountID+":"+d.DraftID] = d
	return nil
}
func (s *memStore) GetDraft(_ context.Context, accID, id string) (domain.ContentDraft, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	d, ok := s.drafts[accID+":"+id]
	if !ok {
		return domain.ContentDraft{}, domain.ErrNotFound
	}
	return d, nil
}
func (s *memStore) DeleteDraft(_ context.Context, accID, id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.drafts, accID+":"+id)
	return nil
}
func (s *memStore) ListDrafts(_ context.Context, accID string) ([]domain.ContentDraft, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var out []domain.ContentDraft
	for _, d := range s.drafts {
		if d.AccountID == accID {
			out = append(out, d)
		}
	}
	return out, nil
}

// -----------------------------------------------------------------------------
// Mock ProviderFactory & AccountDriver test doubles
// -----------------------------------------------------------------------------

type testFactory struct {
	desc          provider.ProviderDescriptor
	onCreate      func(cfg provider.AccountConfig) *testDriver
	lastDecrypted map[string]any
	lastDriver    *testDriver
	mu            sync.Mutex
}

func (f *testFactory) Descriptor() provider.ProviderDescriptor { return f.desc }

func (f *testFactory) NewDriver(_ context.Context, cfg provider.AccountConfig, _ provider.HostServices) (provider.AccountDriver, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.lastDecrypted = cfg.Config
	if f.onCreate != nil {
		d := f.onCreate(cfg)
		f.lastDriver = d
		return d, nil
	}
	d := &testDriver{
		desc:   f.desc,
		events: make(chan domain.EventEnvelope, 16),
	}
	f.lastDriver = d
	return d, nil
}

type testDriver struct {
	desc        provider.ProviderDescriptor
	events      chan domain.EventEnvelope
	sendCalls   atomic.Int32
	pubCalls    atomic.Int32
	replyCalls  atomic.Int32
	sendBlockCh chan struct{}
	sendEntered chan struct{}
	stopped     atomic.Bool
}

func (d *testDriver) Descriptor() provider.ProviderDescriptor { return d.desc }
func (d *testDriver) Start(context.Context) error             { return nil }
func (d *testDriver) Stop(context.Context) error {
	d.stopped.Store(true)
	return nil
}
func (d *testDriver) Health(context.Context) provider.HealthReport {
	return provider.HealthReport{Status: domain.AccountStatusOnline}
}
func (d *testDriver) ResolveCapabilities(context.Context) capability.Report {
	return capability.NewReport(d.desc.StaticCaps.Slice()...)
}
func (d *testDriver) Events() <-chan domain.EventEnvelope { return d.events }

// MessagingPort
func (d *testDriver) SendMessage(ctx context.Context, req provider.SendMessageRequest) (domain.Message, error) {
	if req.Text == "in-flight" {
		if d.sendEntered != nil {
			select {
			case d.sendEntered <- struct{}{}:
			default:
			}
		}
		if d.sendBlockCh != nil {
			select {
			case <-d.sendBlockCh:
			case <-ctx.Done():
				return domain.Message{}, ctx.Err()
			}
		}
	}
	n := d.sendCalls.Add(1)
	return domain.Message{
		MessageID:  "msg-" + string(rune('0'+n)),
		TargetID:   req.TargetID,
		Kind:       req.Kind,
		Text:       req.Text,
		IsOutgoing: true,
	}, nil
}
func (d *testDriver) ReplyMessage(_ context.Context, req provider.ReplyMessageRequest) (domain.Message, error) {
	return domain.Message{MessageID: "reply-1", Text: req.Text, ReplyToMessageID: req.ReplyToMessageID}, nil
}
func (d *testDriver) RecallMessage(context.Context, provider.RecallMessageRequest) error { return nil }
func (d *testDriver) EditMessage(_ context.Context, req provider.EditMessageRequest) (domain.Message, error) {
	return domain.Message{MessageID: req.MessageID, Text: req.Text, IsEdited: true}, nil
}
func (d *testDriver) ForwardMessage(context.Context, provider.ForwardMessageRequest) ([]domain.Message, error) {
	return nil, nil
}
func (d *testDriver) ListMessages(context.Context, provider.ListMessagesRequest) (provider.ListMessagesResult, error) {
	return provider.ListMessagesResult{Messages: []domain.Message{{MessageID: "hist-1", Text: "old"}}}, nil
}
func (d *testDriver) MarkRead(context.Context, provider.MarkReadRequest) error { return nil }

// PublishingPort
func (d *testDriver) PublishContent(_ context.Context, req provider.PublishContentRequest) (domain.Publication, error) {
	n := d.pubCalls.Add(1)
	return domain.Publication{
		PublicationID: "pub-" + string(rune('0'+n)),
		Kind:          req.Kind,
		Title:         req.Title,
		Body:          req.Body,
		Status:        domain.PublishStatusPublished,
	}, nil
}
func (d *testDriver) SaveDraft(_ context.Context, req provider.SaveDraftRequest) (domain.ContentDraft, error) {
	return domain.ContentDraft{DraftID: "draft-1", Title: req.Title, Body: req.Body}, nil
}
func (d *testDriver) SchedulePublish(_ context.Context, req provider.SchedulePublishRequest) (domain.Publication, error) {
	return domain.Publication{PublicationID: "sched-1", Status: domain.PublishStatusScheduled, ScheduledAt: req.ScheduledAt}, nil
}
func (d *testDriver) GetPublishStatus(_ context.Context, id string) (domain.Publication, error) {
	return domain.Publication{PublicationID: id, Status: domain.PublishStatusPublished}, nil
}
func (d *testDriver) DeletePublication(context.Context, provider.DeletePublicationRequest) error {
	return nil
}

// EngagementPort
func (d *testDriver) ListComments(context.Context, provider.ListCommentsRequest) (provider.ListCommentsResult, error) {
	return provider.ListCommentsResult{}, nil
}
func (d *testDriver) ReplyComment(_ context.Context, req provider.ReplyCommentRequest) (domain.Comment, error) {
	n := d.replyCalls.Add(1)
	return domain.Comment{CommentID: "cmt-" + string(rune('0'+n)), ContentID: req.ContentID, Text: req.Text}, nil
}
func (d *testDriver) DeleteComment(context.Context, provider.DeleteCommentRequest) error { return nil }
func (d *testDriver) PinComment(_ context.Context, req provider.PinCommentRequest) (domain.Comment, error) {
	return domain.Comment{CommentID: req.CommentID, Pinned: req.Pinned}, nil
}
func (d *testDriver) SetReaction(_ context.Context, req provider.SetReactionRequest) (bool, error) {
	return req.Active, nil
}

// WebhookInboundPort
func (d *testDriver) WebhookSpec() provider.WebhookSpec {
	return provider.WebhookSpec{Methods: []string{http.MethodPost}}
}
func (d *testDriver) HandleWebhook(_ context.Context, req provider.WebhookRequest) (provider.WebhookResponse, error) {
	return provider.WebhookResponse{StatusCode: http.StatusOK, Body: []byte("wh:" + string(req.Body))}, nil
}

// Minimal driver with NO optional ports (for ErrUnsupportedCapability testing).
type bareDriver struct {
	desc provider.ProviderDescriptor
}

func (d *bareDriver) Descriptor() provider.ProviderDescriptor { return d.desc }
func (d *bareDriver) Start(context.Context) error             { return nil }
func (d *bareDriver) Stop(context.Context) error              { return nil }
func (d *bareDriver) Health(context.Context) provider.HealthReport {
	return provider.HealthReport{Status: domain.AccountStatusOnline}
}
func (d *bareDriver) ResolveCapabilities(context.Context) capability.Report {
	return capability.NewReport(capability.RuntimeOfficialAPI)
}
func (d *bareDriver) Events() <-chan domain.EventEnvelope { return nil }

type bareFactory struct{ desc provider.ProviderDescriptor }

func (f *bareFactory) Descriptor() provider.ProviderDescriptor { return f.desc }
func (f *bareFactory) NewDriver(context.Context, provider.AccountConfig, provider.HostServices) (provider.AccountDriver, error) {
	return &bareDriver{desc: f.desc}, nil
}

// -----------------------------------------------------------------------------
// Engine Tests
// -----------------------------------------------------------------------------

func newTestEngine(t *testing.T, clock *time.Time) (*Engine, *memStore, *testFactory) {
	t.Helper()
	store := newMemStore()
	box, err := security.NewSecretBox([]byte("test-engine-master-key-32-bytes!"))
	if err != nil {
		t.Fatalf("NewSecretBox: %v", err)
	}
	var mu sync.Mutex
	eng, err := New(Options{
		Store:     store,
		SecretBox: box,
		BaseURL:   "https://hub.example.com",
		Now: func() time.Time {
			mu.Lock()
			defer mu.Unlock()
			return *clock
		},
	})
	if err != nil {
		t.Fatalf("engine.New: %v", err)
	}

	factory := &testFactory{
		desc: provider.ProviderDescriptor{
			Type:        "mock.memory",
			Platform:    "mock",
			DisplayName: "Mock Memory",
			StaticCaps: capability.NewSet(
				capability.RuntimeBotAPI,
				capability.MessagingSend,
				capability.MessagingReply,
				capability.MessagingHistory,
				capability.PublishText,
				capability.EngageCommentsReply,
				capability.WebhookInbound,
			),
			ConfigSchema: json.RawMessage(`{
				"type": "object",
				"properties": {
					"bot_token": {"type": "string", "secret": true},
					"endpoint": {"type": "string"}
				}
			}`),
		},
	}
	if _, err := eng.RegisterProvider(nil, factory); err != nil {
		t.Fatalf("RegisterProvider: %v", err)
	}
	return eng, store, factory
}

func TestSecretBoxEncryptMaskAndBlankPreservesSecret(t *testing.T) {
	now := time.Date(2026, 12, 24, 10, 0, 0, 0, time.UTC)
	eng, store, factory := newTestEngine(t, &now)
	defer eng.Shutdown(context.Background())

	acc, err := eng.CreateAccount(context.Background(), CreateAccountRequest{
		IdempotencyKey: "create-acc-1",
		AccountID:      "acc-secret",
		ProviderID:     "mock.memory",
		DisplayName:    "Secret Bot",
		WriteEnabled:   true,
		Config: map[string]any{
			"bot_token": "real-secret-token-123",
			"endpoint":  "https://api.mock.test",
		},
	})
	if err != nil {
		t.Fatalf("CreateAccount: %v", err)
	}

	// Returned account must mask bot_token as "***".
	if acc.Config["bot_token"] != security.MaskSecret {
		t.Fatalf("expected masked secret ***, got %v", acc.Config["bot_token"])
	}
	if acc.Config["endpoint"] != "https://api.mock.test" {
		t.Fatalf("expected plain non-secret field, got %v", acc.Config["endpoint"])
	}

	// Persisted account must hold encrypted ciphertext (NOT plaintext).
	rawStored, _ := store.GetAccount(context.Background(), "acc-secret")
	storedToken, _ := rawStored.Config["bot_token"].(string)
	if !security.IsEncrypted(storedToken) || strings.Contains(storedToken, "real-secret-token-123") {
		t.Fatalf("expected encrypted ciphertext at rest, got %q", storedToken)
	}

	// UpdateAccount submitting "" or "***" must preserve the original encrypted secret.
	newName := "Secret Bot v2"
	_, err = eng.UpdateAccount(context.Background(), UpdateAccountRequest{
		AccountID:   "acc-secret",
		DisplayName: &newName,
		Config: map[string]any{
			"bot_token": "",
			"endpoint":  "https://api2.mock.test",
		},
	})
	if err != nil {
		t.Fatalf("UpdateAccount blank secret: %v", err)
	}
	_, err = eng.UpdateAccount(context.Background(), UpdateAccountRequest{
		AccountID: "acc-secret",
		Config: map[string]any{
			"bot_token": security.MaskSecret,
		},
	})
	if err != nil {
		t.Fatalf("UpdateAccount masked secret: %v", err)
	}

	// Starting the account must pass the original decrypted secret to NewDriver!
	if _, err := eng.StartAccount(context.Background(), "acc-secret"); err != nil {
		t.Fatalf("StartAccount: %v", err)
	}
	if got := factory.lastDecrypted["bot_token"]; got != "real-secret-token-123" {
		t.Fatalf("expected original decrypted secret preserved, got %v", got)
	}
	if got := factory.lastDecrypted["endpoint"]; got != "https://api2.mock.test" {
		t.Fatalf("expected updated endpoint, got %v", got)
	}

	// Explicit ClearSecretFields removes the secret.
	updated, err := eng.UpdateAccount(context.Background(), UpdateAccountRequest{
		AccountID:         "acc-secret",
		ClearSecretFields: []string{"bot_token"},
	})
	if err != nil {
		t.Fatalf("UpdateAccount clear secret: %v", err)
	}
	if _, exists := updated.Config["bot_token"]; exists {
		t.Fatalf("expected bot_token removed after ClearSecretFields, got %+v", updated.Config)
	}
}

func TestWriteAndCooldownGuardrailsAndCapabilities(t *testing.T) {
	now := time.Date(2026, 12, 24, 10, 0, 0, 0, time.UTC)
	eng, _, _ := newTestEngine(t, &now)
	defer eng.Shutdown(context.Background())

	_, err := eng.CreateAccount(context.Background(), CreateAccountRequest{
		AccountID:    "acc-guard",
		ProviderID:   "mock.memory",
		WriteEnabled: false,
		Cooldown:     10 * time.Second,
	})
	if err != nil {
		t.Fatalf("CreateAccount: %v", err)
	}
	if _, err := eng.StartAccount(context.Background(), "acc-guard"); err != nil {
		t.Fatalf("StartAccount: %v", err)
	}

	// Read-only operation works even when write_enabled=false.
	if _, err := eng.ListMessages(context.Background(), "acc-guard", provider.ListMessagesRequest{TargetID: "t1"}); err != nil {
		t.Fatalf("expected read-only ListMessages allowed, got %v", err)
	}

	// Write operation blocked with ErrWriteDisabled.
	_, err = eng.SendMessage(context.Background(), "acc-guard", provider.SendMessageRequest{
		TargetID: "t1", Kind: domain.MessageKindText, Text: "blocked",
	})
	if !errors.Is(err, domain.ErrWriteDisabled) {
		t.Fatalf("expected ErrWriteDisabled, got %v", err)
	}

	// Capabilities reflect read-only guardrail.
	caps, err := eng.GetCapabilities(context.Background(), "acc-guard")
	if err != nil {
		t.Fatalf("GetCapabilities: %v", err)
	}
	if caps.Has(capability.MessagingSend) || !caps.Has(capability.MessagingHistory) {
		t.Fatalf("expected MessagingSend stripped and MessagingHistory kept in %+v", caps)
	}

	// Enable writes -> first send succeeds and starts 10s cooldown.
	if _, err := eng.SetWriteEnabled(context.Background(), "acc-guard", true, "enabled for test"); err != nil {
		t.Fatalf("SetWriteEnabled: %v", err)
	}
	if _, err := eng.SendMessage(context.Background(), "acc-guard", provider.SendMessageRequest{
		TargetID: "t1", Kind: domain.MessageKindText, Text: "first",
	}); err != nil {
		t.Fatalf("first SendMessage failed: %v", err)
	}

	// Immediate second send fails with ErrCooldownActive and RetryAfter=10s.
	_, err = eng.SendMessage(context.Background(), "acc-guard", provider.SendMessageRequest{
		TargetID: "t1", Kind: domain.MessageKindText, Text: "second-too-soon",
	})
	if !errors.Is(err, domain.ErrCooldownActive) {
		t.Fatalf("expected ErrCooldownActive, got %v", err)
	}
	if got := domain.RetryAfterOf(err); got != 10*time.Second {
		t.Fatalf("expected RetryAfter 10s, got %v", got)
	}

	// Capabilities reflect active cooldown.
	caps, _ = eng.GetCapabilities(context.Background(), "acc-guard")
	if caps.Has(capability.MessagingSend) {
		t.Fatalf("expected MessagingSend disabled during cooldown")
	}

	// Advance deterministic clock past cooldown -> second send succeeds.
	now = now.Add(10 * time.Second)
	if _, err := eng.SendMessage(context.Background(), "acc-guard", provider.SendMessageRequest{
		TargetID: "t1", Kind: domain.MessageKindText, Text: "second-ok",
	}); err != nil {
		t.Fatalf("second SendMessage after cooldown failed: %v", err)
	}
}

func TestUnsupportedCapabilityRemediation(t *testing.T) {
	now := time.Date(2026, 12, 24, 10, 0, 0, 0, time.UTC)
	eng, _, _ := newTestEngine(t, &now)
	defer eng.Shutdown(context.Background())

	if _, err := eng.RegisterProvider(nil, &bareFactory{
		desc: provider.ProviderDescriptor{
			Type:       "bare.readonly",
			Platform:   "bare",
			StaticCaps: capability.NewSet(capability.RuntimeOfficialAPI),
		},
	}); err != nil {
		t.Fatalf("RegisterProvider bare: %v", err)
	}
	_, _ = eng.CreateAccount(context.Background(), CreateAccountRequest{
		AccountID: "acc-bare", ProviderID: "bare.readonly", WriteEnabled: true,
	})
	_, _ = eng.StartAccount(context.Background(), "acc-bare")

	_, err := eng.SendMessage(context.Background(), "acc-bare", provider.SendMessageRequest{
		TargetID: "u1", Kind: domain.MessageKindText, Text: "hi",
	})
	if !errors.Is(err, domain.ErrUnsupportedCapability) {
		t.Fatalf("expected ErrUnsupportedCapability, got %v", err)
	}
	if de, ok := domain.AsDomainError(err); !ok || de.Remediation == "" {
		t.Fatalf("expected actionable Remediation on DomainError, got %+v", err)
	}
}

func TestIdempotency24hDeduplicationAndConflict(t *testing.T) {
	now := time.Date(2026, 12, 24, 10, 0, 0, 0, time.UTC)
	eng, _, factory := newTestEngine(t, &now)
	defer eng.Shutdown(context.Background())

	_, _ = eng.CreateAccount(context.Background(), CreateAccountRequest{
		AccountID: "acc-idem", ProviderID: "mock.memory", WriteEnabled: true,
	})
	_, _ = eng.StartAccount(context.Background(), "acc-idem")

	// SendMessage deduplication.
	req := provider.SendMessageRequest{
		IdempotencyKey: "k-msg-1",
		TargetID:       "room-1",
		Kind:           domain.MessageKindText,
		Text:           "hello once",
	}
	m1, err := eng.SendMessage(context.Background(), "acc-idem", req)
	if err != nil {
		t.Fatalf("SendMessage #1: %v", err)
	}
	m2, err := eng.SendMessage(context.Background(), "acc-idem", req)
	if err != nil {
		t.Fatalf("SendMessage #2 replay: %v", err)
	}
	if m1.MessageID != m2.MessageID || factory.lastDriver.sendCalls.Load() != 1 {
		t.Fatalf("expected deduplicated cached message and 1 driver call, got %v vs %v (calls=%d)", m1, m2, factory.lastDriver.sendCalls.Load())
	}

	// Same key + different text -> ErrIdempotencyConflict.
	conflictReq := req
	conflictReq.Text = "mutated text"
	if _, err := eng.SendMessage(context.Background(), "acc-idem", conflictReq); !errors.Is(err, domain.ErrIdempotencyConflict) {
		t.Fatalf("expected ErrIdempotencyConflict, got %v", err)
	}

	// PublishContent & ReplyComment deduplication.
	pubReq := provider.PublishContentRequest{IdempotencyKey: "k-pub-1", Kind: domain.ContentKindPost, Body: "post"}
	p1, err := eng.PublishContent(context.Background(), "acc-idem", pubReq)
	if err != nil {
		t.Fatalf("PublishContent #1: %v", err)
	}
	p2, err := eng.PublishContent(context.Background(), "acc-idem", pubReq)
	if err != nil || p1.PublicationID != p2.PublicationID || factory.lastDriver.pubCalls.Load() != 1 {
		t.Fatalf("PublishContent dedup failed: p1=%+v p2=%+v calls=%d err=%v", p1, p2, factory.lastDriver.pubCalls.Load(), err)
	}

	repReq := provider.ReplyCommentRequest{IdempotencyKey: "k-cmt-1", ContentID: "c1", Text: "thanks"}
	r1, err := eng.ReplyComment(context.Background(), "acc-idem", repReq)
	if err != nil {
		t.Fatalf("ReplyComment #1: %v", err)
	}
	r2, err := eng.ReplyComment(context.Background(), "acc-idem", repReq)
	if err != nil || r1.CommentID != r2.CommentID || factory.lastDriver.replyCalls.Load() != 1 {
		t.Fatalf("ReplyComment dedup failed: r1=%+v r2=%+v calls=%d err=%v", r1, r2, factory.lastDriver.replyCalls.Load(), err)
	}

	// Advance clock past 24h TTL -> key expires and executes anew.
	now = now.Add(domain.DefaultIdempotencyTTL + time.Minute)
	m3, err := eng.SendMessage(context.Background(), "acc-idem", req)
	if err != nil || m3.MessageID == m1.MessageID || factory.lastDriver.sendCalls.Load() != 2 {
		t.Fatalf("expected fresh send after 24h TTL, got m3=%+v calls=%d err=%v", m3, factory.lastDriver.sendCalls.Load(), err)
	}
}

func TestWaterfallHooksAndReentrancySkip(t *testing.T) {
	now := time.Date(2026, 12, 24, 10, 0, 0, 0, time.UTC)
	eng, _, _ := newTestEngine(t, &now)
	defer eng.Shutdown(context.Background())

	_, _ = eng.CreateAccount(context.Background(), CreateAccountRequest{
		AccountID: "acc-wf", ProviderID: "mock.memory", WriteEnabled: true,
	})
	_, _ = eng.StartAccount(context.Background(), "acc-wf")

	// Plugin A appends "+A" via Waterfall hook.
	event.OnPluginWaterfall(eng.EventBus(), eng.RootScope(), "plugin-a", TopicHookOutboundSendMessage,
		func(_ context.Context, h OutboundSendMessageHook) (OutboundSendMessageHook, error) {
			h.Request.Text += "+A"
			return h, nil
		})
	// Plugin B appends "+B" via Waterfall hook.
	event.OnPluginWaterfall(eng.EventBus(), eng.RootScope(), "plugin-b", TopicHookOutboundSendMessage,
		func(_ context.Context, h OutboundSendMessageHook) (OutboundSendMessageHook, error) {
			h.Request.Text += "+B"
			return h, nil
		})

	// Normal caller runs both A and B.
	m1, err := eng.SendMessage(context.Background(), "acc-wf", provider.SendMessageRequest{
		TargetID: "t1", Kind: domain.MessageKindText, Text: "hi",
	})
	if err != nil || m1.Text != "hi+A+B" {
		t.Fatalf("expected hi+A+B, got %q err=%v", m1.Text, err)
	}

	// Plugin A calling SendMessage skips its own Waterfall hook, runs only B.
	ctxA := event.WithPluginOrigin(context.Background(), "plugin-a")
	m2, err := eng.SendMessage(ctxA, "acc-wf", provider.SendMessageRequest{
		TargetID: "t1", Kind: domain.MessageKindText, Text: "hi",
	})
	if err != nil || m2.Text != "hi+B" {
		t.Fatalf("expected plugin-a self-hook skipped (hi+B), got %q err=%v", m2.Text, err)
	}

	// Exceeding MaxReentrancyDepth=4 is rejected immediately.
	deepCtx := context.Background()
	for _, p := range []string{"p1", "p2", "p3", "p4", "p5"} {
		deepCtx = event.WithPluginOrigin(deepCtx, p)
	}
	if _, err := eng.SendMessage(deepCtx, "acc-wf", provider.SendMessageRequest{
		TargetID: "t1", Kind: domain.MessageKindText, Text: "loop",
	}); !errors.Is(err, domain.ErrMaxReentrancyDepth) {
		t.Fatalf("expected ErrMaxReentrancyDepth, got %v", err)
	}
}

func TestEventCursorExpiryAndWebhookScopeAndMediaRelay(t *testing.T) {
	now := time.Date(2026, 12, 24, 10, 0, 0, 0, time.UTC)
	eng, store, _ := newTestEngine(t, &now)
	defer eng.Shutdown(context.Background())

	_, _ = eng.CreateAccount(context.Background(), CreateAccountRequest{
		AccountID: "acc-ev", ProviderID: "mock.memory", WriteEnabled: true,
	})
	_, _ = eng.StartAccount(context.Background(), "acc-ev")

	// Webhook route mounted on StartAccount -> HTTP 200.
	rec := httptest.NewRecorder()
	eng.Webhooks().ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/webhooks/mock.memory/acc-ev", strings.NewReader("ping")))
	if rec.Code != http.StatusOK || rec.Body.String() != "wh:ping" {
		t.Fatalf("expected mounted webhook 200 wh:ping, got %d %q", rec.Code, rec.Body.String())
	}

	// Ingest 5 events and prune cursors < 4 -> EarliestCursor becomes 4.
	for i := range 5 {
		_, err := eng.IngestEvent(context.Background(), domain.EventEnvelope{
			AccountID: "acc-ev",
			Platform:  "mock",
			Message:   &domain.Message{MessageID: "in-" + string(rune('1'+i)), Text: "incoming"},
		})
		if err != nil {
			t.Fatalf("IngestEvent: %v", err)
		}
	}
	if _, err := store.PruneEventsBefore(context.Background(), 4); err != nil {
		t.Fatalf("PruneEventsBefore: %v", err)
	}

	// Subscribing from expired cursor=1 must emit ControlFrame{Kind: CursorExpired, EarliestCursor: 4}.
	subCtx, cancel := context.WithCancel(context.Background())
	defer cancel()
	stream, err := eng.SubscribeEvents(subCtx, SubscribeOptions{
		Cursor:            1,
		HeartbeatInterval: -1,
	})
	if err != nil {
		t.Fatalf("SubscribeEvents: %v", err)
	}
	first := <-stream
	if first.Control == nil || first.Control.Kind != domain.EventControlKindCursorExpired || first.Control.EarliestCursor != 4 {
		t.Fatalf("expected CursorExpired(earliest=4), got %+v", first.Control)
	}

	// StopAccount closes account Scope -> webhook immediately returns 404.
	if _, err := eng.StopAccount(context.Background(), "acc-ev"); err != nil {
		t.Fatalf("StopAccount: %v", err)
	}
	rec = httptest.NewRecorder()
	eng.Webhooks().ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/webhooks/mock.memory/acc-ev", strings.NewReader("ping")))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("expected 404 after StopAccount Scope close, got %d", rec.Code)
	}

	// Media relay: UploadBlob dedup + SignedMediaURL + expiry + >2MiB inline rejection.
	meta1, dedup1, err := eng.UploadBlob(context.Background(), domain.BlobMeta{MimeType: "text/plain"}, []byte("hello-blob"))
	if err != nil || dedup1 {
		t.Fatalf("UploadBlob #1: dedup=%v err=%v", dedup1, err)
	}
	_, dedup2, err := eng.UploadBlob(context.Background(), domain.BlobMeta{MimeType: "text/plain"}, []byte("hello-blob"))
	if err != nil || !dedup2 {
		t.Fatalf("expected dedup=true on identical upload, got dedup=%v err=%v", dedup2, err)
	}

	signedURL, _, err := eng.CreateSignedMediaURL(context.Background(), meta1.BlobSHA256, 60*time.Second)
	if err != nil || !strings.HasPrefix(signedURL, "https://hub.example.com/media/signed/") {
		t.Fatalf("unexpected signed URL: %q err=%v", signedURL, err)
	}
	token := strings.TrimPrefix(signedURL, "https://hub.example.com/media/signed/")
	if gotSHA, err := eng.VerifySignedMediaToken(token); err != nil || gotSHA != meta1.BlobSHA256 {
		t.Fatalf("VerifySignedMediaToken failed: sha=%q err=%v", gotSHA, err)
	}
	now = now.Add(61 * time.Second)
	if _, err := eng.VerifySignedMediaToken(token); !errors.Is(err, domain.ErrPermissionDenied) {
		t.Fatalf("expected expired signed media token rejected, got %v", err)
	}

	// >2 MiB inline media rejected with ErrPayloadTooLarge.
	_, err = eng.SendMessage(context.Background(), "acc-ev", provider.SendMessageRequest{
		TargetID: "t1",
		Kind:     domain.MessageKindImage,
		Media:    []domain.MediaRef{{InlineBytes: make([]byte, domain.MaxInlineMediaBytes+1)}},
	})
	if !errors.Is(err, domain.ErrPayloadTooLarge) {
		t.Fatalf("expected ErrPayloadTooLarge for >2 MiB inline media, got %v", err)
	}
}

func TestGracefulDrainShutdown(t *testing.T) {
	now := time.Date(2026, 12, 24, 10, 0, 0, 0, time.UTC)
	eng, _, factory := newTestEngine(t, &now)

	blockCh := make(chan struct{})
	enteredCh := make(chan struct{}, 1)
	factory.onCreate = func(cfg provider.AccountConfig) *testDriver {
		return &testDriver{
			desc:        factory.desc,
			events:      make(chan domain.EventEnvelope, 8),
			sendBlockCh: blockCh,
			sendEntered: enteredCh,
		}
	}

	_, _ = eng.CreateAccount(context.Background(), CreateAccountRequest{
		AccountID: "acc-drain", ProviderID: "mock.memory", WriteEnabled: true,
	})
	_, _ = eng.StartAccount(context.Background(), "acc-drain")

	var rootCleanupRan atomic.Bool
	eng.RootScope().Effect(func() { rootCleanupRan.Store(true) })

	// Launch an in-flight SendMessage that blocks inside the driver.
	sendDone := make(chan error, 1)
	go func() {
		_, err := eng.SendMessage(context.Background(), "acc-drain", provider.SendMessageRequest{
			TargetID: "t1", Kind: domain.MessageKindText, Text: "in-flight",
		})
		sendDone <- err
	}()
	<-enteredCh

	// Initiate Shutdown while SendMessage is still in flight.
	shutdownDone := make(chan error, 1)
	go func() {
		shutdownDone <- eng.Shutdown(context.Background())
	}()

	// Wait until Shutdown marks the engine draining, then verify new writes are rejected.
	deadline := time.Now().Add(2 * time.Second)
	for !eng.IsDraining() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for engine to enter draining state")
		}
		time.Sleep(time.Millisecond)
	}
	if _, err := eng.SendMessage(context.Background(), "acc-drain", provider.SendMessageRequest{
		TargetID: "t1", Kind: domain.MessageKindText, Text: "new-during-drain",
	}); !errors.Is(err, domain.ErrAccountNotReady) {
		t.Fatalf("expected ErrAccountNotReady for new write during drain, got %v", err)
	}

	// Shutdown must still be waiting for the in-flight SendMessage.
	select {
	case err := <-shutdownDone:
		t.Fatalf("Shutdown returned before in-flight SendMessage finished: %v", err)
	default:
	}

	// Unblock in-flight SendMessage -> both SendMessage and Shutdown complete cleanly!
	close(blockCh)
	if err := <-sendDone; err != nil {
		t.Fatalf("in-flight SendMessage should complete cleanly during drain, got %v", err)
	}
	if err := <-shutdownDone; err != nil {
		t.Fatalf("Shutdown returned error: %v", err)
	}
	if !factory.lastDriver.stopped.Load() {
		t.Fatalf("expected driver Stop() called during Shutdown")
	}
	if !rootCleanupRan.Load() || !eng.RootScope().Closed() {
		t.Fatalf("expected RootScope LIFO cleanup executed on Shutdown")
	}
}

func TestProviderScopeBoundUnregistration(t *testing.T) {
	now := time.Date(2026, 12, 24, 10, 0, 0, 0, time.UTC)
	eng, _, _ := newTestEngine(t, &now)
	defer eng.Shutdown(context.Background())

	customScope := scope.NewRoot("custom-provider")
	_, err := eng.RegisterProvider(customScope, &bareFactory{
		desc: provider.ProviderDescriptor{Type: "custom.webhook", Platform: "custom"},
	})
	if err != nil {
		t.Fatalf("RegisterProvider custom.webhook: %v", err)
	}
	if _, err := eng.GetProvider("custom.webhook"); err != nil {
		t.Fatalf("GetProvider custom.webhook: %v", err)
	}

	// Closing customScope automatically unregisters the dynamic provider.
	customScope.Close()
	if _, err := eng.GetProvider("custom.webhook"); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("expected ErrNotFound after customScope.Close, got %v", err)
	}
}

func TestExtraSchemasValidationInEngineDispatch(t *testing.T) {
	now := time.Date(2026, 12, 24, 10, 0, 0, 0, time.UTC)
	eng, _, factory := newTestEngine(t, &now)
	defer eng.Shutdown(context.Background())

	factory.desc.ExtraSchemas = []provider.ExtraSchema{
		{Key: "mock.channel", Scope: "message", Type: "string", Required: true, Enum: []any{"alerts", "general"}},
		{Key: "mock.priority", Scope: "message", Type: "integer"},
		{Key: "mock.tags", Scope: "publication", Type: "array"},
		{Key: "mock.silent", Scope: "publication", Type: "boolean"},
		{Key: "mock.meta", Scope: "draft", Type: "object"},
		{Key: "mock.score", Scope: "comment", Type: "number"},
	}

	if _, err := eng.CreateAccount(context.Background(), CreateAccountRequest{
		AccountID:    "acc-extras",
		ProviderID:   "mock.memory",
		WriteEnabled: true,
	}); err != nil {
		t.Fatalf("CreateAccount: %v", err)
	}
	if _, err := eng.StartAccount(context.Background(), "acc-extras"); err != nil {
		t.Fatalf("StartAccount: %v", err)
	}

	// Missing required extra -> ErrInvalidArgument with remediation.
	_, err := eng.SendMessage(context.Background(), "acc-extras", provider.SendMessageRequest{
		TargetID: "r1", Kind: domain.MessageKindText, Text: "hi",
	})
	if !errors.Is(err, domain.ErrInvalidArgument) {
		t.Fatalf("expected ErrInvalidArgument for missing required extra, got %v", err)
	}
	if de, ok := domain.AsDomainError(err); !ok || de.Remediation == "" {
		t.Fatalf("expected structured remediation on DomainError, got %+v", err)
	}

	// Invalid enum value -> ErrInvalidArgument.
	_, err = eng.SendMessage(context.Background(), "acc-extras", provider.SendMessageRequest{
		TargetID: "r1", Kind: domain.MessageKindText, Text: "hi",
		Extras: domain.Extras{"mock.channel": "unknown"},
	})
	if !errors.Is(err, domain.ErrInvalidArgument) {
		t.Fatalf("expected ErrInvalidArgument for invalid enum, got %v", err)
	}

	// Wrong type (float with fraction for integer) -> ErrInvalidArgument.
	_, err = eng.SendMessage(context.Background(), "acc-extras", provider.SendMessageRequest{
		TargetID: "r1", Kind: domain.MessageKindText, Text: "hi",
		Extras: domain.Extras{"mock.channel": "alerts", "mock.priority": 1.5},
	})
	if !errors.Is(err, domain.ErrInvalidArgument) {
		t.Fatalf("expected ErrInvalidArgument for non-integer priority, got %v", err)
	}

	// Valid extras + unknown forward-compatible namespaced key -> succeeds.
	if _, err := eng.SendMessage(context.Background(), "acc-extras", provider.SendMessageRequest{
		TargetID: "r1", Kind: domain.MessageKindText, Text: "hi",
		Extras: domain.Extras{
			"mock.channel":  "alerts",
			"mock.priority": json.Number("2"),
			"mock.future_x": "preserved",
		},
	}); err != nil {
		t.Fatalf("expected valid extras + unknown key to succeed, got %v", err)
	}

	// Publication scope validates array/boolean types.
	if _, err := eng.PublishContent(context.Background(), "acc-extras", provider.PublishContentRequest{
		Kind: domain.ContentKindPost, Body: "hello",
		Extras: domain.Extras{"mock.tags": "not-an-array"},
	}); !errors.Is(err, domain.ErrInvalidArgument) {
		t.Fatalf("expected ErrInvalidArgument for non-array mock.tags, got %v", err)
	}
	if _, err := eng.PublishContent(context.Background(), "acc-extras", provider.PublishContentRequest{
		Kind: domain.ContentKindPost, Body: "hello",
		Extras: domain.Extras{"mock.tags": []string{"a", "b"}, "mock.silent": true},
	}); err != nil {
		t.Fatalf("expected valid publication extras to succeed, got %v", err)
	}

	// Comment scope validates number.
	if _, err := eng.ReplyComment(context.Background(), "acc-extras", provider.ReplyCommentRequest{
		ContentID: "c1", ParentCommentID: "cm1", Text: "ok",
		Extras: domain.Extras{"mock.score": "bad"},
	}); !errors.Is(err, domain.ErrInvalidArgument) {
		t.Fatalf("expected ErrInvalidArgument for non-number mock.score, got %v", err)
	}
	if _, err := eng.ReplyComment(context.Background(), "acc-extras", provider.ReplyCommentRequest{
		ContentID: "c1", ParentCommentID: "cm1", Text: "ok",
		Extras: domain.Extras{"mock.score": 4.2},
	}); err != nil {
		t.Fatalf("expected valid comment extras to succeed, got %v", err)
	}
}

func TestInboundPublicationTopicIsolation(t *testing.T) {
	now := time.Date(2026, 12, 28, 4, 0, 0, 0, time.UTC)
	eng, _, _ := newTestEngine(t, &now)
	defer eng.Shutdown(context.Background())

	var gotInbound, gotOutbound []string
	event.On(eng.EventBus(), eng.RootScope(), TopicInboundPublication, func(_ context.Context, ev domain.EventEnvelope) error {
		if ev.Publication != nil {
			gotInbound = append(gotInbound, ev.Publication.PublicationID)
		}
		return nil
	})
	event.On(eng.EventBus(), eng.RootScope(), TopicPublication, func(_ context.Context, ev domain.EventEnvelope) error {
		if ev.Publication != nil {
			gotOutbound = append(gotOutbound, ev.Publication.PublicationID)
		}
		return nil
	})

	if _, err := eng.IngestEvent(context.Background(), domain.EventEnvelope{
		Topic:       domain.EventTopicInboundPublication,
		AccountID:   "acc-1",
		Platform:    "x",
		Publication: &domain.Publication{PublicationID: "in-1", AuthorHandle: "@NASA"},
	}); err != nil {
		t.Fatalf("IngestEvent inbound: %v", err)
	}
	if _, err := eng.IngestEvent(context.Background(), domain.EventEnvelope{
		AccountID:   "acc-1",
		Platform:    "x",
		Publication: &domain.Publication{PublicationID: "out-1"},
	}); err != nil {
		t.Fatalf("IngestEvent outbound default topic: %v", err)
	}

	if len(gotInbound) != 1 || gotInbound[0] != "in-1" {
		t.Fatalf("gotInbound = %v, want [in-1]", gotInbound)
	}
	if len(gotOutbound) != 1 || gotOutbound[0] != "out-1" {
		t.Fatalf("gotOutbound = %v, want [out-1]", gotOutbound)
	}
}

type imageOnlyFactory struct{}

func (imageOnlyFactory) Descriptor() provider.ProviderDescriptor {
	return provider.ProviderDescriptor{
		Type:          "imgonly.test",
		Platform:      "imgonly",
		AccessChannel: provider.AccessChannelOfficial,
		AccountKind:   provider.AccountKindCreator,
		StaticCaps:    capability.NewSet(capability.RuntimeOfficialAPI, capability.PublishImage, capability.PublishGallery),
	}
}

func (f imageOnlyFactory) NewDriver(_ context.Context, cfg provider.AccountConfig, _ provider.HostServices) (provider.AccountDriver, error) {
	return &imageOnlyDriver{desc: f.Descriptor(), accountID: cfg.AccountID, events: make(chan domain.EventEnvelope, 4)}, nil
}

type imageOnlyDriver struct {
	desc      provider.ProviderDescriptor
	accountID string
	events    chan domain.EventEnvelope
}

func (d *imageOnlyDriver) Descriptor() provider.ProviderDescriptor { return d.desc }
func (d *imageOnlyDriver) Start(context.Context) error             { return nil }
func (d *imageOnlyDriver) Stop(context.Context) error              { return nil }
func (d *imageOnlyDriver) Health(context.Context) provider.HealthReport {
	return provider.HealthReport{Status: domain.AccountStatusOnline}
}
func (d *imageOnlyDriver) ResolveCapabilities(context.Context) capability.Report {
	return capability.NewReport(d.desc.StaticCaps.Slice()...)
}
func (d *imageOnlyDriver) Events() <-chan domain.EventEnvelope { return d.events }
func (d *imageOnlyDriver) PublishContent(_ context.Context, req provider.PublishContentRequest) (domain.Publication, error) {
	return domain.Publication{PublicationID: "pub-img-1", AccountID: d.accountID, Platform: "imgonly", Kind: req.Kind, Status: domain.PublishStatusPublished, Media: req.Media}, nil
}
func (d *imageOnlyDriver) SaveDraft(context.Context, provider.SaveDraftRequest) (domain.ContentDraft, error) {
	return domain.ContentDraft{}, domain.ErrUnsupportedCapability
}
func (d *imageOnlyDriver) SchedulePublish(context.Context, provider.SchedulePublishRequest) (domain.Publication, error) {
	return domain.Publication{}, domain.ErrUnsupportedCapability
}
func (d *imageOnlyDriver) GetPublishStatus(_ context.Context, id string) (domain.Publication, error) {
	return domain.Publication{PublicationID: id, AccountID: d.accountID, Status: domain.PublishStatusPublished}, nil
}
func (d *imageOnlyDriver) DeletePublication(context.Context, provider.DeletePublicationRequest) error {
	return domain.ErrUnsupportedCapability
}

func TestPublishContentImageOnlyAndEmptyKindGating(t *testing.T) {
	now := time.Date(2026, 12, 28, 4, 0, 0, 0, time.UTC)
	eng, _, _ := newTestEngine(t, &now)
	defer eng.Shutdown(context.Background())

	if _, err := eng.RegisterProvider(nil, imageOnlyFactory{}); err != nil {
		t.Fatalf("RegisterProvider: %v", err)
	}
	if _, err := eng.CreateAccount(context.Background(), CreateAccountRequest{
		AccountID: "acc-img", ProviderID: "imgonly.test", WriteEnabled: true,
	}); err != nil {
		t.Fatalf("CreateAccount: %v", err)
	}
	if _, err := eng.StartAccount(context.Background(), "acc-img"); err != nil {
		t.Fatalf("StartAccount: %v", err)
	}

	// Single image with ContentKindPost matches PublishImage.
	if pub, err := eng.PublishContent(context.Background(), "acc-img", provider.PublishContentRequest{
		Kind:  domain.ContentKindPost,
		Media: []domain.MediaRef{{RemoteURL: "https://example.com/1.jpg"}},
	}); err != nil || pub.PublicationID != "pub-img-1" {
		t.Fatalf("expected 1-image post to succeed, got pub=%+v err=%v", pub, err)
	}

	// Multiple images with ContentKindPost matches PublishGallery.
	if pub, err := eng.PublishContent(context.Background(), "acc-img", provider.PublishContentRequest{
		Kind: domain.ContentKindPost,
		Media: []domain.MediaRef{
			{RemoteURL: "https://example.com/1.jpg"},
			{RemoteURL: "https://example.com/2.jpg"},
		},
	}); err != nil || pub.PublicationID != "pub-img-1" {
		t.Fatalf("expected 2-image post to succeed, got pub=%+v err=%v", pub, err)
	}

	// Text-only post must fail with ErrUnsupportedCapability on image-only provider.
	if _, err := eng.PublishContent(context.Background(), "acc-img", provider.PublishContentRequest{
		Kind: domain.ContentKindPost,
		Body: "text only",
	}); !errors.Is(err, domain.ErrUnsupportedCapability) {
		t.Fatalf("expected ErrUnsupportedCapability for text-only post, got %v", err)
	}

	// Empty kind with no media must NOT bypass capability check.
	if _, err := eng.PublishContent(context.Background(), "acc-img", provider.PublishContentRequest{
		Body: "empty kind text only",
	}); !errors.Is(err, domain.ErrUnsupportedCapability) {
		t.Fatalf("expected ErrUnsupportedCapability for empty-kind text-only post, got %v", err)
	}

	// Invalid non-empty kind must fail with ErrInvalidArgument.
	if _, err := eng.PublishContent(context.Background(), "acc-img", provider.PublishContentRequest{
		Kind: domain.ContentKind("bogus"),
		Body: "invalid kind",
	}); !errors.Is(err, domain.ErrInvalidArgument) {
		t.Fatalf("expected ErrInvalidArgument for bogus kind, got %v", err)
	}
}

type authTransitionFactory struct{}

func (authTransitionFactory) Descriptor() provider.ProviderDescriptor {
	return provider.ProviderDescriptor{
		Type:          "authtrans.test",
		Platform:      "authtrans",
		AccessChannel: provider.AccessChannelOfficial,
		AccountKind:   provider.AccountKindPersonal,
		StaticCaps:    capability.NewSet(capability.RuntimeOfficialAPI, capability.AuthCode),
	}
}

func (f authTransitionFactory) NewDriver(_ context.Context, cfg provider.AccountConfig, _ provider.HostServices) (provider.AccountDriver, error) {
	return &authTransitionDriver{desc: f.Descriptor(), accountID: cfg.AccountID, events: make(chan domain.EventEnvelope, 4)}, nil
}

type authTransitionDriver struct {
	desc      provider.ProviderDescriptor
	accountID string
	events    chan domain.EventEnvelope
	mu        sync.Mutex
	online    bool
}

func (d *authTransitionDriver) Descriptor() provider.ProviderDescriptor { return d.desc }
func (d *authTransitionDriver) Start(context.Context) error             { return nil }
func (d *authTransitionDriver) Stop(context.Context) error              { return nil }
func (d *authTransitionDriver) Events() <-chan domain.EventEnvelope     { return d.events }
func (d *authTransitionDriver) Health(context.Context) provider.HealthReport {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.online {
		return provider.HealthReport{Status: domain.AccountStatusOnline}
	}
	return provider.HealthReport{Status: domain.AccountStatusAuthRequired}
}
func (d *authTransitionDriver) ResolveCapabilities(context.Context) capability.Report {
	return capability.NewReport(d.desc.StaticCaps.Slice()...)
}
func (d *authTransitionDriver) StartAuth(context.Context, provider.StartAuthRequest) (domain.AuthChallenge, error) {
	return domain.AuthChallenge{SessionID: "s1", AccountID: d.accountID, Kind: domain.AuthStepKindSMSCode}, nil
}
func (d *authTransitionDriver) SubmitAuth(_ context.Context, sub domain.AuthSubmission) (domain.AuthChallenge, error) {
	d.mu.Lock()
	d.online = true
	d.mu.Unlock()
	return domain.AuthChallenge{SessionID: sub.SessionID, AccountID: d.accountID, Kind: domain.AuthStepKindCompleted}, nil
}
func (d *authTransitionDriver) WatchAuth(context.Context, string) (<-chan domain.AuthChallenge, error) {
	ch := make(chan domain.AuthChallenge)
	close(ch)
	return ch, nil
}
func (d *authTransitionDriver) Logout(context.Context) error {
	d.mu.Lock()
	d.online = false
	d.mu.Unlock()
	return nil
}

func TestListAccountsLiveStatusFilterAfterSubmitAuth(t *testing.T) {
	now := time.Date(2026, 12, 28, 4, 0, 0, 0, time.UTC)
	eng, _, _ := newTestEngine(t, &now)
	defer eng.Shutdown(context.Background())

	if _, err := eng.RegisterProvider(nil, authTransitionFactory{}); err != nil {
		t.Fatalf("RegisterProvider: %v", err)
	}
	if _, err := eng.CreateAccount(context.Background(), CreateAccountRequest{
		AccountID: "acc-auth", ProviderID: "authtrans.test",
	}); err != nil {
		t.Fatalf("CreateAccount: %v", err)
	}
	started, err := eng.StartAccount(context.Background(), "acc-auth")
	if err != nil || started.Status != domain.AccountStatusAuthRequired {
		t.Fatalf("expected auth_required on start, got %+v err=%v", started, err)
	}
	if _, err := eng.SubmitAuth(context.Background(), "acc-auth", domain.AuthSubmission{SessionID: "s1", Code: "123456"}); err != nil {
		t.Fatalf("SubmitAuth: %v", err)
	}
	onlineList, err := eng.ListAccounts(context.Background(), storage.AccountFilter{Status: domain.AccountStatusOnline})
	if err != nil || len(onlineList) != 1 || onlineList[0].AccountID != "acc-auth" {
		t.Fatalf("expected acc-auth in Online ListAccounts filter, got %+v err=%v", onlineList, err)
	}
}

func TestAuthEventMetadataOnly(t *testing.T) {
	ctx := context.Background()
	st := newMemStore()
	box, err := security.NewEphemeralSecretBox()
	if err != nil {
		t.Fatal(err)
	}
	eng, err := New(Options{Store: st, SecretBox: box})
	if err != nil {
		t.Fatal(err)
	}
	defer eng.Shutdown(ctx)
	eng.emitAuthChallengeEvent(ctx, "a", domain.AuthChallenge{SessionID: "s", Kind: domain.AuthStepKindCompleted, Extras: domain.Extras{"telegram.session_data": "fixture"}, Prompt: "fixture", OAuthURL: "fixture"})
	events, err := st.ListEventsAfter(ctx, 0, storage.EventFilter{}, 10)
	if err != nil || len(events) != 1 {
		t.Fatalf("events: %d, %v", len(events), err)
	}
	var ch domain.AuthChallenge
	if err := json.Unmarshal([]byte(events[0].PayloadJSON), &ch); err != nil || ch.SessionID != "s" || ch.Extras != nil || ch.Prompt != "" || ch.OAuthURL != "" {
		t.Fatal("unexpected auth event payload")
	}
}

func TestLifecyclePreservesConcurrentPolicy(t *testing.T) {
	now := time.Now()
	eng, _, f := newTestEngine(t, &now)
	ctx := context.Background()
	defer eng.Shutdown(ctx)
	entered, resume := make(chan struct{}), make(chan struct{})
	var made atomic.Int32
	f.onCreate = func(provider.AccountConfig) *testDriver {
		if made.Add(1) == 1 {
			close(entered)
			<-resume
		}
		return &testDriver{desc: f.desc}
	}
	if _, err := eng.CreateAccount(ctx, CreateAccountRequest{AccountID: "a", ProviderID: f.desc.Type, WriteEnabled: true}); err != nil {
		t.Fatal(err)
	}
	results := make(chan error, 2)
	start := func() { _, err := eng.StartAccount(ctx, "a"); results <- err }
	go start()
	<-entered
	go start()
	_, err := eng.SetWriteEnabled(ctx, "a", false, "disabled during start")
	close(resume)
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := <-results; err != nil {
			t.Fatal(err)
		}
	}
	a, err := eng.GetAccount(ctx, "a")
	if err != nil || a.WriteEnabled || made.Load() != 1 {
		t.Fatalf("write=%v drivers=%d err=%v", a.WriteEnabled, made.Load(), err)
	}
}

func TestSharedStoreWriteReservationAndReplay(t *testing.T) {
	ctx := context.Background()
	st := memory.New()
	box, err := security.NewEphemeralSecretBox()
	if err != nil {
		t.Fatal(err)
	}
	newEngine := func() *Engine {
		eng, err := New(Options{Store: st, SecretBox: box})
		if err != nil {
			t.Fatal(err)
		}
		f := &testFactory{desc: provider.ProviderDescriptor{Type: "test.shared", Platform: "test", StaticCaps: capability.NewSet(capability.MessagingSend)}}
		if _, err := eng.RegisterProvider(nil, f); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { eng.Shutdown(ctx) })
		return eng
	}
	a, b := newEngine(), newEngine()
	if _, err := a.CreateAccount(ctx, CreateAccountRequest{ProviderID: "test.shared", AccountID: "a", Cooldown: time.Hour, WriteEnabled: true}); err != nil {
		t.Fatal(err)
	}
	for _, eng := range []*Engine{a, b} {
		if _, err := eng.StartAccount(ctx, "a"); err != nil {
			t.Fatal(err)
		}
	}
	entered, resume := make(chan struct{}), make(chan struct{})
	event.OnWaterfall(a.EventBus(), nil, TopicHookOutboundSendMessage, func(_ context.Context, h OutboundSendMessageHook) (OutboundSendMessageHook, error) {
		close(entered)
		<-resume
		return h, nil
	})
	req := provider.SendMessageRequest{TargetID: "t", Text: "one", IdempotencyKey: "one"}
	done := make(chan error, 1)
	go func() { _, err := a.SendMessage(ctx, "a", req); done <- err }()
	<-entered
	_, err = b.SendMessage(ctx, "a", provider.SendMessageRequest{TargetID: "t", Text: "two", IdempotencyKey: "two"})
	close(resume)
	if !errors.Is(err, domain.ErrCooldownActive) {
		t.Fatalf("second engine: %v", err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if _, err := b.SendMessage(ctx, "a", req); err != nil {
		t.Fatalf("replay: %v", err)
	}
	if _, err := b.SendMessage(ctx, "a", provider.SendMessageRequest{TargetID: "t", Text: "two"}); !errors.Is(err, domain.ErrCooldownActive) {
		t.Fatalf("committed cooldown: %v", err)
	}
}

func TestNestedSecretConfigEncryptionMaskingAndPreservation(t *testing.T) {
	now := time.Date(2026, 12, 29, 4, 0, 0, 0, time.UTC)
	eng, st, _ := newTestEngine(t, &now)
	ctx := context.Background()
	defer eng.Shutdown(ctx)

	schema := json.RawMessage(`{
		"type": "object",
		"properties": {
			"nested": {
				"type": "object",
				"properties": {
					"token": {"type": "string", "secret": true}
				}
			},
			"items": {
				"type": "array",
				"items": {
					"type": "object",
					"properties": {
						"api_key": {"type": "string", "secret": true}
					}
				}
			}
		}
	}`)
	f := &testFactory{desc: provider.ProviderDescriptor{
		Type: "nested.sec", Platform: "test", ConfigSchema: schema, StaticCaps: capability.NewSet(capability.RuntimeOfficialAPI),
	}}
	if _, err := eng.RegisterProvider(nil, f); err != nil {
		t.Fatal(err)
	}
	created, err := eng.CreateAccount(ctx, CreateAccountRequest{
		AccountID:  "acc-sec",
		ProviderID: "nested.sec",
		Config: map[string]any{
			"nested": map[string]any{"token": "plain-secret-1"},
			"items":  []any{map[string]any{"api_key": "plain-secret-2"}},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	nestedCreated := created.Config["nested"].(map[string]any)
	itemsCreated := created.Config["items"].([]any)
	if nestedCreated["token"] != "***" || itemsCreated[0].(map[string]any)["api_key"] != "***" {
		t.Fatalf("expected masked secrets on CreateAccount, got %#v", created.Config)
	}
	rawAcc, err := st.GetAccount(ctx, "acc-sec")
	if err != nil {
		t.Fatal(err)
	}
	encTok := rawAcc.Config["nested"].(map[string]any)["token"].(string)
	if encTok == "plain-secret-1" || encTok == "" {
		t.Fatalf("expected encrypted nested token in store, got %q", encTok)
	}
	// Updating with masked "***" preserves the encrypted secret value.
	if _, err := eng.UpdateAccount(ctx, UpdateAccountRequest{
		AccountID: "acc-sec",
		Config: map[string]any{
			"nested": map[string]any{"token": "***"},
			"items":  []any{map[string]any{"api_key": "***"}},
		},
	}); err != nil {
		t.Fatal(err)
	}
	rawAfter, err := st.GetAccount(ctx, "acc-sec")
	if err != nil {
		t.Fatal(err)
	}
	if got := rawAfter.Config["nested"].(map[string]any)["token"].(string); got != encTok {
		t.Fatalf("expected preserved ciphertext %q, got %q", encTok, got)
	}
}

func TestPreDispatchRejectionMarksIdempotencyFailed(t *testing.T) {
	now := time.Date(2026, 12, 29, 4, 0, 0, 0, time.UTC)
	eng, _, f := newTestEngine(t, &now)
	ctx := context.Background()
	defer eng.Shutdown(ctx)

	if _, err := eng.CreateAccount(ctx, CreateAccountRequest{
		AccountID: "acc-idem", ProviderID: f.desc.Type, WriteEnabled: true,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := eng.StartAccount(ctx, "acc-idem"); err != nil {
		t.Fatal(err)
	}

	var block atomic.Bool
	block.Store(true)
	event.OnWaterfall(eng.EventBus(), nil, TopicHookOutboundSendMessage, func(_ context.Context, h OutboundSendMessageHook) (OutboundSendMessageHook, error) {
		if block.Load() {
			return h, domain.WrapError(domain.ErrPermissionDenied, "blocked by policy")
		}
		return h, nil
	})
	req := provider.SendMessageRequest{TargetID: "t1", Text: "hi", IdempotencyKey: "k-pre"}
	if _, err := eng.SendMessage(ctx, "acc-idem", req); !errors.Is(err, domain.ErrPermissionDenied) {
		t.Fatalf("expected ErrPermissionDenied, got %v", err)
	}
	rec, err := eng.GetIdempotencyStatus(ctx, IdempotencyRef{AccountID: "acc-idem", Operation: "SendMessage", Key: "k-pre"})
	if err != nil || rec.State != domain.IdempotencyFailed {
		t.Fatalf("expected IdempotencyFailed after pre-dispatch rejection, got rec=%+v err=%v", rec, err)
	}
	block.Store(false)
	if _, err := eng.SendMessage(ctx, "acc-idem", req); err != nil {
		t.Fatalf("expected retry with same idempotency key to succeed, got %v", err)
	}
}

type profileNoStatusDriver struct {
	desc   provider.ProviderDescriptor
	events chan domain.EventEnvelope
}

func (d *profileNoStatusDriver) Descriptor() provider.ProviderDescriptor { return d.desc }
func (d *profileNoStatusDriver) Start(context.Context) error             { return nil }
func (d *profileNoStatusDriver) Stop(context.Context) error              { return nil }
func (d *profileNoStatusDriver) Events() <-chan domain.EventEnvelope     { return d.events }
func (d *profileNoStatusDriver) Health(context.Context) provider.HealthReport {
	return provider.HealthReport{Status: domain.AccountStatusOnline}
}
func (d *profileNoStatusDriver) ResolveCapabilities(context.Context) capability.Report {
	return capability.NewReport(d.desc.StaticCaps.Slice()...)
}
func (d *profileNoStatusDriver) GetOwnProfile(context.Context, provider.GetOwnProfileRequest) (domain.OwnProfile, error) {
	return domain.OwnProfile{UserID: "u1"}, nil
}
func (d *profileNoStatusDriver) UpdateOwnProfile(context.Context, provider.UpdateOwnProfileRequest) (domain.OwnProfile, error) {
	return domain.OwnProfile{}, domain.ErrUnsupportedCapability
}
func (d *profileNoStatusDriver) GetTextStatus(context.Context) (domain.TextStatus, error) {
	return domain.TextStatus{Text: "should-not-reach"}, nil
}
func (d *profileNoStatusDriver) SetTextStatus(context.Context, provider.SetTextStatusRequest) (domain.TextStatus, error) {
	return domain.TextStatus{}, domain.ErrUnsupportedCapability
}
func (d *profileNoStatusDriver) ClearTextStatus(context.Context) error {
	return domain.ErrUnsupportedCapability
}
func (d *profileNoStatusDriver) SetTyping(context.Context, provider.SetTypingRequest) (provider.SetTypingResult, error) {
	return provider.SetTypingResult{}, domain.ErrUnsupportedCapability
}

type profileNoStatusFactory struct{}

func (profileNoStatusFactory) Descriptor() provider.ProviderDescriptor {
	return provider.ProviderDescriptor{
		Type: "prof.nostatus", Platform: "test", StaticCaps: capability.NewSet(capability.ProfileRead),
	}
}
func (f profileNoStatusFactory) NewDriver(context.Context, provider.AccountConfig, provider.HostServices) (provider.AccountDriver, error) {
	return &profileNoStatusDriver{desc: f.Descriptor(), events: make(chan domain.EventEnvelope, 1)}, nil
}

func TestGetTextStatusGatedOnProfileStatus(t *testing.T) {
	now := time.Date(2026, 12, 29, 4, 0, 0, 0, time.UTC)
	eng, _, _ := newTestEngine(t, &now)
	ctx := context.Background()
	defer eng.Shutdown(ctx)

	if _, err := eng.RegisterProvider(nil, profileNoStatusFactory{}); err != nil {
		t.Fatal(err)
	}
	if _, err := eng.CreateAccount(ctx, CreateAccountRequest{AccountID: "acc-p", ProviderID: "prof.nostatus"}); err != nil {
		t.Fatal(err)
	}
	if _, err := eng.StartAccount(ctx, "acc-p"); err != nil {
		t.Fatal(err)
	}
	if _, err := eng.GetTextStatus(ctx, "acc-p"); !errors.Is(err, domain.ErrUnsupportedCapability) {
		t.Fatalf("expected ErrUnsupportedCapability without ProfileStatus, got %v", err)
	}
}

type blockingWatchAuthFactory struct{}

func (blockingWatchAuthFactory) Descriptor() provider.ProviderDescriptor {
	return provider.ProviderDescriptor{
		Type: "watchauth.block", Platform: "test", StaticCaps: capability.NewSet(capability.AuthCode),
	}
}
func (f blockingWatchAuthFactory) NewDriver(context.Context, provider.AccountConfig, provider.HostServices) (provider.AccountDriver, error) {
	return &blockingWatchAuthDriver{authTransitionDriver: authTransitionDriver{desc: f.Descriptor(), events: make(chan domain.EventEnvelope, 1)}}, nil
}

type blockingWatchAuthDriver struct{ authTransitionDriver }

func (d *blockingWatchAuthDriver) WatchAuth(ctx context.Context, _ string) (<-chan domain.AuthChallenge, error) {
	ch := make(chan domain.AuthChallenge)
	go func() {
		<-ctx.Done()
		close(ch)
	}()
	return ch, nil
}

func TestWatchAuthCancelledOnStopAccount(t *testing.T) {
	now := time.Date(2026, 12, 29, 4, 0, 0, 0, time.UTC)
	eng, _, _ := newTestEngine(t, &now)
	ctx := context.Background()
	defer eng.Shutdown(ctx)

	if _, err := eng.RegisterProvider(nil, blockingWatchAuthFactory{}); err != nil {
		t.Fatal(err)
	}
	if _, err := eng.CreateAccount(ctx, CreateAccountRequest{AccountID: "acc-wa", ProviderID: "watchauth.block"}); err != nil {
		t.Fatal(err)
	}
	if _, err := eng.StartAccount(ctx, "acc-wa"); err != nil {
		t.Fatal(err)
	}
	stream, err := eng.WatchAuth(ctx, "acc-wa", "sess-1")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := eng.StopAccount(ctx, "acc-wa"); err != nil {
		t.Fatal(err)
	}
	select {
	case _, ok := <-stream:
		if ok {
			t.Fatalf("expected closed WatchAuth stream on StopAccount")
		}
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for WatchAuth stream to close on StopAccount")
	}
}

type sessionPersistFactory struct {
	mu      sync.Mutex
	seenCfg []map[string]any
}

func (f *sessionPersistFactory) Descriptor() provider.ProviderDescriptor {
	return provider.ProviderDescriptor{
		Type:     "auth.persist",
		Platform: "test",
		StaticCaps: capability.NewSet(
			capability.AuthCode,
			capability.RuntimePrivateWeb,
		),
		ConfigSchema: json.RawMessage(`{
			"type": "object",
			"properties": {
				"cookie": {"type": "string", "secret": true},
				"endpoint": {"type": "string"}
			}
		}`),
	}
}

func (f *sessionPersistFactory) NewDriver(_ context.Context, cfg provider.AccountConfig, _ provider.HostServices) (provider.AccountDriver, error) {
	f.mu.Lock()
	f.seenCfg = append(f.seenCfg, maps.Clone(cfg.Config))
	f.mu.Unlock()
	cookie, _ := cfg.Config["cookie"].(string)
	return &sessionPersistDriver{
		authTransitionDriver: authTransitionDriver{
			desc:      f.Descriptor(),
			accountID: cfg.AccountID,
			events:    make(chan domain.EventEnvelope, 1),
			online:    cookie != "",
		},
		cookie: cookie,
	}, nil
}

type sessionPersistDriver struct {
	authTransitionDriver
	cookie string
}

func (d *sessionPersistDriver) SubmitAuth(_ context.Context, sub domain.AuthSubmission) (domain.AuthChallenge, error) {
	d.mu.Lock()
	d.cookie = sub.Secret
	d.online = true
	d.mu.Unlock()
	return domain.AuthChallenge{SessionID: sub.SessionID, AccountID: d.accountID, Kind: domain.AuthStepKindCompleted}, nil
}

func (d *sessionPersistDriver) Logout(context.Context) error {
	d.mu.Lock()
	d.cookie = ""
	d.online = false
	d.mu.Unlock()
	return nil
}

func (d *sessionPersistDriver) GetSessionConfigPatch(context.Context) (map[string]any, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.cookie == "" {
		return nil, nil
	}
	return map[string]any{"cookie": d.cookie}, nil
}

func (d *sessionPersistDriver) ClearSessionConfigKeys() []string {
	return []string{"cookie"}
}

func TestAuthSessionPersistenceAcrossRestartAndLogout(t *testing.T) {
	now := time.Date(2026, 12, 29, 5, 0, 0, 0, time.UTC)
	eng, store, _ := newTestEngine(t, &now)
	ctx := context.Background()
	defer eng.Shutdown(ctx)

	f := &sessionPersistFactory{}
	if _, err := eng.RegisterProvider(nil, f); err != nil {
		t.Fatal(err)
	}
	if _, err := eng.CreateAccount(ctx, CreateAccountRequest{
		AccountID:  "acc-sp",
		ProviderID: "auth.persist",
		Config:     map[string]any{"endpoint": "https://example.test"},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := eng.StartAccount(ctx, "acc-sp"); err != nil {
		t.Fatal(err)
	}
	if _, err := eng.SubmitAuth(ctx, "acc-sp", domain.AuthSubmission{SessionID: "s1", Secret: "sid=fresh-cookie"}); err != nil {
		t.Fatal(err)
	}

	raw, err := store.GetAccount(ctx, "acc-sp")
	if err != nil {
		t.Fatal(err)
	}
	enc, _ := raw.Config["cookie"].(string)
	if enc == "" || enc == "sid=fresh-cookie" {
		t.Fatalf("expected encrypted cookie persisted in store, got %q", enc)
	}

	if _, err := eng.StopAccount(ctx, "acc-sp"); err != nil {
		t.Fatal(err)
	}
	if _, err := eng.StartAccount(ctx, "acc-sp"); err != nil {
		t.Fatal(err)
	}
	f.mu.Lock()
	restartedCookie, _ := f.seenCfg[1]["cookie"].(string)
	f.mu.Unlock()
	if restartedCookie != "sid=fresh-cookie" {
		t.Fatalf("expected decrypted cookie injected on restart, got %q", restartedCookie)
	}

	if _, err := eng.LogoutAccount(ctx, "acc-sp"); err != nil {
		t.Fatal(err)
	}
	rawAfterLogout, err := store.GetAccount(ctx, "acc-sp")
	if err != nil {
		t.Fatal(err)
	}
	if _, exists := rawAfterLogout.Config["cookie"]; exists {
		t.Fatalf("expected cookie removed from persisted config on LogoutAccount, got %#v", rawAfterLogout.Config)
	}
	if rawAfterLogout.Config["endpoint"] != "https://example.test" {
		t.Fatalf("expected unrelated config key preserved, got %#v", rawAfterLogout.Config)
	}

	if _, err := eng.StopAccount(ctx, "acc-sp"); err != nil {
		t.Fatal(err)
	}
	if _, err := eng.StartAccount(ctx, "acc-sp"); err != nil {
		t.Fatal(err)
	}
	f.mu.Lock()
	afterLogoutRestartCookie, _ := f.seenCfg[2]["cookie"].(string)
	f.mu.Unlock()
	if afterLogoutRestartCookie != "" {
		t.Fatalf("expected no cookie re-injected after LogoutAccount + restart, got %q", afterLogoutRestartCookie)
	}
}

type stagingFactory struct {
	desc provider.ProviderDescriptor
}

func (f stagingFactory) Descriptor() provider.ProviderDescriptor { return f.desc }
func (f stagingFactory) NewDriver(_ context.Context, cfg provider.AccountConfig, _ provider.HostServices) (provider.AccountDriver, error) {
	return &stagingDriver{
		testDriver: testDriver{
			desc:   f.desc,
			events: make(chan domain.EventEnvelope, 4),
		},
	}, nil
}

type stagingDriver struct {
	testDriver
}

func (d *stagingDriver) UploadMedia(_ context.Context, req provider.UploadMediaRequest) (domain.MediaRef, error) {
	out := req.Ref.Clone()
	out.RemoteURL = "https://cdn.example.test/" + req.Ref.Filename
	return out, nil
}
func (d *stagingDriver) DownloadMedia(context.Context, domain.MediaRef) (io.ReadCloser, domain.BlobMeta, error) {
	return nil, domain.BlobMeta{}, domain.ErrUnsupportedCapability
}
func (d *stagingDriver) ResolveMediaRef(_ context.Context, ref domain.MediaRef) (domain.MediaRef, error) {
	return ref, nil
}

func TestStagingWritesExemptFromCooldown(t *testing.T) {
	now := time.Date(2026, 12, 29, 5, 0, 0, 0, time.UTC)
	eng, _, _ := newTestEngine(t, &now)
	ctx := context.Background()
	defer eng.Shutdown(ctx)

	f := stagingFactory{desc: provider.ProviderDescriptor{
		Type:     "stage.test",
		Platform: "test",
		StaticCaps: capability.NewSet(
			capability.MessagingSend,
			capability.MediaUpload,
			capability.PublishDraft,
		),
	}}
	if _, err := eng.RegisterProvider(nil, &f); err != nil {
		t.Fatal(err)
	}
	if _, err := eng.CreateAccount(ctx, CreateAccountRequest{
		AccountID:    "acc-stage",
		ProviderID:   "stage.test",
		WriteEnabled: false,
		Cooldown:     10 * time.Second,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := eng.StartAccount(ctx, "acc-stage"); err != nil {
		t.Fatal(err)
	}

	mediaReq := provider.UploadMediaRequest{Ref: domain.MediaRef{InlineBytes: []byte("img"), Filename: "a.png", MimeType: "image/png"}}
	draftReq := provider.SaveDraftRequest{Kind: domain.ContentKindPost, Title: "draft", Body: "body"}

	// WriteEnabled=false must still block staging writes.
	if _, err := eng.UploadMedia(ctx, "acc-stage", mediaReq); !errors.Is(err, domain.ErrWriteDisabled) {
		t.Fatalf("expected ErrWriteDisabled for UploadMedia, got %v", err)
	}
	if _, err := eng.SaveDraft(ctx, "acc-stage", draftReq); !errors.Is(err, domain.ErrWriteDisabled) {
		t.Fatalf("expected ErrWriteDisabled for SaveDraft, got %v", err)
	}

	if _, err := eng.SetWriteEnabled(ctx, "acc-stage", true, "enable"); err != nil {
		t.Fatal(err)
	}
	// Consecutive staging writes succeed and do NOT trigger cooldown on SendMessage.
	if _, err := eng.UploadMedia(ctx, "acc-stage", mediaReq); err != nil {
		t.Fatalf("UploadMedia #1 failed: %v", err)
	}
	if _, err := eng.UploadMedia(ctx, "acc-stage", mediaReq); err != nil {
		t.Fatalf("UploadMedia #2 failed: %v", err)
	}
	if _, err := eng.SaveDraft(ctx, "acc-stage", draftReq); err != nil {
		t.Fatalf("SaveDraft #1 failed: %v", err)
	}
	if _, err := eng.SendMessage(ctx, "acc-stage", provider.SendMessageRequest{TargetID: "t1", Text: "go"}); err != nil {
		t.Fatalf("SendMessage immediately after staging writes failed: %v", err)
	}
	// Even while cooldown IS active from SendMessage, staging writes continue to succeed.
	if _, err := eng.UploadMedia(ctx, "acc-stage", mediaReq); err != nil {
		t.Fatalf("UploadMedia during active cooldown failed: %v", err)
	}
	if _, err := eng.SaveDraft(ctx, "acc-stage", draftReq); err != nil {
		t.Fatalf("SaveDraft during active cooldown failed: %v", err)
	}
	if _, err := eng.SendMessage(ctx, "acc-stage", provider.SendMessageRequest{TargetID: "t1", Text: "blocked"}); !errors.Is(err, domain.ErrCooldownActive) {
		t.Fatalf("expected second SendMessage blocked by ErrCooldownActive, got %v", err)
	}
}
