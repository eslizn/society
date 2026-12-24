package societytest

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/eslizn/society/core/domain"
	"github.com/eslizn/society/core/seam/storage"
)

// tckStore is a minimal internal in-memory storage.Store used exclusively by
// CoreSuite to spin up core/engine.Engine without adding external dependencies
// to testing/societytest.
type tckStore struct {
	mu          sync.RWMutex
	accounts    map[string]domain.Account
	events      []domain.EventEnvelope
	nextCursor  int64
	blobs       map[string]tckBlob
	plugins     map[string]domain.PluginRecord
	pluginKV    map[string]map[string]storage.PluginKVEntry
	configs     map[string][]storage.ConfigRevision
	idempotency map[string]domain.IdempotencyRecord
	remoteNodes map[string]domain.RemoteNodeInfo
	apiKeys     map[string]storage.APIKeyRecord
	schedules   map[string]storage.ScheduleRecord
	drafts      map[string]domain.ContentDraft
	records     map[string]storage.RecordEntry
}

type tckBlob struct {
	meta domain.BlobMeta
	data []byte
}

func newTCKStore() *tckStore {
	return &tckStore{
		accounts:    make(map[string]domain.Account),
		blobs:       make(map[string]tckBlob),
		plugins:     make(map[string]domain.PluginRecord),
		pluginKV:    make(map[string]map[string]storage.PluginKVEntry),
		configs:     make(map[string][]storage.ConfigRevision),
		idempotency: make(map[string]domain.IdempotencyRecord),
		remoteNodes: make(map[string]domain.RemoteNodeInfo),
		apiKeys:     make(map[string]storage.APIKeyRecord),
		schedules:   make(map[string]storage.ScheduleRecord),
		drafts:      make(map[string]domain.ContentDraft),
		records:     make(map[string]storage.RecordEntry),
	}
}

var _ storage.Store = (*tckStore)(nil)

func (s *tckStore) Ping(context.Context) error { return nil }
func (s *tckStore) Close() error               { return nil }

func (s *tckStore) CreateAccount(_ context.Context, acc domain.Account) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.accounts[acc.AccountID]; ok {
		return domain.ErrAlreadyExists
	}
	s.accounts[acc.AccountID] = acc
	return nil
}

func (s *tckStore) GetAccount(_ context.Context, id string) (domain.Account, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	acc, ok := s.accounts[id]
	if !ok {
		return domain.Account{}, domain.ErrNotFound
	}
	return acc, nil
}

func (s *tckStore) UpdateAccount(_ context.Context, acc domain.Account) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.accounts[acc.AccountID]; !ok {
		return domain.ErrNotFound
	}
	s.accounts[acc.AccountID] = acc
	return nil
}

func (s *tckStore) DeleteAccount(_ context.Context, id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.accounts[id]; !ok {
		return domain.ErrNotFound
	}
	delete(s.accounts, id)
	return nil
}

func (s *tckStore) ListAccounts(_ context.Context, f storage.AccountFilter) ([]domain.Account, error) {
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
	return out, nil
}

func (s *tckStore) AppendEvent(_ context.Context, ev domain.EventEnvelope) (domain.EventEnvelope, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.nextCursor++
	ev.Cursor = s.nextCursor
	s.events = append(s.events, ev)
	return ev, nil
}

func (s *tckStore) ListEventsAfter(_ context.Context, after int64, filter storage.EventFilter, limit int) ([]domain.EventEnvelope, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if len(s.events) == 0 {
		return nil, nil
	}
	if after > 0 && after < s.events[0].Cursor-1 {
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

func (s *tckStore) EarliestCursor(context.Context) (int64, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if len(s.events) == 0 {
		return 0, nil
	}
	return s.events[0].Cursor, nil
}

func (s *tckStore) LatestCursor(context.Context) (int64, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.nextCursor, nil
}

func (s *tckStore) PruneEventsBefore(_ context.Context, minCursor int64) (int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var pruned int64
	var kept []domain.EventEnvelope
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

func (s *tckStore) PutBlob(_ context.Context, meta domain.BlobMeta, data []byte) (domain.BlobMeta, bool, error) {
	sum := sha256.Sum256(data)
	digest := hex.EncodeToString(sum[:])
	s.mu.Lock()
	defer s.mu.Unlock()
	if ex, ok := s.blobs[digest]; ok {
		return ex.meta, true, nil
	}
	meta.BlobSHA256 = digest
	meta.SizeBytes = int64(len(data))
	s.blobs[digest] = tckBlob{meta: meta, data: slices.Clone(data)}
	return meta, false, nil
}

func (s *tckStore) GetBlob(_ context.Context, digest string) (io.ReadCloser, domain.BlobMeta, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	it, ok := s.blobs[digest]
	if !ok {
		return nil, domain.BlobMeta{}, domain.ErrNotFound
	}
	return io.NopCloser(bytes.NewReader(it.data)), it.meta, nil
}

func (s *tckStore) GetBlobMeta(_ context.Context, digest string) (domain.BlobMeta, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	it, ok := s.blobs[digest]
	if !ok {
		return domain.BlobMeta{}, domain.ErrNotFound
	}
	return it.meta, nil
}

func (s *tckStore) DeleteBlob(_ context.Context, digest string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.blobs, digest)
	return nil
}

func (s *tckStore) SavePlugin(_ context.Context, rec domain.PluginRecord) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.plugins[rec.PluginID] = rec
	return nil
}

func (s *tckStore) GetPlugin(_ context.Context, id string) (domain.PluginRecord, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	p, ok := s.plugins[id]
	if !ok {
		return domain.PluginRecord{}, domain.ErrNotFound
	}
	return p, nil
}

func (s *tckStore) DeletePlugin(_ context.Context, id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.plugins, id)
	return nil
}

func (s *tckStore) ListPlugins(_ context.Context, _ storage.PluginFilter) ([]domain.PluginRecord, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var out []domain.PluginRecord
	for _, p := range s.plugins {
		out = append(out, p)
	}
	return out, nil
}

func (s *tckStore) GetPluginKV(_ context.Context, pid, key string) (storage.PluginKVEntry, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	e, ok := s.pluginKV[pid][key]
	if !ok {
		return storage.PluginKVEntry{}, domain.ErrNotFound
	}
	return e, nil
}

func (s *tckStore) SetPluginKV(_ context.Context, pid, key, val string, now time.Time) (storage.PluginKVEntry, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.pluginKV[pid] == nil {
		s.pluginKV[pid] = make(map[string]storage.PluginKVEntry)
	}
	e := storage.PluginKVEntry{PluginID: pid, Key: key, ValueJSON: val, UpdatedAt: now}
	s.pluginKV[pid][key] = e
	return e, nil
}

func (s *tckStore) DeletePluginKV(_ context.Context, pid, key string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.pluginKV[pid], key)
	return nil
}

func (s *tckStore) ListPluginKV(_ context.Context, pid, prefix string, _ int) ([]storage.PluginKVEntry, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var out []storage.PluginKVEntry
	for k, v := range s.pluginKV[pid] {
		if strings.HasPrefix(k, prefix) {
			out = append(out, v)
		}
	}
	return out, nil
}

func (s *tckStore) PurgePluginKV(_ context.Context, pid string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.pluginKV, pid)
	return nil
}

func (s *tckStore) GetConfig(_ context.Context, key string) (storage.ConfigRevision, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	h := s.configs[key]
	if len(h) == 0 {
		return storage.ConfigRevision{}, domain.ErrNotFound
	}
	return h[len(h)-1], nil
}

func (s *tckStore) SetConfig(_ context.Context, key, val, by string, now time.Time) (storage.ConfigRevision, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	r := storage.ConfigRevision{Key: key, ValueJSON: val, Revision: int64(len(s.configs[key]) + 1), UpdatedBy: by, UpdatedAt: now}
	s.configs[key] = append(s.configs[key], r)
	return r, nil
}

func (s *tckStore) DeleteConfig(_ context.Context, key string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.configs, key)
	return nil
}

func (s *tckStore) ListConfig(_ context.Context, prefix string) ([]storage.ConfigRevision, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var out []storage.ConfigRevision
	for k, h := range s.configs {
		if strings.HasPrefix(k, prefix) && len(h) > 0 {
			out = append(out, h[len(h)-1])
		}
	}
	return out, nil
}

func (s *tckStore) ListConfigHistory(_ context.Context, key string, _ int) ([]storage.ConfigRevision, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return slices.Clone(s.configs[key]), nil
}

func (s *tckStore) GetIdempotency(_ context.Context, key string, now time.Time) (domain.IdempotencyRecord, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	r, ok := s.idempotency[key]
	if !ok || r.IsExpired(now) {
		return domain.IdempotencyRecord{}, domain.ErrNotFound
	}
	return r, nil
}

func (s *tckStore) PutIdempotency(_ context.Context, rec domain.IdempotencyRecord) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.idempotency[rec.Key] = rec
	return nil
}

func (s *tckStore) PruneExpiredIdempotency(_ context.Context, now time.Time) (int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var n int64
	for k, v := range s.idempotency {
		if v.IsExpired(now) {
			delete(s.idempotency, k)
			n++
		}
	}
	return n, nil
}

func (s *tckStore) UpsertRemoteNode(_ context.Context, node domain.RemoteNodeInfo) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.remoteNodes[node.NodeID] = node
	return nil
}

func (s *tckStore) GetRemoteNode(_ context.Context, id string) (domain.RemoteNodeInfo, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	n, ok := s.remoteNodes[id]
	if !ok {
		return domain.RemoteNodeInfo{}, domain.ErrNotFound
	}
	return n, nil
}

func (s *tckStore) DeleteRemoteNode(_ context.Context, id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.remoteNodes, id)
	return nil
}

func (s *tckStore) ListRemoteNodes(_ context.Context, _ storage.RemoteNodeFilter) ([]domain.RemoteNodeInfo, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var out []domain.RemoteNodeInfo
	for _, n := range s.remoteNodes {
		out = append(out, n)
	}
	return out, nil
}

func (s *tckStore) SaveAPIKey(_ context.Context, rec storage.APIKeyRecord) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.apiKeys[rec.KeyID] = rec
	return nil
}

func (s *tckStore) GetAPIKey(_ context.Context, id string) (storage.APIKeyRecord, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	r, ok := s.apiKeys[id]
	if !ok {
		return storage.APIKeyRecord{}, domain.ErrNotFound
	}
	return r, nil
}

func (s *tckStore) GetAPIKeyByHash(_ context.Context, hash string) (storage.APIKeyRecord, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, r := range s.apiKeys {
		if r.KeyHash == hash {
			return r, nil
		}
	}
	return storage.APIKeyRecord{}, domain.ErrNotFound
}

func (s *tckStore) DeleteAPIKey(_ context.Context, id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.apiKeys, id)
	return nil
}

func (s *tckStore) ListAPIKeys(_ context.Context) ([]storage.APIKeyRecord, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var out []storage.APIKeyRecord
	for _, r := range s.apiKeys {
		out = append(out, r)
	}
	return out, nil
}

func (s *tckStore) SaveSchedule(_ context.Context, rec storage.ScheduleRecord) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.schedules[rec.ScheduleID] = rec
	return nil
}

func (s *tckStore) GetSchedule(_ context.Context, id string) (storage.ScheduleRecord, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	r, ok := s.schedules[id]
	if !ok {
		return storage.ScheduleRecord{}, domain.ErrNotFound
	}
	return r, nil
}

func (s *tckStore) DeleteSchedule(_ context.Context, id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.schedules, id)
	return nil
}

func (s *tckStore) ListSchedules(_ context.Context, accountID string) ([]storage.ScheduleRecord, error) {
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

func (s *tckStore) ListDueSchedules(_ context.Context, now time.Time, limit int) ([]storage.ScheduleRecord, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var out []storage.ScheduleRecord
	for _, r := range s.schedules {
		if r.Status == "pending" && !r.RunAt.IsZero() && !r.RunAt.After(now) {
			out = append(out, r)
			if limit > 0 && len(out) >= limit {
				break
			}
		}
	}
	return out, nil
}

func (s *tckStore) SaveDraft(_ context.Context, draft domain.ContentDraft) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.drafts[draft.AccountID+"/"+draft.DraftID] = draft
	return nil
}

func (s *tckStore) GetDraft(_ context.Context, accountID, draftID string) (domain.ContentDraft, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	d, ok := s.drafts[accountID+"/"+draftID]
	if !ok {
		return domain.ContentDraft{}, domain.ErrNotFound
	}
	return d, nil
}

func (s *tckStore) DeleteDraft(_ context.Context, accountID, draftID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.drafts, accountID+"/"+draftID)
	return nil
}

func (s *tckStore) ListDrafts(_ context.Context, accountID string) ([]domain.ContentDraft, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var out []domain.ContentDraft
	for _, d := range s.drafts {
		if accountID == "" || d.AccountID == accountID {
			out = append(out, d)
		}
	}
	return out, nil
}

func (s *tckStore) PutRecord(_ context.Context, ns, id, payload string, now time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.records[ns+"/"+id] = storage.RecordEntry{Namespace: ns, ID: id, PayloadJSON: payload, UpdatedAt: now}
	return nil
}

func (s *tckStore) GetRecord(_ context.Context, ns, id string) (storage.RecordEntry, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	r, ok := s.records[ns+"/"+id]
	if !ok {
		return storage.RecordEntry{}, domain.ErrNotFound
	}
	return r, nil
}

func (s *tckStore) DeleteRecord(_ context.Context, ns, id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.records, ns+"/"+id)
	return nil
}

func (s *tckStore) ListRecords(_ context.Context, ns, prefix string, limit int) ([]storage.RecordEntry, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var out []storage.RecordEntry
	for _, r := range s.records {
		if r.Namespace == ns && strings.HasPrefix(r.ID, prefix) {
			out = append(out, r)
			if limit > 0 && len(out) >= limit {
				break
			}
		}
	}
	return out, nil
}
