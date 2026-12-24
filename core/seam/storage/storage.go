// Package storage defines the persistence port contracts for Society v2.
// Both the zero-dependency in-memory store (plugin/storage/memory) and the
// 6-table compact CBS store (plugin/storage/cbs) implement the same Store
// interface so core/engine stays storage-agnostic.
package storage

import (
	"context"
	"io"
	"slices"
	"time"

	"github.com/eslizn/society/core/domain"
)

// -----------------------------------------------------------------------------
// 1. AccountStore (CBS table: accounts)
// -----------------------------------------------------------------------------

// AccountFilter restricts AccountStore.ListAccounts queries.
type AccountFilter struct {
	Platform   string
	ProviderID string
	Status     domain.AccountStatus
	NodeID     string
}

// AccountStore persists account definitions, guardrail settings, and encrypted configs.
type AccountStore interface {
	CreateAccount(ctx context.Context, acc domain.Account) error
	GetAccount(ctx context.Context, accountID string) (domain.Account, error)
	UpdateAccount(ctx context.Context, acc domain.Account) error
	DeleteAccount(ctx context.Context, accountID string) error
	ListAccounts(ctx context.Context, filter AccountFilter) ([]domain.Account, error)
}

// -----------------------------------------------------------------------------
// 2. EventStore (CBS table: events)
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
	AppendEvent(ctx context.Context, ev domain.EventEnvelope) (domain.EventEnvelope, error)

	// ListEventsAfter returns events with cursor > afterCursor matching filter.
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
// 3. BlobStore (CBS table: blobs)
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
// 4. PluginStore & PluginKVStore (CBS tables: plugins, kv_config)
// -----------------------------------------------------------------------------

// PluginFilter narrows PluginStore.ListPlugins queries.
type PluginFilter struct {
	Kind    domain.PluginKind
	Enabled *bool
}

// PluginStore persists installed Goja / builtin / webhook plugin records.
type PluginStore interface {
	SavePlugin(ctx context.Context, rec domain.PluginRecord) error
	GetPlugin(ctx context.Context, pluginID string) (domain.PluginRecord, error)
	DeletePlugin(ctx context.Context, pluginID string) error
	ListPlugins(ctx context.Context, filter PluginFilter) ([]domain.PluginRecord, error)
}

// PluginKVEntry represents one key-value pair in a plugin's isolated namespace.
type PluginKVEntry struct {
	PluginID  string    `json:"plugin_id"`
	Key       string    `json:"key"`
	ValueJSON string    `json:"value_json"`
	UpdatedAt time.Time `json:"updated_at"`
}

// PluginKVStore provides per-plugin isolated key-value persistence.
type PluginKVStore interface {
	GetPluginKV(ctx context.Context, pluginID, key string) (PluginKVEntry, error)
	SetPluginKV(ctx context.Context, pluginID, key, valueJSON string, now time.Time) (PluginKVEntry, error)
	DeletePluginKV(ctx context.Context, pluginID, key string) error
	ListPluginKV(ctx context.Context, pluginID, prefix string, limit int) ([]PluginKVEntry, error)
	PurgePluginKV(ctx context.Context, pluginID string) error
}

// -----------------------------------------------------------------------------
// 5. ConfigStore (CBS table: kv_config with revision history)
// -----------------------------------------------------------------------------

// ConfigRevision represents one versioned persisted configuration entry (priority layer 3).
type ConfigRevision struct {
	Key       string    `json:"key"`
	ValueJSON string    `json:"value_json"`
	Revision  int64     `json:"revision"`
	UpdatedBy string    `json:"updated_by,omitempty"`
	UpdatedAt time.Time `json:"updated_at"`
}

// ConfigStore persists dynamic runtime configuration values and revision history.
type ConfigStore interface {
	GetConfig(ctx context.Context, key string) (ConfigRevision, error)
	SetConfig(ctx context.Context, key, valueJSON, updatedBy string, now time.Time) (ConfigRevision, error)
	DeleteConfig(ctx context.Context, key string) error
	ListConfig(ctx context.Context, prefix string) ([]ConfigRevision, error)
	ListConfigHistory(ctx context.Context, key string, limit int) ([]ConfigRevision, error)
}

// -----------------------------------------------------------------------------
// 6. IdempotencyStore (CBS table: idempotency_keys)
// -----------------------------------------------------------------------------

// IdempotencyStore caches 24h idempotency fingerprints and serialized results.
type IdempotencyStore interface {
	GetIdempotency(ctx context.Context, key string, now time.Time) (domain.IdempotencyRecord, error)
	PutIdempotency(ctx context.Context, rec domain.IdempotencyRecord) error
	PruneExpiredIdempotency(ctx context.Context, now time.Time) (int64, error)
}

// -----------------------------------------------------------------------------
// 7. Control-plane auxiliary stores (backed by namespaced kv_config in CBS)
// -----------------------------------------------------------------------------

// RemoteNodeFilter narrows RemoteNodeStore.ListRemoteNodes queries.
type RemoteNodeFilter struct {
	Status   domain.BridgeNodeStatus
	Platform string
}

// RemoteNodeStore persists remote bridge worker node registrations and heartbeats.
type RemoteNodeStore interface {
	UpsertRemoteNode(ctx context.Context, node domain.RemoteNodeInfo) error
	GetRemoteNode(ctx context.Context, nodeID string) (domain.RemoteNodeInfo, error)
	DeleteRemoteNode(ctx context.Context, nodeID string) error
	ListRemoteNodes(ctx context.Context, filter RemoteNodeFilter) ([]domain.RemoteNodeInfo, error)
}

// APIKeyRecord stores a hashed API/Bridge token without persisting plaintext secrets.
type APIKeyRecord struct {
	KeyID      string    `json:"key_id"`
	Name       string    `json:"name"`
	KeyHash    string    `json:"key_hash"` // SHA-256 hex digest of raw token
	Scopes     []string  `json:"scopes,omitempty"`
	Revoked    bool      `json:"revoked,omitempty"`
	CreatedAt  time.Time `json:"created_at"`
	ExpiresAt  time.Time `json:"expires_at,omitempty"`
	LastUsedAt time.Time `json:"last_used_at,omitempty"`
}

// APIKeyStore persists API and remote bridge authentication keys.
type APIKeyStore interface {
	SaveAPIKey(ctx context.Context, rec APIKeyRecord) error
	GetAPIKey(ctx context.Context, keyID string) (APIKeyRecord, error)
	GetAPIKeyByHash(ctx context.Context, keyHash string) (APIKeyRecord, error)
	DeleteAPIKey(ctx context.Context, keyID string) error
	ListAPIKeys(ctx context.Context) ([]APIKeyRecord, error)
}

// ScheduleRecord stores a persisted scheduled publication or recurring task trigger.
type ScheduleRecord struct {
	ScheduleID  string        `json:"schedule_id"`
	AccountID   string        `json:"account_id,omitempty"`
	Kind        string        `json:"kind"` // e.g. "publish", "cron"
	CronSpec    string        `json:"cron_spec,omitempty"`
	RunAt       time.Time     `json:"run_at,omitempty"`
	PayloadJSON string        `json:"payload_json,omitempty"`
	Status      string        `json:"status"` // "pending"|"running"|"completed"|"failed"|"cancelled"
	LastError   string        `json:"last_error,omitempty"`
	CreatedAt   time.Time     `json:"created_at"`
	UpdatedAt   time.Time     `json:"updated_at"`
	Extras      domain.Extras `json:"extras,omitempty"`
}

// ScheduleStore persists scheduled publications and deferred jobs.
type ScheduleStore interface {
	SaveSchedule(ctx context.Context, rec ScheduleRecord) error
	GetSchedule(ctx context.Context, scheduleID string) (ScheduleRecord, error)
	DeleteSchedule(ctx context.Context, scheduleID string) error
	ListSchedules(ctx context.Context, accountID string) ([]ScheduleRecord, error)
	ListDueSchedules(ctx context.Context, now time.Time, limit int) ([]ScheduleRecord, error)
}

// DraftStore persists unpublished content drafts.
type DraftStore interface {
	SaveDraft(ctx context.Context, draft domain.ContentDraft) error
	GetDraft(ctx context.Context, accountID, draftID string) (domain.ContentDraft, error)
	DeleteDraft(ctx context.Context, accountID, draftID string) error
	ListDrafts(ctx context.Context, accountID string) ([]domain.ContentDraft, error)
}

// RecordEntry holds one generic namespaced JSON document in RecordStore.
type RecordEntry struct {
	Namespace   string    `json:"namespace"`
	ID          string    `json:"id"`
	PayloadJSON string    `json:"payload_json"`
	UpdatedAt   time.Time `json:"updated_at"`
}

// RecordStore provides generic namespaced JSON document storage mapped onto kv_config.
type RecordStore interface {
	PutRecord(ctx context.Context, namespace, id, payloadJSON string, now time.Time) error
	GetRecord(ctx context.Context, namespace, id string) (RecordEntry, error)
	DeleteRecord(ctx context.Context, namespace, id string) error
	ListRecords(ctx context.Context, namespace, prefix string, limit int) ([]RecordEntry, error)
}

// Store is the unified persistence port implemented by both memory and CBS storage plugins.
type Store interface {
	AccountStore
	EventStore
	BlobStore
	PluginStore
	PluginKVStore
	ConfigStore
	IdempotencyStore
	RemoteNodeStore
	APIKeyStore
	ScheduleStore
	DraftStore
	RecordStore

	Ping(ctx context.Context) error
	Close() error
}
