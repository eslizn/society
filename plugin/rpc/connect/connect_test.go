package connectrpc_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	stderrors "errors"
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/argos-io/argos/core/client"
	argoserr "github.com/argos-io/argos/core/errors"
	"github.com/argos-io/argos/core/message"
	"github.com/argos-io/argos/core/pipeline"
	argossec "github.com/argos-io/argos/core/security"
	"github.com/argos-io/argos/core/server"
	protocodec "github.com/argos-io/argos/plugin/codec/proto"
	httptransport "github.com/argos-io/argos/plugin/transport/http"
	"github.com/eslizn/society/core/capability"
	"github.com/eslizn/society/core/domain"
	"github.com/eslizn/society/core/engine"
	"github.com/eslizn/society/core/i18n"
	"github.com/eslizn/society/core/scope"
	"github.com/eslizn/society/core/seam/provider"
	"github.com/eslizn/society/core/seam/script"
	"github.com/eslizn/society/core/seam/storage"
	societyv1 "github.com/eslizn/society/gen/go/society/v1"
	"github.com/eslizn/society/plugin/builtin"
	connectrpc "github.com/eslizn/society/plugin/rpc/connect"
	"google.golang.org/protobuf/types/known/structpb"
)

// -----------------------------------------------------------------------------
// Tiny self-contained in-package test doubles (zero dependency on plugin/storage/memory or provider/mock)
// -----------------------------------------------------------------------------

type fakeClock struct {
	mu  sync.Mutex
	now time.Time
}

func newFakeClock(t time.Time) *fakeClock { return &fakeClock{now: t} }
func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}
func (c *fakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	c.now = c.now.Add(d)
	c.mu.Unlock()
}

type stubStore struct {
	mu       sync.RWMutex
	accounts map[string]domain.Account
	events   []domain.EventEnvelope
	nextCur  int64
	earliest int64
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
	records   map[string]storage.RecordEntry
}

func newStubStore() *stubStore {
	return &stubStore{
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
		records:   make(map[string]storage.RecordEntry),
	}
}

var _ storage.Store = (*stubStore)(nil)

func (s *stubStore) CreateAccount(_ context.Context, acc domain.Account) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, exists := s.accounts[acc.AccountID]; exists {
		return domain.ErrAlreadyExists
	}
	s.accounts[acc.AccountID] = acc
	return nil
}

func (s *stubStore) GetAccount(_ context.Context, id string) (domain.Account, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	a, ok := s.accounts[id]
	if !ok {
		return domain.Account{}, domain.WrapError(domain.ErrNotFound, "account not found")
	}
	return a, nil
}

func (s *stubStore) UpdateAccount(_ context.Context, acc domain.Account) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.accounts[acc.AccountID]; !ok {
		return domain.ErrNotFound
	}
	s.accounts[acc.AccountID] = acc
	return nil
}

func (s *stubStore) DeleteAccount(_ context.Context, id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.accounts[id]; !ok {
		return domain.ErrNotFound
	}
	delete(s.accounts, id)
	return nil
}

func (s *stubStore) ListAccounts(_ context.Context, f storage.AccountFilter) ([]domain.Account, error) {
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
		if f.NodeID != "" && a.NodeID != f.NodeID {
			continue
		}
		out = append(out, a)
	}
	slices.SortFunc(out, func(a, b domain.Account) int { return strings.Compare(a.AccountID, b.AccountID) })
	return out, nil
}

func (s *stubStore) AppendEvent(_ context.Context, ev domain.EventEnvelope) (domain.EventEnvelope, error) {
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

func (s *stubStore) ListEventsAfter(_ context.Context, afterCursor int64, filter storage.EventFilter, limit int) ([]domain.EventEnvelope, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if afterCursor > 0 && s.earliest > 1 && afterCursor < s.earliest-1 {
		return nil, domain.WrapError(domain.ErrCursorExpired, "cursor expired")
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

func (s *stubStore) EarliestCursor(_ context.Context) (int64, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.earliest, nil
}

func (s *stubStore) LatestCursor(_ context.Context) (int64, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.nextCur, nil
}

func (s *stubStore) PruneEventsBefore(_ context.Context, minCursor int64) (int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	kept := s.events[:0]
	var pruned int64
	for _, ev := range s.events {
		if ev.Cursor < minCursor {
			pruned++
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
	return pruned, nil
}

func (s *stubStore) PutBlob(_ context.Context, meta domain.BlobMeta, data []byte) (domain.BlobMeta, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if existing, ok := s.blobs[meta.BlobSHA256]; ok {
		return existing.meta, true, nil
	}
	s.blobs[meta.BlobSHA256] = struct {
		meta domain.BlobMeta
		data []byte
	}{meta: meta, data: slices.Clone(data)}
	return meta, false, nil
}

func (s *stubStore) GetBlob(_ context.Context, digest string) (io.ReadCloser, domain.BlobMeta, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	b, ok := s.blobs[digest]
	if !ok {
		return nil, domain.BlobMeta{}, domain.WrapError(domain.ErrNotFound, "blob not found")
	}
	return io.NopCloser(bytes.NewReader(slices.Clone(b.data))), b.meta, nil
}

func (s *stubStore) GetBlobMeta(_ context.Context, digest string) (domain.BlobMeta, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	b, ok := s.blobs[digest]
	if !ok {
		return domain.BlobMeta{}, domain.WrapError(domain.ErrNotFound, "blob not found")
	}
	return b.meta, nil
}

func (s *stubStore) DeleteBlob(_ context.Context, digest string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.blobs, digest)
	return nil
}

func (s *stubStore) SavePlugin(_ context.Context, rec domain.PluginRecord) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.plugins[rec.PluginID] = rec
	return nil
}

func (s *stubStore) GetPlugin(_ context.Context, id string) (domain.PluginRecord, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	p, ok := s.plugins[id]
	if !ok {
		return domain.PluginRecord{}, domain.WrapError(domain.ErrNotFound, "plugin not found")
	}
	return p, nil
}

func (s *stubStore) DeletePlugin(_ context.Context, id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.plugins[id]; !ok {
		return domain.ErrNotFound
	}
	delete(s.plugins, id)
	return nil
}

func (s *stubStore) ListPlugins(_ context.Context, f storage.PluginFilter) ([]domain.PluginRecord, error) {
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
	slices.SortFunc(out, func(a, b domain.PluginRecord) int { return strings.Compare(a.PluginID, b.PluginID) })
	return out, nil
}

func (s *stubStore) GetPluginKV(_ context.Context, pid, key string) (storage.PluginKVEntry, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if m := s.pluginKV[pid]; m != nil {
		if e, ok := m[key]; ok {
			return e, nil
		}
	}
	return storage.PluginKVEntry{}, domain.ErrNotFound
}

func (s *stubStore) SetPluginKV(_ context.Context, pid, key, val string, now time.Time) (storage.PluginKVEntry, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.pluginKV[pid] == nil {
		s.pluginKV[pid] = make(map[string]storage.PluginKVEntry)
	}
	e := storage.PluginKVEntry{PluginID: pid, Key: key, ValueJSON: val, UpdatedAt: now}
	s.pluginKV[pid][key] = e
	return e, nil
}

func (s *stubStore) DeletePluginKV(_ context.Context, pid, key string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if m := s.pluginKV[pid]; m != nil {
		delete(m, key)
	}
	return nil
}

func (s *stubStore) ListPluginKV(_ context.Context, pid, prefix string, limit int) ([]storage.PluginKVEntry, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var out []storage.PluginKVEntry
	for k, e := range s.pluginKV[pid] {
		if prefix != "" && !strings.HasPrefix(k, prefix) {
			continue
		}
		out = append(out, e)
	}
	slices.SortFunc(out, func(a, b storage.PluginKVEntry) int { return strings.Compare(a.Key, b.Key) })
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

func (s *stubStore) PurgePluginKV(_ context.Context, pid string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.pluginKV, pid)
	return nil
}

func (s *stubStore) GetConfig(_ context.Context, key string) (storage.ConfigRevision, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	hist := s.configs[key]
	if len(hist) == 0 {
		return storage.ConfigRevision{}, domain.ErrNotFound
	}
	return hist[len(hist)-1], nil
}

func (s *stubStore) SetConfig(_ context.Context, key, val, by string, now time.Time) (storage.ConfigRevision, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rev := int64(len(s.configs[key]) + 1)
	entry := storage.ConfigRevision{Key: key, ValueJSON: val, Revision: rev, UpdatedBy: by, UpdatedAt: now}
	s.configs[key] = append(s.configs[key], entry)
	return entry, nil
}

func (s *stubStore) DeleteConfig(_ context.Context, key string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.configs, key)
	return nil
}

func (s *stubStore) ListConfig(_ context.Context, prefix string) ([]storage.ConfigRevision, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var out []storage.ConfigRevision
	for k, hist := range s.configs {
		if len(hist) > 0 && (prefix == "" || strings.HasPrefix(k, prefix)) {
			out = append(out, hist[len(hist)-1])
		}
	}
	return out, nil
}

func (s *stubStore) ListConfigHistory(_ context.Context, key string, _ int) ([]storage.ConfigRevision, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return slices.Clone(s.configs[key]), nil
}

func (s *stubStore) GetIdempotency(_ context.Context, key string, now time.Time) (domain.IdempotencyRecord, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	r, ok := s.idem[key]
	if !ok || r.IsExpired(now) {
		return domain.IdempotencyRecord{}, domain.ErrNotFound
	}
	return r, nil
}

func (s *stubStore) PutIdempotency(_ context.Context, rec domain.IdempotencyRecord) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.idem[rec.Key] = rec
	return nil
}

func (s *stubStore) PruneExpiredIdempotency(_ context.Context, now time.Time) (int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var n int64
	for k, r := range s.idem {
		if r.IsExpired(now) {
			delete(s.idem, k)
			n++
		}
	}
	return n, nil
}

func (s *stubStore) UpsertRemoteNode(_ context.Context, node domain.RemoteNodeInfo) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.nodes[node.NodeID] = node
	return nil
}

func (s *stubStore) GetRemoteNode(_ context.Context, nodeID string) (domain.RemoteNodeInfo, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	n, ok := s.nodes[nodeID]
	if !ok {
		return domain.RemoteNodeInfo{}, domain.WrapError(domain.ErrNotFound, "remote node not found")
	}
	return n, nil
}

func (s *stubStore) DeleteRemoteNode(_ context.Context, nodeID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.nodes, nodeID)
	return nil
}

func (s *stubStore) ListRemoteNodes(_ context.Context, f storage.RemoteNodeFilter) ([]domain.RemoteNodeInfo, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var out []domain.RemoteNodeInfo
	for _, n := range s.nodes {
		if f.Status != "" && n.Status != f.Status {
			continue
		}
		if f.Platform != "" && !slices.Contains(n.Platforms, f.Platform) {
			continue
		}
		out = append(out, n)
	}
	slices.SortFunc(out, func(a, b domain.RemoteNodeInfo) int { return strings.Compare(a.NodeID, b.NodeID) })
	return out, nil
}

func (s *stubStore) SaveAPIKey(_ context.Context, rec storage.APIKeyRecord) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.apiKeys[rec.KeyID] = rec
	return nil
}

func (s *stubStore) GetAPIKey(_ context.Context, keyID string) (storage.APIKeyRecord, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	r, ok := s.apiKeys[keyID]
	if !ok {
		return storage.APIKeyRecord{}, domain.ErrNotFound
	}
	return r, nil
}

func (s *stubStore) GetAPIKeyByHash(_ context.Context, keyHash string) (storage.APIKeyRecord, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, r := range s.apiKeys {
		if strings.EqualFold(r.KeyHash, keyHash) {
			return r, nil
		}
	}
	return storage.APIKeyRecord{}, domain.ErrNotFound
}

func (s *stubStore) DeleteAPIKey(_ context.Context, keyID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.apiKeys, keyID)
	return nil
}

func (s *stubStore) ListAPIKeys(_ context.Context) ([]storage.APIKeyRecord, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]storage.APIKeyRecord, 0, len(s.apiKeys))
	for _, r := range s.apiKeys {
		out = append(out, r)
	}
	return out, nil
}

func (s *stubStore) SaveSchedule(_ context.Context, rec storage.ScheduleRecord) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.schedules[rec.ScheduleID] = rec
	return nil
}

func (s *stubStore) GetSchedule(_ context.Context, id string) (storage.ScheduleRecord, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	r, ok := s.schedules[id]
	if !ok {
		return storage.ScheduleRecord{}, domain.ErrNotFound
	}
	return r, nil
}

func (s *stubStore) DeleteSchedule(_ context.Context, id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.schedules, id)
	return nil
}

func (s *stubStore) ListSchedules(_ context.Context, accountID string) ([]storage.ScheduleRecord, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var out []storage.ScheduleRecord
	for _, r := range s.schedules {
		if accountID == "" || r.AccountID == accountID {
			out = append(out, r)
		}
	}
	return out, nil
}

func (s *stubStore) ListDueSchedules(_ context.Context, _ time.Time, _ int) ([]storage.ScheduleRecord, error) {
	return nil, nil
}

func (s *stubStore) SaveDraft(_ context.Context, draft domain.ContentDraft) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.drafts[draft.AccountID+":"+draft.DraftID] = draft
	return nil
}

func (s *stubStore) GetDraft(_ context.Context, accountID, draftID string) (domain.ContentDraft, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	d, ok := s.drafts[accountID+":"+draftID]
	if !ok {
		return domain.ContentDraft{}, domain.ErrNotFound
	}
	return d, nil
}

func (s *stubStore) DeleteDraft(_ context.Context, accountID, draftID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.drafts, accountID+":"+draftID)
	return nil
}

func (s *stubStore) ListDrafts(_ context.Context, accountID string) ([]domain.ContentDraft, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var out []domain.ContentDraft
	for _, d := range s.drafts {
		if d.AccountID == accountID {
			out = append(out, d)
		}
	}
	return out, nil
}

func (s *stubStore) PutRecord(_ context.Context, ns, id, payload string, now time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.records[ns+":"+id] = storage.RecordEntry{Namespace: ns, ID: id, PayloadJSON: payload, UpdatedAt: now}
	return nil
}

func (s *stubStore) GetRecord(_ context.Context, ns, id string) (storage.RecordEntry, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	r, ok := s.records[ns+":"+id]
	if !ok {
		return storage.RecordEntry{}, domain.ErrNotFound
	}
	return r, nil
}

func (s *stubStore) DeleteRecord(_ context.Context, ns, id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.records, ns+":"+id)
	return nil
}

func (s *stubStore) ListRecords(_ context.Context, ns, prefix string, _ int) ([]storage.RecordEntry, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var out []storage.RecordEntry
	for _, r := range s.records {
		if r.Namespace == ns && (prefix == "" || strings.HasPrefix(r.ID, prefix)) {
			out = append(out, r)
		}
	}
	return out, nil
}

func (s *stubStore) Ping(_ context.Context) error { return nil }
func (s *stubStore) Close() error                 { return nil }

// stubProviderFactory builds a lightweight full-port driver for ConnectRPC tests.
type stubProviderFactory struct {
	desc provider.ProviderDescriptor
}

func newStubProviderFactory() *stubProviderFactory {
	return &stubProviderFactory{
		desc: provider.ProviderDescriptor{
			Type:        "stub.memory",
			Platform:    "stub",
			DisplayName: "Stub Memory Provider",
			Version:     "1.0.0",
			StaticCaps: capability.NewSet(
				capability.AuthQR,
				capability.MessagingSend, capability.MessagingReply, capability.MessagingRecall,
				capability.MessagingEdit, capability.MessagingForward, capability.MessagingHistory, capability.MessagingMarkRead,
				capability.DirectoryTargets, capability.DirectoryContacts, capability.DirectoryAlias, capability.DirectorySync,
				capability.RoomRead, capability.RoomMembers, capability.RoomTopic, capability.RoomAnnounce,
				capability.RoomModerate, capability.RoomPin, capability.RoomFriendship,
				capability.PublishText, capability.PublishDraft, capability.PublishSchedule, capability.PublishDelete,
				capability.EngageCommentsRead, capability.EngageCommentsReply, capability.EngageCommentsDelete,
				capability.EngageCommentsPin, capability.EngageReaction,
				capability.AnalyticsAccount, capability.AnalyticsContent,
			),
			ConfigSchema: json.RawMessage(`{"type":"object","properties":{"bot_token":{"type":"string","secret":true}}}`),
		},
	}
}

func (f *stubProviderFactory) Descriptor() provider.ProviderDescriptor { return f.desc }

func (f *stubProviderFactory) NewDriver(_ context.Context, cfg provider.AccountConfig, host provider.HostServices) (provider.AccountDriver, error) {
	return &stubDriver{
		desc:      f.desc,
		accountID: cfg.AccountID,
		host:      host,
		events:    make(chan domain.EventEnvelope, 16),
		messages:  make(map[string]domain.Message),
		pubs:      make(map[string]domain.Publication),
		comments:  make(map[string]domain.Comment),
	}, nil
}

type stubDriver struct {
	desc      provider.ProviderDescriptor
	accountID string
	host      provider.HostServices
	events    chan domain.EventEnvelope

	mu       sync.Mutex
	seq      int
	messages map[string]domain.Message
	pubs     map[string]domain.Publication
	comments map[string]domain.Comment
}

func (d *stubDriver) Descriptor() provider.ProviderDescriptor { return d.desc }
func (d *stubDriver) Start(_ context.Context) error           { return nil }
func (d *stubDriver) Stop(_ context.Context) error            { return nil }
func (d *stubDriver) Health(_ context.Context) provider.HealthReport {
	return provider.HealthReport{Status: domain.AccountStatusOnline, CheckedAt: d.host.Now()}
}
func (d *stubDriver) ResolveCapabilities(_ context.Context) capability.Report {
	rep := capability.NewReport(d.desc.StaticCaps.Slice()...)
	rep.Disable(capability.PublishVideo, i18n.S("Video publishing disabled in stub"))
	return rep
}
func (d *stubDriver) Events() <-chan domain.EventEnvelope { return d.events }

func (d *stubDriver) StartAuth(_ context.Context, _ provider.StartAuthRequest) (domain.AuthChallenge, error) {
	return domain.AuthChallenge{
		SessionID: "sess-1",
		AccountID: d.accountID,
		Kind:      domain.AuthStepKindQRCode,
		QRCodeURL: "https://auth.example.test/qr/1",
	}, nil
}

func (d *stubDriver) SubmitAuth(_ context.Context, sub domain.AuthSubmission) (domain.AuthChallenge, error) {
	return domain.AuthChallenge{
		SessionID: sub.SessionID,
		AccountID: d.accountID,
		Kind:      domain.AuthStepKindCompleted,
	}, nil
}

func (d *stubDriver) WatchAuth(_ context.Context, sessionID string) (<-chan domain.AuthChallenge, error) {
	ch := make(chan domain.AuthChallenge, 2)
	ch <- domain.AuthChallenge{SessionID: sessionID, AccountID: d.accountID, Kind: domain.AuthStepKindQRCode, Prompt: "Scan QR"}
	ch <- domain.AuthChallenge{SessionID: sessionID, AccountID: d.accountID, Kind: domain.AuthStepKindCompleted, Prompt: "Done"}
	close(ch)
	return ch, nil
}

func (d *stubDriver) Logout(_ context.Context) error { return nil }

func (d *stubDriver) SendMessage(_ context.Context, req provider.SendMessageRequest) (domain.Message, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.seq++
	m := domain.Message{
		MessageID:  fmt.Sprintf("msg-%d", d.seq),
		AccountID:  d.accountID,
		Platform:   d.desc.Platform,
		TargetID:   req.TargetID,
		TargetKind: req.TargetKind,
		Kind:       req.Kind,
		Text:       req.Text,
		Media:      req.Media,
		IsOutgoing: true,
		Timestamp:  d.host.Now(),
		Extras:     req.Extras.Clone(),
	}
	d.messages[m.MessageID] = m
	return m, nil
}

func (d *stubDriver) ReplyMessage(ctx context.Context, req provider.ReplyMessageRequest) (domain.Message, error) {
	m, err := d.SendMessage(ctx, provider.SendMessageRequest{
		TargetID: req.TargetID, TargetKind: req.TargetKind, Kind: req.Kind, Text: req.Text, Media: req.Media, Extras: req.Extras,
	})
	m.ReplyToMessageID = req.ReplyToMessageID
	return m, err
}

func (d *stubDriver) RecallMessage(_ context.Context, req provider.RecallMessageRequest) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	m, ok := d.messages[req.MessageID]
	if !ok {
		return domain.ErrNotFound
	}
	m.IsRecalled = true
	d.messages[req.MessageID] = m
	return nil
}

func (d *stubDriver) EditMessage(_ context.Context, req provider.EditMessageRequest) (domain.Message, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	m, ok := d.messages[req.MessageID]
	if !ok {
		return domain.Message{}, domain.ErrNotFound
	}
	m.Text = req.Text
	m.IsEdited = true
	m.EditedAt = d.host.Now()
	d.messages[req.MessageID] = m
	return m, nil
}

func (d *stubDriver) ForwardMessage(ctx context.Context, req provider.ForwardMessageRequest) ([]domain.Message, error) {
	out := make([]domain.Message, 0, len(req.DestinationTargetIDs))
	for _, dst := range req.DestinationTargetIDs {
		m, err := d.SendMessage(ctx, provider.SendMessageRequest{TargetID: dst, Kind: domain.MessageKindText, Text: req.Comment})
		if err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, nil
}

func (d *stubDriver) ListMessages(_ context.Context, req provider.ListMessagesRequest) (provider.ListMessagesResult, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	var out []domain.Message
	for _, m := range d.messages {
		if req.TargetID == "" || m.TargetID == req.TargetID {
			out = append(out, m)
		}
	}
	return provider.ListMessagesResult{Messages: out}, nil
}

func (d *stubDriver) MarkRead(_ context.Context, _ provider.MarkReadRequest) error { return nil }

func (d *stubDriver) PublishContent(_ context.Context, req provider.PublishContentRequest) (domain.Publication, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.seq++
	p := domain.Publication{
		PublicationID: fmt.Sprintf("pub-%d", d.seq),
		AccountID:     d.accountID,
		Platform:      d.desc.Platform,
		Kind:          req.Kind,
		Status:        domain.PublishStatusPublished,
		Title:         req.Title,
		Body:          req.Body,
		PublishedAt:   d.host.Now(),
		CreatedAt:     d.host.Now(),
		Extras:        req.Extras.Clone(),
	}
	d.pubs[p.PublicationID] = p
	return p, nil
}

func (d *stubDriver) SaveDraft(_ context.Context, req provider.SaveDraftRequest) (domain.ContentDraft, error) {
	return domain.ContentDraft{DraftID: "draft-1", AccountID: d.accountID, Kind: req.Kind, Title: req.Title, Body: req.Body}, nil
}

func (d *stubDriver) SchedulePublish(_ context.Context, req provider.SchedulePublishRequest) (domain.Publication, error) {
	return domain.Publication{PublicationID: "pub-sched-1", AccountID: d.accountID, Kind: req.Kind, Status: domain.PublishStatusScheduled, ScheduledAt: req.ScheduledAt}, nil
}

func (d *stubDriver) GetPublishStatus(_ context.Context, pubID string) (domain.Publication, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	p, ok := d.pubs[pubID]
	if !ok {
		return domain.Publication{}, domain.ErrNotFound
	}
	return p, nil
}

func (d *stubDriver) DeletePublication(_ context.Context, req provider.DeletePublicationRequest) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	delete(d.pubs, req.PublicationID)
	return nil
}

type stubScriptRuntime struct {
	mu     sync.Mutex
	loaded map[string]domain.PluginRecord
	logs   map[string][]script.LogEntry
}

func newStubScriptRuntime() *stubScriptRuntime {
	return &stubScriptRuntime{
		loaded: make(map[string]domain.PluginRecord),
		logs:   make(map[string][]script.LogEntry),
	}
}

func (r *stubScriptRuntime) Validate(_ context.Context, rec domain.PluginRecord) (script.ValidationResult, error) {
	if strings.Contains(rec.SourceCode, "SYNTAX_ERROR") {
		return script.ValidationResult{
			Valid:       false,
			Diagnostics: []script.Diagnostic{{Severity: "error", Code: "SYNTAX", Message: "invalid syntax", Line: 1, Column: 1}},
		}, nil
	}
	return script.ValidationResult{Valid: true}, nil
}

func (r *stubScriptRuntime) Load(_ context.Context, _ *scope.Scope, rec domain.PluginRecord, _ script.HostAPI) (scope.DisposeFunc, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.loaded[rec.PluginID] = rec
	r.logs[rec.PluginID] = append(r.logs[rec.PluginID], script.LogEntry{
		Seq: int64(len(r.logs[rec.PluginID]) + 1), PluginID: rec.PluginID, Level: "info", Message: "loaded", Timestamp: time.Now(),
	})
	return func() {}, nil
}

func (r *stubScriptRuntime) Unload(_ context.Context, pluginID string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.loaded, pluginID)
	return nil
}

func (r *stubScriptRuntime) State(pluginID string) (script.PluginRuntimeState, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	_, ok := r.loaded[pluginID]
	return script.PluginRuntimeState{PluginID: pluginID, Loaded: ok, Running: ok}, ok
}

func (r *stubScriptRuntime) ListStates() []script.PluginRuntimeState { return nil }

func (r *stubScriptRuntime) Logs(pluginID, level string, afterSeq int64, limit int) []script.LogEntry {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []script.LogEntry
	for _, e := range r.logs[pluginID] {
		if e.Seq <= afterSeq {
			continue
		}
		if level != "" && e.Level != level {
			continue
		}
		out = append(out, e)
		if limit > 0 && len(out) >= limit {
			break
		}
	}
	return out
}

func (r *stubScriptRuntime) Close(_ context.Context) error { return nil }

// -----------------------------------------------------------------------------
// Unit Tests: ErrorMapper
// -----------------------------------------------------------------------------

func TestErrorMapperAllSentinelsAndMetadata(t *testing.T) {
	t.Parallel()
	mapper := connectrpc.NewErrorMapper()

	cases := []struct {
		sentinel  error
		wantCode  argoserr.Code
		wantName  string
		retryable bool
	}{
		{domain.ErrUnsupportedCapability, argoserr.CodeUnimplemented, "ErrUnsupportedCapability", false},
		{domain.ErrAccountNotReady, argoserr.CodeFailedPrecondition, "ErrAccountNotReady", false},
		{domain.ErrWriteDisabled, argoserr.CodeFailedPrecondition, "ErrWriteDisabled", false},
		{domain.ErrCooldownActive, argoserr.CodeFailedPrecondition, "ErrCooldownActive", true},
		{domain.ErrAuthRequired, argoserr.CodeFailedPrecondition, "ErrAuthRequired", false},
		{domain.ErrCursorExpired, argoserr.CodeFailedPrecondition, "ErrCursorExpired", false},
		{domain.ErrRemoteNodeOffline, argoserr.CodeFailedPrecondition, "ErrRemoteNodeOffline", true},
		{domain.ErrMaxReentrancyDepth, argoserr.CodeFailedPrecondition, "ErrMaxReentrancyDepth", false},
		{domain.ErrIdempotencyConflict, argoserr.CodeAlreadyExists, "ErrIdempotencyConflict", false},
		{domain.ErrPermissionDenied, argoserr.CodePermissionDenied, "ErrPermissionDenied", false},
		{domain.ErrNotFound, argoserr.CodeNotFound, "ErrNotFound", false},
		{domain.ErrAlreadyExists, argoserr.CodeAlreadyExists, "ErrAlreadyExists", false},
		{domain.ErrInvalidArgument, argoserr.CodeInvalidArgument, "ErrInvalidArgument", false},
		{domain.ErrPluginValidationFailed, argoserr.CodeInvalidArgument, "ErrPluginValidationFailed", false},
		{domain.ErrSSRFBlocked, argoserr.CodeInvalidArgument, "ErrSSRFBlocked", false},
		{domain.ErrPayloadTooLarge, argoserr.CodeInvalidArgument, "ErrPayloadTooLarge", false},
		{domain.ErrRateLimited, argoserr.CodeResourceExhausted, "ErrRateLimited", true},
		{domain.ErrUpstreamTemporary, argoserr.CodeUnavailable, "ErrUpstreamTemporary", true},
	}

	for _, tc := range cases {
		// Bare sentinel check
		mapped := mapper.Map(tc.sentinel)
		ae := argoserr.From(mapped)
		if ae.Code != tc.wantCode {
			t.Errorf("bare %s: got code %v, want %v", tc.wantName, ae.Code, tc.wantCode)
		}
		if ae.Retryable != tc.retryable {
			t.Errorf("bare %s: got retryable %v, want %v", tc.wantName, ae.Retryable, tc.retryable)
		}

		// Wrapped *domain.DomainError preserves Message, Remediation, Retryable, RetryAfter, Details
		wrapped := domain.WrapError(
			tc.sentinel,
			"custom message for "+tc.wantName,
			domain.WithRemediation("do action X"),
			domain.WithRetryable(true, 2500*time.Millisecond),
			domain.WithDetail("key", "val"),
		)
		mappedRich := mapper.Map(wrapped)
		aeRich := argoserr.From(mappedRich)
		if aeRich.Code != tc.wantCode {
			t.Errorf("wrapped %s: got code %v, want %v", tc.wantName, aeRich.Code, tc.wantCode)
		}
		if aeRich.Message != "custom message for "+tc.wantName {
			t.Errorf("wrapped %s: message=%q", tc.wantName, aeRich.Message)
		}
		if aeRich.Remediation != "do action X" {
			t.Errorf("wrapped %s: remediation=%q", tc.wantName, aeRich.Remediation)
		}
		if !aeRich.Retryable || aeRich.RetryAfter != 2500*time.Millisecond {
			t.Errorf("wrapped %s: retryable=%v retryAfter=%v", tc.wantName, aeRich.Retryable, aeRich.RetryAfter)
		}
		if len(aeRich.Details) == 0 || aeRich.Details[0].Type != connectrpc.ErrorInfoDetailType {
			t.Errorf("wrapped %s: missing ErrorInfo detail: %+v", tc.wantName, aeRich.Details)
		}
		if gotSent := aeRich.Details[0].Debug["sentinel"]; gotSent != tc.wantName {
			t.Errorf("wrapped %s: detail sentinel=%v", tc.wantName, gotSent)
		}
	}

	// Unknown internal error must be sanitized without leaking raw text.
	rawInternal := stderrors.New("sqlite: secret table password=123")
	sanitized := argoserr.From(mapper.Map(rawInternal))
	if sanitized.Code != argoserr.CodeInternal || strings.Contains(sanitized.Message, "password") {
		t.Fatalf("expected sanitized internal error, got code=%v msg=%q", sanitized.Code, sanitized.Message)
	}
}

// -----------------------------------------------------------------------------
// End-to-End Argos ConnectRPC Tests
// -----------------------------------------------------------------------------

func startTestConnectServer(t *testing.T, eng *engine.Engine, opts ...connectrpc.Option) (string, func()) {
	t.Helper()
	tr, err := httptransport.Listen("127.0.0.1:0")
	if err != nil {
		t.Fatalf("httptransport.Listen: %v", err)
	}
	allOpts := append([]connectrpc.Option{connectrpc.WithServerOptions(server.WithTransports(tr))}, opts...)
	srv, err := connectrpc.NewServer(eng, allOpts...)
	if err != nil {
		_ = tr.Close(context.Background())
		t.Fatalf("connectrpc.NewServer: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	serveDone := make(chan struct{})
	go func() {
		defer close(serveDone)
		_ = srv.Serve(ctx)
	}()

	cleanup := func() {
		drainCtx, drainCancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer drainCancel()
		_ = srv.Drain(drainCtx)
		cancel()
		<-serveDone
	}
	return tr.Addr(), cleanup
}

func newTestArgosClient(addr string, headers map[string]string) *client.Client {
	opts := []client.Option{
		client.WithTarget(addr),
		client.WithTransport(httptransport.NewClientTransport()),
		client.WithProtocol(protocodec.NewConnectProtocol()),
	}
	if len(headers) > 0 {
		hdrs := maps.Clone(headers)
		opts = append(opts, client.WithLogicalInterceptors(pipeline.FuncInterceptor{
			Unary: func(next pipeline.Handler) pipeline.Handler {
				return func(ctx context.Context, req *message.Envelope) (*message.Envelope, error) {
					req.Meta = message.EnsureMetadata(req.Meta)
					for k, v := range hdrs {
						req.Meta.Set(k, v)
					}
					return next(ctx, req)
				}
			},
			Stream: func(next pipeline.StreamHandler) pipeline.StreamHandler {
				return func(ctx context.Context, s pipeline.Stream) error {
					for k, v := range hdrs {
						s.Meta().Set(k, v)
					}
					return next(ctx, s)
				}
			},
		}))
	}
	return client.New(opts...)
}

func TestConnectRPCEndToEndUnaryStreamsAndErrMap(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	clk := newFakeClock(time.Date(2026, 12, 24, 10, 0, 0, 0, time.UTC))
	store := newStubStore()
	rt := newStubScriptRuntime()
	eng, err := engine.New(engine.Options{
		Store:                    store,
		ScriptRuntime:            rt,
		BaseURL:                  "https://hub.example.test",
		Now:                      clk.Now,
		DefaultHeartbeatInterval: 40 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("engine.New: %v", err)
	}
	defer eng.Shutdown(context.Background())

	if _, err := eng.RegisterProvider(nil, newStubProviderFactory()); err != nil {
		t.Fatalf("RegisterProvider: %v", err)
	}
	_ = store.UpsertRemoteNode(ctx, domain.RemoteNodeInfo{
		NodeID:    "node-1",
		Name:      "Worker 1",
		Status:    domain.BridgeNodeStatusOnline,
		Platforms: []string{"stub"},
	})

	addr, stopSrv := startTestConnectServer(t, eng)
	defer stopSrv()

	cli := newTestArgosClient(addr, nil)
	defer cli.Close(context.Background())

	provCli := societyv1.NewProviderServiceClient(cli)
	accCli := societyv1.NewAccountServiceClient(cli)
	msgCli := societyv1.NewMessagingServiceClient(cli)
	mediaCli := societyv1.NewMediaServiceClient(cli)
	evCli := societyv1.NewEventServiceClient(cli)
	plgCli := societyv1.NewPluginServiceClient(cli)

	// 1. ProviderService & RemoteNodes
	provs, err := provCli.ListProviders(ctx, &societyv1.ListProvidersRequest{})
	if err != nil || len(provs.Providers) != 1 || provs.Providers[0].ProviderId != "stub.memory" {
		t.Fatalf("ListProviders: resp=%+v err=%v", provs, err)
	}
	nodes, err := provCli.ListRemoteNodes(ctx, &societyv1.ListRemoteNodesRequest{})
	if err != nil || len(nodes.Nodes) != 1 || nodes.Nodes[0].NodeId != "node-1" {
		t.Fatalf("ListRemoteNodes: resp=%+v err=%v", nodes, err)
	}

	// 2. Account CRUD + Start + WatchAuth + Guardrail errmap
	cfgStruct, _ := structpb.NewStruct(map[string]any{"bot_token": "super-secret"})
	created, err := accCli.CreateAccount(ctx, &societyv1.CreateAccountRequest{
		AccountId:    "acc-1",
		ProviderId:   "stub.memory",
		DisplayName:  "Main Bot",
		WriteEnabled: false,
		CooldownMs:   5000,
		Config:       cfgStruct,
	})
	if err != nil {
		t.Fatalf("CreateAccount: %v", err)
	}
	if created.Account.Config.AsMap()["bot_token"] != "***" {
		t.Fatalf("expected masked bot_token, got %+v", created.Account.Config.AsMap())
	}

	if _, err := accCli.StartAccount(ctx, &societyv1.StartAccountRequest{AccountId: "acc-1"}); err != nil {
		t.Fatalf("StartAccount: %v", err)
	}

	// Verify WriteDisabled -> CodeFailedPrecondition + Remediation preserved over wire!
	_, err = msgCli.SendMessage(ctx, &societyv1.SendMessageRequest{
		AccountId: "acc-1",
		TargetId:  "room-1",
		Kind:      societyv1.MessageKind_MESSAGE_KIND_TEXT,
		Text:      "blocked",
	})
	if err == nil {
		t.Fatal("expected ErrWriteDisabled error")
	}
	ae := argoserr.From(err)
	if ae.Code != argoserr.CodeFailedPrecondition {
		t.Fatalf("expected CodeFailedPrecondition, got %v (%v)", ae.Code, err)
	}
	info, ok := connectrpc.DecodeErrorInfo(err)
	if !ok || info.Sentinel != "ErrWriteDisabled" || info.Remediation == "" {
		t.Fatalf("expected ErrorInfo with ErrWriteDisabled + remediation, got ok=%v info=%+v", ok, info)
	}

	// Enable writes and send message; second immediate send hits CooldownActive!
	if _, err := accCli.SetWriteEnabled(ctx, &societyv1.SetWriteEnabledRequest{AccountId: "acc-1", WriteEnabled: true}); err != nil {
		t.Fatalf("SetWriteEnabled: %v", err)
	}
	sent, err := msgCli.SendMessage(ctx, &societyv1.SendMessageRequest{
		IdempotencyKey: "idem-1",
		AccountId:      "acc-1",
		TargetId:       "room-1",
		Kind:           societyv1.MessageKind_MESSAGE_KIND_TEXT,
		Text:           "hello connect",
	})
	if err != nil || sent.Message.Text != "hello connect" {
		t.Fatalf("SendMessage: resp=%+v err=%v", sent, err)
	}
	// Second immediate send with different key triggers CooldownActive with retry_after_ms
	_, err = msgCli.SendMessage(ctx, &societyv1.SendMessageRequest{
		AccountId: "acc-1",
		TargetId:  "room-1",
		Kind:      societyv1.MessageKind_MESSAGE_KIND_TEXT,
		Text:      "too fast",
	})
	aeCool := argoserr.From(err)
	coolInfo, ok := connectrpc.DecodeErrorInfo(err)
	if aeCool.Code != argoserr.CodeFailedPrecondition || !ok || coolInfo.Sentinel != "ErrCooldownActive" {
		t.Fatalf("expected ErrCooldownActive, got code=%v info=%+v", aeCool.Code, coolInfo)
	}
	if !coolInfo.Retryable || coolInfo.RetryAfterMs <= 0 {
		t.Fatalf("expected retryable=true and retry_after_ms>0 on cooldown error, got %+v", coolInfo)
	}

	// WatchAuth ServerStream
	authSt, err := accCli.WatchAuth(ctx)
	if err != nil {
		t.Fatalf("WatchAuth OpenStream: %v", err)
	}
	if err := authSt.Send(&message.Envelope{Body: &societyv1.WatchAuthRequest{AccountId: "acc-1", SessionId: "sess-1"}}); err != nil {
		t.Fatalf("WatchAuth Send: %v", err)
	}
	_ = authSt.CloseSend()
	var authSteps []societyv1.AuthStepKind
	for {
		env, rErr := authSt.Recv()
		if rErr == io.EOF {
			break
		}
		if rErr != nil {
			t.Fatalf("WatchAuth Recv: %v", rErr)
		}
		authSteps = append(authSteps, env.Body.(*societyv1.WatchAuthResponse).Step.Kind)
	}
	_ = client.CloseStream(authSt)
	if len(authSteps) != 2 || authSteps[0] != societyv1.AuthStepKind_AUTH_STEP_KIND_QR_CODE || authSteps[1] != societyv1.AuthStepKind_AUTH_STEP_KIND_COMPLETED {
		t.Fatalf("unexpected WatchAuth steps: %v", authSteps)
	}

	// 3. MediaService: UploadBlob (ClientStream) + DownloadBlob (ServerStream) + GetBlobMeta + CreateSignedURL
	payload := bytes.Repeat([]byte("society-media-payload-"), 200)
	sum := sha256.Sum256(payload)
	wantDigest := hex.EncodeToString(sum[:])

	upSt, err := mediaCli.UploadBlob(ctx)
	if err != nil {
		t.Fatalf("UploadBlob OpenStream: %v", err)
	}
	if err := upSt.Send(&message.Envelope{Body: &societyv1.UploadBlobRequest{
		Payload: &societyv1.UploadBlobRequest_Header{Header: &societyv1.UploadBlobHeader{
			Filename:          "sample.bin",
			MimeType:          "application/octet-stream",
			ExpectedSha256:    wantDigest,
			ExpectedSizeBytes: int64(len(payload)),
			AccountId:         "acc-1",
		}},
	}}); err != nil {
		t.Fatalf("UploadBlob header: %v", err)
	}
	mid := len(payload) / 2
	for _, chunk := range [][]byte{payload[:mid], payload[mid:]} {
		if err := upSt.Send(&message.Envelope{Body: &societyv1.UploadBlobRequest{
			Payload: &societyv1.UploadBlobRequest_Chunk{Chunk: chunk},
		}}); err != nil {
			t.Fatalf("UploadBlob chunk: %v", err)
		}
	}
	_ = upSt.CloseSend()
	upRespEnv, err := upSt.Recv()
	_ = client.CloseStream(upSt)
	if err != nil {
		t.Fatalf("UploadBlob Recv: %v", err)
	}
	upResp := upRespEnv.Body.(*societyv1.UploadBlobResponse)
	if upResp.Meta.BlobSha256 != wantDigest || upResp.Deduplicated {
		t.Fatalf("unexpected UploadBlobResponse: %+v", upResp)
	}

	// DownloadBlob ServerStream
	dlSt, err := mediaCli.DownloadBlob(ctx)
	if err != nil {
		t.Fatalf("DownloadBlob OpenStream: %v", err)
	}
	if err := dlSt.Send(&message.Envelope{Body: &societyv1.DownloadBlobRequest{
		BlobSha256: wantDigest,
		ChunkSize:  1024,
	}}); err != nil {
		t.Fatalf("DownloadBlob Send: %v", err)
	}
	_ = dlSt.CloseSend()
	var gotMeta *societyv1.BlobMeta
	var gotBytes bytes.Buffer
	for {
		env, rErr := dlSt.Recv()
		if rErr == io.EOF {
			break
		}
		if rErr != nil {
			t.Fatalf("DownloadBlob Recv: %v", rErr)
		}
		resp := env.Body.(*societyv1.DownloadBlobResponse)
		switch p := resp.Payload.(type) {
		case *societyv1.DownloadBlobResponse_Meta:
			gotMeta = p.Meta
		case *societyv1.DownloadBlobResponse_Chunk:
			gotBytes.Write(p.Chunk)
		}
	}
	_ = client.CloseStream(dlSt)
	if gotMeta == nil || gotMeta.Filename != "sample.bin" || !bytes.Equal(gotBytes.Bytes(), payload) {
		t.Fatalf("DownloadBlob mismatch: meta=%+v len=%d", gotMeta, gotBytes.Len())
	}

	signedResp, err := mediaCli.CreateSignedURL(ctx, &societyv1.CreateSignedURLRequest{BlobSha256: wantDigest, TtlSeconds: 60})
	if err != nil || !strings.HasPrefix(signedResp.Url, "https://hub.example.test/media/signed/") {
		t.Fatalf("CreateSignedURL: resp=%+v err=%v", signedResp, err)
	}

	// 4. EventService: SubscribeEvents ServerStream (CURSOR_EXPIRED + REPLAY_COMPLETE + HEARTBEAT)
	for i := 0; i < 4; i++ {
		_, _ = eng.IngestEvent(ctx, domain.EventEnvelope{
			Topic:     engine.TopicSystem.Name(),
			AccountID: "acc-1",
			Platform:  "stub",
		})
	}
	latest, _ := store.LatestCursor(ctx)
	_, _ = store.PruneEventsBefore(ctx, latest) // only `latest` remains

	evCtx, evCancel := context.WithCancel(ctx)
	defer evCancel()
	evSt, err := evCli.SubscribeEvents(evCtx)
	if err != nil {
		t.Fatalf("SubscribeEvents OpenStream: %v", err)
	}
	if err := evSt.Send(&message.Envelope{Body: &societyv1.SubscribeEventsRequest{
		Cursor:              1, // pruned -> triggers CURSOR_EXPIRED!
		HeartbeatIntervalMs: 30,
	}}); err != nil {
		t.Fatalf("SubscribeEvents Send: %v", err)
	}
	_ = evSt.CloseSend()

	var sawExpired, sawReplay, sawHeartbeat bool
	for !(sawExpired && sawReplay && sawHeartbeat) {
		env, rErr := evSt.Recv()
		if rErr != nil {
			t.Fatalf("SubscribeEvents Recv: %v", rErr)
		}
		frame := env.Body.(*societyv1.SubscribeEventsResponse)
		if cf := frame.GetControl(); cf != nil {
			switch cf.Kind {
			case societyv1.EventControlKind_EVENT_CONTROL_KIND_CURSOR_EXPIRED:
				sawExpired = true
				if cf.EarliestCursor != latest {
					t.Fatalf("expected earliest_cursor=%d, got %d", latest, cf.EarliestCursor)
				}
			case societyv1.EventControlKind_EVENT_CONTROL_KIND_REPLAY_COMPLETE:
				sawReplay = true
			case societyv1.EventControlKind_EVENT_CONTROL_KIND_HEARTBEAT:
				sawHeartbeat = true
			}
		}
	}
	evCancel()
	_ = client.CloseStream(evSt)

	// 5. PluginService: Validate + Save + Logs + KV
	badVal, err := plgCli.ValidatePlugin(ctx, &societyv1.ValidatePluginRequest{
		Name:       "bad",
		Kind:       societyv1.PluginKind_PLUGIN_KIND_JS,
		SourceCode: "SYNTAX_ERROR",
	})
	if err != nil || badVal.Valid || len(badVal.Diagnostics) == 0 {
		t.Fatalf("ValidatePlugin bad: resp=%+v err=%v", badVal, err)
	}
	savedPlg, err := plgCli.SavePlugin(ctx, &societyv1.SavePluginRequest{
		PluginId:   "hello-bot",
		Name:       "Hello Bot",
		Kind:       societyv1.PluginKind_PLUGIN_KIND_JS,
		Enabled:    true,
		SourceCode: "function onEvent() {}",
	})
	if err != nil || savedPlg.Plugin.PluginId != "hello-bot" {
		t.Fatalf("SavePlugin: resp=%+v err=%v", savedPlg, err)
	}
	if _, err := plgCli.SetPluginKV(ctx, &societyv1.SetPluginKVRequest{PluginId: "hello-bot", Key: "k1", ValueJson: `"v1"`}); err != nil {
		t.Fatalf("SetPluginKV: %v", err)
	}
	kvList, err := plgCli.ListPluginKV(ctx, &societyv1.ListPluginKVRequest{PluginId: "hello-bot"})
	if err != nil || len(kvList.Entries) != 1 || kvList.Entries[0].ValueJson != `"v1"` {
		t.Fatalf("ListPluginKV: resp=%+v err=%v", kvList, err)
	}
	logsResp, err := plgCli.GetPluginLogs(ctx, &societyv1.GetPluginLogsRequest{PluginId: "hello-bot"})
	if err != nil || len(logsResp.Entries) != 1 {
		t.Fatalf("GetPluginLogs: resp=%+v err=%v", logsResp, err)
	}
}

func TestConnectRPCAPIKeyAuth(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	clk := newFakeClock(time.Date(2026, 12, 24, 10, 0, 0, 0, time.UTC))
	store := newStubStore()
	eng, err := engine.New(engine.Options{Store: store, Now: clk.Now})
	if err != nil {
		t.Fatalf("engine.New: %v", err)
	}
	defer eng.Shutdown(context.Background())

	// Seed active, revoked, and expired API keys in store.
	_ = store.SaveAPIKey(ctx, storage.APIKeyRecord{
		KeyID:   "store-valid",
		Name:    "Store Key",
		KeyHash: connectrpc.HashAPIKey("store-secret-token"),
		Scopes:  []string{"admin"},
	})
	_ = store.SaveAPIKey(ctx, storage.APIKeyRecord{
		KeyID:   "store-revoked",
		Name:    "Revoked Key",
		KeyHash: connectrpc.HashAPIKey("revoked-token"),
		Revoked: true,
	})
	_ = store.SaveAPIKey(ctx, storage.APIKeyRecord{
		KeyID:     "store-expired",
		Name:      "Expired Key",
		KeyHash:   connectrpc.HashAPIKey("expired-token"),
		ExpiresAt: clk.Now().Add(-time.Minute),
	})

	var observedIdentity *argossec.Identity
	var idMu sync.Mutex
	captureID := pipeline.FuncInterceptor{
		Unary: func(next pipeline.Handler) pipeline.Handler {
			return func(ctx context.Context, req *message.Envelope) (*message.Envelope, error) {
				if id, ok := argossec.IdentityFromContext(ctx); ok {
					idMu.Lock()
					observedIdentity = id
					idMu.Unlock()
				}
				return next(ctx, req)
			}
		},
	}

	addr, stopSrv := startTestConnectServer(t, eng,
		connectrpc.WithAuth(connectrpc.AuthConfig{
			Store: store,
			StaticKeys: []connectrpc.StaticAPIKey{
				{KeyID: "static-1", Name: "Static Admin", Token: "static-secret-token", Scopes: []string{"*"}},
			},
			RequireAuth: true,
			Now:         clk.Now,
		}),
		connectrpc.WithServerOptions(server.WithFilters(pipeline.FilterSpec{
			Name:        "capture-id",
			Priority:    pipeline.PriorityBusiness,
			Stages:      []pipeline.Stage{pipeline.StageServer},
			Interceptor: captureID,
		})),
	)
	defer stopSrv()

	// Missing key -> CodeUnauthenticated
	noAuthCli := newTestArgosClient(addr, nil)
	defer noAuthCli.Close(context.Background())
	if _, err := societyv1.NewProviderServiceClient(noAuthCli).ListProviders(ctx, &societyv1.ListProvidersRequest{}); argoserr.CodeOf(err) != argoserr.CodeUnauthenticated {
		t.Fatalf("missing key: got %v, want CodeUnauthenticated", err)
	}

	// Wrong / revoked / expired keys -> CodeUnauthenticated
	for _, bad := range []string{"wrong-token", "revoked-token", "expired-token"} {
		badCli := newTestArgosClient(addr, map[string]string{"authorization": "Bearer " + bad})
		_, err := societyv1.NewProviderServiceClient(badCli).ListProviders(ctx, &societyv1.ListProvidersRequest{})
		_ = badCli.Close(context.Background())
		if argoserr.CodeOf(err) != argoserr.CodeUnauthenticated {
			t.Fatalf("token %q: got %v, want CodeUnauthenticated", bad, err)
		}
	}

	// Valid static key via Authorization: Bearer -> succeeds & injects Identity
	staticCli := newTestArgosClient(addr, map[string]string{"authorization": "Bearer static-secret-token"})
	defer staticCli.Close(context.Background())
	if _, err := societyv1.NewProviderServiceClient(staticCli).ListProviders(ctx, &societyv1.ListProvidersRequest{}); err != nil {
		t.Fatalf("static key failed: %v", err)
	}
	idMu.Lock()
	if observedIdentity == nil || observedIdentity.Subject != "static-1" {
		t.Fatalf("expected identity static-1, got %+v", observedIdentity)
	}
	idMu.Unlock()

	// Valid store key via X-API-Key -> succeeds & injects Identity
	storeCli := newTestArgosClient(addr, map[string]string{"x-api-key": "store-secret-token"})
	defer storeCli.Close(context.Background())
	if _, err := societyv1.NewProviderServiceClient(storeCli).ListProviders(ctx, &societyv1.ListProvidersRequest{}); err != nil {
		t.Fatalf("store key failed: %v", err)
	}
	idMu.Lock()
	if observedIdentity == nil || observedIdentity.Subject != "store-valid" {
		t.Fatalf("expected identity store-valid, got %+v", observedIdentity)
	}
	idMu.Unlock()
}

func TestPluginServiceUnifiedWithBuiltins(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	clk := newFakeClock(time.Date(2026, 12, 24, 10, 0, 0, 0, time.UTC))
	store := newStubStore()
	eng, err := engine.New(engine.Options{Store: store, Now: clk.Now})
	if err != nil {
		t.Fatalf("engine.New: %v", err)
	}
	defer eng.Shutdown(context.Background())

	breg, err := builtin.DefaultRegistry(eng.RootScope(), eng)
	if err != nil {
		t.Fatalf("DefaultRegistry: %v", err)
	}
	defer breg.Close()

	addr, stopSrv := startTestConnectServer(t, eng, connectrpc.WithBuiltins(breg))
	defer stopSrv()

	cli := newTestArgosClient(addr, nil)
	defer cli.Close(context.Background())
	plugCli := societyv1.NewPluginServiceClient(cli)

	listed, err := plugCli.ListPlugins(ctx, &societyv1.ListPluginsRequest{
		Kind: societyv1.PluginKind_PLUGIN_KIND_BUILTIN,
	})
	if err != nil || len(listed.Plugins) < 5 {
		t.Fatalf("ListPlugins(builtin): len=%d err=%v", len(listed.Plugins), err)
	}

	// SavePlugin configures built-in ComplianceFilter via extras["builtin.config"].
	extras, _ := structpb.NewStruct(map[string]any{
		"builtin.config": map[string]any{
			"blocked_keywords": []any{"forbidden"},
			"suffix":           " [rpc]",
		},
	})
	saved, err := plugCli.SavePlugin(ctx, &societyv1.SavePluginRequest{
		PluginId: builtin.ComplianceFilterID,
		Kind:     societyv1.PluginKind_PLUGIN_KIND_BUILTIN,
		Enabled:  true,
		Extras:   extras,
	})
	if err != nil || !saved.Plugin.Enabled {
		t.Fatalf("SavePlugin(builtin): resp=%+v err=%v", saved, err)
	}

	// GetPlugin returns enabled built-in plugin with config.
	got, err := plugCli.GetPlugin(ctx, &societyv1.GetPluginRequest{PluginId: builtin.ComplianceFilterID})
	if err != nil || !got.Plugin.Enabled {
		t.Fatalf("GetPlugin(builtin): resp=%+v err=%v", got, err)
	}

	// SetPluginEnabled toggles off and back on while preserving config.
	if _, err := plugCli.SetPluginEnabled(ctx, &societyv1.SetPluginEnabledRequest{PluginId: builtin.ComplianceFilterID, Enabled: false}); err != nil {
		t.Fatalf("disable builtin: %v", err)
	}
	if breg.IsEnabled(builtin.ComplianceFilterID) {
		t.Fatal("expected builtin disabled")
	}
	if _, err := plugCli.SetPluginEnabled(ctx, &societyv1.SetPluginEnabledRequest{PluginId: builtin.ComplianceFilterID, Enabled: true}); err != nil {
		t.Fatalf("re-enable builtin: %v", err)
	}
	if st, _ := breg.State(builtin.ComplianceFilterID); st.Config["suffix"] != " [rpc]" {
		t.Fatalf("expected config preserved across toggle, got %+v", st.Config)
	}

	// DeletePlugin rejects built-in deletion with CodePermissionDenied.
	if _, err := plugCli.DeletePlugin(ctx, &societyv1.DeletePluginRequest{PluginId: builtin.ComplianceFilterID}); argoserr.CodeOf(err) != argoserr.CodePermissionDenied {
		t.Fatalf("expected CodePermissionDenied deleting built-in, got %v", err)
	}
}
