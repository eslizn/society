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
	"github.com/eslizn/society/core/scope"
	"github.com/eslizn/society/core/seam/provider"
	"github.com/eslizn/society/core/seam/script"
	"github.com/eslizn/society/core/seam/storage"
	"github.com/eslizn/society/sdk"
)

// -----------------------------------------------------------------------------
// Tiny self-contained in-package test doubles (zero 3rd-party dependencies)
// -----------------------------------------------------------------------------

type memStore struct {
	mu       sync.RWMutex
	accounts map[string]domain.Account
	events   []domain.EventEnvelope
	nextCur  int64
	earliest int64
	blobs    map[string]struct {
		meta domain.BlobMeta
		data []byte
	}
	plugins  map[string]domain.PluginRecord
	pluginKV map[string]map[string]storage.PluginKVEntry
	idem     map[string]domain.IdempotencyRecord
	nodes    map[string]domain.RemoteNodeInfo
	drafts   map[string]domain.ContentDraft
}

func newMemStore() *memStore {
	return &memStore{
		accounts: make(map[string]domain.Account),
		blobs: make(map[string]struct {
			meta domain.BlobMeta
			data []byte
		}),
		plugins:  make(map[string]domain.PluginRecord),
		pluginKV: make(map[string]map[string]storage.PluginKVEntry),
		idem:     make(map[string]domain.IdempotencyRecord),
		nodes:    make(map[string]domain.RemoteNodeInfo),
		drafts:   make(map[string]domain.ContentDraft),
	}
}

var _ storage.Store = (*memStore)(nil)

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
	a, ok := s.accounts[id]
	if !ok {
		return domain.Account{}, domain.ErrNotFound
	}
	return a, nil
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
	s.nextCur++
	ev.Cursor = s.nextCur
	if s.earliest == 0 {
		s.earliest = ev.Cursor
	}
	s.events = append(s.events, ev)
	return ev, nil
}

func (s *memStore) ListEventsAfter(_ context.Context, after int64, filter storage.EventFilter, limit int) ([]domain.EventEnvelope, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if after > 0 && s.earliest > 1 && after < s.earliest-1 {
		return nil, domain.ErrCursorExpired
	}
	var out []domain.EventEnvelope
	for _, ev := range s.events {
		if ev.Cursor <= after || !filter.Matches(ev) {
			continue
		}
		out = append(out, ev)
		if limit > 0 && len(out) >= limit {
			break
		}
	}
	return out, nil
}

func (s *memStore) EarliestCursor(_ context.Context) (int64, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.earliest, nil
}

func (s *memStore) LatestCursor(_ context.Context) (int64, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.nextCur, nil
}

func (s *memStore) PruneEventsBefore(_ context.Context, minCursor int64) (int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	kept := s.events[:0]
	var n int64
	for _, ev := range s.events {
		if ev.Cursor < minCursor {
			n++
			continue
		}
		kept = append(kept, ev)
	}
	s.events = kept
	if len(s.events) > 0 {
		s.earliest = s.events[0].Cursor
	} else if minCursor > s.earliest {
		s.earliest = minCursor
	}
	return n, nil
}

func (s *memStore) PutBlob(_ context.Context, meta domain.BlobMeta, data []byte) (domain.BlobMeta, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if e, ok := s.blobs[meta.BlobSHA256]; ok {
		return e.meta, true, nil
	}
	s.blobs[meta.BlobSHA256] = struct {
		meta domain.BlobMeta
		data []byte
	}{meta: meta, data: slices.Clone(data)}
	return meta, false, nil
}

func (s *memStore) GetBlob(_ context.Context, sha string) (io.ReadCloser, domain.BlobMeta, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	e, ok := s.blobs[sha]
	if !ok {
		return nil, domain.BlobMeta{}, domain.ErrNotFound
	}
	return io.NopCloser(bytes.NewReader(slices.Clone(e.data))), e.meta, nil
}

func (s *memStore) GetBlobMeta(_ context.Context, sha string) (domain.BlobMeta, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	e, ok := s.blobs[sha]
	if !ok {
		return domain.BlobMeta{}, domain.ErrNotFound
	}
	return e.meta, nil
}

func (s *memStore) DeleteBlob(_ context.Context, sha string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.blobs, sha)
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
	p, ok := s.plugins[id]
	if !ok {
		return domain.PluginRecord{}, domain.ErrNotFound
	}
	return p, nil
}

func (s *memStore) DeletePlugin(_ context.Context, id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.plugins[id]; !ok {
		return domain.ErrNotFound
	}
	delete(s.plugins, id)
	return nil
}

func (s *memStore) ListPlugins(_ context.Context, _ storage.PluginFilter) ([]domain.PluginRecord, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]domain.PluginRecord, 0, len(s.plugins))
	for _, p := range s.plugins {
		out = append(out, p)
	}
	return out, nil
}

func (s *memStore) GetPluginKV(_ context.Context, pid, key string) (storage.PluginKVEntry, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if m := s.pluginKV[pid]; m != nil {
		if e, ok := m[key]; ok {
			return e, nil
		}
	}
	return storage.PluginKVEntry{}, domain.ErrNotFound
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
	if m := s.pluginKV[pid]; m != nil {
		delete(m, key)
	}
	return nil
}

func (s *memStore) ListPluginKV(_ context.Context, pid, prefix string, _ int) ([]storage.PluginKVEntry, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var out []storage.PluginKVEntry
	for k, e := range s.pluginKV[pid] {
		if prefix == "" || strings.HasPrefix(k, prefix) {
			out = append(out, e)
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

func (s *memStore) GetConfig(_ context.Context, _ string) (storage.ConfigRevision, error) {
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
	r, ok := s.idem[key]
	if !ok || r.IsExpired(now) {
		return domain.IdempotencyRecord{}, domain.ErrNotFound
	}
	return r, nil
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

func (s *memStore) UpsertRemoteNode(_ context.Context, node domain.RemoteNodeInfo) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.nodes[node.NodeID] = node
	return nil
}

func (s *memStore) GetRemoteNode(_ context.Context, id string) (domain.RemoteNodeInfo, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	n, ok := s.nodes[id]
	if !ok {
		return domain.RemoteNodeInfo{}, domain.ErrNotFound
	}
	return n, nil
}

func (s *memStore) DeleteRemoteNode(_ context.Context, id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.nodes, id)
	return nil
}

func (s *memStore) ListRemoteNodes(_ context.Context, _ storage.RemoteNodeFilter) ([]domain.RemoteNodeInfo, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]domain.RemoteNodeInfo, 0, len(s.nodes))
	for _, n := range s.nodes {
		out = append(out, n)
	}
	return out, nil
}

func (s *memStore) SaveAPIKey(_ context.Context, _ storage.APIKeyRecord) error { return nil }
func (s *memStore) GetAPIKey(_ context.Context, _ string) (storage.APIKeyRecord, error) {
	return storage.APIKeyRecord{}, domain.ErrNotFound
}
func (s *memStore) GetAPIKeyByHash(_ context.Context, _ string) (storage.APIKeyRecord, error) {
	return storage.APIKeyRecord{}, domain.ErrNotFound
}
func (s *memStore) DeleteAPIKey(_ context.Context, _ string) error          { return nil }
func (s *memStore) ListAPIKeys(_ context.Context) ([]storage.APIKeyRecord, error) { return nil, nil }
func (s *memStore) SaveSchedule(_ context.Context, _ storage.ScheduleRecord) error { return nil }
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
func (s *memStore) SaveDraft(_ context.Context, d domain.ContentDraft) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.drafts[d.DraftID] = d
	return nil
}
func (s *memStore) GetDraft(_ context.Context, _, id string) (domain.ContentDraft, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	d, ok := s.drafts[id]
	if !ok {
		return domain.ContentDraft{}, domain.ErrNotFound
	}
	return d, nil
}
func (s *memStore) DeleteDraft(_ context.Context, _, id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.drafts, id)
	return nil
}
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

type dummyScriptRT struct{}

func (dummyScriptRT) Validate(_ context.Context, _ domain.PluginRecord) (script.ValidationResult, error) {
	return script.ValidationResult{Valid: true}, nil
}
func (dummyScriptRT) Load(_ context.Context, _ *scope.Scope, _ domain.PluginRecord, _ script.HostAPI) (scope.DisposeFunc, error) {
	return func() {}, nil
}
func (dummyScriptRT) Unload(_ context.Context, _ string) error                        { return nil }
func (dummyScriptRT) State(_ string) (script.PluginRuntimeState, bool)                { return script.PluginRuntimeState{}, false }
func (dummyScriptRT) ListStates() []script.PluginRuntimeState                         { return nil }
func (dummyScriptRT) Logs(_, _ string, _ int64, _ int) []script.LogEntry              { return nil }
func (dummyScriptRT) Close(_ context.Context) error                                   { return nil }

// -----------------------------------------------------------------------------
// Unit Tests
// -----------------------------------------------------------------------------

func TestSDKLocalFluentAndCapabilityGating(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	store := newMemStore()
	eng, err := engine.New(engine.Options{
		Store:         store,
		ScriptRuntime: dummyScriptRT{},
		BaseURL:       "https://local.test",
	})
	if err != nil {
		t.Fatalf("engine.New: %v", err)
	}
	defer eng.Shutdown(ctx)

	if _, err := eng.RegisterProvider(nil, chatOnlyFactory{}); err != nil {
		t.Fatalf("RegisterProvider: %v", err)
	}
	_ = store.UpsertRemoteNode(ctx, domain.RemoteNodeInfo{NodeID: "n1", Status: domain.BridgeNodeStatusOnline})

	cli := sdk.NewLocal(eng)
	defer cli.Close(ctx)

	// Providers & RemoteNodes
	provs, err := cli.Providers().List(ctx, engine.ProviderFilter{})
	if err != nil || len(provs) != 1 || provs[0].Type != "chat.only" {
		t.Fatalf("Providers().List: %+v err=%v", provs, err)
	}
	if _, err := cli.Providers().GetRemoteNode(ctx, "n1"); err != nil {
		t.Fatalf("GetRemoteNode: %v", err)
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
	m1, err := msgClient.SendText(ctx, "u-1", "hello wechaty", "idem-k1")
	if err != nil || m1.Text != "hello wechaty" {
		t.Fatalf("SendText: %+v err=%v", m1, err)
	}
	m1Replay, err := msgClient.SendText(ctx, "u-1", "hello wechaty", "idem-k1")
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

	// Plugins
	saved, err := cli.Plugins().Save(ctx, domain.PluginRecord{
		PluginID:   "p1",
		Name:       "Auto Reply",
		Kind:       domain.PluginKindJS,
		Enabled:    true,
		SourceCode: "/* ok */",
	})
	if err != nil || saved.PluginID != "p1" {
		t.Fatalf("Plugins().Save: %+v err=%v", saved, err)
	}
	if _, err := cli.Plugins().SetKV(ctx, "p1", "count", "1"); err != nil {
		t.Fatalf("SetKV: %v", err)
	}
	kvs, err := cli.Plugins().ListKV(ctx, "p1", "", 10)
	if err != nil || len(kvs) != 1 || kvs[0].ValueJSON != "1" {
		t.Fatalf("ListKV: %+v err=%v", kvs, err)
	}
	if err := cli.Plugins().Delete(ctx, "p1", true); err != nil {
		t.Fatalf("Plugins().Delete: %v", err)
	}
}
