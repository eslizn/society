// Package storage defines the persistence port contracts for Society.
// Both the built-in zero-dependency in-memory store (core/storage/memory) and
// custom persistence adapters implement Store so core/engine stays storage-agnostic.
package storage

import (
	"context"
	"io"
	"slices"
	"time"

	"github.com/eslizn/society/core/capability"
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
	// TryLockWrite reserves (accountID, bucket) across engines sharing this store.
	// Contention returns domain.ErrCooldownActive immediately.
	TryLockWrite(ctx context.Context, id string, bucket capability.CooldownBucket) (release func(), err error)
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
	AppendEvent(ctx context.Context, ev domain.EventEnvelope) (domain.EventEnvelope, error)
	ListEventsAfter(ctx context.Context, afterCursor int64, filter EventFilter, limit int) ([]domain.EventEnvelope, error)
	EarliestCursor(ctx context.Context) (int64, error)
	LatestCursor(ctx context.Context) (int64, error)
	PruneEventsBefore(ctx context.Context, minCursor int64) (int64, error)
}

// -----------------------------------------------------------------------------
// 3. BlobStore (streaming)
// -----------------------------------------------------------------------------

// BlobStore persists content-addressed media blobs keyed by lowercase SHA-256 hex digest.
type BlobStore interface {
	PutBlobStream(ctx context.Context, meta domain.BlobMeta, r io.Reader) (stored domain.BlobMeta, deduplicated bool, err error)
	OpenBlob(ctx context.Context, sha256 string) (domain.ReadSeekCloser, domain.BlobMeta, error)
	GetBlobMeta(ctx context.Context, sha256 string) (domain.BlobMeta, error)
	DeleteBlob(ctx context.Context, sha256 string) error
}

// -----------------------------------------------------------------------------
// 4. IdempotencyStore
// -----------------------------------------------------------------------------

// IdempotencyStore caches 24h idempotency fingerprints and serialized results.
type IdempotencyStore interface {
	CompareAndSwapIdempotency(ctx context.Context, expected, next domain.IdempotencyRecord, now time.Time) (bool, error)
	GetIdempotency(ctx context.Context, key string, now time.Time) (domain.IdempotencyRecord, error)
	PutIdempotency(ctx context.Context, rec domain.IdempotencyRecord) error
	PruneExpiredIdempotency(ctx context.Context, now time.Time) (int64, error)
}

// -----------------------------------------------------------------------------
// 5. DraftStore (with atomic scheduled claim)
// -----------------------------------------------------------------------------

// DraftStore persists local/remote drafts and scheduled publishing state machines.
type DraftStore interface {
	SaveDraft(ctx context.Context, draft domain.ContentDraft) error
	GetDraft(ctx context.Context, accountID, draftID string) (domain.ContentDraft, error)
	DeleteDraft(ctx context.Context, accountID, draftID string) error
	ListDrafts(ctx context.Context, accountID string) ([]domain.ContentDraft, error)
	// ClaimDueScheduledDrafts atomically transitions due scheduled drafts (or
	// expired publishing leases) for accountID into DraftStatePublishing.
	ClaimDueScheduledDrafts(ctx context.Context, accountID string, now time.Time, leaseTTL time.Duration, limit int) ([]domain.ContentDraft, error)
}

// -----------------------------------------------------------------------------
// 6. WatchStore
// -----------------------------------------------------------------------------

// WatchStore persists engine-managed WatchRules and pinned-post-safe watermarks.
type WatchStore interface {
	SaveWatch(ctx context.Context, rule domain.WatchRule) error
	GetWatch(ctx context.Context, accountID, ruleID string) (domain.WatchRule, error)
	DeleteWatch(ctx context.Context, accountID, ruleID string) error
	ListWatches(ctx context.Context, accountID string) ([]domain.WatchRule, error)
}

// -----------------------------------------------------------------------------
// 7. MediaCacheStore
// -----------------------------------------------------------------------------

// MediaCacheStore caches reusable platform-uploaded ProviderMediaIDs / RemoteURLs.
// Providers with single-use tickets set MediaPolicy.ReusableMediaTTL = 0 and bypass this store.
type MediaCacheStore interface {
	GetCachedMedia(ctx context.Context, accountID, purpose, sha256 string, now time.Time) (domain.MediaRef, bool, error)
	PutCachedMedia(ctx context.Context, accountID, purpose, sha256 string, ref domain.MediaRef, expiresAt time.Time) error
	PruneExpiredMediaCache(ctx context.Context, now time.Time) (int64, error)
}

// Store is the mandatory composed persistence contract implemented by
// core/storage/memory and custom persistence adapters.
type Store interface {
	AccountStore
	EventStore
	BlobStore
	IdempotencyStore
	DraftStore
	WatchStore
	MediaCacheStore

	Ping(ctx context.Context) error
	Close() error
}
