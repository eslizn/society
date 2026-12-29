package memory

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/eslizn/society/core/capability"
	"github.com/eslizn/society/core/domain"
	"github.com/eslizn/society/core/seam/storage"
)

// Option customizes a memory Store.
type Option func(*Store)

// WithClock overrides the clock used for default timestamps and TTL checks.
func WithClock(now func() time.Time) Option {
	return func(s *Store) {
		if now != nil {
			s.now = now
		}
	}
}

type blobEntry struct {
	meta domain.BlobMeta
	data []byte
}

type accountItemKey struct {
	accountID string
	itemID    string
}

type lockKey struct {
	accountID string
	bucket    capability.CooldownBucket
}

type mediaCacheKey struct {
	accountID string
	purpose   string
	sha256    string
}

type mediaCacheEntry struct {
	ref       domain.MediaRef
	expiresAt time.Time
}

type nopSeekCloser struct {
	*bytes.Reader
}

func (nopSeekCloser) Close() error { return nil }

// Store is a thread-safe in-memory implementation of core/seam/storage.Store.
type Store struct {
	mu     sync.RWMutex
	closed bool
	now    func() time.Time

	writing  map[lockKey]bool
	accounts map[string]domain.Account

	events       []domain.EventEnvelope
	nextCursor   int64
	prunedBefore int64

	blobs       map[string]blobEntry
	idempotency map[string]domain.IdempotencyRecord
	drafts      map[accountItemKey]domain.ContentDraft
	watches     map[accountItemKey]domain.WatchRule
	mediaCache  map[mediaCacheKey]mediaCacheEntry
}

// Ensure *Store satisfies storage.Store at compile time.
var _ storage.Store = (*Store)(nil)

// New constructs a fresh in-memory Store ready for immediate use.
func New(opts ...Option) *Store {
	s := &Store{
		now:         time.Now,
		writing:     make(map[lockKey]bool),
		accounts:    make(map[string]domain.Account),
		blobs:       make(map[string]blobEntry),
		idempotency: make(map[string]domain.IdempotencyRecord),
		drafts:      make(map[accountItemKey]domain.ContentDraft),
		watches:     make(map[accountItemKey]domain.WatchRule),
		mediaCache:  make(map[mediaCacheKey]mediaCacheEntry),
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
	s.accounts[acc.AccountID] = acc.Clone()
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
	return acc.Clone(), nil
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
	s.accounts[acc.AccountID] = acc.Clone()
	return nil
}

func (s *Store) MutateAccount(ctx context.Context, id string, change func(*domain.Account) error) (domain.Account, error) {
	if change == nil {
		return domain.Account{}, domain.ErrInvalidArgument
	}
	if err := checkCtx(ctx); err != nil {
		return domain.Account{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	a, ok := s.accounts[id]
	if !ok {
		return domain.Account{}, domain.ErrNotFound
	}
	a = a.Clone()
	if err := change(&a); err != nil {
		return domain.Account{}, err
	}
	if a.AccountID != id {
		return domain.Account{}, domain.ErrInvalidArgument
	}
	s.accounts[id] = a.Clone()
	return a, nil
}

func (s *Store) TryLockWrite(ctx context.Context, id string, bucket capability.CooldownBucket) (func(), error) {
	if err := checkCtx(ctx); err != nil {
		return nil, err
	}
	if bucket == "" {
		bucket = capability.CooldownBucketPublic
	}
	if bucket == capability.CooldownBucketNone {
		return func() {}, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.accounts[id]; !ok {
		return nil, domain.ErrNotFound
	}
	key := lockKey{accountID: id, bucket: bucket}
	if s.writing[key] {
		return nil, domain.WrapError(domain.ErrCooldownActive, "another "+string(bucket)+" write is in progress", domain.WithRetryable(true, time.Second))
	}
	s.writing[key] = true
	return sync.OnceFunc(func() {
		s.mu.Lock()
		delete(s.writing, key)
		s.mu.Unlock()
	}), nil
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
	for k := range s.writing {
		if k.accountID == accountID {
			delete(s.writing, k)
		}
	}
	for k := range s.drafts {
		if k.accountID == accountID {
			delete(s.drafts, k)
		}
	}
	for k := range s.watches {
		if k.accountID == accountID {
			delete(s.watches, k)
		}
	}
	for k := range s.mediaCache {
		if k.accountID == accountID {
			delete(s.mediaCache, k)
		}
	}
	for k, rec := range s.idempotency {
		if rec.AccountID == accountID {
			delete(s.idempotency, k)
		}
	}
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
		out = append(out, acc.Clone())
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
	if afterCursor > 0 && afterCursor < earliest-1 {
		return nil, domain.WrapError(
			domain.ErrCursorExpired,
			fmt.Sprintf("cursor %d expired; earliest retained cursor is %d", afterCursor, earliest),
			domain.WithDetail("earliest_cursor", earliest),
			domain.WithDetail("latest_cursor", s.nextCursor),
		)
	}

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
// 3. BlobStore (streaming SHA-256 content-addressed with deduplication)
// -----------------------------------------------------------------------------

func (s *Store) PutBlobStream(ctx context.Context, meta domain.BlobMeta, r io.Reader) (domain.BlobMeta, bool, error) {
	if err := checkCtx(ctx); err != nil {
		return domain.BlobMeta{}, false, err
	}
	if r == nil {
		return domain.BlobMeta{}, false, domain.WrapError(domain.ErrInvalidArgument, "blob reader must not be nil")
	}
	h := sha256.New()
	var buf bytes.Buffer
	if _, err := io.Copy(io.MultiWriter(&buf, h), r); err != nil {
		return domain.BlobMeta{}, false, domain.NormalizeError(err)
	}
	digest := hex.EncodeToString(h.Sum(nil))
	if meta.BlobSHA256 != "" && strings.ToLower(meta.BlobSHA256) != digest {
		return domain.BlobMeta{}, false, domain.WrapError(
			domain.ErrInvalidArgument,
			fmt.Sprintf("blob SHA-256 mismatch: expected %s, got %s", meta.BlobSHA256, digest),
		)
	}
	data := buf.Bytes()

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

func (s *Store) OpenBlob(ctx context.Context, digest string) (domain.ReadSeekCloser, domain.BlobMeta, error) {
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
	return nopSeekCloser{bytes.NewReader(entry.data)}, cloneBlobMeta(entry.meta), nil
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
// 4. IdempotencyStore (24h TTL + conflict detection)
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

func (s *Store) CompareAndSwapIdempotency(ctx context.Context, expected, next domain.IdempotencyRecord, now time.Time) (bool, error) {
	if next.Key == "" || next.AttemptID == "" || (expected.Key != "" && expected.Key != next.Key) {
		return false, domain.ErrInvalidArgument
	}
	if err := checkCtx(ctx); err != nil {
		return false, err
	}
	if now.IsZero() {
		now = s.now()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	current, ok := s.idempotency[next.Key]
	if !ok || current.IsExpired(now) {
		if expected.Key != "" {
			return false, nil
		}
	} else if expected.Key == "" || current.AttemptID != expected.AttemptID || current.State != expected.State || current.RequestHash != expected.RequestHash {
		return false, nil
	}
	s.idempotency[next.Key] = next
	return true, nil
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
// 5. DraftStore (with atomic ClaimDueScheduledDrafts)
// -----------------------------------------------------------------------------

func (s *Store) SaveDraft(ctx context.Context, draft domain.ContentDraft) error {
	if err := checkCtx(ctx); err != nil {
		return err
	}
	if draft.AccountID == "" || draft.DraftID == "" {
		return domain.WrapError(domain.ErrInvalidArgument, "account_id and draft_id must not be empty")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.drafts[accountItemKey{accountID: draft.AccountID, itemID: draft.DraftID}] = draft.Clone()
	return nil
}

func (s *Store) GetDraft(ctx context.Context, accountID, draftID string) (domain.ContentDraft, error) {
	if err := checkCtx(ctx); err != nil {
		return domain.ContentDraft{}, err
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	draft, ok := s.drafts[accountItemKey{accountID: accountID, itemID: draftID}]
	if !ok {
		return domain.ContentDraft{}, domain.WrapError(domain.ErrNotFound, fmt.Sprintf("draft %s/%s not found", accountID, draftID))
	}
	return draft.Clone(), nil
}

func (s *Store) DeleteDraft(ctx context.Context, accountID, draftID string) error {
	if err := checkCtx(ctx); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.drafts, accountItemKey{accountID: accountID, itemID: draftID})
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
		out = append(out, draft.Clone())
	}
	slices.SortFunc(out, func(a, b domain.ContentDraft) int {
		if cmp := strings.Compare(a.AccountID, b.AccountID); cmp != 0 {
			return cmp
		}
		return strings.Compare(a.DraftID, b.DraftID)
	})
	return out, nil
}

func (s *Store) ClaimDueScheduledDrafts(ctx context.Context, accountID string, now time.Time, leaseTTL time.Duration, limit int) ([]domain.ContentDraft, error) {
	if err := checkCtx(ctx); err != nil {
		return nil, err
	}
	if now.IsZero() {
		now = s.now()
	}
	if leaseTTL <= 0 {
		leaseTTL = 2 * time.Minute
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	var candidates []accountItemKey
	for k, d := range s.drafts {
		if accountID != "" && k.accountID != accountID {
			continue
		}
		due := false
		switch d.State {
		case domain.DraftStateScheduled:
			runAt := d.NextAttemptAt
			if runAt.IsZero() {
				runAt = d.ScheduledAt
			}
			due = !runAt.IsZero() && !now.Before(runAt)
		case domain.DraftStatePublishing:
			due = !d.LeaseUntil.IsZero() && !now.Before(d.LeaseUntil)
		}
		if due {
			candidates = append(candidates, k)
		}
	}
	slices.SortFunc(candidates, func(a, b accountItemKey) int {
		if cmp := strings.Compare(a.accountID, b.accountID); cmp != 0 {
			return cmp
		}
		return strings.Compare(a.itemID, b.itemID)
	})
	if limit > 0 && len(candidates) > limit {
		candidates = candidates[:limit]
	}
	claimed := make([]domain.ContentDraft, 0, len(candidates))
	for _, k := range candidates {
		d := s.drafts[k].Clone()
		d.State = domain.DraftStatePublishing
		d.LeaseUntil = now.Add(leaseTTL)
		d.UpdatedAt = now
		s.drafts[k] = d.Clone()
		claimed = append(claimed, d)
	}
	return claimed, nil
}

// -----------------------------------------------------------------------------
// 6. WatchStore
// -----------------------------------------------------------------------------

func (s *Store) SaveWatch(ctx context.Context, rule domain.WatchRule) error {
	if err := checkCtx(ctx); err != nil {
		return err
	}
	if rule.AccountID == "" || rule.RuleID == "" {
		return domain.WrapError(domain.ErrInvalidArgument, "account_id and rule_id must not be empty")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.watches[accountItemKey{accountID: rule.AccountID, itemID: rule.RuleID}] = rule.Clone()
	return nil
}

func (s *Store) GetWatch(ctx context.Context, accountID, ruleID string) (domain.WatchRule, error) {
	if err := checkCtx(ctx); err != nil {
		return domain.WatchRule{}, err
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	r, ok := s.watches[accountItemKey{accountID: accountID, itemID: ruleID}]
	if !ok {
		return domain.WatchRule{}, domain.WrapError(domain.ErrNotFound, fmt.Sprintf("watch rule %s/%s not found", accountID, ruleID))
	}
	return r.Clone(), nil
}

func (s *Store) DeleteWatch(ctx context.Context, accountID, ruleID string) error {
	if err := checkCtx(ctx); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.watches, accountItemKey{accountID: accountID, itemID: ruleID})
	return nil
}

func (s *Store) ListWatches(ctx context.Context, accountID string) ([]domain.WatchRule, error) {
	if err := checkCtx(ctx); err != nil {
		return nil, err
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	var out []domain.WatchRule
	for k, r := range s.watches {
		if accountID != "" && k.accountID != accountID {
			continue
		}
		out = append(out, r.Clone())
	}
	slices.SortFunc(out, func(a, b domain.WatchRule) int {
		if cmp := strings.Compare(a.AccountID, b.AccountID); cmp != 0 {
			return cmp
		}
		return strings.Compare(a.RuleID, b.RuleID)
	})
	return out, nil
}

// -----------------------------------------------------------------------------
// 7. MediaCacheStore
// -----------------------------------------------------------------------------

func (s *Store) GetCachedMedia(ctx context.Context, accountID, purpose, digest string, now time.Time) (domain.MediaRef, bool, error) {
	if err := checkCtx(ctx); err != nil {
		return domain.MediaRef{}, false, err
	}
	if now.IsZero() {
		now = s.now()
	}
	key := mediaCacheKey{accountID: accountID, purpose: purpose, sha256: strings.ToLower(digest)}
	s.mu.RLock()
	defer s.mu.RUnlock()
	entry, ok := s.mediaCache[key]
	if !ok || (!entry.expiresAt.IsZero() && !now.Before(entry.expiresAt)) {
		return domain.MediaRef{}, false, nil
	}
	return entry.ref.Clone(), true, nil
}

func (s *Store) PutCachedMedia(ctx context.Context, accountID, purpose, digest string, ref domain.MediaRef, expiresAt time.Time) error {
	if err := checkCtx(ctx); err != nil {
		return err
	}
	if accountID == "" || digest == "" {
		return domain.WrapError(domain.ErrInvalidArgument, "account_id and sha256 are required for PutCachedMedia")
	}
	key := mediaCacheKey{accountID: accountID, purpose: purpose, sha256: strings.ToLower(digest)}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.mediaCache[key] = mediaCacheEntry{
		ref:       ref.Clone(),
		expiresAt: expiresAt,
	}
	return nil
}

func (s *Store) PruneExpiredMediaCache(ctx context.Context, now time.Time) (int64, error) {
	if err := checkCtx(ctx); err != nil {
		return 0, err
	}
	if now.IsZero() {
		now = s.now()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	var pruned int64
	for k, entry := range s.mediaCache {
		if !entry.expiresAt.IsZero() && !now.Before(entry.expiresAt) {
			delete(s.mediaCache, k)
			pruned++
		}
	}
	return pruned, nil
}

// -----------------------------------------------------------------------------
// Defensive deep-clone helpers
// -----------------------------------------------------------------------------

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
	if in.Container != nil {
		cp := *in.Container
		out.Container = &cp
	}
	if in.ReplyTo != nil {
		cp := *in.ReplyTo
		out.ReplyTo = &cp
	}
	out.Tags = slices.Clone(in.Tags)
	out.Extras = in.Extras.Clone()
	return out
}

func cloneEventEnvelope(in domain.EventEnvelope) domain.EventEnvelope {
	out := in
	if in.Subject != nil {
		cp := *in.Subject
		out.Subject = &cp
	}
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
	if in.Interaction != nil {
		cp := *in.Interaction
		cp.Extras = in.Interaction.Extras.Clone()
		out.Interaction = &cp
	}
	if in.Relation != nil {
		cp := *in.Relation
		cp.Extras = in.Relation.Extras.Clone()
		if in.Relation.Edge != nil {
			e := *in.Relation.Edge
			e.Extras = in.Relation.Edge.Extras.Clone()
			cp.Edge = &e
		}
		out.Relation = &cp
	}
	if in.Mutation != nil {
		cp := *in.Mutation
		cp.Extras = in.Mutation.Extras.Clone()
		out.Mutation = &cp
	}
	if in.Account != nil {
		cp := in.Account.Clone()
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
