package store

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"time"
)

// AuditEventRecord maps 1:1 to a row in audit_events.
type AuditEventRecord struct {
	TS          time.Time
	PrincipalID string
	AuthMethod  string
	Session     string
	Workspace   string
	RootKey     string
	Tool        string
	Path        string
	DryRun      bool
	Yolo        bool
	Result      string // "ok" or "error"
	Error       string
}

func normalizeAuditResult(r string) string {
	if strings.EqualFold(strings.TrimSpace(r), "error") {
		return "error"
	}
	return "ok"
}

func boolToInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

// InsertAuditEvent writes a single audit record synchronously so immediate
// LastActivity queries always see the latest mutation.
func (s *Store) InsertAuditEvent(ctx context.Context, r AuditEventRecord) error {
	ts := r.TS
	if ts.IsZero() {
		ts = time.Now().UTC()
	}
	s.writeMu.Lock()
	defer s.writeMu.Unlock()

	_, err := s.writeDB.ExecContext(ctx, `
INSERT INTO audit_events (
    ts, principal_id, auth_method, session, workspace, root_key,
    tool, path, dry_run, yolo, result, error
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		ts.UnixMilli(),
		r.PrincipalID,
		r.AuthMethod,
		r.Session,
		r.Workspace,
		r.RootKey,
		r.Tool,
		r.Path,
		boolToInt(r.DryRun),
		boolToInt(r.Yolo),
		normalizeAuditResult(r.Result),
		r.Error,
	)
	if err != nil {
		return fmt.Errorf("store: insert audit_event: %w", err)
	}
	return nil
}

// InsertAuditEventsBatch writes imported audit records inside one transaction.
func (s *Store) InsertAuditEventsBatch(ctx context.Context, records []AuditEventRecord) error {
	if len(records) == 0 {
		return nil
	}
	s.writeMu.Lock()
	defer s.writeMu.Unlock()

	tx, err := s.writeDB.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("store: begin audit_events tx: %w", err)
	}
	stmt, err := tx.PrepareContext(ctx, `
INSERT INTO audit_events (
    ts, principal_id, auth_method, session, workspace, root_key,
    tool, path, dry_run, yolo, result, error
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`)
	if err != nil {
		_ = tx.Rollback()
		return fmt.Errorf("store: prepare audit_events insert: %w", err)
	}
	defer stmt.Close()

	for _, r := range records {
		ts := r.TS
		if ts.IsZero() {
			ts = time.Now().UTC()
		}
		if _, err := stmt.ExecContext(ctx,
			ts.UnixMilli(),
			r.PrincipalID,
			r.AuthMethod,
			r.Session,
			r.Workspace,
			r.RootKey,
			r.Tool,
			r.Path,
			boolToInt(r.DryRun),
			boolToInt(r.Yolo),
			normalizeAuditResult(r.Result),
			r.Error,
		); err != nil {
			_ = tx.Rollback()
			return fmt.Errorf("store: insert audit_event batch: %w", err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("store: commit audit_events tx: %w", err)
	}
	return nil
}

// HasAnyAuditEvents reports whether audit_events already contains at least one row.
func (s *Store) HasAnyAuditEvents(ctx context.Context) (bool, error) {
	var exists int
	err := s.readDB.QueryRowContext(ctx, "SELECT 1 FROM audit_events LIMIT 1").Scan(&exists)
	if err == sql.ErrNoRows {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, nil
}

// LatestMutatingAuditEvent returns the newest non-dry-run audit event matching
// rootKey and one of tools.
func (s *Store) LatestMutatingAuditEvent(ctx context.Context, rootKey string, tools []string) (*AuditEventRecord, error) {
	if rootKey == "" || len(tools) == 0 {
		return nil, nil
	}
	placeholders := make([]string, len(tools))
	args := make([]any, 0, len(tools)+1)
	args = append(args, rootKey)
	for i, t := range tools {
		placeholders[i] = "?"
		args = append(args, t)
	}
	query := fmt.Sprintf(`
SELECT ts, principal_id, auth_method, session, workspace, root_key,
       tool, path, dry_run, yolo, result, error
FROM audit_events
WHERE root_key = ? AND dry_run = 0 AND tool IN (%s)
ORDER BY ts DESC, id DESC
LIMIT 1`, strings.Join(placeholders, ","))

	var r AuditEventRecord
	var tsMS int64
	var dryRun, yolo int
	err := s.readDB.QueryRowContext(ctx, query, args...).Scan(
		&tsMS, &r.PrincipalID, &r.AuthMethod, &r.Session, &r.Workspace, &r.RootKey,
		&r.Tool, &r.Path, &dryRun, &yolo, &r.Result, &r.Error,
	)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("store: query latest audit_event: %w", err)
	}
	r.TS = time.UnixMilli(tsMS).UTC()
	r.DryRun = dryRun != 0
	r.Yolo = yolo != 0
	return &r, nil
}
