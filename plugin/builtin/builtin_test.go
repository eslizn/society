package builtin_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/eslizn/society/core/capability"
	"github.com/eslizn/society/core/domain"
	"github.com/eslizn/society/core/engine"
	"github.com/eslizn/society/core/event"
	"github.com/eslizn/society/core/scope"
	"github.com/eslizn/society/core/seam/provider"
	"github.com/eslizn/society/core/seam/scheduler"
	"github.com/eslizn/society/core/seam/storage"
	"github.com/eslizn/society/plugin/builtin"
)

// -----------------------------------------------------------------------------
// Self-contained thread-safe test Store & Provider/Driver fakes
// -----------------------------------------------------------------------------

type memStore struct {
	mu         sync.RWMutex
	accounts   map[string]domain.Account
	events     []domain.EventEnvelope
	nextCursor int64
	blobs      map[string][]byte
	blobMeta   map[string]domain.BlobMeta
	plugins    map[string]domain.PluginRecord
	pluginKV   map[string]map[string]storage.PluginKVEntry
	configs    map[string][]storage.ConfigRevision
	idem       map[string]domain.IdempotencyRecord
	nodes      map[string]domain.RemoteNodeInfo
	apiKeys    map[string]storage.APIKeyRecord
	schedules  map[string]storage.ScheduleRecord
	drafts     map[string]domain.ContentDraft
	records    map[string]map[string]storage.RecordEntry
}

func newMemStore() *memStore {
	return &memStore{
		accounts:  make(map[string]domain.Account),
		blobs:     make(map[string][]byte),
		blobMeta:  make(map[string]domain.BlobMeta),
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
	if _, exists := s.accounts[acc.AccountID]; exists {
		return domain.ErrAlreadyExists
	}
	s.accounts[acc.AccountID] = acc
	return nil
}

func (s *memStore) GetAccount(_ context.Context, accountID string) (domain.Account, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	acc, ok := s.accounts[accountID]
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

func (s *memStore) DeleteAccount(_ context.Context, accountID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.accounts, accountID)
	return nil
}

func (s *memStore) ListAccounts(_ context.Context, filter storage.AccountFilter) ([]domain.Account, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var out []domain.Account
	for _, acc := range s.accounts {
		if filter.Platform != "" && acc.Platform != filter.Platform {
			continue
		}
		if filter.ProviderID != "" && acc.ProviderID != filter.ProviderID {
			continue
		}
		if filter.Status != "" && acc.Status != filter.Status {
			continue
		}
		if filter.NodeID != "" && acc.NodeID != filter.NodeID {
			continue
		}
		out = append(out, acc)
	}
	slices.SortFunc(out, func(a, b domain.Account) int { return strings.Compare(a.AccountID, b.AccountID) })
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
	var out []domain.EventEnvelope
	for _, ev := range s.events {
		if ev.Cursor <= afterCursor || !filter.Matches(ev) {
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
	if len(s.events) == 0 {
		return 0, nil
	}
	return s.events[0].Cursor, nil
}

func (s *memStore) LatestCursor(_ context.Context) (int64, error) {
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
	if existing, ok := s.blobMeta[meta.BlobSHA256]; ok {
		return existing, true, nil
	}
	s.blobs[meta.BlobSHA256] = bytes.Clone(data)
	s.blobMeta[meta.BlobSHA256] = meta
	return meta, false, nil
}

func (s *memStore) GetBlob(_ context.Context, sha string) (io.ReadCloser, domain.BlobMeta, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	data, ok := s.blobs[sha]
	if !ok {
		return nil, domain.BlobMeta{}, domain.ErrNotFound
	}
	return io.NopCloser(bytes.NewReader(data)), s.blobMeta[sha], nil
}

func (s *memStore) GetBlobMeta(_ context.Context, sha string) (domain.BlobMeta, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	meta, ok := s.blobMeta[sha]
	if !ok {
		return domain.BlobMeta{}, domain.ErrNotFound
	}
	return meta, nil
}

func (s *memStore) DeleteBlob(_ context.Context, sha string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.blobs, sha)
	delete(s.blobMeta, sha)
	return nil
}

func (s *memStore) SavePlugin(_ context.Context, rec domain.PluginRecord) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.plugins[rec.PluginID] = rec
	return nil
}

func (s *memStore) GetPlugin(_ context.Context, pluginID string) (domain.PluginRecord, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	rec, ok := s.plugins[pluginID]
	if !ok {
		return domain.PluginRecord{}, domain.ErrNotFound
	}
	return rec, nil
}

func (s *memStore) DeletePlugin(_ context.Context, pluginID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.plugins, pluginID)
	return nil
}

func (s *memStore) ListPlugins(_ context.Context, filter storage.PluginFilter) ([]domain.PluginRecord, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var out []domain.PluginRecord
	for _, rec := range s.plugins {
		if filter.Kind != "" && rec.Kind != filter.Kind {
			continue
		}
		if filter.Enabled != nil && rec.Enabled != *filter.Enabled {
			continue
		}
		out = append(out, rec)
	}
	return out, nil
}

func (s *memStore) GetPluginKV(_ context.Context, pluginID, key string) (storage.PluginKVEntry, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	ns := s.pluginKV[pluginID]
	if ns == nil {
		return storage.PluginKVEntry{}, domain.ErrNotFound
	}
	entry, ok := ns[key]
	if !ok {
		return storage.PluginKVEntry{}, domain.ErrNotFound
	}
	return entry, nil
}

func (s *memStore) SetPluginKV(_ context.Context, pluginID, key, valueJSON string, now time.Time) (storage.PluginKVEntry, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.pluginKV[pluginID] == nil {
		s.pluginKV[pluginID] = make(map[string]storage.PluginKVEntry)
	}
	e := storage.PluginKVEntry{PluginID: pluginID, Key: key, ValueJSON: valueJSON, UpdatedAt: now}
	s.pluginKV[pluginID][key] = e
	return e, nil
}

func (s *memStore) DeletePluginKV(_ context.Context, pluginID, key string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.pluginKV[pluginID] != nil {
		delete(s.pluginKV[pluginID], key)
	}
	return nil
}

func (s *memStore) ListPluginKV(_ context.Context, pluginID, prefix string, limit int) ([]storage.PluginKVEntry, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var out []storage.PluginKVEntry
	for k, e := range s.pluginKV[pluginID] {
		if prefix != "" && !strings.HasPrefix(k, prefix) {
			continue
		}
		out = append(out, e)
		if limit > 0 && len(out) >= limit {
			break
		}
	}
	return out, nil
}

func (s *memStore) PurgePluginKV(_ context.Context, pluginID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.pluginKV, pluginID)
	return nil
}

func (s *memStore) GetConfig(_ context.Context, key string) (storage.ConfigRevision, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	hist := s.configs[key]
	if len(hist) == 0 {
		return storage.ConfigRevision{}, domain.ErrNotFound
	}
	return hist[len(hist)-1], nil
}

func (s *memStore) SetConfig(_ context.Context, key, valueJSON, updatedBy string, now time.Time) (storage.ConfigRevision, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	hist := s.configs[key]
	rev := storage.ConfigRevision{
		Key:       key,
		ValueJSON: valueJSON,
		Revision:  int64(len(hist) + 1),
		UpdatedBy: updatedBy,
		UpdatedAt: now,
	}
	s.configs[key] = append(hist, rev)
	return rev, nil
}

func (s *memStore) DeleteConfig(_ context.Context, key string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.configs, key)
	return nil
}

func (s *memStore) ListConfig(_ context.Context, prefix string) ([]storage.ConfigRevision, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var out []storage.ConfigRevision
	for k, hist := range s.configs {
		if len(hist) == 0 || (prefix != "" && !strings.HasPrefix(k, prefix)) {
			continue
		}
		out = append(out, hist[len(hist)-1])
	}
	return out, nil
}

func (s *memStore) ListConfigHistory(_ context.Context, key string, limit int) ([]storage.ConfigRevision, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	hist := slices.Clone(s.configs[key])
	if limit > 0 && len(hist) > limit {
		hist = hist[len(hist)-limit:]
	}
	return hist, nil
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

func (s *memStore) PruneExpiredIdempotency(_ context.Context, now time.Time) (int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var n int64
	for k, rec := range s.idem {
		if rec.IsExpired(now) {
			delete(s.idem, k)
			n++
		}
	}
	return n, nil
}

func (s *memStore) UpsertRemoteNode(_ context.Context, node domain.RemoteNodeInfo) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.nodes[node.NodeID] = node
	return nil
}

func (s *memStore) GetRemoteNode(_ context.Context, nodeID string) (domain.RemoteNodeInfo, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	n, ok := s.nodes[nodeID]
	if !ok {
		return domain.RemoteNodeInfo{}, domain.ErrNotFound
	}
	return n, nil
}

func (s *memStore) DeleteRemoteNode(_ context.Context, nodeID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.nodes, nodeID)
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

func (s *memStore) SaveAPIKey(_ context.Context, rec storage.APIKeyRecord) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.apiKeys[rec.KeyID] = rec
	return nil
}

func (s *memStore) GetAPIKey(_ context.Context, keyID string) (storage.APIKeyRecord, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	rec, ok := s.apiKeys[keyID]
	if !ok {
		return storage.APIKeyRecord{}, domain.ErrNotFound
	}
	return rec, nil
}

func (s *memStore) GetAPIKeyByHash(_ context.Context, keyHash string) (storage.APIKeyRecord, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, rec := range s.apiKeys {
		if rec.KeyHash == keyHash {
			return rec, nil
		}
	}
	return storage.APIKeyRecord{}, domain.ErrNotFound
}

func (s *memStore) DeleteAPIKey(_ context.Context, keyID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.apiKeys, keyID)
	return nil
}

func (s *memStore) ListAPIKeys(_ context.Context) ([]storage.APIKeyRecord, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]storage.APIKeyRecord, 0, len(s.apiKeys))
	for _, rec := range s.apiKeys {
		out = append(out, rec)
	}
	return out, nil
}

func (s *memStore) SaveSchedule(_ context.Context, rec storage.ScheduleRecord) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	rec.Extras = rec.Extras.Clone()
	s.schedules[rec.ScheduleID] = rec
	return nil
}

func (s *memStore) GetSchedule(_ context.Context, scheduleID string) (storage.ScheduleRecord, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	rec, ok := s.schedules[scheduleID]
	if !ok {
		return storage.ScheduleRecord{}, domain.ErrNotFound
	}
	rec.Extras = rec.Extras.Clone()
	return rec, nil
}

func (s *memStore) DeleteSchedule(_ context.Context, scheduleID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.schedules, scheduleID)
	return nil
}

func (s *memStore) ListSchedules(_ context.Context, accountID string) ([]storage.ScheduleRecord, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var out []storage.ScheduleRecord
	for _, rec := range s.schedules {
		if accountID != "" && rec.AccountID != accountID {
			continue
		}
		out = append(out, rec)
	}
	slices.SortFunc(out, func(a, b storage.ScheduleRecord) int { return strings.Compare(a.ScheduleID, b.ScheduleID) })
	return out, nil
}

func (s *memStore) ListDueSchedules(_ context.Context, now time.Time, limit int) ([]storage.ScheduleRecord, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var out []storage.ScheduleRecord
	for _, rec := range s.schedules {
		if rec.Status != "pending" && rec.Status != "scheduled" {
			continue
		}
		if !rec.RunAt.IsZero() && rec.RunAt.After(now) {
			continue
		}
		rec.Extras = rec.Extras.Clone()
		out = append(out, rec)
	}
	slices.SortFunc(out, func(a, b storage.ScheduleRecord) int { return strings.Compare(a.ScheduleID, b.ScheduleID) })
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

func (s *memStore) SaveDraft(_ context.Context, draft domain.ContentDraft) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.drafts[draft.AccountID+":"+draft.DraftID] = draft
	return nil
}

func (s *memStore) GetDraft(_ context.Context, accountID, draftID string) (domain.ContentDraft, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	d, ok := s.drafts[accountID+":"+draftID]
	if !ok {
		return domain.ContentDraft{}, domain.ErrNotFound
	}
	return d, nil
}

func (s *memStore) DeleteDraft(_ context.Context, accountID, draftID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.drafts, accountID+":"+draftID)
	return nil
}

func (s *memStore) ListDrafts(_ context.Context, accountID string) ([]domain.ContentDraft, error) {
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

func (s *memStore) PutRecord(_ context.Context, namespace, id, payloadJSON string, now time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.records[namespace] == nil {
		s.records[namespace] = make(map[string]storage.RecordEntry)
	}
	s.records[namespace][id] = storage.RecordEntry{Namespace: namespace, ID: id, PayloadJSON: payloadJSON, UpdatedAt: now}
	return nil
}

func (s *memStore) GetRecord(_ context.Context, namespace, id string) (storage.RecordEntry, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.records[namespace] == nil {
		return storage.RecordEntry{}, domain.ErrNotFound
	}
	e, ok := s.records[namespace][id]
	if !ok {
		return storage.RecordEntry{}, domain.ErrNotFound
	}
	return e, nil
}

func (s *memStore) DeleteRecord(_ context.Context, namespace, id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.records[namespace] != nil {
		delete(s.records[namespace], id)
	}
	return nil
}

func (s *memStore) ListRecords(_ context.Context, namespace, prefix string, limit int) ([]storage.RecordEntry, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var out []storage.RecordEntry
	for k, e := range s.records[namespace] {
		if prefix != "" && !strings.HasPrefix(k, prefix) {
			continue
		}
		out = append(out, e)
		if limit > 0 && len(out) >= limit {
			break
		}
	}
	return out, nil
}

func (s *memStore) Ping(_ context.Context) error { return nil }
func (s *memStore) Close() error                 { return nil }

var _ storage.Store = (*memStore)(nil)

// fakeFactory / fakeDriver implementing MessagingPort and PublishingPort.
type fakeFactory struct {
	mu      sync.Mutex
	drivers map[string]*fakeDriver
	onSend  func(ctx context.Context, accountID string, msg domain.Message)
}

func newFakeFactory() *fakeFactory {
	return &fakeFactory{drivers: make(map[string]*fakeDriver)}
}

func (f *fakeFactory) Descriptor() provider.ProviderDescriptor {
	return provider.ProviderDescriptor{
		Type:        "mock.memory",
		Platform:    "mock",
		DisplayName: "Mock Provider",
		StaticCaps: capability.NewSet(
			capability.MessagingSend,
			capability.MessagingReply,
			capability.MessagingHistory,
			capability.PublishText,
			capability.PublishArticleHTML,
		),
	}
}

func (f *fakeFactory) NewDriver(_ context.Context, cfg provider.AccountConfig, host provider.HostServices) (provider.AccountDriver, error) {
	d := &fakeDriver{
		desc:      f.Descriptor(),
		accountID: cfg.AccountID,
		platform:  cfg.Platform,
		host:      host,
		eventsCh:  make(chan domain.EventEnvelope, 16),
		factory:   f,
	}
	f.mu.Lock()
	f.drivers[cfg.AccountID] = d
	f.mu.Unlock()
	return d, nil
}

func (f *fakeFactory) driver(accountID string) *fakeDriver {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.drivers[accountID]
}

type fakeDriver struct {
	desc      provider.ProviderDescriptor
	accountID string
	platform  string
	host      provider.HostServices
	eventsCh  chan domain.EventEnvelope
	factory   *fakeFactory

	mu        sync.Mutex
	sent      []domain.Message
	replies   []provider.ReplyMessageRequest
	published []domain.Publication
	seq       int
}

func (d *fakeDriver) Descriptor() provider.ProviderDescriptor { return d.desc }
func (d *fakeDriver) Start(_ context.Context) error           { return nil }
func (d *fakeDriver) Stop(_ context.Context) error            { return nil }
func (d *fakeDriver) Health(_ context.Context) provider.HealthReport {
	return provider.HealthReport{Status: domain.AccountStatusOnline}
}
func (d *fakeDriver) ResolveCapabilities(_ context.Context) capability.Report {
	return capability.NewReport(d.desc.StaticCaps.Slice()...)
}
func (d *fakeDriver) Events() <-chan domain.EventEnvelope { return d.eventsCh }

func (d *fakeDriver) SendMessage(ctx context.Context, req provider.SendMessageRequest) (domain.Message, error) {
	d.mu.Lock()
	d.seq++
	msg := domain.Message{
		MessageID:  fmt.Sprintf("msg-%s-%d", d.accountID, d.seq),
		AccountID:  d.accountID,
		Platform:   d.platform,
		TargetID:   req.TargetID,
		TargetKind: req.TargetKind,
		Kind:       req.Kind,
		Text:       req.Text,
		Media:      slices.Clone(req.Media),
		IsOutgoing: true,
		Timestamp:  d.host.Now(),
	}
	d.sent = append(d.sent, msg)
	d.mu.Unlock()

	if d.factory != nil && d.factory.onSend != nil {
		d.factory.onSend(ctx, d.accountID, msg)
	}
	return msg, nil
}

func (d *fakeDriver) ReplyMessage(ctx context.Context, req provider.ReplyMessageRequest) (domain.Message, error) {
	d.mu.Lock()
	d.seq++
	d.replies = append(d.replies, req)
	msg := domain.Message{
		MessageID:        fmt.Sprintf("reply-%s-%d", d.accountID, d.seq),
		AccountID:        d.accountID,
		Platform:         d.platform,
		TargetID:         req.TargetID,
		TargetKind:       req.TargetKind,
		ReplyToMessageID: req.ReplyToMessageID,
		Kind:             req.Kind,
		Text:             req.Text,
		IsOutgoing:       true,
		Timestamp:        d.host.Now(),
	}
	d.sent = append(d.sent, msg)
	d.mu.Unlock()

	if d.factory != nil && d.factory.onSend != nil {
		d.factory.onSend(ctx, d.accountID, msg)
	}
	return msg, nil
}

func (d *fakeDriver) RecallMessage(context.Context, provider.RecallMessageRequest) error {
	return domain.ErrUnsupportedCapability
}
func (d *fakeDriver) EditMessage(context.Context, provider.EditMessageRequest) (domain.Message, error) {
	return domain.Message{}, domain.ErrUnsupportedCapability
}
func (d *fakeDriver) ForwardMessage(context.Context, provider.ForwardMessageRequest) ([]domain.Message, error) {
	return nil, domain.ErrUnsupportedCapability
}
func (d *fakeDriver) ListMessages(context.Context, provider.ListMessagesRequest) (provider.ListMessagesResult, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return provider.ListMessagesResult{Messages: slices.Clone(d.sent)}, nil
}
func (d *fakeDriver) MarkRead(context.Context, provider.MarkReadRequest) error {
	return domain.ErrUnsupportedCapability
}

func (d *fakeDriver) PublishContent(_ context.Context, req provider.PublishContentRequest) (domain.Publication, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.seq++
	pub := domain.Publication{
		PublicationID: fmt.Sprintf("pub-%s-%d", d.accountID, d.seq),
		AccountID:     d.accountID,
		Platform:      d.platform,
		Kind:          req.Kind,
		Status:        domain.PublishStatusPublished,
		Title:         req.Title,
		Body:          req.Body,
		Tags:          slices.Clone(req.Tags),
		PublishedAt:   d.host.Now(),
	}
	d.published = append(d.published, pub)
	return pub, nil
}
func (d *fakeDriver) SaveDraft(context.Context, provider.SaveDraftRequest) (domain.ContentDraft, error) {
	return domain.ContentDraft{}, domain.ErrUnsupportedCapability
}
func (d *fakeDriver) SchedulePublish(context.Context, provider.SchedulePublishRequest) (domain.Publication, error) {
	return domain.Publication{}, domain.ErrUnsupportedCapability
}
func (d *fakeDriver) GetPublishStatus(context.Context, string) (domain.Publication, error) {
	return domain.Publication{}, domain.ErrUnsupportedCapability
}
func (d *fakeDriver) DeletePublication(context.Context, provider.DeletePublicationRequest) error {
	return domain.ErrUnsupportedCapability
}

func (d *fakeDriver) sentSnapshot() []domain.Message {
	d.mu.Lock()
	defer d.mu.Unlock()
	return slices.Clone(d.sent)
}

func (d *fakeDriver) repliesSnapshot() []provider.ReplyMessageRequest {
	d.mu.Lock()
	defer d.mu.Unlock()
	return slices.Clone(d.replies)
}

func (d *fakeDriver) publishedSnapshot() []domain.Publication {
	d.mu.Lock()
	defer d.mu.Unlock()
	return slices.Clone(d.published)
}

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
func (c *fakeClock) Advance(d time.Duration) time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
	return c.now
}

type testEnv struct {
	store   *memStore
	clock   *fakeClock
	sched   *scheduler.CoreScheduler
	factory *fakeFactory
	eng     *engine.Engine
	reg     *builtin.Registry
}

func newTestEnv(t *testing.T) *testEnv {
	t.Helper()
	store := newMemStore()
	clock := newFakeClock(time.Date(2026, 12, 24, 10, 0, 0, 0, time.UTC))
	sched := scheduler.NewCoreScheduler(scheduler.WithClock(clock.Now))
	eng, err := engine.New(engine.Options{
		Store:     store,
		Scheduler: sched,
		Now:       clock.Now,
	})
	if err != nil {
		t.Fatalf("engine.New: %v", err)
	}
	t.Cleanup(func() { _ = eng.Shutdown(context.Background()) })

	fac := newFakeFactory()
	if _, err := eng.RegisterProvider(nil, fac); err != nil {
		t.Fatalf("RegisterProvider: %v", err)
	}
	reg, err := builtin.DefaultRegistry(eng.RootScope().Child("builtin"), eng)
	if err != nil {
		t.Fatalf("DefaultRegistry: %v", err)
	}
	return &testEnv{
		store:   store,
		clock:   clock,
		sched:   sched,
		factory: fac,
		eng:     eng,
		reg:     reg,
	}
}

func (e *testEnv) createStartedAccount(t *testing.T, id string, writeEnabled bool) {
	t.Helper()
	ctx := context.Background()
	if _, err := e.eng.CreateAccount(ctx, engine.CreateAccountRequest{
		AccountID:    id,
		ProviderID:   "mock.memory",
		DisplayName:  "Account " + id,
		WriteEnabled: writeEnabled,
	}); err != nil {
		t.Fatalf("CreateAccount(%s): %v", id, err)
	}
	if _, err := e.eng.StartAccount(ctx, id); err != nil {
		t.Fatalf("StartAccount(%s): %v", id, err)
	}
}

// -----------------------------------------------------------------------------
// 1. Registry lifecycle tests
// -----------------------------------------------------------------------------

func TestRegistryLifecycleAndScopeDisposal(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)

	states := env.reg.List()
	if len(states) != 5 {
		t.Fatalf("expected 5 default built-in plugins, got %d", len(states))
	}
	for _, st := range states {
		if st.Enabled {
			t.Errorf("expected plugin %q disabled initially", st.ID)
		}
		if len(st.ConfigSchema) == 0 || !json.Valid(st.ConfigSchema) {
			t.Errorf("plugin %q has invalid ConfigSchema: %s", st.ID, string(st.ConfigSchema))
		}
	}

	// Duplicate registration must fail with ErrAlreadyExists.
	if err := env.reg.Register(builtin.NewRiskGuardPlugin()); !errors.Is(err, domain.ErrAlreadyExists) {
		t.Fatalf("expected ErrAlreadyExists for duplicate registration, got %v", err)
	}

	// Enable with invalid config must fail and leave plugin disabled with LastError.
	if err := env.reg.Enable(builtin.RiskGuardID, map[string]any{"threshold": -5}); !errors.Is(err, domain.ErrInvalidArgument) {
		t.Fatalf("expected ErrInvalidArgument for negative threshold, got %v", err)
	}
	if env.reg.IsEnabled(builtin.RiskGuardID) {
		t.Fatalf("plugin must remain disabled after Mount error")
	}

	// Enable validly, verify PluginRecords & IsEnabled, then Disable cleanly.
	if err := env.reg.Enable(builtin.ComplianceFilterID, map[string]any{
		"blocked_keywords": []string{"secret"},
	}); err != nil {
		t.Fatalf("Enable compliance_filter: %v", err)
	}
	if !env.reg.IsEnabled(builtin.ComplianceFilterID) {
		t.Fatalf("expected compliance_filter enabled")
	}
	recs := env.reg.PluginRecords()
	foundEnabled := false
	for _, r := range recs {
		if r.PluginID == builtin.ComplianceFilterID && r.Kind == domain.PluginKindBuiltin && r.Enabled {
			foundEnabled = true
		}
	}
	if !foundEnabled {
		t.Fatalf("expected compliance_filter enabled in PluginRecords: %+v", recs)
	}

	if err := env.reg.Disable(builtin.ComplianceFilterID); err != nil {
		t.Fatalf("Disable compliance_filter: %v", err)
	}
	if env.reg.IsEnabled(builtin.ComplianceFilterID) {
		t.Fatalf("expected compliance_filter disabled after Disable")
	}
	// Unknown plugin operations return ErrNotFound.
	if err := env.reg.Disable("builtin.unknown"); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("expected ErrNotFound, got %v", err)
	}

	// Parent scope close cascades to all enabled plugins.
	parent := scope.NewRoot("custom-parent")
	customReg, err := builtin.DefaultRegistry(parent, env.eng)
	if err != nil {
		t.Fatalf("DefaultRegistry: %v", err)
	}
	if err := customReg.Enable(builtin.RiskGuardID, nil); err != nil {
		t.Fatalf("Enable: %v", err)
	}
	parent.Close()
	if customReg.IsEnabled(builtin.RiskGuardID) {
		t.Fatalf("expected plugin disabled once parent scope closes")
	}
}

// -----------------------------------------------------------------------------
// 2. RiskGuardPlugin tests
// -----------------------------------------------------------------------------

func TestRiskGuardPluginTriggersCooldownAndRecovers(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	env.createStartedAccount(t, "acc-1", true)

	if err := env.reg.Enable(builtin.RiskGuardID, map[string]any{
		"threshold":          2,
		"window":             "1m",
		"cooldown":           "2m",
		"backoff_multiplier": 2.0,
		"max_cooldown":       "10m",
	}); err != nil {
		t.Fatalf("Enable risk_guard: %v", err)
	}

	ctx := context.Background()

	// 1st rate-limit event (below threshold 2) -> no cooldown yet.
	if _, err := env.eng.IngestEvent(ctx, domain.EventEnvelope{
		Topic:       engine.TopicSystem.Name(),
		AccountID:   "acc-1",
		PayloadJSON: `{"status_code":429,"error":"rate_limited"}`,
	}); err != nil {
		t.Fatalf("IngestEvent 1: %v", err)
	}
	acc, _ := env.eng.GetAccount(ctx, "acc-1")
	if acc.Cooldown != 0 {
		t.Fatalf("expected cooldown=0 below threshold, got %v", acc.Cooldown)
	}

	// 2nd upstream error within window -> crosses threshold, sets 2m cooldown immediately.
	if err := event.Emit(ctx, env.eng.EventBus(), builtin.TopicRiskSignal, builtin.RiskSignal{
		AccountID: "acc-1",
		Err:       domain.WrapError(domain.ErrUpstreamTemporary, "upstream 503"),
	}); err != nil {
		t.Fatalf("Emit RiskSignal: %v", err)
	}

	acc, _ = env.eng.GetAccount(ctx, "acc-1")
	if acc.Cooldown != 2*time.Minute {
		t.Fatalf("expected cooldown=2m, got %v", acc.Cooldown)
	}

	// Outbound write must immediately fail with ErrCooldownActive.
	_, err := env.eng.SendMessage(ctx, "acc-1", provider.SendMessageRequest{
		TargetID: "room-1",
		Kind:     domain.MessageKindText,
		Text:     "blocked during risk cooldown",
	})
	if !errors.Is(err, domain.ErrCooldownActive) {
		t.Fatalf("expected ErrCooldownActive, got %v", err)
	}

	// Advance past cooldown -> write succeeds.
	env.clock.Advance(3 * time.Minute)
	if _, err := env.eng.SendMessage(ctx, "acc-1", provider.SendMessageRequest{
		TargetID: "room-1",
		Kind:     domain.MessageKindText,
		Text:     "recovered",
	}); err != nil {
		t.Fatalf("SendMessage after cooldown expiry failed: %v", err)
	}

	// Trigger again via AccountStatus degraded event (2 hits -> backoff 2x => 4m).
	env.clock.Advance(3 * time.Minute)
	for range 2 {
		_, _ = env.eng.IngestEvent(ctx, domain.EventEnvelope{
			Topic:     engine.TopicAccountStatus.Name(),
			AccountID: "acc-1",
			Account: &domain.Account{
				AccountID:     "acc-1",
				Status:        domain.AccountStatusDegraded,
				StatusMessage: "HTTP 429 Too Many Requests",
			},
		})
	}
	acc, _ = env.eng.GetAccount(ctx, "acc-1")
	if acc.Cooldown != 4*time.Minute {
		t.Fatalf("expected escalated cooldown=4m, got %v", acc.Cooldown)
	}

	// Disable RiskGuardPlugin -> further errors no longer adjust cooldown.
	if err := env.reg.Disable(builtin.RiskGuardID); err != nil {
		t.Fatalf("Disable risk_guard: %v", err)
	}
	if _, err := env.eng.SetCooldown(ctx, "acc-1", 0); err != nil {
		t.Fatalf("SetCooldown 0: %v", err)
	}
	for range 3 {
		_ = event.Emit(ctx, env.eng.EventBus(), builtin.TopicRiskSignal, builtin.RiskSignal{
			AccountID: "acc-1",
			Err:       domain.ErrRateLimited,
		})
	}
	acc, _ = env.eng.GetAccount(ctx, "acc-1")
	if acc.Cooldown != 0 {
		t.Fatalf("expected cooldown to remain 0 after plugin disabled, got %v", acc.Cooldown)
	}
}

// -----------------------------------------------------------------------------
// 3. ComplianceFilterPlugin tests
// -----------------------------------------------------------------------------

func TestComplianceFilterPluginBlocksAndWatermarks(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	env.createStartedAccount(t, "acc-1", true)

	if err := env.reg.Enable(builtin.ComplianceFilterID, map[string]any{
		"blocked_keywords": []string{"confidential", "banword"},
		"message_suffix":   " [AI]",
		"publish_suffix":   "\n-- Posted via Society",
	}); err != nil {
		t.Fatalf("Enable compliance_filter: %v", err)
	}

	ctx := context.Background()

	// Blocked keyword on SendMessage -> ErrPermissionDenied.
	_, err := env.eng.SendMessage(ctx, "acc-1", provider.SendMessageRequest{
		TargetID: "user-1",
		Kind:     domain.MessageKindText,
		Text:     "Here is CONFIDENTIAL info",
	})
	if !errors.Is(err, domain.ErrPermissionDenied) {
		t.Fatalf("expected ErrPermissionDenied on blocked message, got %v", err)
	}

	// Clean message gets watermark suffix appended.
	msg, err := env.eng.SendMessage(ctx, "acc-1", provider.SendMessageRequest{
		TargetID: "user-1",
		Kind:     domain.MessageKindText,
		Text:     "Hello world",
	})
	if err != nil {
		t.Fatalf("SendMessage clean: %v", err)
	}
	if msg.Text != "Hello world [AI]" {
		t.Fatalf("expected watermarked text, got %q", msg.Text)
	}

	// Blocked keyword in PublishContent title -> ErrPermissionDenied.
	_, err = env.eng.PublishContent(ctx, "acc-1", provider.PublishContentRequest{
		Kind:  domain.ContentKindPost,
		Title: "Contains BanWord here",
		Body:  "Normal body",
	})
	if !errors.Is(err, domain.ErrPermissionDenied) {
		t.Fatalf("expected ErrPermissionDenied on blocked publication, got %v", err)
	}

	// Clean publication gets publish_suffix appended idempotently.
	pub, err := env.eng.PublishContent(ctx, "acc-1", provider.PublishContentRequest{
		Kind:  domain.ContentKindPost,
		Title: "Release Notes",
		Body:  "Society v2 is live!",
	})
	if err != nil {
		t.Fatalf("PublishContent clean: %v", err)
	}
	if pub.Body != "Society v2 is live!\n-- Posted via Society" {
		t.Fatalf("expected watermarked body, got %q", pub.Body)
	}

	// Disable plugin -> hooks cleanly unmounted via Scope.
	if err := env.reg.Disable(builtin.ComplianceFilterID); err != nil {
		t.Fatalf("Disable compliance_filter: %v", err)
	}
	msg2, err := env.eng.SendMessage(ctx, "acc-1", provider.SendMessageRequest{
		TargetID: "user-1",
		Kind:     domain.MessageKindText,
		Text:     "confidential allowed now",
	})
	if err != nil {
		t.Fatalf("expected message allowed after disable, got %v", err)
	}
	if msg2.Text != "confidential allowed now" {
		t.Fatalf("expected no watermark after disable, got %q", msg2.Text)
	}
}

// -----------------------------------------------------------------------------
// 4. KeywordAutoReplyPlugin tests (including loop prevention)
// -----------------------------------------------------------------------------

func TestKeywordAutoReplyPluginAndLoopPrevention(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	env.createStartedAccount(t, "acc-1", true)

	// Simulate an adversarial driver that echoes every outbound reply back into
	// IngestEvent as an inbound message carrying the caller ctx to verify
	// event.WithPluginOrigin loop prevention!
	var echoCount atomic.Int32
	env.factory.onSend = func(ctx context.Context, accountID string, msg domain.Message) {
		if echoCount.Add(1) > 10 {
			return
		}
		echoed := msg
		echoed.IsOutgoing = false
		echoed.MessageID = "echo-" + msg.MessageID
		_, _ = env.eng.IngestEvent(ctx, domain.EventEnvelope{
			Topic:     engine.TopicInboundMessage.Name(),
			AccountID: accountID,
			Platform:  "mock",
			TargetID:  msg.TargetID,
			Message:   &echoed,
		})
	}

	if err := env.reg.Enable(builtin.KeywordAutoReplyID, map[string]any{
		"rules": []map[string]any{
			{
				"prefix": "/help",
				"reply":  "Hi {{sender}}, try /help anytime!",
			},
			{
				"keyword": "ping",
				"match":   "exact",
				"reply":   "pong",
			},
		},
	}); err != nil {
		t.Fatalf("Enable keyword_autoreply: %v", err)
	}

	ctx := context.Background()
	if _, err := env.eng.IngestEvent(ctx, domain.EventEnvelope{
		AccountID: "acc-1",
		Platform:  "mock",
		TargetID:  "room-1",
		Message: &domain.Message{
			MessageID:  "in-1",
			AccountID:  "acc-1",
			TargetID:   "room-1",
			TargetKind: domain.TargetKindRoom,
			SenderID:   "u-alice",
			SenderName: "Alice",
			Kind:       domain.MessageKindText,
			Text:       "/help please",
		},
	}); err != nil {
		t.Fatalf("IngestEvent: %v", err)
	}

	drv := env.factory.driver("acc-1")
	replies := drv.repliesSnapshot()
	if len(replies) != 1 {
		t.Fatalf("expected exactly 1 reply (no echo loop!), got %d: %+v", len(replies), replies)
	}
	if replies[0].Text != "Hi Alice, try /help anytime!" || replies[0].ReplyToMessageID != "in-1" {
		t.Fatalf("unexpected reply: %+v", replies[0])
	}

	// Exact match rule works, non-matching ignored.
	_, _ = env.eng.IngestEvent(ctx, domain.EventEnvelope{
		AccountID: "acc-1",
		Platform:  "mock",
		TargetID:  "room-1",
		Message: &domain.Message{
			MessageID: "in-2",
			AccountID: "acc-1",
			TargetID:  "room-1",
			Kind:      domain.MessageKindText,
			Text:      "PING",
		},
	})
	replies = drv.repliesSnapshot()
	if len(replies) != 2 || replies[1].Text != "pong" {
		t.Fatalf("expected second reply 'pong', got %+v", replies)
	}

	// Disable -> no more auto-replies.
	if err := env.reg.Disable(builtin.KeywordAutoReplyID); err != nil {
		t.Fatalf("Disable keyword_autoreply: %v", err)
	}
	_, _ = env.eng.IngestEvent(ctx, domain.EventEnvelope{
		AccountID: "acc-1",
		Platform:  "mock",
		TargetID:  "room-1",
		Message: &domain.Message{
			MessageID: "in-3",
			AccountID: "acc-1",
			TargetID:  "room-1",
			Kind:      domain.MessageKindText,
			Text:      "ping",
		},
	})
	if len(drv.repliesSnapshot()) != 2 {
		t.Fatalf("expected no reply after disable, got %d", len(drv.repliesSnapshot()))
	}
}

// -----------------------------------------------------------------------------
// 5. CrossPlatformRelayPlugin tests (including bidirectional bounce protection)
// -----------------------------------------------------------------------------

func TestCrossPlatformRelayPluginAndReentrancyGuard(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	env.createStartedAccount(t, "acc-a", true)
	env.createStartedAccount(t, "acc-b", true)

	// Simulate bidirectional echo: sending to acc-b re-emits inbound on acc-b
	// carrying ctx (which holds plugin origin chain) to verify ReentrancyGuard
	// prevents A -> B -> A infinite bounce!
	var totalEchoes atomic.Int32
	env.factory.onSend = func(ctx context.Context, accountID string, msg domain.Message) {
		if totalEchoes.Add(1) > 10 {
			return
		}
		inbound := msg
		inbound.IsOutgoing = false
		inbound.MessageID = "relayed-" + msg.MessageID
		_, _ = env.eng.IngestEvent(ctx, domain.EventEnvelope{
			Topic:     engine.TopicInboundMessage.Name(),
			AccountID: accountID,
			Platform:  "mock",
			TargetID:  msg.TargetID,
			Message:   &inbound,
		})
	}

	if err := env.reg.Enable(builtin.CrossPlatformRelayID, map[string]any{
		"routes": []map[string]any{
			{
				"source_account_id": "acc-a",
				"source_target_id":  "room-a",
				"dest_account_id":   "acc-b",
				"dest_target_id":    "room-b",
				"dest_target_kind":  "room",
				"keywords":          []string{"alert"},
				"prefix_template":   "[{{platform}}/{{sender}}] ",
			},
			{
				"source_account_id": "acc-b",
				"source_target_id":  "room-b",
				"dest_account_id":   "acc-a",
				"dest_target_id":    "room-a",
				"dest_target_kind":  "room",
			},
		},
	}); err != nil {
		t.Fatalf("Enable cross_relay: %v", err)
	}

	ctx := context.Background()

	// Non-matching keyword must not relay.
	_, _ = env.eng.IngestEvent(ctx, domain.EventEnvelope{
		AccountID: "acc-a",
		Platform:  "telegram",
		TargetID:  "room-a",
		Message: &domain.Message{
			MessageID:  "m-ignore",
			AccountID:  "acc-a",
			TargetID:   "room-a",
			SenderName: "Bob",
			Kind:       domain.MessageKindText,
			Text:       "just chatting",
		},
	})
	if len(env.factory.driver("acc-b").sentSnapshot()) != 0 {
		t.Fatalf("expected non-matching message not to relay")
	}

	// Matching message relays A -> B once and does NOT bounce back B -> A!
	_, _ = env.eng.IngestEvent(ctx, domain.EventEnvelope{
		AccountID: "acc-a",
		Platform:  "telegram",
		TargetID:  "room-a",
		Message: &domain.Message{
			MessageID:  "m-alert",
			AccountID:  "acc-a",
			TargetID:   "room-a",
			SenderName: "Bob",
			Kind:       domain.MessageKindText,
			Text:       "ALERT: server hot",
		},
	})

	sentB := env.factory.driver("acc-b").sentSnapshot()
	sentA := env.factory.driver("acc-a").sentSnapshot()
	if len(sentB) != 1 {
		t.Fatalf("expected exactly 1 relayed message on acc-b, got %d: %+v", len(sentB), sentB)
	}
	if sentB[0].TargetID != "room-b" || sentB[0].Text != "[telegram/Bob] ALERT: server hot" {
		t.Fatalf("unexpected relayed message on acc-b: %+v", sentB[0])
	}
	if len(sentA) != 0 {
		t.Fatalf("expected 0 bounced messages back on acc-a, got %d", len(sentA))
	}
}

// -----------------------------------------------------------------------------
// 6. ScheduleDispatcherPlugin tests (deterministic CoreScheduler.Tick)
// -----------------------------------------------------------------------------

func TestScheduleDispatcherPluginPublishesDueAndMarksFailures(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	env.createStartedAccount(t, "acc-pub", true)
	env.createStartedAccount(t, "acc-ro", false)

	if err := env.reg.Enable(builtin.ScheduleDispatcherID, map[string]any{
		"cron_spec":  "@every 1m",
		"batch_size": 10,
	}); err != nil {
		t.Fatalf("Enable schedule_dispatcher: %v", err)
	}

	ctx := context.Background()
	now := env.clock.Now()

	payloadOK, _ := json.Marshal(provider.PublishContentRequest{
		Kind:  domain.ContentKindPost,
		Title: "Morning Post",
		Body:  "Scheduled content body",
		Tags:  []string{"launch"},
	})
	payloadRO, _ := json.Marshal(provider.PublishContentRequest{
		Kind: domain.ContentKindPost,
		Body: "Will fail because read-only",
	})

	// 1. Due schedule on writable account -> should publish.
	if err := env.store.SaveSchedule(ctx, storage.ScheduleRecord{
		ScheduleID:  "sched-1",
		AccountID:   "acc-pub",
		Kind:        "publish",
		RunAt:       now.Add(30 * time.Second),
		PayloadJSON: string(payloadOK),
		Status:      "pending",
		CreatedAt:   now,
	}); err != nil {
		t.Fatalf("SaveSchedule sched-1: %v", err)
	}

	// 2. Due schedule on read-only account -> should fail cleanly.
	if err := env.store.SaveSchedule(ctx, storage.ScheduleRecord{
		ScheduleID:  "sched-2",
		AccountID:   "acc-ro",
		Kind:        "publish",
		RunAt:       now.Add(30 * time.Second),
		PayloadJSON: string(payloadRO),
		Status:      "pending",
		CreatedAt:   now,
	}); err != nil {
		t.Fatalf("SaveSchedule sched-2: %v", err)
	}

	// 3. Future schedule not yet due -> must remain pending.
	if err := env.store.SaveSchedule(ctx, storage.ScheduleRecord{
		ScheduleID:  "sched-3",
		AccountID:   "acc-pub",
		Kind:        "publish",
		RunAt:       now.Add(10 * time.Minute),
		PayloadJSON: string(payloadOK),
		Status:      "pending",
		CreatedAt:   now,
	}); err != nil {
		t.Fatalf("SaveSchedule sched-3: %v", err)
	}

	// Advance clock 1m and tick scheduler deterministically.
	env.clock.Advance(1 * time.Minute)
	fired := env.sched.Tick(ctx, env.clock.Now())
	if fired != 1 {
		t.Fatalf("expected 1 cron job fired, got %d", fired)
	}
	env.sched.WaitJobs()

	// Verify sched-1 is published with publication_id stored.
	rec1, err := env.store.GetSchedule(ctx, "sched-1")
	if err != nil {
		t.Fatalf("GetSchedule sched-1: %v", err)
	}
	if rec1.Status != "published" || rec1.LastError != "" {
		t.Fatalf("expected sched-1 published, got %+v", rec1)
	}
	if pubID, ok := rec1.Extras.GetString("builtin.publication_id"); !ok || pubID == "" {
		t.Fatalf("expected builtin.publication_id in sched-1 extras, got %+v", rec1.Extras)
	}

	pubs := env.factory.driver("acc-pub").publishedSnapshot()
	if len(pubs) != 1 || pubs[0].Title != "Morning Post" {
		t.Fatalf("expected 1 publication dispatched, got %+v", pubs)
	}

	// Verify sched-2 is marked failed with LastError explaining write disabled.
	rec2, err := env.store.GetSchedule(ctx, "sched-2")
	if err != nil {
		t.Fatalf("GetSchedule sched-2: %v", err)
	}
	if rec2.Status != "failed" || rec2.LastError == "" {
		t.Fatalf("expected sched-2 failed with LastError, got %+v", rec2)
	}

	// Verify sched-3 is still pending.
	rec3, err := env.store.GetSchedule(ctx, "sched-3")
	if err != nil {
		t.Fatalf("GetSchedule sched-3: %v", err)
	}
	if rec3.Status != "pending" {
		t.Fatalf("expected future sched-3 to remain pending, got %q", rec3.Status)
	}

	// Disable plugin -> cron job disposed via Scope so advancing past sched-3 does NOT fire.
	if err := env.reg.Disable(builtin.ScheduleDispatcherID); err != nil {
		t.Fatalf("Disable schedule_dispatcher: %v", err)
	}
	env.clock.Advance(15 * time.Minute)
	if firedAfter := env.sched.Tick(ctx, env.clock.Now()); firedAfter != 0 {
		t.Fatalf("expected 0 cron jobs after disable, got %d", firedAfter)
	}
	rec3, _ = env.store.GetSchedule(ctx, "sched-3")
	if rec3.Status != "pending" {
		t.Fatalf("expected sched-3 untouched after disable, got %q", rec3.Status)
	}
}

// -----------------------------------------------------------------------------
// 7. Concurrent -race stress test on Registry + Plugins
// -----------------------------------------------------------------------------

func TestBuiltinConcurrencyRaceSafe(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	env.createStartedAccount(t, "acc-race", true)

	if err := env.reg.Enable(builtin.ComplianceFilterID, map[string]any{
		"blocked_keywords": []string{"forbidden"},
		"suffix":           " [ok]",
	}); err != nil {
		t.Fatalf("Enable compliance_filter: %v", err)
	}
	if err := env.reg.Enable(builtin.RiskGuardID, map[string]any{
		"threshold": 100,
		"cooldown":  "1s",
	}); err != nil {
		t.Fatalf("Enable risk_guard: %v", err)
	}

	var wg sync.WaitGroup
	ctx := context.Background()
	for i := range 8 {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			for j := range 5 {
				_ = env.reg.List()
				_, _ = env.eng.SendMessage(ctx, "acc-race", provider.SendMessageRequest{
					TargetID: "room-1",
					Kind:     domain.MessageKindText,
					Text:     fmt.Sprintf("msg-%d-%d", idx, j),
				})
				_ = event.Emit(ctx, env.eng.EventBus(), builtin.TopicRiskSignal, builtin.RiskSignal{
					AccountID: "acc-race",
					Err:       domain.ErrRateLimited,
				})
			}
		}(i)
	}
	wg.Wait()
	_ = maps.Clone(map[string]any{})
}

func TestRegistryPersistenceAndSyncFromStore(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	env := newTestEnv(t)

	// Enable RiskGuard with custom config and verify persisted to ConfigStore.
	cfg := map[string]any{"threshold": float64(5), "cooldown": "30s"}
	if err := env.reg.Enable(builtin.RiskGuardID, cfg); err != nil {
		t.Fatalf("Enable risk_guard: %v", err)
	}

	// Disable and re-enable with nil config -> saved config MUST be preserved.
	if err := env.reg.Disable(builtin.RiskGuardID); err != nil {
		t.Fatalf("Disable risk_guard: %v", err)
	}
	if err := env.reg.Enable(builtin.RiskGuardID, nil); err != nil {
		t.Fatalf("Re-enable risk_guard: %v", err)
	}
	st, ok := env.reg.State(builtin.RiskGuardID)
	if !ok || !st.Enabled || st.Config["cooldown"] != "30s" {
		t.Fatalf("expected preserved config after nil re-enable, got %+v ok=%v", st, ok)
	}

	// Configure a disabled plugin -> persists config without enabling.
	compCfg := map[string]any{"blocked_keywords": []any{"secret-word"}, "suffix": " [filtered]"}
	if err := env.reg.Configure(builtin.ComplianceFilterID, compCfg); err != nil {
		t.Fatalf("Configure compliance_filter: %v", err)
	}
	if env.reg.IsEnabled(builtin.ComplianceFilterID) {
		t.Fatal("Configure on disabled plugin must keep it disabled")
	}

	// Simulate restart with a brand-new Registry sharing the same ConfigStore.
	env.reg.Close()
	restarted, err := builtin.DefaultRegistry(env.eng.RootScope().Child("restarted"), env.eng)
	if err != nil {
		t.Fatalf("DefaultRegistry(restarted): %v", err)
	}
	defer restarted.Close()
	if err := restarted.SyncFromStore(ctx); err != nil {
		t.Fatalf("SyncFromStore: %v", err)
	}
	rgState, _ := restarted.State(builtin.RiskGuardID)
	if !rgState.Enabled || rgState.Config["cooldown"] != "30s" {
		t.Fatalf("expected RiskGuard restored enabled with cooldown=30s, got %+v", rgState)
	}
	cfState, _ := restarted.State(builtin.ComplianceFilterID)
	if cfState.Enabled || cfState.Config["suffix"] != " [filtered]" {
		t.Fatalf("expected ComplianceFilter restored disabled with suffix, got %+v", cfState)
	}
}
