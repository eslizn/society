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

	"github.com/eslizn/society/core/domain"
	"github.com/eslizn/society/core/seam/storage"
)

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

type blobEntry struct {
	meta domain.BlobMeta
	data []byte
}

type draftKey struct {
	accountID string
	draftID   string
}

// Store is a thread-safe in-memory implementation of core/seam/storage.Store.
type Store struct {
	mu     sync.RWMutex
	closed bool
	now    func() time.Time

	writing  map[string]bool
	accounts map[string]domain.Account

	events       []domain.EventEnvelope
	nextCursor   int64
	prunedBefore int64

	blobs       map[string]blobEntry
	idempotency map[string]domain.IdempotencyRecord
	drafts      map[draftKey]domain.ContentDraft
}

// Ensure *Store satisfies storage.Store at compile time.
var _ storage.Store = (*Store)(nil)

// New constructs a fresh in-memory Store ready for immediate use.
func New(opts ...Option) *Store {
	s := &Store{
		now:         time.Now,
		accounts:    make(map[string]domain.Account),
		blobs:       make(map[string]blobEntry),
		idempotency: make(map[string]domain.IdempotencyRecord),
		drafts:      make(map[draftKey]domain.ContentDraft),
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

func (s *Store) TryLockWrite(ctx context.Context, id string) (func(), error) {
	if err := checkCtx(ctx); err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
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
	delete(s.writing, accountID)
	for k := range s.drafts {
		if k.accountID == accountID {
			delete(s.drafts, k)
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
// -----------------------------------------------------------------------------
// 5. DraftStore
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
