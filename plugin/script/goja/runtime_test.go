package gojascript

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/eslizn/society/core/capability"
	"github.com/eslizn/society/core/domain"
	"github.com/eslizn/society/core/engine"
	"github.com/eslizn/society/core/event"
	"github.com/eslizn/society/core/seam/provider"
	"github.com/eslizn/society/core/seam/scheduler"
	"github.com/eslizn/society/core/seam/storage"
	"github.com/eslizn/society/core/seam/ui"
)

// -----------------------------------------------------------------------------
// Minimal zero-dependency in-memory Store & Mock Provider for isolated tests
// -----------------------------------------------------------------------------

type memStore struct {
	mu       sync.RWMutex
	accounts map[string]domain.Account
	events   []domain.EventEnvelope
	cursor   int64
	blobs    map[string]struct {
		meta domain.BlobMeta
		data []byte
	}
	plugins   map[string]domain.PluginRecord
	pluginKV  map[string]map[string]storage.PluginKVEntry
	configs   map[string][]storage.ConfigRevision
	idem      map[string]domain.IdempotencyRecord
	nodes     map[string]domain.RemoteNodeInfo
	apiKeys   map[string]storage.APIKeyRecord
	schedules map[string]storage.ScheduleRecord
	drafts    map[string]domain.ContentDraft
	records   map[string]map[string]storage.RecordEntry
}

func newMemStore() *memStore {
	return &memStore{
		accounts: make(map[string]domain.Account),
		blobs: make(map[string]struct {
			meta domain.BlobMeta
			data []byte
		}),
		plugins:   make(map[string]domain.PluginRecord),
		pluginKV:  make(map[string]map[string]storage.PluginKVEntry),
		configs:   make(map[string][]storage.ConfigRevision),
		idem:      make(map[string]domain.IdempotencyRecord),
		nodes:     make(map[string]domain.RemoteNodeInfo),
		apiKeys:   make(map[string]storage.APIKeyRecord),
		schedules: make(map[string]storage.ScheduleRecord),
		drafts:    make(map[string]domain.ContentDraft),
		records:   make(map[string]map[string]storage.RecordEntry),
	}
}

func (s *memStore) CreateAccount(_ context.Context, acc domain.Account) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.accounts[acc.AccountID]; ok {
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
	s.accounts[acc.AccountID] = acc
	return nil
}
func (s *memStore) DeleteAccount(_ context.Context, id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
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
	s.cursor++
	ev.Cursor = s.cursor
	s.events = append(s.events, ev)
	return ev, nil
}
func (s *memStore) ListEventsAfter(_ context.Context, after int64, f storage.EventFilter, limit int) ([]domain.EventEnvelope, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var out []domain.EventEnvelope
	for _, e := range s.events {
		if e.Cursor <= after || !f.Matches(e) {
			continue
		}
		out = append(out, e)
		if limit > 0 && len(out) >= limit {
			break
		}
	}
	return out, nil
}
func (s *memStore) EarliestCursor(_ context.Context) (int64, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if len(s.events) == 0 {
		return 0, nil
	}
	return s.events[0].Cursor, nil
}
func (s *memStore) LatestCursor(_ context.Context) (int64, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.cursor, nil
}
func (s *memStore) PruneEventsBefore(_ context.Context, minCursor int64) (int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var kept []domain.EventEnvelope
	var pruned int64
	for _, e := range s.events {
		if e.Cursor < minCursor {
			pruned++
		} else {
			kept = append(kept, e)
		}
	}
	s.events = kept
	return pruned, nil
}
func (s *memStore) PutBlob(_ context.Context, meta domain.BlobMeta, data []byte) (domain.BlobMeta, bool, error) {
	sum := sha256.Sum256(data)
	dig := hex.EncodeToString(sum[:])
	meta.BlobSHA256 = dig
	meta.SizeBytes = int64(len(data))
	s.mu.Lock()
	defer s.mu.Unlock()
	if ex, ok := s.blobs[dig]; ok {
		return ex.meta, true, nil
	}
	cp := append([]byte(nil), data...)
	s.blobs[dig] = struct {
		meta domain.BlobMeta
		data []byte
	}{meta: meta, data: cp}
	return meta, false, nil
}
func (s *memStore) GetBlob(_ context.Context, dig string) (io.ReadCloser, domain.BlobMeta, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	b, ok := s.blobs[dig]
	if !ok {
		return nil, domain.BlobMeta{}, domain.ErrNotFound
	}
	return io.NopCloser(bytes.NewReader(b.data)), b.meta, nil
}
func (s *memStore) GetBlobMeta(_ context.Context, dig string) (domain.BlobMeta, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	b, ok := s.blobs[dig]
	if !ok {
		return domain.BlobMeta{}, domain.ErrNotFound
	}
	return b.meta, nil
}
func (s *memStore) DeleteBlob(_ context.Context, dig string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.blobs, dig)
	return nil
}
func (s *memStore) SavePlugin(_ context.Context, rec domain.PluginRecord) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.plugins[rec.PluginID] = rec
	return nil
}
func (s *memStore) GetPlugin(_ context.Context, id string) (domain.PluginRecord, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	rec, ok := s.plugins[id]
	if !ok {
		return domain.PluginRecord{}, domain.ErrNotFound
	}
	return rec, nil
}
func (s *memStore) DeletePlugin(_ context.Context, id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.plugins, id)
	return nil
}
func (s *memStore) ListPlugins(_ context.Context, f storage.PluginFilter) ([]domain.PluginRecord, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var out []domain.PluginRecord
	for _, p := range s.plugins {
		if f.Kind != "" && p.Kind != f.Kind {
			continue
		}
		if f.Enabled != nil && p.Enabled != *f.Enabled {
			continue
		}
		out = append(out, p)
	}
	return out, nil
}
func (s *memStore) GetPluginKV(_ context.Context, pid, key string) (storage.PluginKVEntry, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	e, ok := s.pluginKV[pid][key]
	if !ok {
		return storage.PluginKVEntry{}, domain.ErrNotFound
	}
	return e, nil
}
func (s *memStore) SetPluginKV(_ context.Context, pid, key, val string, now time.Time) (storage.PluginKVEntry, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.pluginKV[pid] == nil {
		s.pluginKV[pid] = make(map[string]storage.PluginKVEntry)
	}
	e := storage.PluginKVEntry{PluginID: pid, Key: key, ValueJSON: val, UpdatedAt: now}
	s.pluginKV[pid][key] = e
	return e, nil
}
func (s *memStore) DeletePluginKV(_ context.Context, pid, key string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.pluginKV[pid], key)
	return nil
}
func (s *memStore) ListPluginKV(_ context.Context, pid, prefix string, limit int) ([]storage.PluginKVEntry, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var out []storage.PluginKVEntry
	for k, v := range s.pluginKV[pid] {
		if prefix != "" && !strings.HasPrefix(k, prefix) {
			continue
		}
		out = append(out, v)
		if limit > 0 && len(out) >= limit {
			break
		}
	}
	return out, nil
}
func (s *memStore) PurgePluginKV(_ context.Context, pid string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.pluginKV, pid)
	return nil
}
func (s *memStore) GetConfig(_ context.Context, key string) (storage.ConfigRevision, error) {
	return storage.ConfigRevision{}, domain.ErrNotFound
}
func (s *memStore) SetConfig(_ context.Context, key, val, by string, now time.Time) (storage.ConfigRevision, error) {
	return storage.ConfigRevision{Key: key, ValueJSON: val, Revision: 1, UpdatedBy: by, UpdatedAt: now}, nil
}
func (s *memStore) DeleteConfig(_ context.Context, _ string) error { return nil }
func (s *memStore) ListConfig(_ context.Context, _ string) ([]storage.ConfigRevision, error) {
	return nil, nil
}
func (s *memStore) ListConfigHistory(_ context.Context, _ string, _ int) ([]storage.ConfigRevision, error) {
	return nil, nil
}
func (s *memStore) GetIdempotency(_ context.Context, key string, now time.Time) (domain.IdempotencyRecord, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	rec, ok := s.idem[key]
	if !ok || rec.IsExpired(now) {
		return domain.IdempotencyRecord{}, domain.ErrNotFound
	}
	return rec, nil
}
func (s *memStore) PutIdempotency(_ context.Context, rec domain.IdempotencyRecord) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.idem[rec.Key] = rec
	return nil
}
func (s *memStore) PruneExpiredIdempotency(_ context.Context, _ time.Time) (int64, error) {
	return 0, nil
}
func (s *memStore) UpsertRemoteNode(_ context.Context, n domain.RemoteNodeInfo) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.nodes[n.NodeID] = n
	return nil
}
func (s *memStore) GetRemoteNode(_ context.Context, id string) (domain.RemoteNodeInfo, error) {
	return domain.RemoteNodeInfo{}, domain.ErrNotFound
}
func (s *memStore) DeleteRemoteNode(_ context.Context, _ string) error { return nil }
func (s *memStore) ListRemoteNodes(_ context.Context, _ storage.RemoteNodeFilter) ([]domain.RemoteNodeInfo, error) {
	return nil, nil
}
func (s *memStore) SaveAPIKey(_ context.Context, _ storage.APIKeyRecord) error { return nil }
func (s *memStore) GetAPIKey(_ context.Context, _ string) (storage.APIKeyRecord, error) {
	return storage.APIKeyRecord{}, domain.ErrNotFound
}
func (s *memStore) GetAPIKeyByHash(_ context.Context, _ string) (storage.APIKeyRecord, error) {
	return storage.APIKeyRecord{}, domain.ErrNotFound
}
func (s *memStore) DeleteAPIKey(_ context.Context, _ string) error                { return nil }
func (s *memStore) ListAPIKeys(_ context.Context) ([]storage.APIKeyRecord, error) { return nil, nil }
func (s *memStore) SaveSchedule(_ context.Context, _ storage.ScheduleRecord) error {
	return nil
}
func (s *memStore) GetSchedule(_ context.Context, _ string) (storage.ScheduleRecord, error) {
	return storage.ScheduleRecord{}, domain.ErrNotFound
}
func (s *memStore) DeleteSchedule(_ context.Context, _ string) error { return nil }
func (s *memStore) ListSchedules(_ context.Context, _ string) ([]storage.ScheduleRecord, error) {
	return nil, nil
}
func (s *memStore) ListDueSchedules(_ context.Context, _ time.Time, _ int) ([]storage.ScheduleRecord, error) {
	return nil, nil
}
func (s *memStore) SaveDraft(_ context.Context, _ domain.ContentDraft) error { return nil }
func (s *memStore) GetDraft(_ context.Context, _, _ string) (domain.ContentDraft, error) {
	return domain.ContentDraft{}, domain.ErrNotFound
}
func (s *memStore) DeleteDraft(_ context.Context, _, _ string) error { return nil }
func (s *memStore) ListDrafts(_ context.Context, _ string) ([]domain.ContentDraft, error) {
	return nil, nil
}
func (s *memStore) PutRecord(_ context.Context, _, _, _ string, _ time.Time) error { return nil }
func (s *memStore) GetRecord(_ context.Context, _, _ string) (storage.RecordEntry, error) {
	return storage.RecordEntry{}, domain.ErrNotFound
}
func (s *memStore) DeleteRecord(_ context.Context, _, _ string) error { return nil }
func (s *memStore) ListRecords(_ context.Context, _, _ string, _ int) ([]storage.RecordEntry, error) {
	return nil, nil
}
func (s *memStore) Ping(_ context.Context) error { return nil }
func (s *memStore) Close() error                 { return nil }

type mockFactory struct {
	mu      sync.Mutex
	drivers map[string]*mockDriver
}

func newMockFactory() *mockFactory {
	return &mockFactory{drivers: make(map[string]*mockDriver)}
}

func (f *mockFactory) Descriptor() provider.ProviderDescriptor {
	return provider.ProviderDescriptor{
		Type:        "mock.memory",
		Platform:    "mock",
		DisplayName: "Mock Memory",
		StaticCaps: capability.NewSet(
			capability.MessagingSend,
			capability.MessagingReply,
			capability.PublishText,
			capability.EngageCommentsReply,
		),
	}
}

func (f *mockFactory) NewDriver(_ context.Context, cfg provider.AccountConfig, _ provider.HostServices) (provider.AccountDriver, error) {
	d := &mockDriver{
		desc:   f.Descriptor(),
		cfg:    cfg,
		events: make(chan domain.EventEnvelope, 64),
		sentCh: make(chan domain.Message, 64),
	}
	f.mu.Lock()
	f.drivers[cfg.AccountID] = d
	f.mu.Unlock()
	return d, nil
}

func (f *mockFactory) Driver(accID string) *mockDriver {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.drivers[accID]
}

type mockDriver struct {
	desc   provider.ProviderDescriptor
	cfg    provider.AccountConfig
	events chan domain.EventEnvelope
	sentCh chan domain.Message

	mu      sync.Mutex
	started bool
	sent    []domain.Message
	seq     int
}

func (d *mockDriver) Descriptor() provider.ProviderDescriptor { return d.desc }
func (d *mockDriver) Start(_ context.Context) error {
	d.mu.Lock()
	d.started = true
	d.mu.Unlock()
	return nil
}
func (d *mockDriver) Stop(_ context.Context) error {
	d.mu.Lock()
	d.started = false
	d.mu.Unlock()
	return nil
}
func (d *mockDriver) Health(_ context.Context) provider.HealthReport {
	d.mu.Lock()
	st := domain.AccountStatusStopped
	if d.started {
		st = domain.AccountStatusOnline
	}
	d.mu.Unlock()
	return provider.HealthReport{Status: st}
}
func (d *mockDriver) ResolveCapabilities(_ context.Context) capability.Report {
	return capability.NewReport(d.desc.StaticCaps.Slice()...)
}
func (d *mockDriver) Events() <-chan domain.EventEnvelope { return d.events }

func (d *mockDriver) SendMessage(_ context.Context, req provider.SendMessageRequest) (domain.Message, error) {
	d.mu.Lock()
	d.seq++
	msg := domain.Message{
		MessageID:  fmt.Sprintf("m-%d", d.seq),
		AccountID:  d.cfg.AccountID,
		Platform:   d.cfg.Platform,
		TargetID:   req.TargetID,
		Kind:       req.Kind,
		Text:       req.Text,
		IsOutgoing: true,
	}
	d.sent = append(d.sent, msg)
	d.mu.Unlock()
	select {
	case d.sentCh <- msg:
	default:
	}
	return msg, nil
}
func (d *mockDriver) ReplyMessage(ctx context.Context, req provider.ReplyMessageRequest) (domain.Message, error) {
	return d.SendMessage(ctx, provider.SendMessageRequest{
		TargetID: req.TargetID,
		Kind:     req.Kind,
		Text:     req.Text,
	})
}
func (d *mockDriver) RecallMessage(_ context.Context, _ provider.RecallMessageRequest) error {
	return nil
}
func (d *mockDriver) EditMessage(_ context.Context, _ provider.EditMessageRequest) (domain.Message, error) {
	return domain.Message{}, nil
}
func (d *mockDriver) ForwardMessage(_ context.Context, _ provider.ForwardMessageRequest) ([]domain.Message, error) {
	return nil, nil
}
func (d *mockDriver) ListMessages(_ context.Context, _ provider.ListMessagesRequest) (provider.ListMessagesResult, error) {
	return provider.ListMessagesResult{}, nil
}
func (d *mockDriver) MarkRead(_ context.Context, _ provider.MarkReadRequest) error { return nil }

func (d *mockDriver) PublishContent(_ context.Context, req provider.PublishContentRequest) (domain.Publication, error) {
	return domain.Publication{
		PublicationID: "pub-1",
		AccountID:     d.cfg.AccountID,
		Title:         req.Title,
		Body:          req.Body,
		Status:        domain.PublishStatusPublished,
	}, nil
}
func (d *mockDriver) SaveDraft(_ context.Context, _ provider.SaveDraftRequest) (domain.ContentDraft, error) {
	return domain.ContentDraft{}, nil
}
func (d *mockDriver) SchedulePublish(_ context.Context, _ provider.SchedulePublishRequest) (domain.Publication, error) {
	return domain.Publication{}, nil
}
func (d *mockDriver) GetPublishStatus(_ context.Context, _ string) (domain.Publication, error) {
	return domain.Publication{}, nil
}
func (d *mockDriver) DeletePublication(_ context.Context, _ provider.DeletePublicationRequest) error {
	return nil
}
func (d *mockDriver) ListComments(_ context.Context, _ provider.ListCommentsRequest) (provider.ListCommentsResult, error) {
	return provider.ListCommentsResult{}, nil
}
func (d *mockDriver) ReplyComment(_ context.Context, req provider.ReplyCommentRequest) (domain.Comment, error) {
	return domain.Comment{
		CommentID: "cmt-1",
		AccountID: d.cfg.AccountID,
		ContentID: req.ContentID,
		Text:      req.Text,
	}, nil
}
func (d *mockDriver) DeleteComment(_ context.Context, _ provider.DeleteCommentRequest) error {
	return nil
}
func (d *mockDriver) PinComment(_ context.Context, _ provider.PinCommentRequest) (domain.Comment, error) {
	return domain.Comment{}, nil
}
func (d *mockDriver) SetReaction(_ context.Context, _ provider.SetReactionRequest) (bool, error) {
	return true, nil
}

type testHarness struct {
	store   *memStore
	sched   *scheduler.CoreScheduler
	mock    *mockFactory
	eng     *engine.Engine
	rt      *Runtime
	clockMu sync.Mutex
	now     time.Time
}

func newTestHarness(t *testing.T, optsFn func(*Options)) *testHarness {
	t.Helper()
	h := &testHarness{
		store: newMemStore(),
		mock:  newMockFactory(),
		now:   time.Date(2026, 12, 24, 10, 0, 0, 0, time.UTC),
	}
	nowFn := func() time.Time {
		h.clockMu.Lock()
		defer h.clockMu.Unlock()
		return h.now
	}
	h.sched = scheduler.NewCoreScheduler(scheduler.WithClock(nowFn))
	eng, err := engine.New(engine.Options{
		Store:     h.store,
		Scheduler: h.sched,
		Now:       nowFn,
	})
	if err != nil {
		t.Fatalf("engine.New: %v", err)
	}
	if _, err := eng.RegisterProvider(eng.RootScope(), h.mock); err != nil {
		t.Fatalf("RegisterProvider: %v", err)
	}
	opts := Options{
		RootScope: eng.RootScope(),
		Host:      eng,
		Store:     h.store,
		KVStore:   h.store,
		Catalog:   eng.Catalog(),
		Now:       nowFn,
	}
	if optsFn != nil {
		optsFn(&opts)
	}
	h.eng = eng
	h.rt = New(opts)
	t.Cleanup(func() {
		_ = h.rt.Close(context.Background())
		_ = h.eng.Shutdown(context.Background())
	})
	return h
}

func (h *testHarness) advanceClock(d time.Duration) time.Time {
	h.clockMu.Lock()
	h.now = h.now.Add(d)
	t := h.now
	h.clockMu.Unlock()
	return t
}

func (h *testHarness) createAndStartAccount(t *testing.T, accID string, writeEnabled bool) *mockDriver {
	t.Helper()
	ctx := context.Background()
	_, err := h.eng.CreateAccount(ctx, engine.CreateAccountRequest{
		AccountID:    accID,
		ProviderID:   "mock.memory",
		DisplayName:  accID,
		WriteEnabled: writeEnabled,
	})
	if err != nil {
		t.Fatalf("CreateAccount(%s): %v", accID, err)
	}
	if _, err := h.eng.StartAccount(ctx, accID); err != nil {
		t.Fatalf("StartAccount(%s): %v", accID, err)
	}
	return h.mock.Driver(accID)
}

func waitMsg(t *testing.T, ch <-chan domain.Message, timeout time.Duration) domain.Message {
	t.Helper()
	select {
	case m := <-ch:
		return m
	case <-time.After(timeout):
		t.Fatalf("timed out after %v waiting for outbound message", timeout)
		return domain.Message{}
	}
}

// -----------------------------------------------------------------------------
// 1. Events & Automation + 64-line Console Ring Buffer + Queue Overflow
// -----------------------------------------------------------------------------

func TestCapability1_EventsAutoReplyAndConsoleRing(t *testing.T) {
	h := newTestHarness(t, nil)
	drv := h.createAndStartAccount(t, "acc-1", true)
	ctx := context.Background()

	code := `
function apply(ctx) {
  for (var i = 1; i <= 70; i++) {
    if (i === 69) {
      console.warn("warn-line-" + i);
    } else if (i === 70) {
      console.error("err-line-" + i);
    } else {
      console.log("init-line-" + i);
    }
  }
  ctx.events.on("message.received", function(ev) {
    if (ev.payload && ev.payload.text === "/ping") {
      var n = Number(ctx.kv.get("pings") || 0) + 1;
      ctx.kv.set("pings", n);
      console.info("replied #" + n);
      ctx.accounts.sendMessage({
        account_id: ev.account_id,
        target_id: ev.target_id,
        kind: "text",
        text: "pong #" + n
      });
    }
  });
}
`
	_, err := h.rt.SavePlugin(ctx, domain.PluginRecord{
		PluginID:    "welcome-bot",
		Name:        "Welcome Bot",
		Kind:        domain.PluginKindJS,
		Enabled:     true,
		Permissions: []domain.PluginPermission{"events", "accounts:write", "kv"},
		SourceCode:  code,
	})
	if err != nil {
		t.Fatalf("SavePlugin: %v", err)
	}

	// Verify 64-line ring buffer cap and filtering.
	logs := h.rt.GetPluginLogs("welcome-bot", "", 0, 0)
	if len(logs) != maxConsoleLogs {
		t.Fatalf("expected %d ring buffer entries, got %d", maxConsoleLogs, len(logs))
	}
	if logs[0].Seq != 7 || logs[len(logs)-1].Seq != 70 {
		t.Fatalf("unexpected ring seq range: [%d..%d]", logs[0].Seq, logs[len(logs)-1].Seq)
	}
	warns := h.rt.GetPluginLogs("welcome-bot", "warn", 0, 10)
	if len(warns) != 1 || warns[0].Message != "warn-line-69" {
		t.Fatalf("unexpected warn logs: %+v", warns)
	}

	// Trigger inbound message event.
	_, err = h.eng.IngestEvent(ctx, domain.EventEnvelope{
		AccountID: "acc-1",
		Platform:  "mock",
		TargetID:  "room-1",
		Message: &domain.Message{
			MessageID: "in-1",
			TargetID:  "room-1",
			SenderID:  "user-1",
			Kind:      domain.MessageKindText,
			Text:      "/ping",
		},
	})
	if err != nil {
		t.Fatalf("IngestEvent: %v", err)
	}

	reply := waitMsg(t, drv.sentCh, 3*time.Second)
	if reply.Text != "pong #1" || reply.TargetID != "room-1" {
		t.Fatalf("unexpected auto-reply: %+v", reply)
	}
}

func TestCapability1_EventQueueOverflowDropsCleanly(t *testing.T) {
	h := newTestHarness(t, func(o *Options) {
		o.EventQueueSize = 2
		o.EvalTimeout = 200 * time.Millisecond
	})
	ctx := context.Background()

	// Plugin handler burns CPU briefly so queue fills up while flooding.
	code := `
function apply(ctx) {
  ctx.events.on("event.inbound.message", function(ev) {
    var x = 0;
    for (var i = 0; i < 400000; i++) { x += i; }
    console.log("done", ev.event_id, x);
  });
}
`
	if _, err := h.rt.SavePlugin(ctx, domain.PluginRecord{
		PluginID:    "slow-consumer",
		Enabled:     true,
		Permissions: []domain.PluginPermission{"events"},
		SourceCode:  code,
	}); err != nil {
		t.Fatalf("SavePlugin: %v", err)
	}

	// Flood 20 events synchronously on EventBus: must never block!
	for i := 0; i < 20; i++ {
		_ = event.Emit(ctx, h.eng.EventBus(), engine.TopicInboundMessage, domain.EventEnvelope{
			EventID:   fmt.Sprintf("ev-%d", i),
			AccountID: "acc-1",
			Topic:     engine.TopicInboundMessage.Name(),
		})
	}

	st, ok := h.rt.State("slow-consumer")
	if !ok || !st.Running {
		t.Fatalf("expected running plugin state, got %+v (ok=%v)", st, ok)
	}
	if st.DroppedEvents == 0 {
		t.Fatalf("expected DroppedEvents > 0 on small queue overflow, got 0")
	}
	warns := h.rt.GetPluginLogs("slow-consumer", "warn", 0, 10)
	if len(warns) == 0 || !strings.Contains(warns[0].Message, "dropped") {
		t.Fatalf("expected overflow warning log, got %+v", warns)
	}
}

// -----------------------------------------------------------------------------
// 2. Waterfall Hooks (Mutation, Block, and Fast-Path No-HTTP/No-Write)
// -----------------------------------------------------------------------------

func TestCapability2_WaterfallMutationBlockAndFastPath(t *testing.T) {
	h := newTestHarness(t, nil)
	drv := h.createAndStartAccount(t, "acc-1", true)
	ctx := context.Background()

	code := `
function apply(ctx) {
  ctx.hooks.waterfall("hook.outbound.send_message", function(h) {
    if (h.request.text.indexOf("FORBIDDEN") >= 0) {
      return { block: true, reason: "contains forbidden keyword" };
    }
    h.request.text = h.request.text + " [signed]";
    return h;
  });
  ctx.hooks.waterfall("hook.inbound.message", function(h) {
    if (h.message && h.message.text === "spam") {
      return { drop: true };
    }
    if (h.message) {
      h.message.text = "[clean] " + h.message.text;
    }
    return h;
  });
}
`
	if _, err := h.rt.SavePlugin(ctx, domain.PluginRecord{
		PluginID:    "wf-filter",
		Enabled:     true,
		Permissions: []domain.PluginPermission{"hooks"},
		SourceCode:  code,
	}); err != nil {
		t.Fatalf("SavePlugin: %v", err)
	}

	// Outbound mutation.
	msg, err := h.eng.SendMessage(ctx, "acc-1", provider.SendMessageRequest{
		TargetID: "u-1",
		Kind:     domain.MessageKindText,
		Text:     "hello",
	})
	if err != nil {
		t.Fatalf("SendMessage: %v", err)
	}
	if msg.Text != "hello [signed]" {
		t.Fatalf("expected mutated text 'hello [signed]', got %q", msg.Text)
	}
	_ = waitMsg(t, drv.sentCh, time.Second)

	// Outbound block.
	_, err = h.eng.SendMessage(ctx, "acc-1", provider.SendMessageRequest{
		TargetID: "u-1",
		Kind:     domain.MessageKindText,
		Text:     "this is FORBIDDEN content",
	})
	if !errors.Is(err, domain.ErrPermissionDenied) {
		t.Fatalf("expected ErrPermissionDenied on blocked waterfall, got %v", err)
	}

	// Inbound drop & mutation.
	evDropped, err := h.eng.IngestEvent(ctx, domain.EventEnvelope{
		AccountID: "acc-1",
		Message:   &domain.Message{TargetID: "u-1", Kind: domain.MessageKindText, Text: "spam"},
	})
	if err != nil {
		t.Fatalf("IngestEvent(spam): %v", err)
	}
	if evDropped.Cursor != 0 {
		t.Fatalf("expected dropped inbound message not to be persisted (cursor=0), got %d", evDropped.Cursor)
	}
	evClean, err := h.eng.IngestEvent(ctx, domain.EventEnvelope{
		AccountID: "acc-1",
		Message:   &domain.Message{TargetID: "u-1", Kind: domain.MessageKindText, Text: "hi"},
	})
	if err != nil {
		t.Fatalf("IngestEvent(hi): %v", err)
	}
	if evClean.Message == nil || evClean.Message.Text != "[clean] hi" {
		t.Fatalf("expected mutated inbound text '[clean] hi', got %+v", evClean.Message)
	}

	// Fast-path enforcement: waterfall calling ctx.http.fetch or ctx.accounts.sendMessage MUST fail cleanly.
	badWFCode := `
function apply(ctx) {
  ctx.hooks.waterfall("hook.outbound.send_message", function(h) {
    if (h.request.text.indexOf("try-http") === 0) {
      ctx.http.fetch("https://api.example.com/test");
    } else if (h.request.text.indexOf("try-write") === 0) {
      ctx.accounts.sendMessage({ account_id: "acc-1", target_id: "u-1", text: "nested" });
    }
    return h;
  });
}
`
	if _, err := h.rt.SavePlugin(ctx, domain.PluginRecord{
		PluginID:     "wf-fastpath-guard",
		Enabled:      true,
		Permissions:  []domain.PluginPermission{"hooks", "http", "accounts:write"},
		AllowedHosts: []string{"api.example.com"},
		SourceCode:   badWFCode,
	}); err != nil {
		t.Fatalf("SavePlugin(wf-fastpath-guard): %v", err)
	}

	_, err = h.eng.SendMessage(ctx, "acc-1", provider.SendMessageRequest{
		TargetID: "u-1",
		Kind:     domain.MessageKindText,
		Text:     "try-http",
	})
	if !errors.Is(err, domain.ErrPermissionDenied) {
		t.Fatalf("expected waterfall http.fetch to fail with ErrPermissionDenied, got %v", err)
	}

	_, err = h.eng.SendMessage(ctx, "acc-1", provider.SendMessageRequest{
		TargetID: "u-1",
		Kind:     domain.MessageKindText,
		Text:     "try-write",
	})
	if !errors.Is(err, domain.ErrPermissionDenied) {
		t.Fatalf("expected waterfall accounts.sendMessage to fail with ErrPermissionDenied, got %v", err)
	}
}

// -----------------------------------------------------------------------------
// Reentrancy Deadlock Prevention
// -----------------------------------------------------------------------------

func TestReentrancyDeadlockPrevention(t *testing.T) {
	h := newTestHarness(t, nil)
	drv := h.createAndStartAccount(t, "acc-1", true)
	ctx := context.Background()

	// Plugin registers BOTH inbound event auto-reply AND outbound waterfall hook.
	// When it replies from events.on, event.WithPluginOrigin(ctx, "echo-guard")
	// causes its own outbound waterfall to be skipped with zero deadlock!
	code := `
function apply(ctx) {
  ctx.hooks.waterfall("hook.outbound.send_message", function(h) {
    h.request.text = h.request.text + " [wf-applied]";
    return h;
  });
  ctx.events.on("event.inbound.message", function(ev) {
    if (ev.message && ev.message.text === "hello") {
      ctx.accounts.sendMessage({
        account_id: ev.account_id,
        target_id: ev.target_id,
        kind: "text",
        text: "auto-reply"
      });
    }
  });
}
`
	if _, err := h.rt.SavePlugin(ctx, domain.PluginRecord{
		PluginID:    "echo-guard",
		Enabled:     true,
		Permissions: []domain.PluginPermission{"events", "hooks", "accounts:write"},
		SourceCode:  code,
	}); err != nil {
		t.Fatalf("SavePlugin: %v", err)
	}

	// 1) Inbound event triggers plugin auto-reply -> own waterfall MUST be skipped, no deadlock.
	_, err := h.eng.IngestEvent(ctx, domain.EventEnvelope{
		AccountID: "acc-1",
		Platform:  "mock",
		TargetID:  "chat-1",
		Message:   &domain.Message{TargetID: "chat-1", Kind: domain.MessageKindText, Text: "hello"},
	})
	if err != nil {
		t.Fatalf("IngestEvent: %v", err)
	}

	reply := waitMsg(t, drv.sentCh, 3*time.Second)
	if reply.Text != "auto-reply" {
		t.Fatalf("expected own waterfall to be skipped on plugin-originated reply, got %q", reply.Text)
	}

	// 2) External (non-plugin) SendMessage DOES pass through echo-guard's waterfall.
	extMsg, err := h.eng.SendMessage(ctx, "acc-1", provider.SendMessageRequest{
		TargetID: "chat-1",
		Kind:     domain.MessageKindText,
		Text:     "manual",
	})
	if err != nil {
		t.Fatalf("SendMessage(manual): %v", err)
	}
	if extMsg.Text != "manual [wf-applied]" {
		t.Fatalf("expected waterfall on external message, got %q", extMsg.Text)
	}
}

// -----------------------------------------------------------------------------
// 3. Declarative SDUI Mount + Dynamic Action + LIFO Auto-Unmount
// -----------------------------------------------------------------------------

func TestCapability3_DeclarativeSDUIAndLIFOUnmount(t *testing.T) {
	h := newTestHarness(t, nil)
	ctx := context.Background()

	code := `
function apply(ctx) {
  ctx.ui.mount({
    id: "sdui-demo",
    locales: {
      "en-US": { "title": "Demo Panel" },
      "zh-CN": { "title": "演示面板" }
    },
    pages: [{
      id: "main",
      path: "/p/sdui-demo",
      title: { "$t": "plugin.sdui-demo.title" },
      node: {
        kind: "card",
        title: "Welcome",
        body: [{ kind: "stat_metric", label: "Users", value: "42" }]
      }
    }],
    slots: [{
      slot: "dashboard.widgets",
      id: "demo-widget",
      order: 10,
      node: { kind: "badge", label: "Active", tone: "success" }
    }],
    actions: [{
      id: "toast_ok",
      type: "toast",
      message: "Declarative OK",
      tone: "success"
    }]
  });
  ctx.ui.onAction("dynamic_ping", function(req) {
    return { type: "toast", message: "Pong " + (req.form.name || "anon"), tone: "info" };
  });
}
`
	if _, err := h.rt.SavePlugin(ctx, domain.PluginRecord{
		PluginID:    "sdui-demo",
		Enabled:     true,
		Permissions: []domain.PluginPermission{"ui"},
		SourceCode:  code,
	}); err != nil {
		t.Fatalf("SavePlugin: %v", err)
	}

	uiReg := h.eng.UIRegistry()
	page, ok := uiReg.LookupPage("/p/sdui-demo")
	if !ok {
		t.Fatalf("expected page /p/sdui-demo mounted")
	}
	node, err := page.Render(&ui.Request{Ctx: ctx})
	if err != nil || node.Kind != ui.KindCard {
		t.Fatalf("unexpected rendered page node: %+v, err=%v", node, err)
	}
	if got := h.eng.Catalog().T("zh-CN", "plugin.sdui-demo.title", nil); got != "演示面板" {
		t.Fatalf("expected zh-CN i18n bundle mounted, got %q", got)
	}
	if slots := uiReg.SlotEntries(ui.SlotDashboardWidgets); len(slots) != 1 || slots[0].ID != "demo-widget" {
		t.Fatalf("unexpected dashboard slots: %+v", slots)
	}

	resp, found, err := uiReg.InvokeAction("sdui-demo", "toast_ok", &ui.Request{Ctx: ctx})
	if err != nil || !found || resp.ToastMsg.Literal != "Declarative OK" {
		t.Fatalf("unexpected declarative action result: resp=%+v found=%v err=%v", resp, found, err)
	}
	dynResp, found, err := uiReg.InvokeAction("sdui-demo", "dynamic_ping", &ui.Request{
		Ctx:  ctx,
		Form: map[string]string{"name": "Alice"},
	})
	if err != nil || !found || dynResp.ToastMsg.Literal != "Pong Alice" {
		t.Fatalf("unexpected dynamic action result: resp=%+v found=%v err=%v", dynResp, found, err)
	}

	// Disable plugin -> LIFO auto-unmount removes pages, slots, actions, and i18n bundles!
	if _, err := h.rt.SetPluginEnabled(ctx, "sdui-demo", false); err != nil {
		t.Fatalf("SetPluginEnabled(false): %v", err)
	}
	if _, ok := uiReg.LookupPage("/p/sdui-demo"); ok {
		t.Fatalf("expected page /p/sdui-demo unmounted after disable")
	}
	if slots := uiReg.SlotEntries(ui.SlotDashboardWidgets); len(slots) != 0 {
		t.Fatalf("expected slots empty after disable, got %+v", slots)
	}
	if _, found, _ := uiReg.InvokeAction("sdui-demo", "dynamic_ping", &ui.Request{Ctx: ctx}); found {
		t.Fatalf("expected action removed after disable")
	}
	if h.eng.Catalog().Has("zh-CN", "plugin.sdui-demo.title") {
		t.Fatalf("expected i18n bundle removed after disable")
	}
}

// -----------------------------------------------------------------------------
// 4. Scheduler (Cron + After) & Isolated KV
// -----------------------------------------------------------------------------

func TestCapability4_SchedulerCronAfterAndIsolatedKV(t *testing.T) {
	h := newTestHarness(t, nil)
	ctx := context.Background()

	codeA := `
function apply(ctx) {
  ctx.kv.set("secret", "from-A");
  ctx.scheduler.after(5000, function() {
    ctx.kv.set("after_ran", true);
  });
  ctx.scheduler.cron("@every 1m", function() {
    var c = Number(ctx.kv.get("ticks") || 0) + 1;
    ctx.kv.set("ticks", c);
  });
}
`
	codeB := `
function apply(ctx) {
  ctx.scheduler.after(1000, function() {
    var stolen = ctx.kv.get("secret");
    ctx.kv.set("saw_secret", stolen === null ? "isolated" : String(stolen));
  });
}
`
	if _, err := h.rt.SavePlugin(ctx, domain.PluginRecord{
		PluginID:    "plugin-a",
		Enabled:     true,
		Permissions: []domain.PluginPermission{"cron", "kv"},
		SourceCode:  codeA,
	}); err != nil {
		t.Fatalf("SavePlugin(plugin-a): %v", err)
	}
	if _, err := h.rt.SavePlugin(ctx, domain.PluginRecord{
		PluginID:    "plugin-b",
		Enabled:     true,
		Permissions: []domain.PluginPermission{"cron", "kv"},
		SourceCode:  codeB,
	}); err != nil {
		t.Fatalf("SavePlugin(plugin-b): %v", err)
	}

	// Advance +5s: both plugin-b's 1s after and plugin-a's 5s after run.
	h.sched.Tick(ctx, h.advanceClock(5*time.Second))
	h.sched.WaitJobs()

	entryA, err := h.store.GetPluginKV(ctx, "plugin-a", "after_ran")
	if err != nil || entryA.ValueJSON != "true" {
		t.Fatalf("expected plugin-a after_ran=true, got %+v err=%v", entryA, err)
	}
	entryB, err := h.store.GetPluginKV(ctx, "plugin-b", "saw_secret")
	if err != nil || entryB.ValueJSON != `"isolated"` {
		t.Fatalf("expected plugin-b KV isolation, got %+v err=%v", entryB, err)
	}

	// Advance +1m twice: cron ticks twice.
	h.sched.Tick(ctx, h.advanceClock(time.Minute))
	h.sched.WaitJobs()
	h.sched.Tick(ctx, h.advanceClock(time.Minute))
	h.sched.WaitJobs()

	ticks, err := h.store.GetPluginKV(ctx, "plugin-a", "ticks")
	if err != nil || ticks.ValueJSON != "2" {
		t.Fatalf("expected 2 cron ticks, got %+v err=%v", ticks, err)
	}

	// Disable plugin-a -> cron disposed -> further ticks do NOT increment.
	if _, err := h.rt.SetPluginEnabled(ctx, "plugin-a", false); err != nil {
		t.Fatalf("SetPluginEnabled(false): %v", err)
	}
	h.sched.Tick(ctx, h.advanceClock(time.Minute))
	h.sched.WaitJobs()
	ticksAfter, _ := h.store.GetPluginKV(ctx, "plugin-a", "ticks")
	if ticksAfter.ValueJSON != "2" {
		t.Fatalf("expected cron stopped after disable, got %s", ticksAfter.ValueJSON)
	}

	// Delete with purgeKV=true cleans up KV namespace.
	if err := h.rt.DeletePlugin(ctx, "plugin-a", true); err != nil {
		t.Fatalf("DeletePlugin: %v", err)
	}
	if _, err := h.store.GetPluginKV(ctx, "plugin-a", "ticks"); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("expected plugin-a KV purged, got err=%v", err)
	}
}

// -----------------------------------------------------------------------------
// 5. Custom Lightweight Webhook Provider + Per-AccountDriver Isolated VMs
// -----------------------------------------------------------------------------

func TestCapability5_CustomWebhookProviderAndIsolatedDriverVMs(t *testing.T) {
	h := newTestHarness(t, nil)
	ctx := context.Background()

	code := `
function apply(ctx) {
  ctx.providers.register({
    id: "webhookbot",
    display_name: "Goja Webhook Bot",
    capabilities: ["messaging.send", "webhook.inbound"],
    createDriver: function(cfg, host) {
      var localSeq = 0;
      host.webhooks.register({ methods: ["POST"] }, function(req) {
        var data = JSON.parse(req.body);
        host.emitMessage({
          target_id: data.chat_id,
          sender_id: data.user_id,
          text: "[" + cfg.account_id + "] " + data.text
        });
        return { status: 200, body: { accepted: true, account: cfg.account_id } };
      });
      return {
        start: function() { console.log("started", cfg.account_id); },
        stop: function() { console.log("stopped", cfg.account_id); },
        sendMessage: function(req) {
          localSeq++;
          return {
            message_id: cfg.account_id + "-msg-" + localSeq,
            target_id: req.target_id,
            kind: "text",
            text: req.text + " (#" + localSeq + ")"
          };
        }
      };
    }
  });
}
`
	if _, err := h.rt.SavePlugin(ctx, domain.PluginRecord{
		PluginID:    "webhookbot",
		Enabled:     true,
		Permissions: []domain.PluginPermission{"provider"},
		SourceCode:  code,
	}); err != nil {
		t.Fatalf("SavePlugin: %v", err)
	}

	desc, err := h.eng.GetProvider("goja.webhookbot")
	if err != nil {
		t.Fatalf("GetProvider(goja.webhookbot): %v", err)
	}
	if !desc.StaticCaps.Has(capability.RuntimeGoja) || !desc.StaticCaps.Has(capability.WebhookInbound) {
		t.Fatalf("unexpected provider caps: %v", desc.StaticCaps.Strings())
	}

	// Create & start TWO separate accounts on goja.webhookbot to verify per-driver VM isolation.
	for _, accID := range []string{"bot-1", "bot-2"} {
		if _, err := h.eng.CreateAccount(ctx, engine.CreateAccountRequest{
			AccountID:    accID,
			ProviderID:   "goja.webhookbot",
			WriteEnabled: true,
		}); err != nil {
			t.Fatalf("CreateAccount(%s): %v", accID, err)
		}
		if _, err := h.eng.StartAccount(ctx, accID); err != nil {
			t.Fatalf("StartAccount(%s): %v", accID, err)
		}
	}

	// Subscribe to inbound messages on EventBus.
	inboundCh := make(chan domain.EventEnvelope, 8)
	event.On(h.eng.EventBus(), h.eng.RootScope(), engine.TopicInboundMessage, func(_ context.Context, ev domain.EventEnvelope) error {
		inboundCh <- ev
		return nil
	})

	// Send inbound webhook POST to /webhooks/goja.webhookbot/bot-1.
	req := httptest.NewRequest(http.MethodPost, "/webhooks/goja.webhookbot/bot-1", strings.NewReader(`{"chat_id":"c-9","user_id":"u-7","text":"hello webhook"}`))
	rec := httptest.NewRecorder()
	h.eng.Webhooks().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected webhook 200 OK, got %d body=%s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), `"accepted":true`) {
		t.Fatalf("unexpected webhook response body: %s", rec.Body.String())
	}

	select {
	case ev := <-inboundCh:
		if ev.AccountID != "bot-1" || ev.Message == nil || ev.Message.Text != "[bot-1] hello webhook" {
			t.Fatalf("unexpected inbound webhook message: %+v", ev)
		}
	case <-time.After(3 * time.Second):
		t.Fatalf("timed out waiting for async emitted webhook message")
	}

	// Concurrent SendMessage across bot-1 and bot-2: each driver has isolated VM & localSeq!
	var wg sync.WaitGroup
	var m1, m2 domain.Message
	var err1, err2 error
	wg.Add(2)
	go func() {
		defer wg.Done()
		m1, err1 = h.eng.SendMessage(ctx, "bot-1", provider.SendMessageRequest{
			TargetID: "c-9",
			Kind:     domain.MessageKindText,
			Text:     "hi-1",
		})
	}()
	go func() {
		defer wg.Done()
		m2, err2 = h.eng.SendMessage(ctx, "bot-2", provider.SendMessageRequest{
			TargetID: "c-9",
			Kind:     domain.MessageKindText,
			Text:     "hi-2",
		})
	}()
	wg.Wait()
	if err1 != nil || err2 != nil {
		t.Fatalf("concurrent SendMessage errors: err1=%v err2=%v", err1, err2)
	}
	if m1.Text != "hi-1 (#1)" || m2.Text != "hi-2 (#1)" {
		t.Fatalf("expected isolated per-driver VM counters (#1 each), got m1=%q m2=%q", m1.Text, m2.Text)
	}

	// Stop bot-1 -> webhook immediately returns 404.
	if _, err := h.eng.StopAccount(ctx, "bot-1"); err != nil {
		t.Fatalf("StopAccount(bot-1): %v", err)
	}
	rec404 := httptest.NewRecorder()
	h.eng.Webhooks().ServeHTTP(rec404, httptest.NewRequest(http.MethodPost, "/webhooks/goja.webhookbot/bot-1", strings.NewReader(`{}`)))
	if rec404.Code != http.StatusNotFound {
		t.Fatalf("expected 404 after stopping bot-1, got %d", rec404.Code)
	}

	// Delete plugin -> provider unregistered cleanly in LIFO order.
	_, _ = h.eng.StopAccount(ctx, "bot-2")
	if err := h.rt.DeletePlugin(ctx, "webhookbot", false); err != nil {
		t.Fatalf("DeletePlugin: %v", err)
	}
	if _, err := h.eng.GetProvider("goja.webhookbot"); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("expected provider unregistered after delete, got %v", err)
	}
}

// -----------------------------------------------------------------------------
// Infinite Loop vm.Interrupt Timeout
// -----------------------------------------------------------------------------

func TestInfiniteLoopVMInterruptTimeout(t *testing.T) {
	h := newTestHarness(t, func(o *Options) {
		o.EvalTimeout = 80 * time.Millisecond
	})
	ctx := context.Background()

	// 1) Infinite loop inside apply(ctx) interrupted during ValidatePlugin.
	start := time.Now()
	valRes, err := h.rt.ValidatePlugin(ctx, domain.PluginRecord{
		PluginID:   "spin-init",
		SourceCode: `function apply(ctx) { while (true) {} }`,
	})
	elapsed := time.Since(start)
	if err == nil || valRes.Valid {
		t.Fatalf("expected infinite loop to fail validation, got valid=%v err=%v", valRes.Valid, err)
	}
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected context.DeadlineExceeded, got %v", err)
	}
	if elapsed > 2*time.Second {
		t.Fatalf("vm.Interrupt took too long: %v", elapsed)
	}

	// 2) Infinite loop inside event handler interrupted cleanly and recorded in LastError.
	if _, err := h.rt.SavePlugin(ctx, domain.PluginRecord{
		PluginID:    "spin-event",
		Enabled:     true,
		Permissions: []domain.PluginPermission{"events"},
		SourceCode:  `function apply(ctx) { ctx.events.on("event.system", function() { while (true) {} }); }`,
	}); err != nil {
		t.Fatalf("SavePlugin(spin-event): %v", err)
	}

	_ = event.Emit(ctx, h.eng.EventBus(), engine.TopicSystem, domain.EventEnvelope{
		EventID: "sys-1",
		Topic:   engine.TopicSystem.Name(),
	})

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		st, ok := h.rt.State("spin-event")
		if ok && st.LastError != "" {
			if !strings.Contains(st.LastError, "deadline") {
				t.Fatalf("expected deadline error in LastError, got %q", st.LastError)
			}
			return
		}
		time.Sleep(15 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for spin-event interrupt LastError")
}

// -----------------------------------------------------------------------------
// Permission Denial & Unsafe HTML Rejection in TestScope
// -----------------------------------------------------------------------------

func TestPermissionDenialAndUnsafeHTMLRejectionInTestScope(t *testing.T) {
	h := newTestHarness(t, nil)
	ctx := context.Background()

	permCases := []struct {
		name string
		code string
	}{
		{"events", `function apply(ctx) { ctx.events.on("event.system", function(){}); }`},
		{"hooks", `function apply(ctx) { ctx.hooks.waterfall("hook.outbound.send_message", function(h){ return h; }); }`},
		{"ui", `function apply(ctx) { ctx.ui.mount({ id: "x", pages: [] }); }`},
		{"kv", `function apply(ctx) { ctx.kv.set("k", "v"); }`},
		{"cron", `function apply(ctx) { ctx.scheduler.cron("@hourly", function(){}); }`},
		{"http", `function apply(ctx) { ctx.http.fetch("https://api.example.com"); }`},
		{"provider", `function apply(ctx) { ctx.providers.register({ id: "x", createDriver: function(){ return {}; } }); }`},
	}

	for _, tc := range permCases {
		t.Run("missing_perm_"+tc.name, func(t *testing.T) {
			res, err := h.rt.ValidatePlugin(ctx, domain.PluginRecord{
				PluginID:    "no-perm-" + tc.name,
				Permissions: nil, // No permissions declared!
				SourceCode:  tc.code,
			})
			if res.Valid || !errors.Is(err, domain.ErrPermissionDenied) {
				t.Fatalf("expected ErrPermissionDenied for %s, got valid=%v err=%v diags=%+v", tc.name, res.Valid, err, res.Diagnostics)
			}
		})
	}

	// Unsafe HTML / script rejection in TestScope.
	unsafeUICases := []struct {
		name string
		code string
	}{
		{
			"html_fragment",
			`function apply(ctx) { ctx.ui.mount({ id: "bad1", pages: [{ id: "p", path: "/p/bad1", node: { kind: "html_fragment", html: "<b>x</b>" } }] }); }`,
		},
		{
			"raw_html",
			`function apply(ctx) { ctx.ui.mount({ id: "bad2", slots: [{ slot: "dashboard.widgets", id: "s", node: { kind: "raw_html", html: "<div>x</div>" } }] }); }`,
		},
		{
			"script_tag_in_title",
			`function apply(ctx) { ctx.ui.mount({ id: "bad3", pages: [{ id: "p", path: "/p/bad3", node: { kind: "card", title: "<script>alert(1)</script>" } }] }); }`,
		},
		{
			"javascript_url",
			`function apply(ctx) { ctx.ui.mount({ id: "bad4", pages: [{ id: "p", path: "/p/bad4", node: { kind: "link", href: "javascript:alert(1)" } }] }); }`,
		},
	}
	for _, tc := range unsafeUICases {
		t.Run("unsafe_ui_"+tc.name, func(t *testing.T) {
			res, err := h.rt.ValidatePlugin(ctx, domain.PluginRecord{
				PluginID:    "unsafe-" + tc.name,
				Permissions: []domain.PluginPermission{"ui"},
				SourceCode:  tc.code,
			})
			if res.Valid || !errors.Is(err, domain.ErrPluginValidationFailed) {
				t.Fatalf("expected validation failure for %s, got valid=%v err=%v", tc.name, res.Valid, err)
			}
		})
	}

	// Disallow real outbound account write & real HTTP during TestScope.
	if res, err := h.rt.ValidatePlugin(ctx, domain.PluginRecord{
		PluginID:    "testscope-write",
		Permissions: []domain.PluginPermission{"accounts:write"},
		SourceCode:  `function apply(ctx) { ctx.accounts.sendMessage({ account_id: "acc-1", target_id: "u-1", text: "nope" }); }`,
	}); res.Valid || err == nil {
		t.Fatalf("expected real outbound account write rejected in TestScope")
	}

	if res, err := h.rt.ValidatePlugin(ctx, domain.PluginRecord{
		PluginID:     "testscope-http",
		Permissions:  []domain.PluginPermission{"http"},
		AllowedHosts: []string{"api.example.com"},
		SourceCode:   `function apply(ctx) { ctx.http.fetch("https://api.example.com"); }`,
	}); res.Valid || err == nil {
		t.Fatalf("expected real external HTTP rejected in TestScope")
	}

	// Runtime permission check for accounts:write inside event handler.
	h.createAndStartAccount(t, "acc-1", true)
	if _, err := h.rt.SavePlugin(ctx, domain.PluginRecord{
		PluginID:    "readonly-events",
		Enabled:     true,
		Permissions: []domain.PluginPermission{"events"}, // NO accounts:write
		SourceCode: `
function apply(ctx) {
  ctx.events.on("event.system", function() {
    ctx.accounts.sendMessage({ account_id: "acc-1", target_id: "u-1", text: "blocked" });
  });
}
`,
	}); err != nil {
		t.Fatalf("SavePlugin(readonly-events): %v", err)
	}
	_ = event.Emit(ctx, h.eng.EventBus(), engine.TopicSystem, domain.EventEnvelope{EventID: "sys-perm"})
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if st, ok := h.rt.State("readonly-events"); ok && strings.Contains(st.LastError, "permission denied") {
			return
		}
		time.Sleep(15 * time.Millisecond)
	}
	t.Fatalf("expected runtime ErrPermissionDenied recorded in LastError")
}

// -----------------------------------------------------------------------------
// SSRF Blocking (127.0.0.1, 169.254.169.254, localhost DNS) & allowed_hosts
// -----------------------------------------------------------------------------

func TestSSRFBlockAndAllowedHosts(t *testing.T) {
	var localHits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		localHits.Add(1)
		_, _ = w.Write([]byte("secret-internal-data"))
	}))
	defer srv.Close()

	// Unit-test safeDialerControl directly across private/metadata/loopback/public IPs.
	for _, blocked := range []string{
		"127.0.0.1:80",
		"169.254.169.254:80",
		"10.0.0.1:443",
		"172.16.0.5:443",
		"192.168.1.10:8080",
		"[::1]:80",
		"[fe80::1]:80",
	} {
		if err := safeDialerControl("tcp", blocked, nil); !errors.Is(err, domain.ErrSSRFBlocked) {
			t.Fatalf("safeDialerControl(%q) = %v, want ErrSSRFBlocked", blocked, err)
		}
	}
	if err := safeDialerControl("tcp", "93.184.216.34:443", nil); err != nil {
		t.Fatalf("safeDialerControl(public IP) unexpected error: %v", err)
	}

	h := newTestHarness(t, nil)
	ctx := context.Background()

	// Even if a plugin explicitly lists 127.0.0.1, 169.254.169.254, and localhost in allowed_hosts,
	// SSRF IP protection MUST block them all, and unlisted hosts MUST be blocked by allowlist!
	port := strings.TrimPrefix(srv.URL, "http://127.0.0.1:")
	code := fmt.Sprintf(`
function apply(ctx) {
  ctx.ui.onAction("probe", function(req) {
    var target = req.form.url;
    ctx.http.fetch(target);
    return { type: "toast", message: "fetched" };
  });
}
`)
	if _, err := h.rt.SavePlugin(ctx, domain.PluginRecord{
		PluginID:     "ssrf-probe",
		Enabled:      true,
		Permissions:  []domain.PluginPermission{"ui", "http"},
		AllowedHosts: []string{"127.0.0.1", "169.254.169.254", "localhost", "api.trusted.example"},
		SourceCode:   code,
	}); err != nil {
		t.Fatalf("SavePlugin(ssrf-probe): %v", err)
	}

	blockedURLs := []string{
		"http://127.0.0.1:" + port + "/secret",
		"http://localhost:" + port + "/secret",
		"http://169.254.169.254/latest/meta-data/",
		"https://evil.untrusted.example/steal",
		"file:///etc/passwd",
	}
	for _, target := range blockedURLs {
		_, _, err := h.eng.UIRegistry().InvokeAction("ssrf-probe", "probe", &ui.Request{
			Ctx:  ctx,
			Form: map[string]string{"url": target},
		})
		if !errors.Is(err, domain.ErrSSRFBlocked) {
			t.Fatalf("expected ErrSSRFBlocked for %q, got %v", target, err)
		}
	}
	if localHits.Load() != 0 {
		t.Fatalf("expected 0 hits on loopback test server, got %d", localHits.Load())
	}

	// Verify allowed_hosts wildcard "*" is rejected at validation time.
	if res, err := h.rt.ValidatePlugin(ctx, domain.PluginRecord{
		PluginID:     "wildcard-bad",
		Permissions:  []domain.PluginPermission{"http"},
		AllowedHosts: []string{"*"},
		SourceCode:   `function apply(ctx) {}`,
	}); res.Valid || !errors.Is(err, domain.ErrPluginValidationFailed) {
		t.Fatalf("expected global wildcard allowed_hosts rejected, got valid=%v err=%v", res.Valid, err)
	}

	// Verify allowed host fetch + response body cap using a mock RoundTripper.
	h2 := newTestHarness(t, func(o *Options) {
		o.MaxHTTPBodyBytes = 16
		o.HTTPTransport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
			if r.URL.Path == "/big" {
				return &http.Response{
					StatusCode: 200,
					Status:     "200 OK",
					Header:     http.Header{"Content-Type": []string{"text/plain"}},
					Body:       io.NopCloser(strings.NewReader(strings.Repeat("x", 64))),
				}, nil
			}
			return &http.Response{
				StatusCode: 200,
				Status:     "200 OK",
				Header:     http.Header{"Content-Type": []string{"application/json"}},
				Body:       io.NopCloser(strings.NewReader(`{"ok":true}`)),
			}, nil
		})
	})
	if _, err := h2.rt.SavePlugin(ctx, domain.PluginRecord{
		PluginID:     "http-ok",
		Enabled:      true,
		Permissions:  []domain.PluginPermission{"ui", "http"},
		AllowedHosts: []string{"*.trusted.example"},
		SourceCode: `
function apply(ctx) {
  ctx.ui.onAction("call", function(req) {
    var resp = ctx.http.fetch(req.form.url);
    return { type: "toast", message: String(resp.json().ok) };
  });
}
`,
	}); err != nil {
		t.Fatalf("SavePlugin(http-ok): %v", err)
	}
	okResp, found, err := h2.eng.UIRegistry().InvokeAction("http-ok", "call", &ui.Request{
		Ctx:  ctx,
		Form: map[string]string{"url": "https://api.trusted.example/ok"},
	})
	if err != nil || !found || okResp.ToastMsg.Literal != "true" {
		t.Fatalf("expected allowed subdomain fetch to succeed, resp=%+v found=%v err=%v", okResp, found, err)
	}
	_, _, err = h2.eng.UIRegistry().InvokeAction("http-ok", "call", &ui.Request{
		Ctx:  ctx,
		Form: map[string]string{"url": "https://api.trusted.example/big"},
	})
	if !errors.Is(err, domain.ErrPayloadTooLarge) {
		t.Fatalf("expected ErrPayloadTooLarge for oversized response body, got %v", err)
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// -----------------------------------------------------------------------------
// Atomic Hot-Reload (Validate-Before-Swap) & SyncFromStore
// -----------------------------------------------------------------------------

func TestAtomicHotReloadAndSyncFromStore(t *testing.T) {
	h := newTestHarness(t, nil)
	h.createAndStartAccount(t, "acc-1", true)
	ctx := context.Background()

	v1 := `
function apply(ctx) {
  ctx.ui.mount({
    id: "hot",
    pages: [{ id: "main", path: "/p/hot", title: "v1", node: { kind: "card", title: "v1" } }]
  });
  ctx.hooks.waterfall("hook.outbound.send_message", function(h) {
    h.request.text = h.request.text + " [v1]";
    return h;
  });
}
`
	if _, err := h.rt.SavePlugin(ctx, domain.PluginRecord{
		PluginID:    "hot",
		Enabled:     true,
		Permissions: []domain.PluginPermission{"ui", "hooks"},
		SourceCode:  v1,
	}); err != nil {
		t.Fatalf("SavePlugin(v1): %v", err)
	}

	// Attempt invalid hot-reload (unsafe html_fragment) -> MUST fail AND leave v1 mounted & working!
	v2Invalid := `
function apply(ctx) {
  ctx.ui.mount({
    id: "hot",
    pages: [{ id: "main", path: "/p/hot", title: "v2", node: { kind: "html_fragment", html: "<b>bad</b>" } }]
  });
}
`
	if _, err := h.rt.SavePlugin(ctx, domain.PluginRecord{
		PluginID:    "hot",
		Enabled:     true,
		Permissions: []domain.PluginPermission{"ui", "hooks"},
		SourceCode:  v2Invalid,
	}); err == nil {
		t.Fatalf("expected invalid v2 SavePlugin to fail")
	}

	// Verify v1 is completely untouched!
	msgV1, err := h.eng.SendMessage(ctx, "acc-1", provider.SendMessageRequest{
		TargetID: "u-1",
		Kind:     domain.MessageKindText,
		Text:     "still",
	})
	if err != nil || msgV1.Text != "still [v1]" {
		t.Fatalf("expected v1 still mounted after failed v2 reload, got msg=%q err=%v", msgV1.Text, err)
	}
	pageV1, ok := h.eng.UIRegistry().LookupPage("/p/hot")
	if !ok || pageV1.Title.Literal != "v1" {
		t.Fatalf("expected v1 page intact, got %+v ok=%v", pageV1, ok)
	}

	// Valid v3 hot-reload -> atomically closes v1 Scope and mounts v3 (zero double-fire!).
	v3 := `
function apply(ctx) {
  ctx.ui.mount({
    id: "hot",
    pages: [{ id: "main", path: "/p/hot", title: "v3", node: { kind: "card", title: "v3" } }]
  });
  ctx.hooks.waterfall("hook.outbound.send_message", function(h) {
    h.request.text = h.request.text + " [v3]";
    return h;
  });
}
`
	if _, err := h.rt.SavePlugin(ctx, domain.PluginRecord{
		PluginID:    "hot",
		Enabled:     true,
		Permissions: []domain.PluginPermission{"ui", "hooks"},
		SourceCode:  v3,
	}); err != nil {
		t.Fatalf("SavePlugin(v3): %v", err)
	}

	msgV3, err := h.eng.SendMessage(ctx, "acc-1", provider.SendMessageRequest{
		TargetID: "u-1",
		Kind:     domain.MessageKindText,
		Text:     "upgraded",
	})
	if err != nil || msgV3.Text != "upgraded [v3]" {
		t.Fatalf("expected v3 only (no v1 double-fire), got msg=%q err=%v", msgV3.Text, err)
	}
	pageV3, ok := h.eng.UIRegistry().LookupPage("/p/hot")
	if !ok || pageV3.Title.Literal != "v3" {
		t.Fatalf("expected v3 page mounted, got %+v ok=%v", pageV3, ok)
	}

	// Verify ListPlugins / GetPlugin / ListStates.
	plugins, err := h.rt.ListPlugins(ctx, storage.PluginFilter{Kind: domain.PluginKindJS})
	if err != nil || len(plugins) != 1 || plugins[0].PluginID != "hot" {
		t.Fatalf("unexpected ListPlugins: %+v err=%v", plugins, err)
	}
	gotPlugin, err := h.rt.GetPlugin(ctx, "hot")
	if err != nil || gotPlugin.PluginID != "hot" {
		t.Fatalf("unexpected GetPlugin: %+v err=%v", gotPlugin, err)
	}
	if states := h.rt.ListStates(); len(states) != 1 || states[0].HookCount != 1 {
		t.Fatalf("unexpected ListStates: %+v", states)
	}

	// Verify SyncFromStore on a fresh Runtime restores v3 cleanly.
	_ = h.rt.Close(ctx)
	rt2 := New(Options{
		RootScope: h.eng.RootScope(),
		Host:      h.eng,
		Store:     h.store,
		KVStore:   h.store,
		Catalog:   h.eng.Catalog(),
	})
	defer func() { _ = rt2.Close(ctx) }()
	if err := rt2.SyncFromStore(ctx); err != nil {
		t.Fatalf("SyncFromStore: %v", err)
	}
	msgSynced, err := h.eng.SendMessage(ctx, "acc-1", provider.SendMessageRequest{
		TargetID: "u-1",
		Kind:     domain.MessageKindText,
		Text:     "synced",
	})
	if err != nil || msgSynced.Text != "synced [v3]" {
		t.Fatalf("expected v3 active after SyncFromStore, got msg=%q err=%v", msgSynced.Text, err)
	}
}
