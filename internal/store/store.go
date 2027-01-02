// Package store provides the unified SQLite persistence layer for NgodingMCP
// using the pure-Go modernc.org/sqlite driver (compatible with CGO_ENABLED=0).
package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	_ "modernc.org/sqlite"
)

const (
	// DefaultDBFile is the SQLite database filename under the config dir.
	DefaultDBFile = "ngodingmcp.db"
	// DefaultBusyTimeoutMS bounds SQLite lock waits before returning SQLITE_BUSY.
	DefaultBusyTimeoutMS = 5000
	// DefaultRetentionChunk limits rows deleted per batch so cleanup never stalls writers.
	DefaultRetentionChunk = 500
)

// DefaultDBPath returns ~/.config/ngodingmcp/ngodingmcp.db.
func DefaultDBPath() (string, error) {
	cfgDir, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(cfgDir, "ngodingmcp", DefaultDBFile), nil
}

// Store wraps separate writer (1 conn) and reader (mode=ro, multi-conn) pools
// backed by a single WAL-mode SQLite file.
type Store struct {
	path    string
	writeMu sync.Mutex // serializes explicit multi-statement write helpers inside this process
	writeDB *sql.DB
	readDB  *sql.DB
}

// Open creates or opens the SQLite database at path with strict 0700/0600
// permissions, WAL mode, security pragmas, and runs pending schema migrations.
func Open(path string) (*Store, error) {
	if path == "" {
		return nil, errors.New("store: empty database path")
	}
	absPath, err := filepath.Abs(path)
	if err != nil {
		return nil, fmt.Errorf("store: abs path: %w", err)
	}
	dir := filepath.Dir(absPath)
	_, dirStatErr := os.Stat(dir)
	dirExisted := dirStatErr == nil
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("store: mkdir %s: %w", dir, err)
	}
	if !dirExisted {
		_ = os.Chmod(dir, 0o700)
	}

	// Pre-create DB file with 0600 so SQLite never initializes it world-readable.
	if f, err := os.OpenFile(absPath, os.O_CREATE|os.O_RDWR, 0o600); err == nil {
		_ = f.Close()
	} else {
		return nil, fmt.Errorf("store: create db file: %w", err)
	}
	_ = os.Chmod(absPath, 0o600)

	writeDSN := buildDSN(absPath, "rwc", true)
	writeDB, err := sql.Open("sqlite", writeDSN)
	if err != nil {
		return nil, fmt.Errorf("store: open writer: %w", err)
	}
	writeDB.SetMaxOpenConns(1)
	writeDB.SetMaxIdleConns(1)
	writeDB.SetConnMaxLifetime(0)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	if err := retryBusy(ctx, func() error { return writeDB.PingContext(ctx) }); err != nil {
		_ = writeDB.Close()
		return nil, fmt.Errorf("store: ping writer: %w", err)
	}
	// Ensure WAL mode is active on the database header before opening read pool.
	if err := retryBusy(ctx, func() error {
		_, e := writeDB.ExecContext(ctx, "PRAGMA journal_mode = WAL")
		return e
	}); err != nil {
		_ = writeDB.Close()
		return nil, fmt.Errorf("store: enable WAL: %w", err)
	}

	s := &Store{
		path:    absPath,
		writeDB: writeDB,
	}
	if err := retryBusy(ctx, func() error { return s.migrate(ctx) }); err != nil {
		_ = writeDB.Close()
		return nil, fmt.Errorf("store: migrate: %w", err)
	}

	readDSN := buildDSN(absPath, "ro", false)
	readDB, err := sql.Open("sqlite", readDSN)
	if err != nil {
		_ = writeDB.Close()
		return nil, fmt.Errorf("store: open reader: %w", err)
	}
	readDB.SetMaxOpenConns(4)
	readDB.SetMaxIdleConns(2)
	readDB.SetConnMaxLifetime(0)

	if err := readDB.PingContext(ctx); err != nil {
		_ = readDB.Close()
		_ = writeDB.Close()
		return nil, fmt.Errorf("store: ping reader: %w", err)
	}
	s.readDB = readDB

	s.tightenSidecarPerms()
	return s, nil
}

func buildDSN(absPath, mode string, writer bool) string {
	u := url.URL{
		Scheme: "file",
		Path:   filepath.ToSlash(absPath),
	}
	q := url.Values{}
	q.Set("mode", mode)
	q.Add("_pragma", fmt.Sprintf("busy_timeout(%d)", DefaultBusyTimeoutMS))
	q.Add("_pragma", "foreign_keys(1)")
	q.Add("_pragma", "trusted_schema(0)")
	if writer {
		q.Add("_pragma", "journal_mode(WAL)")
		q.Add("_pragma", "synchronous(NORMAL)")
		q.Add("_pragma", "secure_delete(1)")
		q.Add("_txlock", "immediate")
	}
	u.RawQuery = q.Encode()
	return u.String()
}

func (s *Store) tightenSidecarPerms() {
	for _, p := range []string{s.path, s.path + "-wal", s.path + "-shm"} {
		if _, err := os.Stat(p); err == nil {
			_ = os.Chmod(p, 0o600)
		}
	}
}

// Path returns the absolute path to the database file.
func (s *Store) Path() string { return s.path }

// Close cleanly closes reader and writer connection pools.
func (s *Store) Close() error {
	var firstErr error
	if s.readDB != nil {
		if err := s.readDB.Close(); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	if s.writeDB != nil {
		if err := s.writeDB.Close(); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

// BackupTo writes a consistent snapshot of the database to destPath using
// SQLite's VACUUM INTO (safe while WAL mode is active).
func (s *Store) BackupTo(ctx context.Context, destPath string) error {
	if destPath == "" {
		return errors.New("store: empty backup path")
	}
	absDest, err := filepath.Abs(destPath)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(absDest), 0o700); err != nil {
		return err
	}
	tmpFile, err := os.CreateTemp(filepath.Dir(absDest), ".ngodingmcp-backup-*.tmp")
	if err != nil {
		return err
	}
	tmpPath := tmpFile.Name()
	_ = tmpFile.Close()
	// VACUUM INTO refuses to write to an existing file.
	_ = os.Remove(tmpPath)
	defer func() { _ = os.Remove(tmpPath) }()

	s.writeMu.Lock()
	_, vacuumErr := s.writeDB.ExecContext(ctx, "VACUUM INTO ?", tmpPath)
	s.writeMu.Unlock()
	if vacuumErr != nil {
		return fmt.Errorf("store: backup: %w", vacuumErr)
	}
	_ = os.Chmod(tmpPath, 0o600)
	if err := os.Rename(tmpPath, absDest); err != nil {
		return fmt.Errorf("store: backup rename: %w", err)
	}
	return nil
}

func retryBusy(ctx context.Context, fn func() error) error {
	var err error
	delay := 15 * time.Millisecond
	for attempt := 0; attempt < 20; attempt++ {
		err = fn()
		if err == nil {
			return nil
		}
		if !isSQLiteBusy(err) || ctx.Err() != nil {
			return err
		}
		select {
		case <-ctx.Done():
			return err
		case <-time.After(delay):
		}
		if delay < 200*time.Millisecond {
			delay *= 2
		}
	}
	return err
}

func isSQLiteBusy(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "sqlite_busy") || strings.Contains(msg, "database is locked") || strings.Contains(msg, "sqlite_locked")
}

// RetentionOptions specifies cutoff ages for chunked background cleanup.
// Zero values skip cleanup for that table.
type RetentionOptions struct {
	SystemLogsMaxAge    time.Duration
	AuditEventsMaxAge   time.Duration
	ChangeHistoryMaxAge time.Duration
	ChunkSize           int
}

// RetentionReport counts rows deleted per table in a RunRetention pass.
type RetentionReport struct {
	SystemLogsDeleted    int64
	AuditEventsDeleted   int64
	ChangeHistoryDeleted int64
}

// RunRetention deletes expired rows in small chunks to avoid blocking writers,
// then triggers a passive WAL checkpoint.
func (s *Store) RunRetention(ctx context.Context, opts RetentionOptions) (RetentionReport, error) {
	chunk := opts.ChunkSize
	if chunk <= 0 {
		chunk = DefaultRetentionChunk
	}
	now := time.Now()
	var rep RetentionReport
	var err error

	if opts.SystemLogsMaxAge > 0 {
		cutoff := now.Add(-opts.SystemLogsMaxAge).UnixMilli()
		rep.SystemLogsDeleted, err = s.deleteChunked(ctx, "system_logs", "id", cutoff, chunk)
		if err != nil {
			return rep, err
		}
	}
	if opts.AuditEventsMaxAge > 0 {
		cutoff := now.Add(-opts.AuditEventsMaxAge).UnixMilli()
		rep.AuditEventsDeleted, err = s.deleteChunked(ctx, "audit_events", "id", cutoff, chunk)
		if err != nil {
			return rep, err
		}
	}
	if opts.ChangeHistoryMaxAge > 0 {
		cutoff := now.Add(-opts.ChangeHistoryMaxAge).UnixMilli()
		rep.ChangeHistoryDeleted, err = s.deleteChunked(ctx, "change_history", "id", cutoff, chunk)
		if err != nil {
			return rep, err
		}
	}
	if rep.SystemLogsDeleted > 0 || rep.AuditEventsDeleted > 0 || rep.ChangeHistoryDeleted > 0 {
		s.writeMu.Lock()
		_, _ = s.writeDB.ExecContext(ctx, "PRAGMA wal_checkpoint(PASSIVE)")
		s.writeMu.Unlock()
	}
	return rep, nil
}

func (s *Store) deleteChunked(ctx context.Context, table, pkCol string, cutoffMS int64, chunk int) (int64, error) {
	// Only internal constants are passed as table/pkCol.
	query := fmt.Sprintf("DELETE FROM %s WHERE %s IN (SELECT %s FROM %s WHERE ts < ? ORDER BY ts ASC LIMIT ?)", table, pkCol, pkCol, table)
	var total int64
	for {
		s.writeMu.Lock()
		res, err := s.writeDB.ExecContext(ctx, query, cutoffMS, chunk)
		s.writeMu.Unlock()
		if err != nil {
			return total, fmt.Errorf("store: retention %s: %w", table, err)
		}
		n, _ := res.RowsAffected()
		total += n
		if n < int64(chunk) {
			break
		}
		if ctx.Err() != nil {
			return total, ctx.Err()
		}
	}
	return total, nil
}

type migration struct {
	version int
	name    string
	sql     string
}

var migrations = []migration{
	{
		version: 1,
		name:    "init_observability",
		sql: `
CREATE TABLE IF NOT EXISTS system_logs (
    id          INTEGER PRIMARY KEY AUTOINCREMENT,
    seq         INTEGER NOT NULL,
    ts          INTEGER NOT NULL,
    level       TEXT NOT NULL CHECK (level IN ('debug','info','warn','error')),
    category    TEXT NOT NULL,
    msg         TEXT NOT NULL,
    attrs_json  TEXT
);
CREATE INDEX IF NOT EXISTS idx_system_logs_ts ON system_logs(ts DESC);
CREATE INDEX IF NOT EXISTS idx_system_logs_cat_ts ON system_logs(category, ts DESC);
CREATE INDEX IF NOT EXISTS idx_system_logs_lvl_ts ON system_logs(level, ts DESC);

CREATE TABLE IF NOT EXISTS audit_events (
    id            INTEGER PRIMARY KEY AUTOINCREMENT,
    ts            INTEGER NOT NULL,
    principal_id  TEXT,
    auth_method   TEXT,
    session       TEXT,
    workspace     TEXT,
    root_key      TEXT,
    tool          TEXT NOT NULL,
    path          TEXT,
    dry_run       INTEGER NOT NULL DEFAULT 0 CHECK (dry_run IN (0,1)),
    yolo          INTEGER NOT NULL DEFAULT 0 CHECK (yolo IN (0,1)),
    result        TEXT NOT NULL CHECK (result IN ('ok','error')),
    error         TEXT
);
CREATE INDEX IF NOT EXISTS idx_audit_ts ON audit_events(ts DESC);
CREATE INDEX IF NOT EXISTS idx_audit_ws_ts ON audit_events(workspace, ts DESC);
CREATE INDEX IF NOT EXISTS idx_audit_root_ts ON audit_events(root_key, ts DESC);
CREATE INDEX IF NOT EXISTS idx_audit_tool_ts ON audit_events(tool, ts DESC);

CREATE TABLE IF NOT EXISTS change_history (
    id            TEXT PRIMARY KEY,
    seq           INTEGER NOT NULL,
    workspace_key TEXT NOT NULL,
    ts            INTEGER NOT NULL,
    op            TEXT NOT NULL,
    source        TEXT,
    path          TEXT NOT NULL,
    old_path      TEXT,
    added         INTEGER NOT NULL DEFAULT 0,
    removed       INTEGER NOT NULL DEFAULT 0,
    is_binary     INTEGER NOT NULL DEFAULT 0 CHECK (is_binary IN (0,1)),
    truncated     INTEGER NOT NULL DEFAULT 0 CHECK (truncated IN (0,1)),
    has_snapshot  INTEGER NOT NULL DEFAULT 0 CHECK (has_snapshot IN (0,1)),
    UNIQUE(workspace_key, seq)
);
CREATE INDEX IF NOT EXISTS idx_change_ws_ts ON change_history(workspace_key, ts DESC);

CREATE TABLE IF NOT EXISTS change_diffs (
    change_id     TEXT PRIMARY KEY REFERENCES change_history(id) ON DELETE CASCADE,
    diff          TEXT NOT NULL
);
`,
	},
	{
		version: 2,
		name:    "import_markers",
		sql: `
CREATE TABLE IF NOT EXISTS import_markers (
    name         TEXT PRIMARY KEY,
    row_count    INTEGER NOT NULL DEFAULT 0,
    completed_at INTEGER NOT NULL
);
`,
	},
	{
		version: 3,
		name:    "ui_sessions",
		sql: `
CREATE TABLE IF NOT EXISTS ui_sessions (
    id_hash    TEXT PRIMARY KEY,
    expires_at INTEGER NOT NULL,
    remember   INTEGER NOT NULL DEFAULT 0 CHECK (remember IN (0,1)),
    updated_at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_ui_sessions_exp ON ui_sessions(expires_at);
`,
	},
	{
		version: 4,
		name:    "api_keys",
		sql: `
CREATE TABLE IF NOT EXISTS api_keys (
    id          TEXT PRIMARY KEY,
    name        TEXT NOT NULL,
    prefix      TEXT NOT NULL,
    key_hash    TEXT NOT NULL UNIQUE,
    scopes_json TEXT NOT NULL,
    created_at  INTEGER NOT NULL,
    expires_at  INTEGER,
    revoked_at  INTEGER
);
`,
	},
	{
		version: 5,
		name:    "oauth_tokens",
		sql: `
CREATE TABLE IF NOT EXISTS oauth_refresh_tokens (
    token_hash  TEXT PRIMARY KEY,
    client_id   TEXT NOT NULL,
    scope       TEXT NOT NULL,
    family_id   TEXT NOT NULL,
    session_id  TEXT,
    expires_at  INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_oauth_refresh_family ON oauth_refresh_tokens(family_id);
CREATE INDEX IF NOT EXISTS idx_oauth_refresh_exp ON oauth_refresh_tokens(expires_at);

CREATE TABLE IF NOT EXISTS oauth_replay_consumed (
    token_hash  TEXT PRIMARY KEY,
    family_id   TEXT NOT NULL,
    expires_at  INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_oauth_replay_family ON oauth_replay_consumed(family_id);
CREATE INDEX IF NOT EXISTS idx_oauth_replay_exp ON oauth_replay_consumed(expires_at);
`,
	},
	{
		version: 6,
		name:    "config_tables",
		sql: `
CREATE TABLE IF NOT EXISTS settings (
    key        TEXT PRIMARY KEY,
    value_json TEXT NOT NULL,
    version    INTEGER NOT NULL DEFAULT 1,
    updated_at INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS workspaces (
    name          TEXT PRIMARY KEY,
    path          TEXT NOT NULL UNIQUE,
    root_key      TEXT,
    settings_json TEXT,
    updated_at    INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS client_tokens (
    label       TEXT PRIMARY KEY,
    token_value TEXT NOT NULL,
    updated_at  INTEGER NOT NULL
);
`,
	},
	{
		version: 7,
		name:    "runtime_state_tables",
		sql: `
CREATE TABLE IF NOT EXISTS updater_state (
    id         INTEGER PRIMARY KEY CHECK (id = 1),
    state_json TEXT NOT NULL,
    updated_at INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS mcp_sessions (
    session_id TEXT PRIMARY KEY,
    root       TEXT NOT NULL,
    name       TEXT,
    label      TEXT,
    explicit   INTEGER NOT NULL DEFAULT 0 CHECK (explicit IN (0,1)),
    last_seen  INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_mcp_sessions_last_seen ON mcp_sessions(last_seen);
`,
	},
	{
		version: 8,
		name:    "oauth_refresh_token_resource",
		sql: `
ALTER TABLE oauth_refresh_tokens ADD COLUMN resource TEXT;
`,
	},
}

func (s *Store) migrate(ctx context.Context) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()

	if _, err := s.writeDB.ExecContext(ctx, `
CREATE TABLE IF NOT EXISTS schema_migrations (
    version    INTEGER PRIMARY KEY,
    name       TEXT NOT NULL,
    applied_at INTEGER NOT NULL
)`); err != nil {
		return err
	}

	var current int
	if err := s.writeDB.QueryRowContext(ctx, "SELECT COALESCE(MAX(version), 0) FROM schema_migrations").Scan(&current); err != nil {
		return err
	}

	for _, m := range migrations {
		if m.version <= current {
			continue
		}
		tx, err := s.writeDB.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		var applied int
		if err := tx.QueryRowContext(ctx, "SELECT 1 FROM schema_migrations WHERE version = ?", m.version).Scan(&applied); err == nil {
			_ = tx.Rollback()
			continue
		} else if !errors.Is(err, sql.ErrNoRows) {
			_ = tx.Rollback()
			return fmt.Errorf("check migration %d: %w", m.version, err)
		}
		if _, err := tx.ExecContext(ctx, m.sql); err != nil {
			_ = tx.Rollback()
			return fmt.Errorf("migration %d (%s): %w", m.version, m.name, err)
		}
		if _, err := tx.ExecContext(ctx,
			"INSERT INTO schema_migrations(version, name, applied_at) VALUES (?, ?, ?)",
			m.version, m.name, time.Now().UnixMilli(),
		); err != nil {
			_ = tx.Rollback()
			return fmt.Errorf("record migration %d: %w", m.version, err)
		}
		if err := tx.Commit(); err != nil {
			return fmt.Errorf("commit migration %d: %w", m.version, err)
		}
	}
	return nil
}
