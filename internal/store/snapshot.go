package store

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// SnapshotCounts holds lightweight row counts for backup inspection UI/CLI.
type SnapshotCounts struct {
	Workspaces  int `json:"workspaces"`
	APIKeys     int `json:"apiKeys"`
	OAuthTokens int `json:"oauthTokens"`
	AuditEvents int `json:"auditEvents"`
}

var portableStripTables = []string{
	"workspaces",
	"audit_events",
	"system_logs",
	"change_history",
	"change_diffs",
	"ui_sessions",
	"mcp_sessions",
}

// IntegrityCheck opens dbPath read-only and verifies PRAGMA integrity_check == "ok".
func IntegrityCheck(ctx context.Context, dbPath string) error {
	abs, err := filepath.Abs(dbPath)
	if err != nil {
		return err
	}
	if info, err := os.Stat(abs); err != nil {
		return fmt.Errorf("store: stat %s: %w", abs, err)
	} else if !info.Mode().IsRegular() {
		return fmt.Errorf("store: %s is not a regular file", abs)
	}
	dsn := "file:" + filepath.ToSlash(abs) + "?mode=ro&_pragma=busy_timeout(5000)"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return fmt.Errorf("store: open ro for integrity check: %w", err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)

	var res string
	if err := db.QueryRowContext(ctx, "PRAGMA integrity_check").Scan(&res); err != nil {
		return fmt.Errorf("store: integrity_check: %w", err)
	}
	if !strings.EqualFold(strings.TrimSpace(res), "ok") {
		return fmt.Errorf("store: integrity_check failed: %s", res)
	}
	return nil
}

// ReadSnapshotCounts opens dbPath read-only and counts core tables for inspection.
// Missing tables are treated as zero so older schema versions remain readable.
func ReadSnapshotCounts(ctx context.Context, dbPath string) (SnapshotCounts, error) {
	abs, err := filepath.Abs(dbPath)
	if err != nil {
		return SnapshotCounts{}, err
	}
	dsn := "file:" + filepath.ToSlash(abs) + "?mode=ro&_pragma=busy_timeout(5000)"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return SnapshotCounts{}, fmt.Errorf("store: open ro for counts: %w", err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)

	var counts SnapshotCounts
	countTable := func(table string, dst *int) {
		var n int
		if err := db.QueryRowContext(ctx, "SELECT COUNT(*) FROM "+table).Scan(&n); err == nil {
			*dst = n
		}
	}
	countTable("workspaces", &counts.Workspaces)
	countTable("api_keys", &counts.APIKeys)
	countTable("oauth_refresh_tokens", &counts.OAuthTokens)
	countTable("audit_events", &counts.AuditEvents)
	return counts, nil
}

// ExportPortableCopy writes a consistent snapshot of the store to destPath
// with machine-bound workspaces and runtime tables stripped and VACUUMed.
// The live database is never modified.
func (s *Store) ExportPortableCopy(ctx context.Context, destPath string) error {
	absDest, err := filepath.Abs(destPath)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(absDest), 0o700); err != nil {
		return err
	}
	tmpFile, err := os.CreateTemp(filepath.Dir(absDest), ".ngodingmcp-portable-*.tmp")
	if err != nil {
		return err
	}
	tmpPath := tmpFile.Name()
	_ = tmpFile.Close()
	_ = os.Remove(tmpPath)
	defer func() { _ = os.Remove(tmpPath) }()

	if err := s.BackupTo(ctx, tmpPath); err != nil {
		return err
	}

	dsn := "file:" + filepath.ToSlash(tmpPath) + "?_pragma=busy_timeout(5000)"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return fmt.Errorf("store: open portable copy: %w", err)
	}
	db.SetMaxOpenConns(1)

	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		_ = db.Close()
		return fmt.Errorf("store: begin strip tx: %w", err)
	}
	for _, table := range portableStripTables {
		if _, err := tx.ExecContext(ctx, "DELETE FROM "+table); err != nil {
			_ = tx.Rollback()
			_ = db.Close()
			return fmt.Errorf("store: strip %s: %w", table, err)
		}
	}
	if err := tx.Commit(); err != nil {
		_ = db.Close()
		return fmt.Errorf("store: commit strip tx: %w", err)
	}
	if _, err := db.ExecContext(ctx, "VACUUM"); err != nil {
		_ = db.Close()
		return fmt.Errorf("store: vacuum portable copy: %w", err)
	}
	if err := db.Close(); err != nil {
		return fmt.Errorf("store: close portable copy: %w", err)
	}
	_ = os.Chmod(tmpPath, 0o600)
	if err := os.Rename(tmpPath, absDest); err != nil {
		return fmt.Errorf("store: rename portable copy: %w", err)
	}
	return nil
}
