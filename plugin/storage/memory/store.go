package memory

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/eslizn/society/core/domain"
	"github.com/eslizn/society/core/seam/storage"
)

const defaultMaxConfigHistory = 20

// Option customizes a memory Store.
type Option func(*Store)

// WithClock overrides the clock used for default timestamps (e.g. BlobMeta.CreatedAt
// and IdempotencyRecord TTL calculation).
func WithClock(now func() time.Time) Option {
	return func(s *Store) {
		if now != nil {
			s.now = now
		}
	}
}

// WithMaxConfigHistory overrides the maximum number of retained revisions per
// ConfigStore key (default 20).
func WithMaxConfigHistory(n int) Option {
	return func(s *Store) {
		if n > 0 {
			s.maxConfigHistory = n
		}
	}
}

type blobEntry struct {
	meta domain.BlobMeta
	data []byte
}

type configKeyState struct {
	nextRev int64
	history []storage.ConfigRevision
}

type recordKey struct {
	namespace string
	id        string
}

type draftKey struct {
	accountID string
	draftID   string
}

// Store is a thread-safe in-memory implementation of core/seam/storage.Store.
type Store struct {
	mu               sync.RWMutex
	closed           bool
	now              func() time.Time
	maxConfigHistory int

	accounts map[string]domain.Account

	events       []domain.EventEnvelope
	nextCursor   int64
	prunedBefore int64

	blobs       map[string]blobEntry
	plugins     map[string]domain.PluginRecord
	pluginKV    map[string]map[string]storage.PluginKVEntry
	configs     map[string]*configKeyState
	idempotency map[string]domain.IdempotencyRecord
	remoteNodes map[string]domain.RemoteNodeInfo
	apiKeys     map[string]storage.APIKeyRecord
	schedules   map[string]storage.ScheduleRecord
	drafts      map[draftKey]domain.ContentDraft
	records     map[recordKey]storage.RecordEntry
}

// Ensure *Store satisfies storage.Store at compile time.
var _ storage.Store = (*Store)(nil)

// New constructs a fresh in-memory Store ready for immediate use.
func New(opts ...Option) *Store {
	s := &Store{
		now:              time.Now,
		maxConfigHistory: defaultMaxConfigHistory,
		accounts:         make(map[string]domain.Account),
		blobs:            make(map[string]blobEntry),
		plugins:          make(map[string]domain.PluginRecord),
		pluginKV:         make(map[string]map[string]storage.PluginKVEntry),
		configs:          make(map[string]*configKeyState),
		idempotency:      make(map[string]domain.IdempotencyRecord),
		remoteNodes:      make(map[string]domain.RemoteNodeInfo),
		apiKeys:          make(map[string]storage.APIKeyRecord),
		schedules:        make(map[string]storage.ScheduleRecord),
		drafts:           make(map[draftKey]domain.ContentDraft),
		records:          make(map[recordKey]storage.RecordEntry),
	}
	for _, opt := range opts {
		if opt != nil {
			opt(s)
		}
	}
	return s
}

func checkCtx(ctx context.Context) error {
	if ctx != nil {
		return ctx.Err()
	}
	return nil
}

// Ping verifies that the store is open and responsive.
func (s *Store) Ping(ctx context.Context) error {
	if err := checkCtx(ctx); err != nil {
		return err
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.closed {
		return domain.WrapError(domain.ErrAccountNotReady, "memory store is closed")
	}
	return nil
}

// Close marks the store closed (idempotent).
func (s *Store) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.closed = true
	return nil
}

// -----------------------------------------------------------------------------
// 1. AccountStore
// -----------------------------------------------------------------------------

func (s *Store) CreateAccount(ctx context.Context, acc domain.Account) error {
	if err := checkCtx(ctx); err != nil {
		return err
	}
	if acc.AccountID == "" {
		return domain.WrapError(domain.ErrInvalidArgument, "account_id must not be empty")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, exists := s.accounts[acc.AccountID]; exists {
		return domain.WrapError(domain.ErrAlreadyExists, fmt.Sprintf("account %q already exists", acc.AccountID))
	}
	s.accounts[acc.AccountID] = cloneAccount(acc)
	return nil
}

func (s *Store) GetAccount(ctx context.Context, accountID string) (domain.Account, error) {
	if err := checkCtx(ctx); err != nil {
		return domain.Account{}, err
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	acc, ok := s.accounts[accountID]
	if !ok {
		return domain.Account{}, domain.WrapError(domain.ErrNotFound, fmt.Sprintf("account %q not found", accountID))
	}
	return cloneAccount(acc), nil
}

func (s *Store) UpdateAccount(ctx context.Context, acc domain.Account) error {
	if err := checkCtx(ctx); err != nil {
		return err
	}
	if acc.AccountID == "" {
		return domain.WrapError(domain.ErrInvalidArgument, "account_id must not be empty")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, exists := s.accounts[acc.AccountID]; !exists {
		return domain.WrapError(domain.ErrNotFound, fmt.Sprintf("account %q not found", acc.AccountID))
	}
	s.accounts[acc.AccountID] = cloneAccount(acc)
	return nil
}

func (s *Store) DeleteAccount(ctx context.Context, accountID string) error {
	if err := checkCtx(ctx); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, exists := s.accounts[accountID]; !exists {
		return domain.WrapError(domain.ErrNotFound, fmt.Sprintf("account %q not found", accountID))
	}
	delete(s.accounts, accountID)
	return nil
}

func (s *Store) ListAccounts(ctx context.Context, filter storage.AccountFilter) ([]domain.Account, error) {
	if err := checkCtx(ctx); err != nil {
		return nil, err
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]domain.Account, 0, len(s.accounts))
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
		out = append(out, cloneAccount(acc))
	}
	slices.SortFunc(out, func(a, b domain.Account) int {
		return strings.Compare(a.AccountID, b.AccountID)
	})
	return out, nil
}

// -----------------------------------------------------------------------------
// 2. EventStore
// -----------------------------------------------------------------------------

func (s *Store) AppendEvent(ctx context.Context, ev domain.EventEnvelope) (domain.EventEnvelope, error) {
	if err := checkCtx(ctx); err != nil {
		return domain.EventEnvelope{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.nextCursor++
	stored := cloneEventEnvelope(ev)
	stored.Cursor = s.nextCursor
	s.events = append(s.events, stored)
	return cloneEventEnvelope(stored), nil
}

func (s *Store) ListEventsAfter(ctx context.Context, afterCursor int64, filter storage.EventFilter, limit int) ([]domain.EventEnvelope, error) {
	if err := checkCtx(ctx); err != nil {
		return nil, err
	}
	s.mu.RLock()
	defer s.mu.RUnlock()

	if len(s.events) == 0 {
		// If events existed previously and were pruned past afterCursor, signal expiry.
		if afterCursor > 0 && s.prunedBefore > 0 && afterCursor < s.prunedBefore-1 && afterCursor < s.nextCursor {
			return nil, domain.WrapError(
				domain.ErrCursorExpired,
				fmt.Sprintf("cursor %d expired; events before %d were pruned", afterCursor, s.prunedBefore),
				domain.WithDetail("earliest_cursor", int64(0)),
				domain.WithDetail("latest_cursor", s.nextCursor),
			)
		}
		return nil, nil
	}

	earliest := s.events[0].Cursor
	// A caller passing afterCursor == earliest-1 wants events starting at earliest
	// (no gap). Anything strictly smaller than earliest-1 (when > 0) has missed
	// pruned events and must receive domain.ErrCursorExpired.
	if afterCursor > 0 && afterCursor < earliest-1 {
		return nil, domain.WrapError(
			domain.ErrCursorExpired,
			fmt.Sprintf("cursor %d expired; earliest retained cursor is %d", afterCursor, earliest),
			domain.WithDetail("earliest_cursor", earliest),
			domain.WithDetail("latest_cursor", s.nextCursor),
		)
	}

	// Binary search for the first event with Cursor > afterCursor.
	startIdx, _ := slices.BinarySearchFunc(s.events, afterCursor+1, func(e domain.EventEnvelope, target int64) int {
		if e.Cursor < target {
			return -1
		}
		if e.Cursor > target {
			return 1
		}
		return 0
	})

	var out []domain.EventEnvelope
	for i := startIdx; i < len(s.events); i++ {
		ev := s.events[i]
		if ev.Cursor <= afterCursor {
			continue
		}
		if !filter.Matches(ev) {
			continue
		}
		out = append(out, cloneEventEnvelope(ev))
		if limit > 0 && len(out) >= limit {
			break
		}
	}
	return out, nil
}

func (s *Store) EarliestCursor(ctx context.Context) (int64, error) {
	if err := checkCtx(ctx); err != nil {
		return 0, err
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if len(s.events) == 0 {
		return 0, nil
	}
	return s.events[0].Cursor, nil
}

func (s *Store) LatestCursor(ctx context.Context) (int64, error) {
	if err := checkCtx(ctx); err != nil {
		return 0, err
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.nextCursor, nil
}

func (s *Store) PruneEventsBefore(ctx context.Context, minCursor int64) (int64, error) {
	if err := checkCtx(ctx); err != nil {
		return 0, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.events) == 0 || minCursor <= 0 {
		return 0, nil
	}
	idx, _ := slices.BinarySearchFunc(s.events, minCursor, func(e domain.EventEnvelope, target int64) int {
		if e.Cursor < target {
			return -1
		}
		if e.Cursor > target {
			return 1
		}
		return 0
	})
	if idx == 0 {
		return 0, nil
	}
	pruned := int64(idx)
	if minCursor > s.prunedBefore {
		s.prunedBefore = minCursor
	}
	remaining := make([]domain.EventEnvelope, len(s.events)-idx)
	copy(remaining, s.events[idx:])
	s.events = remaining
	return pruned, nil
}

// -----------------------------------------------------------------------------
// 3. BlobStore (SHA-256 content-addressed with deduplication)
// -----------------------------------------------------------------------------

func (s *Store) PutBlob(ctx context.Context, meta domain.BlobMeta, data []byte) (domain.BlobMeta, bool, error) {
	if err := checkCtx(ctx); err != nil {
		return domain.BlobMeta{}, false, err
	}
	sum := sha256.Sum256(data)
	digest := hex.EncodeToString(sum[:])
	if meta.BlobSHA256 != "" && strings.ToLower(meta.BlobSHA256) != digest {
		return domain.BlobMeta{}, false, domain.WrapError(
			domain.ErrInvalidArgument,
			fmt.Sprintf("blob SHA-256 mismatch: expected %s, got %s", meta.BlobSHA256, digest),
		)
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if existing, ok := s.blobs[digest]; ok {
		return cloneBlobMeta(existing.meta), true, nil
	}

	storedMeta := cloneBlobMeta(meta)
	storedMeta.BlobSHA256 = digest
	storedMeta.SizeBytes = int64(len(data))
	if storedMeta.CreatedAt.IsZero() {
		storedMeta.CreatedAt = s.now()
	}

	s.blobs[digest] = blobEntry{
		meta: storedMeta,
		data: slices.Clone(data),
	}
	return cloneBlobMeta(storedMeta), false, nil
}

func (s *Store) GetBlob(ctx context.Context, digest string) (io.ReadCloser, domain.BlobMeta, error) {
	if err := checkCtx(ctx); err != nil {
		return nil, domain.BlobMeta{}, err
	}
	key := strings.ToLower(strings.TrimSpace(digest))
	s.mu.RLock()
	defer s.mu.RUnlock()
	entry, ok := s.blobs[key]
	if !ok {
		return nil, domain.BlobMeta{}, domain.WrapError(domain.ErrNotFound, fmt.Sprintf("blob %q not found", digest))
	}
	return io.NopCloser(bytes.NewReader(entry.data)), cloneBlobMeta(entry.meta), nil
}

func (s *Store) GetBlobMeta(ctx context.Context, digest string) (domain.BlobMeta, error) {
	if err := checkCtx(ctx); err != nil {
		return domain.BlobMeta{}, err
	}
	key := strings.ToLower(strings.TrimSpace(digest))
	s.mu.RLock()
	defer s.mu.RUnlock()
	entry, ok := s.blobs[key]
	if !ok {
		return domain.BlobMeta{}, domain.WrapError(domain.ErrNotFound, fmt.Sprintf("blob %q not found", digest))
	}
	return cloneBlobMeta(entry.meta), nil
}

func (s *Store) DeleteBlob(ctx context.Context, digest string) error {
	if err := checkCtx(ctx); err != nil {
		return err
	}
	key := strings.ToLower(strings.TrimSpace(digest))
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.blobs, key)
	return nil
}

// -----------------------------------------------------------------------------
// 4. PluginStore & PluginKVStore
// -----------------------------------------------------------------------------

func (s *Store) SavePlugin(ctx context.Context, rec domain.PluginRecord) error {
	if err := checkCtx(ctx); err != nil {
		return err
	}
	if rec.PluginID == "" {
		return domain.WrapError(domain.ErrInvalidArgument, "plugin_id must not be empty")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.plugins[rec.PluginID] = clonePluginRecord(rec)
	return nil
}

func (s *Store) GetPlugin(ctx context.Context, pluginID string) (domain.PluginRecord, error) {
	if err := checkCtx(ctx); err != nil {
		return domain.PluginRecord{}, err
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	rec, ok := s.plugins[pluginID]
	if !ok {
		return domain.PluginRecord{}, domain.WrapError(domain.ErrNotFound, fmt.Sprintf("plugin %q not found", pluginID))
	}
	return clonePluginRecord(rec), nil
}

func (s *Store) DeletePlugin(ctx context.Context, pluginID string) error {
	if err := checkCtx(ctx); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.plugins, pluginID)
	return nil
}

func (s *Store) ListPlugins(ctx context.Context, filter storage.PluginFilter) ([]domain.PluginRecord, error) {
	if err := checkCtx(ctx); err != nil {
		return nil, err
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]domain.PluginRecord, 0, len(s.plugins))
	for _, rec := range s.plugins {
		if filter.Kind != "" && rec.Kind != filter.Kind {
			continue
		}
		if filter.Enabled != nil && rec.Enabled != *filter.Enabled {
			continue
		}
		out = append(out, clonePluginRecord(rec))
	}
	slices.SortFunc(out, func(a, b domain.PluginRecord) int {
		return strings.Compare(a.PluginID, b.PluginID)
	})
	return out, nil
}

func (s *Store) GetPluginKV(ctx context.Context, pluginID, key string) (storage.PluginKVEntry, error) {
	if err := checkCtx(ctx); err != nil {
		return storage.PluginKVEntry{}, err
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	ns := s.pluginKV[pluginID]
	if ns == nil {
		return storage.PluginKVEntry{}, domain.WrapError(domain.ErrNotFound, fmt.Sprintf("plugin kv %s/%s not found", pluginID, key))
	}
	entry, ok := ns[key]
	if !ok {
		return storage.PluginKVEntry{}, domain.WrapError(domain.ErrNotFound, fmt.Sprintf("plugin kv %s/%s not found", pluginID, key))
	}
	return entry, nil
}

func (s *Store) SetPluginKV(ctx context.Context, pluginID, key, valueJSON string, now time.Time) (storage.PluginKVEntry, error) {
	if err := checkCtx(ctx); err != nil {
		return storage.PluginKVEntry{}, err
	}
	if pluginID == "" || key == "" {
		return storage.PluginKVEntry{}, domain.WrapError(domain.ErrInvalidArgument, "plugin_id and key must not be empty")
	}
	if now.IsZero() {
		now = s.now()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	ns := s.pluginKV[pluginID]
	if ns == nil {
		ns = make(map[string]storage.PluginKVEntry)
		s.pluginKV[pluginID] = ns
	}
	entry := storage.PluginKVEntry{
		PluginID:  pluginID,
		Key:       key,
		ValueJSON: valueJSON,
		UpdatedAt: now,
	}
	ns[key] = entry
	return entry, nil
}

func (s *Store) DeletePluginKV(ctx context.Context, pluginID, key string) error {
	if err := checkCtx(ctx); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if ns := s.pluginKV[pluginID]; ns != nil {
		delete(ns, key)
		if len(ns) == 0 {
			delete(s.pluginKV, pluginID)
		}
	}
	return nil
}

func (s *Store) ListPluginKV(ctx context.Context, pluginID, prefix string, limit int) ([]storage.PluginKVEntry, error) {
	if err := checkCtx(ctx); err != nil {
		return nil, err
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	ns := s.pluginKV[pluginID]
	if len(ns) == 0 {
		return nil, nil
	}
	out := make([]storage.PluginKVEntry, 0, len(ns))
	for k, v := range ns {
		if prefix != "" && !strings.HasPrefix(k, prefix) {
			continue
		}
		out = append(out, v)
	}
	slices.SortFunc(out, func(a, b storage.PluginKVEntry) int {
		return strings.Compare(a.Key, b.Key)
	})
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

func (s *Store) PurgePluginKV(ctx context.Context, pluginID string) error {
	if err := checkCtx(ctx); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.pluginKV, pluginID)
	return nil
}

// -----------------------------------------------------------------------------
// 5. ConfigStore (20-revision history pruning)
// -----------------------------------------------------------------------------

func (s *Store) GetConfig(ctx context.Context, key string) (storage.ConfigRevision, error) {
	if err := checkCtx(ctx); err != nil {
		return storage.ConfigRevision{}, err
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	st := s.configs[key]
	if st == nil || len(st.history) == 0 {
		return storage.ConfigRevision{}, domain.WrapError(domain.ErrNotFound, fmt.Sprintf("config key %q not found", key))
	}
	return st.history[len(st.history)-1], nil
}

func (s *Store) SetConfig(ctx context.Context, key, valueJSON, updatedBy string, now time.Time) (storage.ConfigRevision, error) {
	if err := checkCtx(ctx); err != nil {
		return storage.ConfigRevision{}, err
	}
	if key == "" {
		return storage.ConfigRevision{}, domain.WrapError(domain.ErrInvalidArgument, "config key must not be empty")
	}
	if now.IsZero() {
		now = s.now()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	st := s.configs[key]
	if st == nil {
		st = &configKeyState{}
		s.configs[key] = st
	}
	st.nextRev++
	rev := storage.ConfigRevision{
		Key:       key,
		ValueJSON: valueJSON,
		Revision:  st.nextRev,
		UpdatedBy: updatedBy,
		UpdatedAt: now,
	}
	st.history = append(st.history, rev)
	if len(st.history) > s.maxConfigHistory {
		trimmed := make([]storage.ConfigRevision, s.maxConfigHistory)
		copy(trimmed, st.history[len(st.history)-s.maxConfigHistory:])
		st.history = trimmed
	}
	return rev, nil
}

func (s *Store) DeleteConfig(ctx context.Context, key string) error {
	if err := checkCtx(ctx); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.configs, key)
	return nil
}

func (s *Store) ListConfig(ctx context.Context, prefix string) ([]storage.ConfigRevision, error) {
	if err := checkCtx(ctx); err != nil {
		return nil, err
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]storage.ConfigRevision, 0, len(s.configs))
	for k, st := range s.configs {
		if len(st.history) == 0 {
			continue
		}
		if prefix != "" && !strings.HasPrefix(k, prefix) {
			continue
		}
		out = append(out, st.history[len(st.history)-1])
	}
	slices.SortFunc(out, func(a, b storage.ConfigRevision) int {
		return strings.Compare(a.Key, b.Key)
	})
	return out, nil
}

// ListConfigHistory returns retained revisions for key in newest-first order
// (capped at limit when limit > 0).
func (s *Store) ListConfigHistory(ctx context.Context, key string, limit int) ([]storage.ConfigRevision, error) {
	if err := checkCtx(ctx); err != nil {
		return nil, err
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	st := s.configs[key]
	if st == nil || len(st.history) == 0 {
		return nil, nil
	}
	n := len(st.history)
	if limit > 0 && limit < n {
		n = limit
	}
	out := make([]storage.ConfigRevision, n)
	for i := 0; i < n; i++ {
		out[i] = st.history[len(st.history)-1-i]
	}
	return out, nil
}

// -----------------------------------------------------------------------------
// 6. IdempotencyStore (24h TTL + conflict detection)
// -----------------------------------------------------------------------------

func (s *Store) GetIdempotency(ctx context.Context, key string, now time.Time) (domain.IdempotencyRecord, error) {
	if err := checkCtx(ctx); err != nil {
		return domain.IdempotencyRecord{}, err
	}
	if now.IsZero() {
		now = s.now()
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	rec, ok := s.idempotency[key]
	if !ok || rec.IsExpired(now) {
		return domain.IdempotencyRecord{}, domain.WrapError(domain.ErrNotFound, fmt.Sprintf("idempotency key %q not found", key))
	}
	return rec, nil
}

func (s *Store) PutIdempotency(ctx context.Context, rec domain.IdempotencyRecord) error {
	if err := checkCtx(ctx); err != nil {
		return err
	}
	if rec.Key == "" {
		return domain.WrapError(domain.ErrInvalidArgument, "idempotency key must not be empty")
	}
	now := rec.CreatedAt
	if now.IsZero() {
		now = s.now()
		rec.CreatedAt = now
	}
	if rec.ExpiresAt.IsZero() {
		rec.ExpiresAt = now.Add(domain.DefaultIdempotencyTTL)
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if existing, ok := s.idempotency[rec.Key]; ok && !existing.IsExpired(now) {
		if existing.RequestHash != "" && rec.RequestHash != "" && existing.RequestHash != rec.RequestHash {
			return domain.WrapError(
				domain.ErrIdempotencyConflict,
				fmt.Sprintf("idempotency key %q already exists with a different request fingerprint", rec.Key),
				domain.WithDetail("key", rec.Key),
			)
		}
		return domain.WrapError(domain.ErrAlreadyExists, fmt.Sprintf("idempotency key %q already exists", rec.Key))
	}
	s.idempotency[rec.Key] = rec
	return nil
}

func (s *Store) PruneExpiredIdempotency(ctx context.Context, now time.Time) (int64, error) {
	if err := checkCtx(ctx); err != nil {
		return 0, err
	}
	if now.IsZero() {
		now = s.now()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	var pruned int64
	for k, rec := range s.idempotency {
		if rec.IsExpired(now) {
			delete(s.idempotency, k)
			pruned++
		}
	}
	return pruned, nil
}

// -----------------------------------------------------------------------------
// 7. Control-plane auxiliary stores
// -----------------------------------------------------------------------------

func (s *Store) UpsertRemoteNode(ctx context.Context, node domain.RemoteNodeInfo) error {
	if err := checkCtx(ctx); err != nil {
		return err
	}
	if node.NodeID == "" {
		return domain.WrapError(domain.ErrInvalidArgument, "node_id must not be empty")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.remoteNodes[node.NodeID] = cloneRemoteNode(node)
	return nil
}

func (s *Store) GetRemoteNode(ctx context.Context, nodeID string) (domain.RemoteNodeInfo, error) {
	if err := checkCtx(ctx); err != nil {
		return domain.RemoteNodeInfo{}, err
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	node, ok := s.remoteNodes[nodeID]
	if !ok {
		return domain.RemoteNodeInfo{}, domain.WrapError(domain.ErrNotFound, fmt.Sprintf("remote node %q not found", nodeID))
	}
	return cloneRemoteNode(node), nil
}

func (s *Store) DeleteRemoteNode(ctx context.Context, nodeID string) error {
	if err := checkCtx(ctx); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.remoteNodes, nodeID)
	return nil
}

func (s *Store) ListRemoteNodes(ctx context.Context, filter storage.RemoteNodeFilter) ([]domain.RemoteNodeInfo, error) {
	if err := checkCtx(ctx); err != nil {
		return nil, err
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]domain.RemoteNodeInfo, 0, len(s.remoteNodes))
	for _, node := range s.remoteNodes {
		if filter.Status != "" && node.Status != filter.Status {
			continue
		}
		if filter.Platform != "" && !slices.Contains(node.Platforms, filter.Platform) {
			continue
		}
		out = append(out, cloneRemoteNode(node))
	}
	slices.SortFunc(out, func(a, b domain.RemoteNodeInfo) int {
		return strings.Compare(a.NodeID, b.NodeID)
	})
	return out, nil
}

func (s *Store) SaveAPIKey(ctx context.Context, rec storage.APIKeyRecord) error {
	if err := checkCtx(ctx); err != nil {
		return err
	}
	if rec.KeyID == "" {
		return domain.WrapError(domain.ErrInvalidArgument, "key_id must not be empty")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.apiKeys[rec.KeyID] = cloneAPIKey(rec)
	return nil
}

func (s *Store) GetAPIKey(ctx context.Context, keyID string) (storage.APIKeyRecord, error) {
	if err := checkCtx(ctx); err != nil {
		return storage.APIKeyRecord{}, err
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	rec, ok := s.apiKeys[keyID]
	if !ok {
		return storage.APIKeyRecord{}, domain.WrapError(domain.ErrNotFound, fmt.Sprintf("api key %q not found", keyID))
	}
	return cloneAPIKey(rec), nil
}

func (s *Store) GetAPIKeyByHash(ctx context.Context, keyHash string) (storage.APIKeyRecord, error) {
	if err := checkCtx(ctx); err != nil {
		return storage.APIKeyRecord{}, err
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, rec := range s.apiKeys {
		if rec.KeyHash == keyHash {
			return cloneAPIKey(rec), nil
		}
	}
	return storage.APIKeyRecord{}, domain.WrapError(domain.ErrNotFound, "api key hash not found")
}

func (s *Store) DeleteAPIKey(ctx context.Context, keyID string) error {
	if err := checkCtx(ctx); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.apiKeys, keyID)
	return nil
}

func (s *Store) ListAPIKeys(ctx context.Context) ([]storage.APIKeyRecord, error) {
	if err := checkCtx(ctx); err != nil {
		return nil, err
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]storage.APIKeyRecord, 0, len(s.apiKeys))
	for _, rec := range s.apiKeys {
		out = append(out, cloneAPIKey(rec))
	}
	slices.SortFunc(out, func(a, b storage.APIKeyRecord) int {
		return strings.Compare(a.KeyID, b.KeyID)
	})
	return out, nil
}

func (s *Store) SaveSchedule(ctx context.Context, rec storage.ScheduleRecord) error {
	if err := checkCtx(ctx); err != nil {
		return err
	}
	if rec.ScheduleID == "" {
		return domain.WrapError(domain.ErrInvalidArgument, "schedule_id must not be empty")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.schedules[rec.ScheduleID] = cloneSchedule(rec)
	return nil
}

func (s *Store) GetSchedule(ctx context.Context, scheduleID string) (storage.ScheduleRecord, error) {
	if err := checkCtx(ctx); err != nil {
		return storage.ScheduleRecord{}, err
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	rec, ok := s.schedules[scheduleID]
	if !ok {
		return storage.ScheduleRecord{}, domain.WrapError(domain.ErrNotFound, fmt.Sprintf("schedule %q not found", scheduleID))
	}
	return cloneSchedule(rec), nil
}

func (s *Store) DeleteSchedule(ctx context.Context, scheduleID string) error {
	if err := checkCtx(ctx); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.schedules, scheduleID)
	return nil
}

func (s *Store) ListSchedules(ctx context.Context, accountID string) ([]storage.ScheduleRecord, error) {
	if err := checkCtx(ctx); err != nil {
		return nil, err
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]storage.ScheduleRecord, 0, len(s.schedules))
	for _, rec := range s.schedules {
		if accountID != "" && rec.AccountID != accountID {
			continue
		}
		out = append(out, cloneSchedule(rec))
	}
	slices.SortFunc(out, func(a, b storage.ScheduleRecord) int {
		return strings.Compare(a.ScheduleID, b.ScheduleID)
	})
	return out, nil
}

func (s *Store) ListDueSchedules(ctx context.Context, now time.Time, limit int) ([]storage.ScheduleRecord, error) {
	if err := checkCtx(ctx); err != nil {
		return nil, err
	}
	if now.IsZero() {
		now = s.now()
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	var out []storage.ScheduleRecord
	for _, rec := range s.schedules {
		if rec.Status != "pending" {
			continue
		}
		if rec.RunAt.IsZero() || rec.RunAt.After(now) {
			continue
		}
		out = append(out, cloneSchedule(rec))
	}
	slices.SortFunc(out, func(a, b storage.ScheduleRecord) int {
		if cmp := a.RunAt.Compare(b.RunAt); cmp != 0 {
			return cmp
		}
		return strings.Compare(a.ScheduleID, b.ScheduleID)
	})
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

func (s *Store) SaveDraft(ctx context.Context, draft domain.ContentDraft) error {
	if err := checkCtx(ctx); err != nil {
		return err
	}
	if draft.AccountID == "" || draft.DraftID == "" {
		return domain.WrapError(domain.ErrInvalidArgument, "account_id and draft_id must not be empty")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.drafts[draftKey{accountID: draft.AccountID, draftID: draft.DraftID}] = cloneDraft(draft)
	return nil
}

func (s *Store) GetDraft(ctx context.Context, accountID, draftID string) (domain.ContentDraft, error) {
	if err := checkCtx(ctx); err != nil {
		return domain.ContentDraft{}, err
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	draft, ok := s.drafts[draftKey{accountID: accountID, draftID: draftID}]
	if !ok {
		return domain.ContentDraft{}, domain.WrapError(domain.ErrNotFound, fmt.Sprintf("draft %s/%s not found", accountID, draftID))
	}
	return cloneDraft(draft), nil
}

func (s *Store) DeleteDraft(ctx context.Context, accountID, draftID string) error {
	if err := checkCtx(ctx); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.drafts, draftKey{accountID: accountID, draftID: draftID})
	return nil
}

func (s *Store) ListDrafts(ctx context.Context, accountID string) ([]domain.ContentDraft, error) {
	if err := checkCtx(ctx); err != nil {
		return nil, err
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	var out []domain.ContentDraft
	for k, draft := range s.drafts {
		if accountID != "" && k.accountID != accountID {
			continue
		}
		out = append(out, cloneDraft(draft))
	}
	slices.SortFunc(out, func(a, b domain.ContentDraft) int {
		if cmp := strings.Compare(a.AccountID, b.AccountID); cmp != 0 {
			return cmp
		}
		return strings.Compare(a.DraftID, b.DraftID)
	})
	return out, nil
}

func (s *Store) PutRecord(ctx context.Context, namespace, id, payloadJSON string, now time.Time) error {
	if err := checkCtx(ctx); err != nil {
		return err
	}
	if namespace == "" || id == "" {
		return domain.WrapError(domain.ErrInvalidArgument, "namespace and id must not be empty")
	}
	if now.IsZero() {
		now = s.now()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.records[recordKey{namespace: namespace, id: id}] = storage.RecordEntry{
		Namespace:   namespace,
		ID:          id,
		PayloadJSON: payloadJSON,
		UpdatedAt:   now,
	}
	return nil
}

func (s *Store) GetRecord(ctx context.Context, namespace, id string) (storage.RecordEntry, error) {
	if err := checkCtx(ctx); err != nil {
		return storage.RecordEntry{}, err
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	rec, ok := s.records[recordKey{namespace: namespace, id: id}]
	if !ok {
		return storage.RecordEntry{}, domain.WrapError(domain.ErrNotFound, fmt.Sprintf("record %s/%s not found", namespace, id))
	}
	return rec, nil
}

func (s *Store) DeleteRecord(ctx context.Context, namespace, id string) error {
	if err := checkCtx(ctx); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.records, recordKey{namespace: namespace, id: id})
	return nil
}

func (s *Store) ListRecords(ctx context.Context, namespace, prefix string, limit int) ([]storage.RecordEntry, error) {
	if err := checkCtx(ctx); err != nil {
		return nil, err
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	var out []storage.RecordEntry
	for k, rec := range s.records {
		if k.namespace != namespace {
			continue
		}
		if prefix != "" && !strings.HasPrefix(k.id, prefix) {
			continue
		}
		out = append(out, rec)
	}
	slices.SortFunc(out, func(a, b storage.RecordEntry) int {
		return strings.Compare(a.ID, b.ID)
	})
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

// -----------------------------------------------------------------------------
// Defensive deep-clone helpers
// -----------------------------------------------------------------------------

func cloneAccount(in domain.Account) domain.Account {
	out := in
	if in.Labels != nil {
		out.Labels = maps.Clone(in.Labels)
	}
	if in.Config != nil {
		out.Config = maps.Clone(in.Config)
	}
	if in.Capabilities != nil {
		cp := in.Capabilities.Clone()
		out.Capabilities = &cp
	}
	out.Extras = in.Extras.Clone()
	return out
}

func cloneMediaSlice(in []domain.MediaRef) []domain.MediaRef {
	if len(in) == 0 {
		return nil
	}
	out := make([]domain.MediaRef, len(in))
	for i, m := range in {
		out[i] = m.Clone()
	}
	return out
}

func cloneMessage(in domain.Message) domain.Message {
	out := in
	out.Media = cloneMediaSlice(in.Media)
	out.MentionIDs = slices.Clone(in.MentionIDs)
	out.Extras = in.Extras.Clone()
	return out
}

func cloneComment(in domain.Comment) domain.Comment {
	out := in
	out.Media = cloneMediaSlice(in.Media)
	out.Extras = in.Extras.Clone()
	return out
}

func clonePublication(in domain.Publication) domain.Publication {
	out := in
	out.Media = cloneMediaSlice(in.Media)
	if in.Cover != nil {
		cp := in.Cover.Clone()
		out.Cover = &cp
	}
	out.Tags = slices.Clone(in.Tags)
	out.Extras = in.Extras.Clone()
	return out
}

func cloneEventEnvelope(in domain.EventEnvelope) domain.EventEnvelope {
	out := in
	if in.Message != nil {
		cp := cloneMessage(*in.Message)
		out.Message = &cp
	}
	if in.Comment != nil {
		cp := cloneComment(*in.Comment)
		out.Comment = &cp
	}
	if in.Publication != nil {
		cp := clonePublication(*in.Publication)
		out.Publication = &cp
	}
	if in.Account != nil {
		cp := cloneAccount(*in.Account)
		out.Account = &cp
	}
	out.Extras = in.Extras.Clone()
	return out
}

func cloneBlobMeta(in domain.BlobMeta) domain.BlobMeta {
	out := in
	out.Extras = in.Extras.Clone()
	return out
}

func clonePluginRecord(in domain.PluginRecord) domain.PluginRecord {
	out := in
	out.SubscribedTopics = slices.Clone(in.SubscribedTopics)
	out.Permissions = slices.Clone(in.Permissions)
	out.AllowedHosts = slices.Clone(in.AllowedHosts)
	out.Extras = in.Extras.Clone()
	return out
}

func cloneRemoteNode(in domain.RemoteNodeInfo) domain.RemoteNodeInfo {
	out := in
	out.Platforms = slices.Clone(in.Platforms)
	out.ProviderIDs = slices.Clone(in.ProviderIDs)
	if in.Labels != nil {
		out.Labels = maps.Clone(in.Labels)
	}
	out.Extras = in.Extras.Clone()
	return out
}

func cloneAPIKey(in storage.APIKeyRecord) storage.APIKeyRecord {
	out := in
	out.Scopes = slices.Clone(in.Scopes)
	return out
}

func cloneSchedule(in storage.ScheduleRecord) storage.ScheduleRecord {
	out := in
	out.Extras = in.Extras.Clone()
	return out
}

func cloneDraft(in domain.ContentDraft) domain.ContentDraft {
	out := in
	out.Media = cloneMediaSlice(in.Media)
	if in.Cover != nil {
		cp := in.Cover.Clone()
		out.Cover = &cp
	}
	out.Tags = slices.Clone(in.Tags)
	out.Extras = in.Extras.Clone()
	return out
}
