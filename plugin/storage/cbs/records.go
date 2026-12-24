package cbsstore

import (
	"context"
	"database/sql"
	"encoding/json"
	stderrors "errors"
	"fmt"
	"net/url"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/eslizn/society/core/domain"
	"github.com/eslizn/society/core/seam/storage"
)

const (
	domPlugin      = "plugin"
	domPluginKVPfx = "plugin_kv:"
	domIdempotency = "idempotency"
	domRemoteNode  = "remote_node"
	domAPIKey      = "apikey"
	domSchedule    = "schedule"
	domDraft       = "draft"
	domRecordPfx   = "rec:"
)

func upsertRecordTx(ctx context.Context, tx *sql.Tx, dom, key, status, body, meta, ts string) error {
	if _, err := tx.ExecContext(ctx, `DELETE FROM records WHERE dom = ? AND k = ?`, dom, key); err != nil {
		return fmt.Errorf("cbsstore: delete prior record (%s/%s): %w", dom, key, err)
	}
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO records(dom,k,ver,cur,status,body,meta,ts) VALUES (?,?,1,1,?,?,?,?)`,
		dom, key, status, body, meta, ts,
	); err != nil {
		return fmt.Errorf("cbsstore: insert record (%s/%s): %w", dom, key, err)
	}
	return nil
}

func (s *Store) upsertRecord(ctx context.Context, dom, key, status, body, meta, ts string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("cbsstore: begin upsert record tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	if err := upsertRecordTx(ctx, tx, dom, key, status, body, meta, ts); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) getRecordBody(ctx context.Context, dom, key string) (body, meta, ts string, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	err = s.db.QueryRowContext(ctx,
		`SELECT body, meta, ts FROM records WHERE dom = ? AND k = ? AND cur = 1`, dom, key,
	).Scan(&body, &meta, &ts)
	if stderrors.Is(err, sql.ErrNoRows) {
		return "", "", "", domain.WrapError(domain.ErrNotFound, fmt.Sprintf("record %s/%q not found", dom, key))
	}
	if err != nil {
		return "", "", "", fmt.Errorf("cbsstore: get record (%s/%s): %w", dom, key, err)
	}
	return body, meta, ts, nil
}

func (s *Store) deleteRecord(ctx context.Context, dom, key string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if _, err := s.db.ExecContext(ctx, `DELETE FROM records WHERE dom = ? AND k = ?`, dom, key); err != nil {
		return fmt.Errorf("cbsstore: delete record (%s/%s): %w", dom, key, err)
	}
	return nil
}

// -----------------------------------------------------------------------------
// 5. PluginStore (records dom='plugin')
// -----------------------------------------------------------------------------

// SavePlugin inserts or replaces a plugin record.
func (s *Store) SavePlugin(ctx context.Context, rec domain.PluginRecord) error {
	if strings.TrimSpace(rec.PluginID) == "" {
		return domain.WrapError(domain.ErrInvalidArgument, "plugin_id is required")
	}
	raw, err := json.Marshal(rec)
	if err != nil {
		return domain.WrapError(domain.ErrInvalidArgument, fmt.Sprintf("marshal plugin: %v", err))
	}
	status := "disabled"
	if rec.Enabled {
		status = "enabled"
	}
	ts := rec.UpdatedAt
	if ts.IsZero() {
		ts = time.Now().UTC()
	}
	return s.upsertRecord(ctx, domPlugin, rec.PluginID, status, string(raw), string(rec.Kind), formatTime(ts))
}

// GetPlugin loads a plugin record by plugin_id, or returns domain.ErrNotFound.
func (s *Store) GetPlugin(ctx context.Context, pluginID string) (domain.PluginRecord, error) {
	if strings.TrimSpace(pluginID) == "" {
		return domain.PluginRecord{}, domain.WrapError(domain.ErrInvalidArgument, "plugin_id is required")
	}
	body, _, _, err := s.getRecordBody(ctx, domPlugin, pluginID)
	if err != nil {
		return domain.PluginRecord{}, err
	}
	var rec domain.PluginRecord
	if err := json.Unmarshal([]byte(body), &rec); err != nil {
		return domain.PluginRecord{}, fmt.Errorf("cbsstore: decode plugin: %w", err)
	}
	return rec, nil
}

// DeletePlugin deletes a plugin record by plugin_id.
func (s *Store) DeletePlugin(ctx context.Context, pluginID string) error {
	if strings.TrimSpace(pluginID) == "" {
		return domain.WrapError(domain.ErrInvalidArgument, "plugin_id is required")
	}
	return s.deleteRecord(ctx, domPlugin, pluginID)
}

// ListPlugins returns all plugins matching filter ordered by plugin_id ASC.
func (s *Store) ListPlugins(ctx context.Context, filter storage.PluginFilter) ([]domain.PluginRecord, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	rows, err := s.db.QueryContext(ctx,
		`SELECT body FROM records WHERE dom = ? AND cur = 1 ORDER BY k ASC`, domPlugin,
	)
	if err != nil {
		return nil, fmt.Errorf("cbsstore: list plugins: %w", err)
	}
	defer rows.Close()

	var out []domain.PluginRecord
	for rows.Next() {
		var body string
		if err := rows.Scan(&body); err != nil {
			return nil, fmt.Errorf("cbsstore: scan plugin: %w", err)
		}
		var rec domain.PluginRecord
		if err := json.Unmarshal([]byte(body), &rec); err != nil {
			return nil, fmt.Errorf("cbsstore: decode plugin: %w", err)
		}
		if filter.Kind != "" && rec.Kind != filter.Kind {
			continue
		}
		if filter.Enabled != nil && rec.Enabled != *filter.Enabled {
			continue
		}
		out = append(out, rec)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("cbsstore: iterate plugins: %w", err)
	}
	return out, nil
}

// -----------------------------------------------------------------------------
// 6. PluginKVStore (records dom='plugin_kv:<pluginID>')
// -----------------------------------------------------------------------------

func pluginKVDom(pluginID string) string {
	return domPluginKVPfx + pluginID
}

// GetPluginKV retrieves one KV entry in a plugin's isolated namespace, or domain.ErrNotFound.
func (s *Store) GetPluginKV(ctx context.Context, pluginID, key string) (storage.PluginKVEntry, error) {
	if strings.TrimSpace(pluginID) == "" || strings.TrimSpace(key) == "" {
		return storage.PluginKVEntry{}, domain.WrapError(domain.ErrInvalidArgument, "plugin_id and key are required")
	}
	body, _, ts, err := s.getRecordBody(ctx, pluginKVDom(pluginID), key)
	if err != nil {
		return storage.PluginKVEntry{}, err
	}
	return storage.PluginKVEntry{
		PluginID:  pluginID,
		Key:       key,
		ValueJSON: body,
		UpdatedAt: parseTime(ts),
	}, nil
}

// SetPluginKV stores or updates one KV entry in a plugin's isolated namespace.
func (s *Store) SetPluginKV(ctx context.Context, pluginID, key, valueJSON string, now time.Time) (storage.PluginKVEntry, error) {
	if strings.TrimSpace(pluginID) == "" || strings.TrimSpace(key) == "" {
		return storage.PluginKVEntry{}, domain.WrapError(domain.ErrInvalidArgument, "plugin_id and key are required")
	}
	if now.IsZero() {
		now = time.Now().UTC()
	} else {
		now = now.UTC()
	}
	if err := s.upsertRecord(ctx, pluginKVDom(pluginID), key, "active", valueJSON, "", formatTime(now)); err != nil {
		return storage.PluginKVEntry{}, err
	}
	return storage.PluginKVEntry{
		PluginID:  pluginID,
		Key:       key,
		ValueJSON: valueJSON,
		UpdatedAt: now,
	}, nil
}

// DeletePluginKV deletes one key from a plugin's KV namespace.
func (s *Store) DeletePluginKV(ctx context.Context, pluginID, key string) error {
	if strings.TrimSpace(pluginID) == "" || strings.TrimSpace(key) == "" {
		return domain.WrapError(domain.ErrInvalidArgument, "plugin_id and key are required")
	}
	return s.deleteRecord(ctx, pluginKVDom(pluginID), key)
}

// ListPluginKV lists KV entries in a plugin's namespace matching prefix, ordered by key ASC.
func (s *Store) ListPluginKV(ctx context.Context, pluginID, prefix string, limit int) ([]storage.PluginKVEntry, error) {
	if strings.TrimSpace(pluginID) == "" {
		return nil, domain.WrapError(domain.ErrInvalidArgument, "plugin_id is required")
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	rows, err := s.db.QueryContext(ctx,
		`SELECT k, body, ts FROM records WHERE dom = ? AND cur = 1 ORDER BY k ASC`, pluginKVDom(pluginID),
	)
	if err != nil {
		return nil, fmt.Errorf("cbsstore: list plugin kv: %w", err)
	}
	defer rows.Close()

	var out []storage.PluginKVEntry
	for rows.Next() {
		var k, body, ts string
		if err := rows.Scan(&k, &body, &ts); err != nil {
			return nil, fmt.Errorf("cbsstore: scan plugin kv: %w", err)
		}
		if prefix != "" && !strings.HasPrefix(k, prefix) {
			continue
		}
		out = append(out, storage.PluginKVEntry{
			PluginID:  pluginID,
			Key:       k,
			ValueJSON: body,
			UpdatedAt: parseTime(ts),
		})
		if limit > 0 && len(out) >= limit {
			break
		}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("cbsstore: iterate plugin kv: %w", err)
	}
	return out, nil
}

// PurgePluginKV removes all KV entries belonging to pluginID.
func (s *Store) PurgePluginKV(ctx context.Context, pluginID string) error {
	if strings.TrimSpace(pluginID) == "" {
		return domain.WrapError(domain.ErrInvalidArgument, "plugin_id is required")
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	if _, err := s.db.ExecContext(ctx, `DELETE FROM records WHERE dom = ?`, pluginKVDom(pluginID)); err != nil {
		return fmt.Errorf("cbsstore: purge plugin kv: %w", err)
	}
	return nil
}

// -----------------------------------------------------------------------------
// 7. IdempotencyStore (records dom='idempotency', 24h TTL + conflict detection)
// -----------------------------------------------------------------------------

// GetIdempotency retrieves a non-expired idempotency record by key, or domain.ErrNotFound.
func (s *Store) GetIdempotency(ctx context.Context, key string, now time.Time) (domain.IdempotencyRecord, error) {
	if strings.TrimSpace(key) == "" {
		return domain.IdempotencyRecord{}, domain.WrapError(domain.ErrInvalidArgument, "idempotency key is required")
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}

	body, _, _, err := s.getRecordBody(ctx, domIdempotency, key)
	if err != nil {
		return domain.IdempotencyRecord{}, err
	}
	var rec domain.IdempotencyRecord
	if err := json.Unmarshal([]byte(body), &rec); err != nil {
		return domain.IdempotencyRecord{}, fmt.Errorf("cbsstore: decode idempotency record: %w", err)
	}
	if rec.IsExpired(now) {
		return domain.IdempotencyRecord{}, domain.WrapError(domain.ErrNotFound, fmt.Sprintf("idempotency key %q expired", key))
	}
	return rec, nil
}

// PutIdempotency inserts a 24h-TTL idempotency record.
// If an unexpired record already exists for the same key:
//   - returns domain.ErrIdempotencyConflict if its RequestHash differs
//   - returns domain.ErrAlreadyExists if its RequestHash matches
//
// If an existing record is expired as of rec.CreatedAt, it is atomically replaced.
func (s *Store) PutIdempotency(ctx context.Context, rec domain.IdempotencyRecord) error {
	if strings.TrimSpace(rec.Key) == "" {
		return domain.WrapError(domain.ErrInvalidArgument, "idempotency key is required")
	}
	if rec.CreatedAt.IsZero() {
		rec.CreatedAt = time.Now().UTC()
	} else {
		rec.CreatedAt = rec.CreatedAt.UTC()
	}
	if rec.ExpiresAt.IsZero() {
		rec.ExpiresAt = rec.CreatedAt.Add(domain.DefaultIdempotencyTTL)
	} else {
		rec.ExpiresAt = rec.ExpiresAt.UTC()
	}

	raw, err := json.Marshal(rec)
	if err != nil {
		return domain.WrapError(domain.ErrInvalidArgument, fmt.Sprintf("marshal idempotency record: %v", err))
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("cbsstore: begin put idempotency tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	var existingBody string
	err = tx.QueryRowContext(ctx,
		`SELECT body FROM records WHERE dom = ? AND k = ? AND cur = 1`, domIdempotency, rec.Key,
	).Scan(&existingBody)
	if err == nil {
		var existing domain.IdempotencyRecord
		if uerr := json.Unmarshal([]byte(existingBody), &existing); uerr == nil && !existing.IsExpired(rec.CreatedAt) {
			if existing.RequestHash != "" && rec.RequestHash != "" && existing.RequestHash != rec.RequestHash {
				return domain.WrapError(
					domain.ErrIdempotencyConflict,
					fmt.Sprintf("idempotency key %q already used with a different request hash", rec.Key),
					domain.WithDetail("idempotency_key", rec.Key),
				)
			}
			return domain.WrapError(
				domain.ErrAlreadyExists,
				fmt.Sprintf("idempotency key %q already exists", rec.Key),
			)
		}
	} else if !stderrors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("cbsstore: check existing idempotency key: %w", err)
	}

	if err := upsertRecordTx(ctx, tx, domIdempotency, rec.Key, "active", string(raw), rec.RequestHash, formatTime(rec.ExpiresAt)); err != nil {
		return err
	}
	return tx.Commit()
}

// PruneExpiredIdempotency deletes all idempotency records expired at or before now.
func (s *Store) PruneExpiredIdempotency(ctx context.Context, now time.Time) (int64, error) {
	if now.IsZero() {
		now = time.Now().UTC()
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, fmt.Errorf("cbsstore: begin prune idempotency tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	rows, err := tx.QueryContext(ctx,
		`SELECT id, body FROM records WHERE dom = ?`, domIdempotency,
	)
	if err != nil {
		return 0, fmt.Errorf("cbsstore: select idempotency records for prune: %w", err)
	}
	var expiredIDs []int64
	for rows.Next() {
		var id int64
		var body string
		if err := rows.Scan(&id, &body); err != nil {
			_ = rows.Close()
			return 0, fmt.Errorf("cbsstore: scan idempotency record: %w", err)
		}
		var rec domain.IdempotencyRecord
		if json.Unmarshal([]byte(body), &rec) == nil && rec.IsExpired(now) {
			expiredIDs = append(expiredIDs, id)
		}
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return 0, fmt.Errorf("cbsstore: iterate idempotency records: %w", err)
	}
	_ = rows.Close()

	for _, id := range expiredIDs {
		if _, err := tx.ExecContext(ctx, `DELETE FROM records WHERE id = ?`, id); err != nil {
			return 0, fmt.Errorf("cbsstore: delete expired idempotency record: %w", err)
		}
	}
	if err := tx.Commit(); err != nil {
		return 0, fmt.Errorf("cbsstore: commit prune idempotency: %w", err)
	}
	return int64(len(expiredIDs)), nil
}

// -----------------------------------------------------------------------------
// 8. RemoteNodeStore (records dom='remote_node')
// -----------------------------------------------------------------------------

// UpsertRemoteNode inserts or updates a remote bridge worker node registration.
func (s *Store) UpsertRemoteNode(ctx context.Context, node domain.RemoteNodeInfo) error {
	if strings.TrimSpace(node.NodeID) == "" {
		return domain.WrapError(domain.ErrInvalidArgument, "node_id is required")
	}
	raw, err := json.Marshal(node)
	if err != nil {
		return domain.WrapError(domain.ErrInvalidArgument, fmt.Sprintf("marshal remote node: %v", err))
	}
	ts := node.LastHeartbeatAt
	if ts.IsZero() {
		ts = time.Now().UTC()
	}
	return s.upsertRecord(ctx, domRemoteNode, node.NodeID, string(node.Status), string(raw), "", formatTime(ts))
}

// GetRemoteNode loads a remote node by node_id, or domain.ErrNotFound.
func (s *Store) GetRemoteNode(ctx context.Context, nodeID string) (domain.RemoteNodeInfo, error) {
	if strings.TrimSpace(nodeID) == "" {
		return domain.RemoteNodeInfo{}, domain.WrapError(domain.ErrInvalidArgument, "node_id is required")
	}
	body, _, _, err := s.getRecordBody(ctx, domRemoteNode, nodeID)
	if err != nil {
		return domain.RemoteNodeInfo{}, err
	}
	var node domain.RemoteNodeInfo
	if err := json.Unmarshal([]byte(body), &node); err != nil {
		return domain.RemoteNodeInfo{}, fmt.Errorf("cbsstore: decode remote node: %w", err)
	}
	return node, nil
}

// DeleteRemoteNode deletes a remote node by node_id.
func (s *Store) DeleteRemoteNode(ctx context.Context, nodeID string) error {
	if strings.TrimSpace(nodeID) == "" {
		return domain.WrapError(domain.ErrInvalidArgument, "node_id is required")
	}
	return s.deleteRecord(ctx, domRemoteNode, nodeID)
}

// ListRemoteNodes returns remote nodes matching filter ordered by node_id ASC.
func (s *Store) ListRemoteNodes(ctx context.Context, filter storage.RemoteNodeFilter) ([]domain.RemoteNodeInfo, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	rows, err := s.db.QueryContext(ctx,
		`SELECT body FROM records WHERE dom = ? AND cur = 1 ORDER BY k ASC`, domRemoteNode,
	)
	if err != nil {
		return nil, fmt.Errorf("cbsstore: list remote nodes: %w", err)
	}
	defer rows.Close()

	var out []domain.RemoteNodeInfo
	for rows.Next() {
		var body string
		if err := rows.Scan(&body); err != nil {
			return nil, fmt.Errorf("cbsstore: scan remote node: %w", err)
		}
		var node domain.RemoteNodeInfo
		if err := json.Unmarshal([]byte(body), &node); err != nil {
			return nil, fmt.Errorf("cbsstore: decode remote node: %w", err)
		}
		if filter.Status != "" && node.Status != filter.Status {
			continue
		}
		if filter.Platform != "" && !slices.Contains(node.Platforms, filter.Platform) {
			continue
		}
		out = append(out, node)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("cbsstore: iterate remote nodes: %w", err)
	}
	return out, nil
}

// -----------------------------------------------------------------------------
// 9. APIKeyStore (records dom='apikey', meta=key_hash)
// -----------------------------------------------------------------------------

// SaveAPIKey inserts or replaces a hashed API key record.
func (s *Store) SaveAPIKey(ctx context.Context, rec storage.APIKeyRecord) error {
	if strings.TrimSpace(rec.KeyID) == "" {
		return domain.WrapError(domain.ErrInvalidArgument, "key_id is required")
	}
	raw, err := json.Marshal(rec)
	if err != nil {
		return domain.WrapError(domain.ErrInvalidArgument, fmt.Sprintf("marshal api key: %v", err))
	}
	status := "active"
	if rec.Revoked {
		status = "revoked"
	}
	ts := rec.CreatedAt
	if ts.IsZero() {
		ts = time.Now().UTC()
	}
	return s.upsertRecord(ctx, domAPIKey, rec.KeyID, status, string(raw), rec.KeyHash, formatTime(ts))
}

// GetAPIKey retrieves an API key record by key_id, or domain.ErrNotFound.
func (s *Store) GetAPIKey(ctx context.Context, keyID string) (storage.APIKeyRecord, error) {
	if strings.TrimSpace(keyID) == "" {
		return storage.APIKeyRecord{}, domain.WrapError(domain.ErrInvalidArgument, "key_id is required")
	}
	body, _, _, err := s.getRecordBody(ctx, domAPIKey, keyID)
	if err != nil {
		return storage.APIKeyRecord{}, err
	}
	var rec storage.APIKeyRecord
	if err := json.Unmarshal([]byte(body), &rec); err != nil {
		return storage.APIKeyRecord{}, fmt.Errorf("cbsstore: decode api key: %w", err)
	}
	return rec, nil
}

// GetAPIKeyByHash retrieves an API key record by its SHA-256 key_hash, or domain.ErrNotFound.
func (s *Store) GetAPIKeyByHash(ctx context.Context, keyHash string) (storage.APIKeyRecord, error) {
	if strings.TrimSpace(keyHash) == "" {
		return storage.APIKeyRecord{}, domain.WrapError(domain.ErrInvalidArgument, "key_hash is required")
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	var body string
	err := s.db.QueryRowContext(ctx,
		`SELECT body FROM records WHERE dom = ? AND cur = 1 AND meta = ? LIMIT 1`, domAPIKey, keyHash,
	).Scan(&body)
	if stderrors.Is(err, sql.ErrNoRows) {
		return storage.APIKeyRecord{}, domain.WrapError(domain.ErrNotFound, "api key not found")
	}
	if err != nil {
		return storage.APIKeyRecord{}, fmt.Errorf("cbsstore: get api key by hash: %w", err)
	}
	var rec storage.APIKeyRecord
	if err := json.Unmarshal([]byte(body), &rec); err != nil {
		return storage.APIKeyRecord{}, fmt.Errorf("cbsstore: decode api key: %w", err)
	}
	return rec, nil
}

// DeleteAPIKey deletes an API key by key_id.
func (s *Store) DeleteAPIKey(ctx context.Context, keyID string) error {
	if strings.TrimSpace(keyID) == "" {
		return domain.WrapError(domain.ErrInvalidArgument, "key_id is required")
	}
	return s.deleteRecord(ctx, domAPIKey, keyID)
}

// ListAPIKeys returns all API key records ordered by key_id ASC.
func (s *Store) ListAPIKeys(ctx context.Context) ([]storage.APIKeyRecord, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	rows, err := s.db.QueryContext(ctx,
		`SELECT body FROM records WHERE dom = ? AND cur = 1 ORDER BY k ASC`, domAPIKey,
	)
	if err != nil {
		return nil, fmt.Errorf("cbsstore: list api keys: %w", err)
	}
	defer rows.Close()

	var out []storage.APIKeyRecord
	for rows.Next() {
		var body string
		if err := rows.Scan(&body); err != nil {
			return nil, fmt.Errorf("cbsstore: scan api key: %w", err)
		}
		var rec storage.APIKeyRecord
		if err := json.Unmarshal([]byte(body), &rec); err != nil {
			return nil, fmt.Errorf("cbsstore: decode api key: %w", err)
		}
		out = append(out, rec)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("cbsstore: iterate api keys: %w", err)
	}
	return out, nil
}

// -----------------------------------------------------------------------------
// 10. ScheduleStore (records dom='schedule')
// -----------------------------------------------------------------------------

// SaveSchedule inserts or replaces a scheduled job record.
func (s *Store) SaveSchedule(ctx context.Context, rec storage.ScheduleRecord) error {
	if strings.TrimSpace(rec.ScheduleID) == "" {
		return domain.WrapError(domain.ErrInvalidArgument, "schedule_id is required")
	}
	raw, err := json.Marshal(rec)
	if err != nil {
		return domain.WrapError(domain.ErrInvalidArgument, fmt.Sprintf("marshal schedule: %v", err))
	}
	ts := rec.UpdatedAt
	if ts.IsZero() {
		ts = time.Now().UTC()
	}
	return s.upsertRecord(ctx, domSchedule, rec.ScheduleID, rec.Status, string(raw), rec.AccountID, formatTime(ts))
}

// GetSchedule retrieves a schedule record by schedule_id, or domain.ErrNotFound.
func (s *Store) GetSchedule(ctx context.Context, scheduleID string) (storage.ScheduleRecord, error) {
	if strings.TrimSpace(scheduleID) == "" {
		return storage.ScheduleRecord{}, domain.WrapError(domain.ErrInvalidArgument, "schedule_id is required")
	}
	body, _, _, err := s.getRecordBody(ctx, domSchedule, scheduleID)
	if err != nil {
		return storage.ScheduleRecord{}, err
	}
	var rec storage.ScheduleRecord
	if err := json.Unmarshal([]byte(body), &rec); err != nil {
		return storage.ScheduleRecord{}, fmt.Errorf("cbsstore: decode schedule: %w", err)
	}
	return rec, nil
}

// DeleteSchedule deletes a schedule record by schedule_id.
func (s *Store) DeleteSchedule(ctx context.Context, scheduleID string) error {
	if strings.TrimSpace(scheduleID) == "" {
		return domain.WrapError(domain.ErrInvalidArgument, "schedule_id is required")
	}
	return s.deleteRecord(ctx, domSchedule, scheduleID)
}

// ListSchedules returns all schedules, optionally filtered by accountID, ordered by schedule_id ASC.
func (s *Store) ListSchedules(ctx context.Context, accountID string) ([]storage.ScheduleRecord, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	rows, err := s.db.QueryContext(ctx,
		`SELECT body FROM records WHERE dom = ? AND cur = 1 ORDER BY k ASC`, domSchedule,
	)
	if err != nil {
		return nil, fmt.Errorf("cbsstore: list schedules: %w", err)
	}
	defer rows.Close()

	var out []storage.ScheduleRecord
	for rows.Next() {
		var body string
		if err := rows.Scan(&body); err != nil {
			return nil, fmt.Errorf("cbsstore: scan schedule: %w", err)
		}
		var rec storage.ScheduleRecord
		if err := json.Unmarshal([]byte(body), &rec); err != nil {
			return nil, fmt.Errorf("cbsstore: decode schedule: %w", err)
		}
		if accountID != "" && rec.AccountID != accountID {
			continue
		}
		out = append(out, rec)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("cbsstore: iterate schedules: %w", err)
	}
	return out, nil
}

// ListDueSchedules returns pending schedules with non-zero RunAt <= now, ordered by RunAt ASC.
func (s *Store) ListDueSchedules(ctx context.Context, now time.Time, limit int) ([]storage.ScheduleRecord, error) {
	if now.IsZero() {
		now = time.Now().UTC()
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	rows, err := s.db.QueryContext(ctx,
		`SELECT body FROM records WHERE dom = ? AND cur = 1 AND status = 'pending'`, domSchedule,
	)
	if err != nil {
		return nil, fmt.Errorf("cbsstore: list due schedules: %w", err)
	}
	defer rows.Close()

	var out []storage.ScheduleRecord
	for rows.Next() {
		var body string
		if err := rows.Scan(&body); err != nil {
			return nil, fmt.Errorf("cbsstore: scan due schedule: %w", err)
		}
		var rec storage.ScheduleRecord
		if err := json.Unmarshal([]byte(body), &rec); err != nil {
			return nil, fmt.Errorf("cbsstore: decode due schedule: %w", err)
		}
		if rec.RunAt.IsZero() || rec.RunAt.After(now) {
			continue
		}
		out = append(out, rec)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("cbsstore: iterate due schedules: %w", err)
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].RunAt.Equal(out[j].RunAt) {
			return out[i].RunAt.Before(out[j].RunAt)
		}
		return out[i].ScheduleID < out[j].ScheduleID
	})
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

// -----------------------------------------------------------------------------
// 11. DraftStore (records dom='draft')
// -----------------------------------------------------------------------------

func draftRecordKey(accountID, draftID string) string {
	return url.PathEscape(accountID) + "/" + url.PathEscape(draftID)
}

// SaveDraft inserts or replaces an unpublished content draft.
func (s *Store) SaveDraft(ctx context.Context, draft domain.ContentDraft) error {
	if strings.TrimSpace(draft.AccountID) == "" || strings.TrimSpace(draft.DraftID) == "" {
		return domain.WrapError(domain.ErrInvalidArgument, "account_id and draft_id are required")
	}
	raw, err := json.Marshal(draft)
	if err != nil {
		return domain.WrapError(domain.ErrInvalidArgument, fmt.Sprintf("marshal draft: %v", err))
	}
	ts := draft.UpdatedAt
	if ts.IsZero() {
		ts = time.Now().UTC()
	}
	return s.upsertRecord(ctx, domDraft, draftRecordKey(draft.AccountID, draft.DraftID), "draft", string(raw), draft.AccountID, formatTime(ts))
}

// GetDraft retrieves a draft by (accountID, draftID), or domain.ErrNotFound.
func (s *Store) GetDraft(ctx context.Context, accountID, draftID string) (domain.ContentDraft, error) {
	if strings.TrimSpace(accountID) == "" || strings.TrimSpace(draftID) == "" {
		return domain.ContentDraft{}, domain.WrapError(domain.ErrInvalidArgument, "account_id and draft_id are required")
	}
	body, _, _, err := s.getRecordBody(ctx, domDraft, draftRecordKey(accountID, draftID))
	if err != nil {
		return domain.ContentDraft{}, err
	}
	var draft domain.ContentDraft
	if err := json.Unmarshal([]byte(body), &draft); err != nil {
		return domain.ContentDraft{}, fmt.Errorf("cbsstore: decode draft: %w", err)
	}
	return draft, nil
}

// DeleteDraft deletes a draft by (accountID, draftID).
func (s *Store) DeleteDraft(ctx context.Context, accountID, draftID string) error {
	if strings.TrimSpace(accountID) == "" || strings.TrimSpace(draftID) == "" {
		return domain.WrapError(domain.ErrInvalidArgument, "account_id and draft_id are required")
	}
	return s.deleteRecord(ctx, domDraft, draftRecordKey(accountID, draftID))
}

// ListDrafts returns all drafts for accountID (or all drafts if accountID == ""), ordered by key ASC.
func (s *Store) ListDrafts(ctx context.Context, accountID string) ([]domain.ContentDraft, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	var (
		rows *sql.Rows
		err  error
	)
	if accountID != "" {
		rows, err = s.db.QueryContext(ctx,
			`SELECT body FROM records WHERE dom = ? AND cur = 1 AND meta = ? ORDER BY k ASC`, domDraft, accountID,
		)
	} else {
		rows, err = s.db.QueryContext(ctx,
			`SELECT body FROM records WHERE dom = ? AND cur = 1 ORDER BY k ASC`, domDraft,
		)
	}
	if err != nil {
		return nil, fmt.Errorf("cbsstore: list drafts: %w", err)
	}
	defer rows.Close()

	var out []domain.ContentDraft
	for rows.Next() {
		var body string
		if err := rows.Scan(&body); err != nil {
			return nil, fmt.Errorf("cbsstore: scan draft: %w", err)
		}
		var draft domain.ContentDraft
		if err := json.Unmarshal([]byte(body), &draft); err != nil {
			return nil, fmt.Errorf("cbsstore: decode draft: %w", err)
		}
		out = append(out, draft)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("cbsstore: iterate drafts: %w", err)
	}
	return out, nil
}

// -----------------------------------------------------------------------------
// 12. RecordStore (records dom='rec:<namespace>')
// -----------------------------------------------------------------------------

func genericRecordDom(namespace string) string {
	return domRecordPfx + namespace
}

// PutRecord inserts or replaces a generic namespaced JSON record.
func (s *Store) PutRecord(ctx context.Context, namespace, id, payloadJSON string, now time.Time) error {
	if strings.TrimSpace(namespace) == "" || strings.TrimSpace(id) == "" {
		return domain.WrapError(domain.ErrInvalidArgument, "namespace and id are required")
	}
	if now.IsZero() {
		now = time.Now().UTC()
	} else {
		now = now.UTC()
	}
	return s.upsertRecord(ctx, genericRecordDom(namespace), id, "active", payloadJSON, "", formatTime(now))
}

// GetRecord retrieves a generic namespaced record by (namespace, id), or domain.ErrNotFound.
func (s *Store) GetRecord(ctx context.Context, namespace, id string) (storage.RecordEntry, error) {
	if strings.TrimSpace(namespace) == "" || strings.TrimSpace(id) == "" {
		return storage.RecordEntry{}, domain.WrapError(domain.ErrInvalidArgument, "namespace and id are required")
	}
	body, _, ts, err := s.getRecordBody(ctx, genericRecordDom(namespace), id)
	if err != nil {
		return storage.RecordEntry{}, err
	}
	return storage.RecordEntry{
		Namespace:   namespace,
		ID:          id,
		PayloadJSON: body,
		UpdatedAt:   parseTime(ts),
	}, nil
}

// DeleteRecord deletes a generic namespaced record by (namespace, id).
func (s *Store) DeleteRecord(ctx context.Context, namespace, id string) error {
	if strings.TrimSpace(namespace) == "" || strings.TrimSpace(id) == "" {
		return domain.WrapError(domain.ErrInvalidArgument, "namespace and id are required")
	}
	return s.deleteRecord(ctx, genericRecordDom(namespace), id)
}

// ListRecords returns generic namespaced records whose ID starts with prefix, ordered by id ASC.
func (s *Store) ListRecords(ctx context.Context, namespace, prefix string, limit int) ([]storage.RecordEntry, error) {
	if strings.TrimSpace(namespace) == "" {
		return nil, domain.WrapError(domain.ErrInvalidArgument, "namespace is required")
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	rows, err := s.db.QueryContext(ctx,
		`SELECT k, body, ts FROM records WHERE dom = ? AND cur = 1 ORDER BY k ASC`, genericRecordDom(namespace),
	)
	if err != nil {
		return nil, fmt.Errorf("cbsstore: list records: %w", err)
	}
	defer rows.Close()

	var out []storage.RecordEntry
	for rows.Next() {
		var k, body, ts string
		if err := rows.Scan(&k, &body, &ts); err != nil {
			return nil, fmt.Errorf("cbsstore: scan record: %w", err)
		}
		if prefix != "" && !strings.HasPrefix(k, prefix) {
			continue
		}
		out = append(out, storage.RecordEntry{
			Namespace:   namespace,
			ID:          k,
			PayloadJSON: body,
			UpdatedAt:   parseTime(ts),
		})
		if limit > 0 && len(out) >= limit {
			break
		}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("cbsstore: iterate records: %w", err)
	}
	return out, nil
}
