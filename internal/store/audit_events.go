package store

import (
	"context"
	"database/sql"
	"fmt"
	"regexp"
	"strings"
	"time"
)

var (
	auditQuerySecretRE = regexp.MustCompile(`(?i)([?&](?:token|access_token|refresh_token|id_token|code|code_verifier|api_key|apikey|secret|key|client_secret|password|passwd|authorization|cookie)=)[^&#\s]+`)
	auditBearerRE      = regexp.MustCompile(`(?i)\b(bearer|basic)\s+[^\s,;"']+`)
	auditAPIKeyRE      = regexp.MustCompile(`\bngm_[A-Za-z0-9_-]{8,}`)
)

func redactAuditText(s string) string {
	if s == "" {
		return s
	}
	s = auditBearerRE.ReplaceAllString(s, "$1 [REDACTED]")
	s = auditAPIKeyRE.ReplaceAllString(s, "[REDACTED]")
	if strings.Contains(s, "?") || strings.Contains(s, "&") {
		s = auditQuerySecretRE.ReplaceAllString(s, "${1}[REDACTED]")
	}
	return s
}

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
		redactAuditText(r.Path),
		boolToInt(r.DryRun),
		boolToInt(r.Yolo),
		normalizeAuditResult(r.Result),
		redactAuditText(r.Error),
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
			redactAuditText(r.Path),
			boolToInt(r.DryRun),
			boolToInt(r.Yolo),
			normalizeAuditResult(r.Result),
			redactAuditText(r.Error),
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

// HasImportMarker reports whether the named one-shot import has completed.
func (s *Store) HasImportMarker(ctx context.Context, name string) (bool, error) {
	var exists int
	err := s.readDB.QueryRowContext(ctx, "SELECT 1 FROM import_markers WHERE name = ? LIMIT 1", name).Scan(&exists)
	if err == sql.ErrNoRows {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, nil
}

// ImportAuditEventsAtomic inserts all records and records the completion marker
// in a single transaction so partial imports never commit.
func (s *Store) ImportAuditEventsAtomic(ctx context.Context, markerName string, records []AuditEventRecord) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()

	tx, err := s.writeDB.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("store: begin atomic audit import tx: %w", err)
	}

	var exists int
	if err := tx.QueryRowContext(ctx, "SELECT 1 FROM import_markers WHERE name = ? LIMIT 1", markerName).Scan(&exists); err == nil {
		_ = tx.Rollback()
		return nil
	} else if err != sql.ErrNoRows {
		_ = tx.Rollback()
		return fmt.Errorf("store: check import marker: %w", err)
	}

	if len(records) > 0 {
		stmt, err := tx.PrepareContext(ctx, `
INSERT INTO audit_events (
    ts, principal_id, auth_method, session, workspace, root_key,
    tool, path, dry_run, yolo, result, error
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`)
		if err != nil {
			_ = tx.Rollback()
			return fmt.Errorf("store: prepare atomic audit insert: %w", err)
		}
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
				redactAuditText(r.Path),
				boolToInt(r.DryRun),
				boolToInt(r.Yolo),
				normalizeAuditResult(r.Result),
				redactAuditText(r.Error),
			); err != nil {
				_ = stmt.Close()
				_ = tx.Rollback()
				return fmt.Errorf("store: insert atomic audit_event: %w", err)
			}
		}
		_ = stmt.Close()
	}

	if _, err := tx.ExecContext(ctx,
		"INSERT INTO import_markers (name, row_count, completed_at) VALUES (?, ?, ?)",
		markerName, len(records), time.Now().UnixMilli(),
	); err != nil {
		_ = tx.Rollback()
		return fmt.Errorf("store: record import marker: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("store: commit atomic audit import tx: %w", err)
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

// AuditFilter constrains rows returned by ListAuditEvents.
type AuditFilter struct {
	Workspace string
	RootKey   string
	Tool      string
	Result    string
	Since     time.Time
	Limit     int
}

// ListAuditEvents returns audit events matching filter ordered newest-first.
func (s *Store) ListAuditEvents(ctx context.Context, filter AuditFilter) ([]AuditEventRecord, error) {
	limit := filter.Limit
	if limit <= 0 {
		limit = 100
	}
	if limit > 500 {
		limit = 500
	}

	var clauses []string
	var args []any
	if v := strings.TrimSpace(filter.Workspace); v != "" {
		clauses = append(clauses, "workspace = ?")
		args = append(args, v)
	}
	if v := strings.TrimSpace(filter.RootKey); v != "" {
		clauses = append(clauses, "root_key = ?")
		args = append(args, v)
	}
	if v := strings.TrimSpace(filter.Tool); v != "" {
		clauses = append(clauses, "tool = ?")
		args = append(args, v)
	}
	if v := strings.TrimSpace(filter.Result); v != "" {
		clauses = append(clauses, "result = ?")
		args = append(args, normalizeAuditResult(v))
	}
	if !filter.Since.IsZero() {
		clauses = append(clauses, "ts >= ?")
		args = append(args, filter.Since.UnixMilli())
	}

	var sb strings.Builder
	sb.WriteString(`SELECT ts, principal_id, auth_method, session, workspace, root_key, tool, path, dry_run, yolo, result, error FROM audit_events`)
	if len(clauses) > 0 {
		sb.WriteString(" WHERE ")
		sb.WriteString(strings.Join(clauses, " AND "))
	}
	sb.WriteString(" ORDER BY ts DESC, id DESC LIMIT ?")
	args = append(args, limit)

	rows, err := s.readDB.QueryContext(ctx, sb.String(), args...)
	if err != nil {
		return nil, fmt.Errorf("store: list audit_events: %w", err)
	}
	defer rows.Close()

	out := make([]AuditEventRecord, 0, min(limit, 64))
	for rows.Next() {
		var r AuditEventRecord
		var tsMS int64
		var dryRun, yolo int
		if err := rows.Scan(
			&tsMS, &r.PrincipalID, &r.AuthMethod, &r.Session, &r.Workspace, &r.RootKey,
			&r.Tool, &r.Path, &dryRun, &yolo, &r.Result, &r.Error,
		); err != nil {
			return nil, fmt.Errorf("store: scan audit_event: %w", err)
		}
		r.TS = time.UnixMilli(tsMS).UTC()
		r.DryRun = dryRun != 0
		r.Yolo = yolo != 0
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: iterate audit_events: %w", err)
	}
	return out, nil
}
