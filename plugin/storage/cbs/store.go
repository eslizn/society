package cbsstore

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	stderrors "errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/eslizn/society/core/domain"
	"github.com/eslizn/society/core/seam/storage"
)

const (
	// MaxConfigHistory is the maximum number of revisions retained per config key
	// (1 active cur=1 row + 19 historical cur=0 rows = 20 versions total).
	MaxConfigHistory = 20

	metaKeySchemaVersion = "schema_version"
	metaKeyLatestCursor  = "latest_cursor"

	domBlobMeta = "blob_meta"
)

// Store implements core/seam/storage.Store backed by github.com/eslizn/cbs.
type Store struct {
	mu          sync.Mutex
	db          *sql.DB
	backendKind string
	redactedDSN string
}

var _ storage.Store = (*Store)(nil)

func formatTime(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339Nano)
}

func parseTime(s string) time.Time {
	s = strings.TrimSpace(s)
	if s == "" {
		return time.Time{}
	}
	if t, err := time.Parse(time.RFC3339Nano, s); err == nil {
		return t.UTC()
	}
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t.UTC()
	}
	return time.Time{}
}

// Ping verifies database connectivity.
func (s *Store) Ping(ctx context.Context) error {
	if s == nil || s.db == nil {
		return domain.WrapError(domain.ErrInvalidArgument, "cbsstore: store is not initialized")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.db.PingContext(ctx); err != nil {
		return fmt.Errorf("cbsstore: ping failed: %w", err)
	}
	return nil
}

// Close closes the underlying CBS database handle.
func (s *Store) Close() error {
	if s == nil || s.db == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.db.Close()
}

// Stop implements argos plugin.Stopper.
func (s *Store) Stop(_ context.Context) error {
	return s.Close()
}

// Info returns redacted DSN, schema version, DDL byte count, live sqlite_schema
// size, and per-domain row counts for status APIs and `society doctor`.
func (s *Store) Info(ctx context.Context) (BackendInfo, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	var stats TableStats
	queries := []struct {
		sql string
		dst *int64
	}{
		{`SELECT count(*) FROM accounts`, &stats.Accounts},
		{`SELECT count(*) FROM configs WHERE cur = 1`, &stats.ConfigKeys},
		{`SELECT count(*) FROM events`, &stats.Events},
		{`SELECT count(*) FROM blobs`, &stats.Blobs},
		{`SELECT count(*) FROM records WHERE dom = 'plugin' AND cur = 1`, &stats.Plugins},
		{`SELECT count(*) FROM records WHERE dom LIKE 'plugin_kv:%' AND cur = 1`, &stats.PluginKV},
		{`SELECT count(*) FROM records WHERE dom = 'idempotency' AND cur = 1`, &stats.Idempotency},
		{`SELECT count(*) FROM records WHERE dom = 'remote_node' AND cur = 1`, &stats.RemoteNodes},
		{`SELECT count(*) FROM records WHERE dom = 'apikey' AND cur = 1`, &stats.APIKeys},
		{`SELECT count(*) FROM records WHERE dom = 'schedule' AND cur = 1`, &stats.Schedules},
		{`SELECT count(*) FROM records WHERE dom = 'draft' AND cur = 1`, &stats.Drafts},
		{`SELECT count(*) FROM records WHERE dom LIKE 'rec:%' AND cur = 1`, &stats.Records},
	}
	for _, q := range queries {
		if err := s.db.QueryRowContext(ctx, q.sql).Scan(q.dst); err != nil {
			return BackendInfo{}, fmt.Errorf("cbsstore: count stats failed: %w", err)
		}
	}

	schemaVer := CurrentSchemaVersion
	var verStr string
	if err := s.db.QueryRowContext(ctx, `SELECT v FROM meta WHERE k = ?`, metaKeySchemaVersion).Scan(&verStr); err == nil {
		if parsed, perr := strconv.Atoi(verStr); perr == nil {
			schemaVer = parsed
		}
	}

	sqliteBytes, _, err := s.inspectSQLiteSchemaLocked(ctx)
	if err != nil {
		return BackendInfo{}, err
	}

	return BackendInfo{
		Driver:            DriverName,
		BackendKind:       s.backendKind,
		RedactedDSN:       s.redactedDSN,
		SchemaVersion:     schemaVer,
		DDLBytes:          SchemaDDLBytes(),
		SQLiteSchemaBytes: sqliteBytes,
		Page1BudgetBytes:  MaxPage1DDLBytes,
		Stats:             stats,
	}, nil
}

// -----------------------------------------------------------------------------
// 1. AccountStore (CBS table: accounts)
// -----------------------------------------------------------------------------

func encodeAccountParts(acc domain.Account) (cfgJSON, stateJSON, updatedAt string, err error) {
	cfgBytes, err := json.Marshal(acc.Config)
	if err != nil {
		return "", "", "", domain.WrapError(domain.ErrInvalidArgument, fmt.Sprintf("marshal account config: %v", err))
	}
	stateCopy := acc
	stateCopy.Config = nil
	stateBytes, err := json.Marshal(stateCopy)
	if err != nil {
		return "", "", "", domain.WrapError(domain.ErrInvalidArgument, fmt.Sprintf("marshal account state: %v", err))
	}
	ts := acc.UpdatedAt
	if ts.IsZero() {
		ts = time.Now().UTC()
	}
	return string(cfgBytes), string(stateBytes), formatTime(ts), nil
}

func decodeAccountParts(cfgJSON, stateJSON string) (domain.Account, error) {
	var acc domain.Account
	if err := json.Unmarshal([]byte(stateJSON), &acc); err != nil {
		return domain.Account{}, fmt.Errorf("cbsstore: decode account state: %w", err)
	}
	if strings.TrimSpace(cfgJSON) != "" && cfgJSON != "null" {
		var cfg map[string]any
		if err := json.Unmarshal([]byte(cfgJSON), &cfg); err != nil {
			return domain.Account{}, fmt.Errorf("cbsstore: decode account config: %w", err)
		}
		acc.Config = cfg
	}
	return acc, nil
}

// CreateAccount inserts a new account, returning domain.ErrAlreadyExists if its ID exists.
func (s *Store) CreateAccount(ctx context.Context, acc domain.Account) error {
	if strings.TrimSpace(acc.AccountID) == "" {
		return domain.WrapError(domain.ErrInvalidArgument, "account_id is required")
	}
	cfgJSON, stateJSON, updatedAt, err := encodeAccountParts(acc)
	if err != nil {
		return err
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("cbsstore: begin create account tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	var exists int
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM accounts WHERE id = ?`, acc.AccountID).Scan(&exists); err != nil {
		return fmt.Errorf("cbsstore: check account exists: %w", err)
	}
	if exists > 0 {
		return domain.WrapError(domain.ErrAlreadyExists, fmt.Sprintf("account %q already exists", acc.AccountID))
	}

	if _, err := tx.ExecContext(ctx,
		`INSERT INTO accounts(id,ptype,name,status,cfg,state,updated_at) VALUES (?,?,?,?,?,?,?)`,
		acc.AccountID, acc.ProviderID, acc.DisplayName, string(acc.Status), cfgJSON, stateJSON, updatedAt,
	); err != nil {
		return fmt.Errorf("cbsstore: insert account: %w", err)
	}
	return tx.Commit()
}

// GetAccount loads a persisted account by ID, returning domain.ErrNotFound if absent.
func (s *Store) GetAccount(ctx context.Context, accountID string) (domain.Account, error) {
	if strings.TrimSpace(accountID) == "" {
		return domain.Account{}, domain.WrapError(domain.ErrInvalidArgument, "account_id is required")
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	var cfgJSON, stateJSON string
	err := s.db.QueryRowContext(ctx, `SELECT cfg, state FROM accounts WHERE id = ?`, accountID).Scan(&cfgJSON, &stateJSON)
	if stderrors.Is(err, sql.ErrNoRows) {
		return domain.Account{}, domain.WrapError(domain.ErrNotFound, fmt.Sprintf("account %q not found", accountID))
	}
	if err != nil {
		return domain.Account{}, fmt.Errorf("cbsstore: get account: %w", err)
	}
	return decodeAccountParts(cfgJSON, stateJSON)
}

// UpdateAccount replaces an existing account, returning domain.ErrNotFound if absent.
func (s *Store) UpdateAccount(ctx context.Context, acc domain.Account) error {
	if strings.TrimSpace(acc.AccountID) == "" {
		return domain.WrapError(domain.ErrInvalidArgument, "account_id is required")
	}
	cfgJSON, stateJSON, updatedAt, err := encodeAccountParts(acc)
	if err != nil {
		return err
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("cbsstore: begin update account tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	var exists int
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM accounts WHERE id = ?`, acc.AccountID).Scan(&exists); err != nil {
		return fmt.Errorf("cbsstore: check account exists: %w", err)
	}
	if exists == 0 {
		return domain.WrapError(domain.ErrNotFound, fmt.Sprintf("account %q not found", acc.AccountID))
	}

	if _, err := tx.ExecContext(ctx,
		`UPDATE accounts SET ptype = ?, name = ?, status = ?, cfg = ?, state = ?, updated_at = ? WHERE id = ?`,
		acc.ProviderID, acc.DisplayName, string(acc.Status), cfgJSON, stateJSON, updatedAt, acc.AccountID,
	); err != nil {
		return fmt.Errorf("cbsstore: update account: %w", err)
	}
	return tx.Commit()
}

// DeleteAccount deletes an account by ID, returning domain.ErrNotFound if absent.
func (s *Store) DeleteAccount(ctx context.Context, accountID string) error {
	if strings.TrimSpace(accountID) == "" {
		return domain.WrapError(domain.ErrInvalidArgument, "account_id is required")
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("cbsstore: begin delete account tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	var exists int
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM accounts WHERE id = ?`, accountID).Scan(&exists); err != nil {
		return fmt.Errorf("cbsstore: check account exists: %w", err)
	}
	if exists == 0 {
		return domain.WrapError(domain.ErrNotFound, fmt.Sprintf("account %q not found", accountID))
	}

	if _, err := tx.ExecContext(ctx, `DELETE FROM accounts WHERE id = ?`, accountID); err != nil {
		return fmt.Errorf("cbsstore: delete account: %w", err)
	}
	return tx.Commit()
}

// ListAccounts returns accounts matching filter ordered by account_id ASC.
func (s *Store) ListAccounts(ctx context.Context, filter storage.AccountFilter) ([]domain.Account, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	rows, err := s.db.QueryContext(ctx, `SELECT cfg, state FROM accounts ORDER BY id ASC`)
	if err != nil {
		return nil, fmt.Errorf("cbsstore: list accounts: %w", err)
	}
	defer rows.Close()

	var out []domain.Account
	for rows.Next() {
		var cfgJSON, stateJSON string
		if err := rows.Scan(&cfgJSON, &stateJSON); err != nil {
			return nil, fmt.Errorf("cbsstore: scan account: %w", err)
		}
		acc, err := decodeAccountParts(cfgJSON, stateJSON)
		if err != nil {
			return nil, err
		}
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
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("cbsstore: iterate accounts: %w", err)
	}
	return out, nil
}

// -----------------------------------------------------------------------------
// 2. ConfigStore (CBS table: configs, 20-version history pruning)
// -----------------------------------------------------------------------------

type configValEnvelope struct {
	V  string `json:"v"`
	By string `json:"by,omitempty"`
}

func encodeConfigVal(valueJSON, updatedBy string) string {
	raw, _ := json.Marshal(configValEnvelope{V: valueJSON, By: updatedBy})
	return string(raw)
}

func decodeConfigVal(stored string) (valueJSON, updatedBy string) {
	var env configValEnvelope
	if err := json.Unmarshal([]byte(stored), &env); err == nil {
		// Verify it actually had the "v" field so raw non-envelope values also decode cleanly.
		var raw map[string]json.RawMessage
		if json.Unmarshal([]byte(stored), &raw) == nil {
			if _, ok := raw["v"]; ok {
				return env.V, env.By
			}
		}
	}
	return stored, ""
}

// GetConfig returns the current (cur=1) revision for key, or domain.ErrNotFound.
func (s *Store) GetConfig(ctx context.Context, key string) (storage.ConfigRevision, error) {
	if strings.TrimSpace(key) == "" {
		return storage.ConfigRevision{}, domain.WrapError(domain.ErrInvalidArgument, "config key is required")
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	var storedVal, ts string
	var rev int64
	err := s.db.QueryRowContext(ctx,
		`SELECT val, rev, ts FROM configs WHERE path = ? AND cur = 1`, key,
	).Scan(&storedVal, &rev, &ts)
	if stderrors.Is(err, sql.ErrNoRows) {
		return storage.ConfigRevision{}, domain.WrapError(domain.ErrNotFound, fmt.Sprintf("config key %q not found", key))
	}
	if err != nil {
		return storage.ConfigRevision{}, fmt.Errorf("cbsstore: get config: %w", err)
	}
	valJSON, by := decodeConfigVal(storedVal)
	return storage.ConfigRevision{
		Key:       key,
		ValueJSON: valJSON,
		Revision:  rev,
		UpdatedBy: by,
		UpdatedAt: parseTime(ts),
	}, nil
}

// SetConfig atomically stores a new current revision for key and prunes history to
// retain at most MaxConfigHistory (20) total versions per key.
func (s *Store) SetConfig(ctx context.Context, key, valueJSON, updatedBy string, now time.Time) (storage.ConfigRevision, error) {
	if strings.TrimSpace(key) == "" {
		return storage.ConfigRevision{}, domain.WrapError(domain.ErrInvalidArgument, "config key is required")
	}
	if now.IsZero() {
		now = time.Now().UTC()
	} else {
		now = now.UTC()
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return storage.ConfigRevision{}, fmt.Errorf("cbsstore: begin set config tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	var maxRev int64
	if err := tx.QueryRowContext(ctx,
		`SELECT coalesce(max(rev), 0) FROM configs WHERE path = ?`, key,
	).Scan(&maxRev); err != nil {
		return storage.ConfigRevision{}, fmt.Errorf("cbsstore: select max config rev: %w", err)
	}

	if maxRev > 0 {
		if _, err := tx.ExecContext(ctx,
			`UPDATE configs SET cur = 0 WHERE path = ? AND cur = 1`, key,
		); err != nil {
			return storage.ConfigRevision{}, fmt.Errorf("cbsstore: demote prior config: %w", err)
		}
	}

	nextRev := maxRev + 1
	ts := formatTime(now)
	encoded := encodeConfigVal(valueJSON, updatedBy)
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO configs(path,val,rev,cur,ts) VALUES (?,?,?,1,?)`,
		key, encoded, nextRev, ts,
	); err != nil {
		return storage.ConfigRevision{}, fmt.Errorf("cbsstore: insert config: %w", err)
	}

	// Prune old historical rows so total retained versions per key <= MaxConfigHistory (20).
	if err := pruneConfigHistoryTx(ctx, tx, key, MaxConfigHistory-1); err != nil {
		return storage.ConfigRevision{}, err
	}

	if err := tx.Commit(); err != nil {
		return storage.ConfigRevision{}, fmt.Errorf("cbsstore: commit config: %w", err)
	}
	return storage.ConfigRevision{
		Key:       key,
		ValueJSON: valueJSON,
		Revision:  nextRev,
		UpdatedBy: updatedBy,
		UpdatedAt: now,
	}, nil
}

func pruneConfigHistoryTx(ctx context.Context, tx *sql.Tx, key string, keepHistorical int) error {
	if keepHistorical < 0 {
		keepHistorical = 0
	}
	rows, err := tx.QueryContext(ctx,
		`SELECT id FROM configs WHERE path = ? AND cur = 0 ORDER BY rev DESC`, key,
	)
	if err != nil {
		return fmt.Errorf("cbsstore: list config history for prune: %w", err)
	}
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			_ = rows.Close()
			return fmt.Errorf("cbsstore: scan config history id: %w", err)
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return fmt.Errorf("cbsstore: iterate config history: %w", err)
	}
	_ = rows.Close()

	for i := keepHistorical; i < len(ids); i++ {
		if _, err := tx.ExecContext(ctx, `DELETE FROM configs WHERE id = ?`, ids[i]); err != nil {
			return fmt.Errorf("cbsstore: prune config history row: %w", err)
		}
	}
	return nil
}

// DeleteConfig deletes all revisions of key.
func (s *Store) DeleteConfig(ctx context.Context, key string) error {
	if strings.TrimSpace(key) == "" {
		return domain.WrapError(domain.ErrInvalidArgument, "config key is required")
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	if _, err := s.db.ExecContext(ctx, `DELETE FROM configs WHERE path = ?`, key); err != nil {
		return fmt.Errorf("cbsstore: delete config: %w", err)
	}
	return nil
}

// ListConfig returns all active (cur=1) config revisions whose key starts with prefix, ordered by key ASC.
func (s *Store) ListConfig(ctx context.Context, prefix string) ([]storage.ConfigRevision, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	rows, err := s.db.QueryContext(ctx, `SELECT path, val, rev, ts FROM configs WHERE cur = 1 ORDER BY path ASC`)
	if err != nil {
		return nil, fmt.Errorf("cbsstore: list configs: %w", err)
	}
	defer rows.Close()

	var out []storage.ConfigRevision
	for rows.Next() {
		var path, storedVal, ts string
		var rev int64
		if err := rows.Scan(&path, &storedVal, &rev, &ts); err != nil {
			return nil, fmt.Errorf("cbsstore: scan config: %w", err)
		}
		if prefix != "" && !strings.HasPrefix(path, prefix) {
			continue
		}
		valJSON, by := decodeConfigVal(storedVal)
		out = append(out, storage.ConfigRevision{
			Key:       path,
			ValueJSON: valJSON,
			Revision:  rev,
			UpdatedBy: by,
			UpdatedAt: parseTime(ts),
		})
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("cbsstore: iterate configs: %w", err)
	}
	return out, nil
}

// ListConfigHistory returns retained revisions for key ordered newest-first (rev DESC).
func (s *Store) ListConfigHistory(ctx context.Context, key string, limit int) ([]storage.ConfigRevision, error) {
	if strings.TrimSpace(key) == "" {
		return nil, domain.WrapError(domain.ErrInvalidArgument, "config key is required")
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	var (
		rows *sql.Rows
		err  error
	)
	if limit > 0 {
		rows, err = s.db.QueryContext(ctx,
			`SELECT val, rev, ts FROM configs WHERE path = ? ORDER BY rev DESC LIMIT ?`, key, limit,
		)
	} else {
		rows, err = s.db.QueryContext(ctx,
			`SELECT val, rev, ts FROM configs WHERE path = ? ORDER BY rev DESC`, key,
		)
	}
	if err != nil {
		return nil, fmt.Errorf("cbsstore: list config history: %w", err)
	}
	defer rows.Close()

	var out []storage.ConfigRevision
	for rows.Next() {
		var storedVal, ts string
		var rev int64
		if err := rows.Scan(&storedVal, &rev, &ts); err != nil {
			return nil, fmt.Errorf("cbsstore: scan config history: %w", err)
		}
		valJSON, by := decodeConfigVal(storedVal)
		out = append(out, storage.ConfigRevision{
			Key:       key,
			ValueJSON: valJSON,
			Revision:  rev,
			UpdatedBy: by,
			UpdatedAt: parseTime(ts),
		})
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("cbsstore: iterate config history: %w", err)
	}
	return out, nil
}

// -----------------------------------------------------------------------------
// 3. EventStore (CBS table: events + meta['latest_cursor'])
// -----------------------------------------------------------------------------

func latestCursorTx(ctx context.Context, q interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}) (int64, error) {
	var tableMax int64
	if err := q.QueryRowContext(ctx, `SELECT coalesce(max(cursor), 0) FROM events`).Scan(&tableMax); err != nil {
		return 0, fmt.Errorf("cbsstore: query max event cursor: %w", err)
	}
	var metaVal string
	var metaCursor int64
	if err := q.QueryRowContext(ctx, `SELECT v FROM meta WHERE k = ?`, metaKeyLatestCursor).Scan(&metaVal); err == nil {
		if parsed, perr := strconv.ParseInt(metaVal, 10, 64); perr == nil {
			metaCursor = parsed
		}
	} else if !stderrors.Is(err, sql.ErrNoRows) {
		return 0, fmt.Errorf("cbsstore: query meta latest_cursor: %w", err)
	}
	return max(tableMax, metaCursor), nil
}

// AppendEvent allocates the next monotonic cursor (> 0) and persists ev.
func (s *Store) AppendEvent(ctx context.Context, ev domain.EventEnvelope) (domain.EventEnvelope, error) {
	if ev.Timestamp.IsZero() {
		ev.Timestamp = time.Now().UTC()
	} else {
		ev.Timestamp = ev.Timestamp.UTC()
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return domain.EventEnvelope{}, fmt.Errorf("cbsstore: begin append event tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	latest, err := latestCursorTx(ctx, tx)
	if err != nil {
		return domain.EventEnvelope{}, err
	}
	ev.Cursor = latest + 1

	bodyBytes, err := json.Marshal(ev)
	if err != nil {
		return domain.EventEnvelope{}, domain.WrapError(domain.ErrInvalidArgument, fmt.Sprintf("marshal event: %v", err))
	}

	if _, err := tx.ExecContext(ctx,
		`INSERT INTO events(cursor,acc_id,topic,target_id,body,ts) VALUES (?,?,?,?,?,?)`,
		ev.Cursor, ev.AccountID, ev.Topic, ev.TargetID, string(bodyBytes), formatTime(ev.Timestamp),
	); err != nil {
		return domain.EventEnvelope{}, fmt.Errorf("cbsstore: insert event: %w", err)
	}
	if _, err := tx.ExecContext(ctx,
		`INSERT OR REPLACE INTO meta(k,v) VALUES (?,?)`,
		metaKeyLatestCursor, strconv.FormatInt(ev.Cursor, 10),
	); err != nil {
		return domain.EventEnvelope{}, fmt.Errorf("cbsstore: update latest_cursor: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return domain.EventEnvelope{}, fmt.Errorf("cbsstore: commit append event: %w", err)
	}
	return ev, nil
}

// ListEventsAfter returns events with cursor > afterCursor matching filter in cursor ASC order.
// Returns domain.ErrCursorExpired when retained events exist and afterCursor > 0 && afterCursor < earliest-1.
func (s *Store) ListEventsAfter(ctx context.Context, afterCursor int64, filter storage.EventFilter, limit int) ([]domain.EventEnvelope, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	var earliest int64
	if err := s.db.QueryRowContext(ctx, `SELECT coalesce(min(cursor), 0) FROM events`).Scan(&earliest); err != nil {
		return nil, fmt.Errorf("cbsstore: query earliest cursor: %w", err)
	}
	if earliest == 0 {
		return nil, nil
	}
	if afterCursor > 0 && afterCursor < earliest-1 {
		return nil, domain.WrapError(
			domain.ErrCursorExpired,
			fmt.Sprintf("cursor %d expired; earliest retained cursor is %d", afterCursor, earliest),
			domain.WithDetail("requested_cursor", afterCursor),
			domain.WithDetail("earliest_cursor", earliest),
		)
	}

	rows, err := s.db.QueryContext(ctx,
		`SELECT body FROM events WHERE cursor > ? ORDER BY cursor ASC`, afterCursor,
	)
	if err != nil {
		return nil, fmt.Errorf("cbsstore: list events after %d: %w", afterCursor, err)
	}
	defer rows.Close()

	var out []domain.EventEnvelope
	for rows.Next() {
		var body string
		if err := rows.Scan(&body); err != nil {
			return nil, fmt.Errorf("cbsstore: scan event: %w", err)
		}
		var ev domain.EventEnvelope
		if err := json.Unmarshal([]byte(body), &ev); err != nil {
			return nil, fmt.Errorf("cbsstore: decode event: %w", err)
		}
		if !filter.Matches(ev) {
			continue
		}
		out = append(out, ev)
		if limit > 0 && len(out) >= limit {
			break
		}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("cbsstore: iterate events: %w", err)
	}
	return out, nil
}

// EarliestCursor returns the smallest retained cursor, or 0 if no events are retained.
func (s *Store) EarliestCursor(ctx context.Context) (int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	var earliest int64
	if err := s.db.QueryRowContext(ctx, `SELECT coalesce(min(cursor), 0) FROM events`).Scan(&earliest); err != nil {
		return 0, fmt.Errorf("cbsstore: query earliest cursor: %w", err)
	}
	return earliest, nil
}

// LatestCursor returns the highest assigned cursor (persisted across prunes and restarts), or 0 if none.
func (s *Store) LatestCursor(ctx context.Context) (int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return latestCursorTx(ctx, s.db)
}

// PruneEventsBefore deletes retained events with cursor < minCursor and returns the count deleted.
func (s *Store) PruneEventsBefore(ctx context.Context, minCursor int64) (int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, fmt.Errorf("cbsstore: begin prune events tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	var count int64
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM events WHERE cursor < ?`, minCursor).Scan(&count); err != nil {
		return 0, fmt.Errorf("cbsstore: count pruned events: %w", err)
	}
	if count > 0 {
		if _, err := tx.ExecContext(ctx, `DELETE FROM events WHERE cursor < ?`, minCursor); err != nil {
			return 0, fmt.Errorf("cbsstore: prune events: %w", err)
		}
	}
	if err := tx.Commit(); err != nil {
		return 0, fmt.Errorf("cbsstore: commit prune events: %w", err)
	}
	return count, nil
}

// -----------------------------------------------------------------------------
// 4. BlobStore (CBS table: blobs + optional blob_meta in records)
// -----------------------------------------------------------------------------

type blobExtraMeta struct {
	Filename  string        `json:"filename,omitempty"`
	AccountID string        `json:"account_id,omitempty"`
	Extras    domain.Extras `json:"extras,omitempty"`
}

// PutBlob stores content-addressed bytes under their lowercase SHA-256 digest.
// Returns deduplicated=true and the existing metadata if the digest already exists.
func (s *Store) PutBlob(ctx context.Context, meta domain.BlobMeta, data []byte) (domain.BlobMeta, bool, error) {
	if data == nil {
		data = []byte{}
	}
	sum := sha256.Sum256(data)
	digest := hex.EncodeToString(sum[:])

	if expected := strings.ToLower(strings.TrimSpace(meta.BlobSHA256)); expected != "" && expected != digest {
		return domain.BlobMeta{}, false, domain.WrapError(
			domain.ErrInvalidArgument,
			fmt.Sprintf("blob SHA-256 mismatch: expected %s, computed %s", expected, digest),
		)
	}
	meta.BlobSHA256 = digest
	meta.SizeBytes = int64(len(data))
	if meta.CreatedAt.IsZero() {
		meta.CreatedAt = time.Now().UTC()
	} else {
		meta.CreatedAt = meta.CreatedAt.UTC()
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return domain.BlobMeta{}, false, fmt.Errorf("cbsstore: begin put blob tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	var existingMime, existingTS string
	var existingSz int64
	err = tx.QueryRowContext(ctx,
		`SELECT mime, sz, ts FROM blobs WHERE sha = ?`, digest,
	).Scan(&existingMime, &existingSz, &existingTS)
	if err == nil {
		stored := domain.BlobMeta{
			BlobSHA256: digest,
			MimeType:   existingMime,
			SizeBytes:  existingSz,
			CreatedAt:  parseTime(existingTS),
		}
		loadBlobExtraMetaTx(ctx, tx, digest, &stored)
		return stored, true, nil
	}
	if !stderrors.Is(err, sql.ErrNoRows) {
		return domain.BlobMeta{}, false, fmt.Errorf("cbsstore: check existing blob: %w", err)
	}

	ts := formatTime(meta.CreatedAt)
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO blobs(sha,mime,sz,data,ts) VALUES (?,?,?,?,?)`,
		digest, meta.MimeType, meta.SizeBytes, data, ts,
	); err != nil {
		return domain.BlobMeta{}, false, fmt.Errorf("cbsstore: insert blob: %w", err)
	}

	if meta.Filename != "" || meta.AccountID != "" || len(meta.Extras) > 0 {
		extraBytes, err := json.Marshal(blobExtraMeta{
			Filename:  meta.Filename,
			AccountID: meta.AccountID,
			Extras:    meta.Extras,
		})
		if err != nil {
			return domain.BlobMeta{}, false, domain.WrapError(domain.ErrInvalidArgument, fmt.Sprintf("marshal blob metadata: %v", err))
		}
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO records(dom,k,ver,cur,status,body,meta,ts) VALUES (?,?,1,1,'active','',?,?)`,
			domBlobMeta, digest, string(extraBytes), ts,
		); err != nil {
			return domain.BlobMeta{}, false, fmt.Errorf("cbsstore: insert blob metadata: %w", err)
		}
	}

	if err := tx.Commit(); err != nil {
		return domain.BlobMeta{}, false, fmt.Errorf("cbsstore: commit put blob: %w", err)
	}
	return meta, false, nil
}

func loadBlobExtraMetaTx(ctx context.Context, q interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}, digest string, meta *domain.BlobMeta) {
	var raw string
	if err := q.QueryRowContext(ctx,
		`SELECT meta FROM records WHERE dom = ? AND k = ? AND cur = 1`, domBlobMeta, digest,
	).Scan(&raw); err == nil && raw != "" {
		var extra blobExtraMeta
		if json.Unmarshal([]byte(raw), &extra) == nil {
			meta.Filename = extra.Filename
			meta.AccountID = extra.AccountID
			meta.Extras = extra.Extras
		}
	}
}

// GetBlob retrieves blob bytes and metadata by SHA-256 digest, or domain.ErrNotFound.
func (s *Store) GetBlob(ctx context.Context, digest string) (io.ReadCloser, domain.BlobMeta, error) {
	digest = strings.ToLower(strings.TrimSpace(digest))
	if digest == "" {
		return nil, domain.BlobMeta{}, domain.WrapError(domain.ErrInvalidArgument, "blob sha256 is required")
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	var mime, ts string
	var sz int64
	var data []byte
	err := s.db.QueryRowContext(ctx,
		`SELECT mime, sz, data, ts FROM blobs WHERE sha = ?`, digest,
	).Scan(&mime, &sz, &data, &ts)
	if stderrors.Is(err, sql.ErrNoRows) {
		return nil, domain.BlobMeta{}, domain.WrapError(domain.ErrNotFound, fmt.Sprintf("blob %q not found", digest))
	}
	if err != nil {
		return nil, domain.BlobMeta{}, fmt.Errorf("cbsstore: get blob: %w", err)
	}

	meta := domain.BlobMeta{
		BlobSHA256: digest,
		MimeType:   mime,
		SizeBytes:  sz,
		CreatedAt:  parseTime(ts),
	}
	loadBlobExtraMetaTx(ctx, s.db, digest, &meta)
	return io.NopCloser(bytes.NewReader(data)), meta, nil
}

// GetBlobMeta retrieves blob metadata without loading binary data, or domain.ErrNotFound.
func (s *Store) GetBlobMeta(ctx context.Context, digest string) (domain.BlobMeta, error) {
	digest = strings.ToLower(strings.TrimSpace(digest))
	if digest == "" {
		return domain.BlobMeta{}, domain.WrapError(domain.ErrInvalidArgument, "blob sha256 is required")
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	var mime, ts string
	var sz int64
	err := s.db.QueryRowContext(ctx,
		`SELECT mime, sz, ts FROM blobs WHERE sha = ?`, digest,
	).Scan(&mime, &sz, &ts)
	if stderrors.Is(err, sql.ErrNoRows) {
		return domain.BlobMeta{}, domain.WrapError(domain.ErrNotFound, fmt.Sprintf("blob %q not found", digest))
	}
	if err != nil {
		return domain.BlobMeta{}, fmt.Errorf("cbsstore: get blob meta: %w", err)
	}

	meta := domain.BlobMeta{
		BlobSHA256: digest,
		MimeType:   mime,
		SizeBytes:  sz,
		CreatedAt:  parseTime(ts),
	}
	loadBlobExtraMetaTx(ctx, s.db, digest, &meta)
	return meta, nil
}

// DeleteBlob deletes a stored blob and its associated metadata by SHA-256 digest.
func (s *Store) DeleteBlob(ctx context.Context, digest string) error {
	digest = strings.ToLower(strings.TrimSpace(digest))
	if digest == "" {
		return domain.WrapError(domain.ErrInvalidArgument, "blob sha256 is required")
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("cbsstore: begin delete blob tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	if _, err := tx.ExecContext(ctx, `DELETE FROM blobs WHERE sha = ?`, digest); err != nil {
		return fmt.Errorf("cbsstore: delete blob: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM records WHERE dom = ? AND k = ?`, domBlobMeta, digest); err != nil {
		return fmt.Errorf("cbsstore: delete blob meta: %w", err)
	}
	return tx.Commit()
}
