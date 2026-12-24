package cbsstore

import (
	"context"
	"fmt"
	"slices"
	"strconv"

	"github.com/eslizn/society/core/domain"
)

const (
	// MaxPage1DDLBytes is the hard Society v2 DDL budget (AGENTS.md Guardrail 4)
	// ensuring all sqlite_schema definitions remain on SQLite/CBS Page 1 (~3996B usable)
	// without triggering a RootPage == 1 split.
	MaxPage1DDLBytes = 3000
)

// Compact single-line DDL strictly limited to 6 tables and 3 explicit indexes.
// Total length is well below 2000 bytes (hard ceiling: 3000 bytes).
var schemaStatements = []string{
	`CREATE TABLE IF NOT EXISTS meta(k TEXT PRIMARY KEY,v TEXT)`,
	`CREATE TABLE IF NOT EXISTS configs(id INTEGER PRIMARY KEY,path TEXT,val TEXT,rev INTEGER,cur INTEGER,ts TEXT)`,
	`CREATE INDEX IF NOT EXISTS idx_cfg ON configs(path,cur)`,
	`CREATE TABLE IF NOT EXISTS accounts(id TEXT PRIMARY KEY,ptype TEXT,name TEXT,status TEXT,cfg TEXT,state TEXT,updated_at TEXT)`,
	`CREATE TABLE IF NOT EXISTS events(id INTEGER PRIMARY KEY,cursor INTEGER UNIQUE,acc_id TEXT,topic TEXT,target_id TEXT,body TEXT,ts TEXT)`,
	`CREATE INDEX IF NOT EXISTS idx_ev ON events(cursor,acc_id,topic)`,
	`CREATE TABLE IF NOT EXISTS blobs(id INTEGER PRIMARY KEY,sha TEXT UNIQUE,mime TEXT,sz INTEGER,data BLOB,ts TEXT)`,
	`CREATE TABLE IF NOT EXISTS records(id INTEGER PRIMARY KEY,dom TEXT,k TEXT,ver INTEGER,cur INTEGER,status TEXT,body TEXT,meta TEXT,ts TEXT)`,
	`CREATE INDEX IF NOT EXISTS idx_rec ON records(dom,k,cur)`,
}

// SchemaStatements returns a copy of all compact DDL statements executed by Migrate.
func SchemaStatements() []string {
	return slices.Clone(schemaStatements)
}

// SchemaDDLBytes returns the total byte length of all CREATE TABLE and CREATE INDEX
// DDL statements so callers (including `society doctor`) can enforce the Page-1 budget.
func SchemaDDLBytes() int {
	total := 0
	for _, stmt := range schemaStatements {
		total += len(stmt)
	}
	return total
}

// Migrate applies the idempotent 6-table compact schema and records CurrentSchemaVersion.
func (s *Store) Migrate(ctx context.Context) error {
	if ddlBytes := SchemaDDLBytes(); ddlBytes >= MaxPage1DDLBytes {
		return domain.WrapError(
			domain.ErrPayloadTooLarge,
			fmt.Sprintf("CBS DDL size %d bytes exceeds Page-1 budget (%d bytes)", ddlBytes, MaxPage1DDLBytes),
			domain.WithDetail("ddl_bytes", ddlBytes),
			domain.WithDetail("max_bytes", MaxPage1DDLBytes),
		)
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	for _, stmt := range schemaStatements {
		if _, err := s.db.ExecContext(ctx, stmt); err != nil {
			return fmt.Errorf("cbsstore: schema migration failed: %w", err)
		}
	}
	if _, err := s.db.ExecContext(ctx,
		`INSERT OR REPLACE INTO meta(k,v) VALUES ('schema_version',?)`,
		strconv.Itoa(CurrentSchemaVersion),
	); err != nil {
		return fmt.Errorf("cbsstore: record schema_version failed: %w", err)
	}
	return nil
}

// InspectSQLiteSchema returns the live total byte length of SQL definitions stored in
// sqlite_schema and the number of schema objects (tables + indexes) with non-null SQL.
func (s *Store) InspectSQLiteSchema(ctx context.Context) (sqlBytes int, objectCount int, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.inspectSQLiteSchemaLocked(ctx)
}

func (s *Store) inspectSQLiteSchemaLocked(ctx context.Context) (sqlBytes int, objectCount int, err error) {
	if err := s.db.QueryRowContext(ctx,
		`SELECT coalesce(sum(length(sql)), 0), count(*) FROM sqlite_schema WHERE sql IS NOT NULL`,
	).Scan(&sqlBytes, &objectCount); err != nil {
		return 0, 0, fmt.Errorf("cbsstore: inspect sqlite_schema failed: %w", err)
	}
	return sqlBytes, objectCount, nil
}
