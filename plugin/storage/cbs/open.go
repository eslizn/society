package cbsstore

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/argos-io/argos/core/config"
	"github.com/argos-io/argos/core/plugin"
	cbsdriver "github.com/eslizn/cbs/driver"
	"github.com/eslizn/society/core/domain"
	"github.com/eslizn/society/core/seam/storage"
)

const (
	// DriverName identifies the CBS storage backend in telemetry, doctor, and status APIs.
	DriverName = "github.com/eslizn/cbs"
	// CurrentSchemaVersion tracks the CBS compact DDL schema version.
	CurrentSchemaVersion = 1
	// DefaultDSN is used when Open receives an empty DSN.
	DefaultDSN = ".society/society.db"
)

// TableStats reports live entity counts across Society v2 storage domains.
type TableStats struct {
	Accounts    int64 `json:"accounts"`
	ConfigKeys  int64 `json:"config_keys"`
	Events      int64 `json:"events"`
	Blobs       int64 `json:"blobs"`
	Plugins     int64 `json:"plugins"`
	PluginKV    int64 `json:"plugin_kv"`
	Idempotency int64 `json:"idempotency"`
	RemoteNodes int64 `json:"remote_nodes"`
	APIKeys     int64 `json:"api_keys"`
	Schedules   int64 `json:"schedules"`
	Drafts      int64 `json:"drafts"`
	Records     int64 `json:"records"`
}

// BackendInfo describes live CBS backend metadata, Page-1 DDL budget, and row stats.
type BackendInfo struct {
	Driver            string     `json:"driver"`
	BackendKind       string     `json:"backend_kind"`
	RedactedDSN       string     `json:"redacted_dsn"`
	SchemaVersion     int        `json:"schema_version"`
	DDLBytes          int        `json:"ddl_bytes"`
	SQLiteSchemaBytes int        `json:"sqlite_schema_bytes"`
	Page1BudgetBytes  int        `json:"page1_budget_bytes"`
	Stats             TableStats `json:"stats"`
}

// Open opens an isolated CBS database handle via cbsdriver.Driver.OpenConnector
// (no global sql.Register singleton and zero environment variable reads),
// creates parent directories for local files, and runs idempotent migrations.
func Open(ctx context.Context, dsn string) (*Store, error) {
	dsn = strings.TrimSpace(dsn)
	if dsn == "" {
		dsn = DefaultDSN
	}

	kind, redacted := ClassifyAndRedactDSN(dsn)
	if kind == "local-file" {
		cleanPath := stripLocalQuery(dsn)
		if dir := filepath.Dir(cleanPath); dir != "" && dir != "." {
			if err := os.MkdirAll(dir, 0o755); err != nil {
				return nil, fmt.Errorf("cbsstore: create parent directory: %w", err)
			}
		}
	}

	drv := &cbsdriver.Driver{}
	connector, err := drv.OpenConnector(dsn)
	if err != nil {
		return nil, domain.WrapError(
			domain.ErrInvalidArgument,
			fmt.Sprintf("invalid CBS DSN %q: %v", redacted, err),
			domain.WithRemediation("Use :memory:, a local .db file path, or a CBS container DSN such as s3:///path/to/container?db=society.db&mode=rw."),
		)
	}

	db := sql.OpenDB(connector)
	// Serialize SQLite/CBS connections to avoid :memory: handle divergence and write contention.
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)

	if err := db.PingContext(ctx); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("cbsstore: ping CBS database (%s): %w", redacted, err)
	}

	s := &Store{
		db:          db,
		backendKind: kind,
		redactedDSN: redacted,
	}
	if err := s.Migrate(ctx); err != nil {
		_ = db.Close()
		return nil, err
	}
	return s, nil
}

// ClassifyAndRedactDSN detects backend kind ("memory", "local-file", "cbs-container")
// and redacts userinfo secrets and credential query parameters.
func ClassifyAndRedactDSN(dsn string) (kind, redacted string) {
	trimmed := strings.TrimSpace(dsn)
	if trimmed == ":memory:" || strings.HasPrefix(trimmed, ":memory:?") {
		return "memory", ":memory:"
	}
	if strings.Contains(trimmed, "://") {
		u, err := url.Parse(trimmed)
		if err != nil {
			return "cbs-container", "<redacted-dsn>"
		}
		if u.User != nil {
			user := u.User.Username()
			if _, hasPass := u.User.Password(); hasPass {
				u.User = url.UserPassword(user, "***REDACTED***")
			} else if user != "" {
				u.User = url.User("***REDACTED***")
			}
		}
		q := u.Query()
		sensitiveKeys := []string{
			"access_token",
			"account_key",
			"api_key",
			"auth",
			"aws_secret_access_key",
			"password",
			"secret",
			"secret_key",
			"session_token",
			"token",
		}
		for _, k := range sensitiveKeys {
			if q.Has(k) {
				q.Set(k, "***REDACTED***")
			}
		}
		u.RawQuery = q.Encode()
		return "cbs-container", u.String()
	}
	return "local-file", trimmed
}

func stripLocalQuery(dsn string) string {
	if idx := strings.IndexByte(dsn, '?'); idx >= 0 {
		return dsn[:idx]
	}
	return dsn
}

// Descriptor exposes the CBS storage adapter as a stateless Argos plugin Descriptor.
func Descriptor(defaultDSN string) *plugin.Descriptor {
	if strings.TrimSpace(defaultDSN) == "" {
		defaultDSN = DefaultDSN
	}
	return &plugin.Descriptor{
		Ref:          plugin.Ref{Kind: plugin.Kind("storage"), Name: "cbs"},
		Version:      "0.2.0",
		Description:  "Compact 6-table Cloud Backed SQLite (github.com/eslizn/cbs) storage for Society v2",
		ConfigPrefix: "storage",
		ConfigSchema: json.RawMessage(`{"type":"object","properties":{"dsn":{"type":"string","default":".society/society.db","title":"CBS DSN"}}}`),
		New: func(ctx context.Context, cfg config.Decoder, _ plugin.Resolver) (plugin.Instance, error) {
			dsn := defaultDSN
			if cfg != nil {
				dsn = cfg.String("dsn", defaultDSN)
			}
			return Open(ctx, dsn)
		},
	}
}

// HydrateArgosConfig overlays scalar persisted configuration values (priority layer 3)
// onto an Argos config.Store. Structured JSON values are skipped.
func HydrateArgosConfig(ctx context.Context, st storage.ConfigStore, cfgStore *config.Store) error {
	if st == nil || cfgStore == nil {
		return nil
	}
	entries, err := st.ListConfig(ctx, "")
	if err != nil {
		return err
	}
	for _, e := range entries {
		var val any
		if err := json.Unmarshal([]byte(e.ValueJSON), &val); err != nil {
			continue
		}
		var formatted string
		switch v := val.(type) {
		case string:
			formatted = v
		case bool:
			formatted = strconv.FormatBool(v)
		case float64:
			formatted = strconv.FormatFloat(v, 'f', -1, 64)
		default:
			continue
		}
		_, _ = cfgStore.LoadFlags([]string{"--set", e.Key + "=" + formatted})
	}
	return nil
}
