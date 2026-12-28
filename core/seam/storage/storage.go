// Package storage defines the persistence port contracts for Society v2.
// Both the built-in zero-dependency in-memory store (core/storage/memory) and
// custom persistence adapters implement Store so core/engine stays storage-agnostic.
package storage

import (
	"context"
	"io"
	"slices"
	"time"

	"github.com/eslizn/society/core/domain"
)

// -----------------------------------------------------------------------------
// 1. AccountStore
// -----------------------------------------------------------------------------

// AccountFilter restricts AccountStore.ListAccounts queries.
type AccountFilter struct {
	Platform   string
	ProviderID string
	Status     domain.AccountStatus
}

// AccountStore persists account definitions, guardrail settings, and encrypted configs.
type AccountStore interface {
	CreateAccount(ctx context.Context, acc domain.Account) error
	GetAccount(ctx context.Context, accountID string) (domain.Account, error)
	UpdateAccount(ctx context.Context, acc domain.Account) error
	// MutateAccount serializes read-modify-write against all account updates.
	// The callback must not call the store. An error aborts the mutation.
	MutateAccount(ctx context.Context, id string, change func(*domain.Account) error) (domain.Account, error)
	// TryLockWrite reserves an account across engines sharing this store.
	// Return ErrCooldownActive immediately on contention. The caller releases
	// the reservation after committing the cooldown or abandoning the write.
	TryLockWrite(ctx context.Context, id string) (release func(), err error)
	DeleteAccount(ctx context.Context, accountID string) error
	ListAccounts(ctx context.Context, filter AccountFilter) ([]domain.Account, error)
}

// -----------------------------------------------------------------------------
// 2. EventStore
// -----------------------------------------------------------------------------

// EventFilter narrows cursor-ordered event queries and live subscriptions.
type EventFilter struct {
	AccountIDs []string
	Platforms  []string
	Topics     []string
}

// Matches reports whether ev satisfies f.
func (f EventFilter) Matches(ev domain.EventEnvelope) bool {
	if len(f.AccountIDs) > 0 && !slices.Contains(f.AccountIDs, ev.AccountID) {
		return false
	}
	if len(f.Platforms) > 0 && !slices.Contains(f.Platforms, ev.Platform) {
		return false
	}
	if len(f.Topics) > 0 && !slices.Contains(f.Topics, ev.Topic) {
		return false
	}
	return true
}

// EventStore persists monotonic cursor-ordered domain events supporting replay
// and explicit cursor expiration checks.
type EventStore interface {
	// AppendEvent assigns the next monotonic cursor (> 0) and persists ev.
	// Publishing a cursor must make all earlier retained events readable.
	AppendEvent(ctx context.Context, ev domain.EventEnvelope) (domain.EventEnvelope, error)

	// ListEventsAfter returns matching events in strictly increasing cursor order
	// after afterCursor. An empty page means no further matching events.
	// If afterCursor > 0 and afterCursor < EarliestCursor()-1 (when retained events
	// exist and earlier cursors were pruned), implementations MUST return
	// domain.ErrCursorExpired (optionally wrapped with earliest_cursor details).
	ListEventsAfter(ctx context.Context, afterCursor int64, filter EventFilter, limit int) ([]domain.EventEnvelope, error)

	// EarliestCursor returns the smallest retained cursor (0 if store is empty).
	EarliestCursor(ctx context.Context) (int64, error)

	// LatestCursor returns the highest assigned cursor (0 if no events ever appended).
	LatestCursor(ctx context.Context) (int64, error)

	// PruneEventsBefore deletes retained events with cursor < minCursor, advancing EarliestCursor.
	PruneEventsBefore(ctx context.Context, minCursor int64) (int64, error)
}

// -----------------------------------------------------------------------------
// 3. BlobStore
// -----------------------------------------------------------------------------

// BlobStore persists content-addressed media blobs keyed by lowercase SHA-256 hex digest.
type BlobStore interface {
	// PutBlob stores data under its SHA-256 digest, returning stored metadata and
	// deduplicated=true if an identical digest already existed.
	PutBlob(ctx context.Context, meta domain.BlobMeta, data []byte) (stored domain.BlobMeta, deduplicated bool, err error)
	GetBlob(ctx context.Context, sha256 string) (io.ReadCloser, domain.BlobMeta, error)
	GetBlobMeta(ctx context.Context, sha256 string) (domain.BlobMeta, error)
	DeleteBlob(ctx context.Context, sha256 string) error
}

// -----------------------------------------------------------------------------
// 4. IdempotencyStore
// -----------------------------------------------------------------------------

// IdempotencyStore caches 24h idempotency fingerprints and serialized results.
type IdempotencyStore interface {
	// CompareAndSwapIdempotency atomically checks the expected attempt and state
	// and replaces it. Empty expected.Key matches only absent or expired records.
	// Contention returns false, nil. Pending and unknown never expire.
	CompareAndSwapIdempotency(ctx context.Context, expected, next domain.IdempotencyRecord, now time.Time) (bool, error)
	GetIdempotency(ctx context.Context, key string, now time.Time) (domain.IdempotencyRecord, error)
	PutIdempotency(ctx context.Context, rec domain.IdempotencyRecord) error
	PruneExpiredIdempotency(ctx context.Context, now time.Time) (int64, error)
}

// -----------------------------------------------------------------------------
// 5. DraftStore
// -----------------------------------------------------------------------------

// DraftStore persists unpublished content drafts.
type DraftStore interface {
	SaveDraft(ctx context.Context, draft domain.ContentDraft) error
	GetDraft(ctx context.Context, accountID, draftID string) (domain.ContentDraft, error)
	DeleteDraft(ctx context.Context, accountID, draftID string) error
	ListDrafts(ctx context.Context, accountID string) ([]domain.ContentDraft, error)
}

// Store is the unified persistence port implemented by core/storage/memory and
// custom persistence adapters.
type Store interface {
	AccountStore
	EventStore
	BlobStore
	IdempotencyStore
	DraftStore

	Ping(ctx context.Context) error
	Close() error
}
