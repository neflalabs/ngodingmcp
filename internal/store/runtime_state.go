package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// MCPSessionRecord mirrors a row in mcp_sessions.
type MCPSessionRecord struct {
	SessionID string
	Root      string
	Name      string
	Label     string
	Explicit  bool
	LastSeen  time.Time
}

// GetUpdaterState returns the single persisted updater state JSON blob, if present.
func (s *Store) GetUpdaterState(ctx context.Context) (string, bool, error) {
	var stateJSON string
	err := s.readDB.QueryRowContext(ctx, "SELECT state_json FROM updater_state WHERE id = 1").Scan(&stateJSON)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, fmt.Errorf("store: get updater_state: %w", err)
	}
	return stateJSON, true, nil
}

// SaveUpdaterState upserts the single updater_state row (id = 1).
func (s *Store) SaveUpdaterState(ctx context.Context, stateJSON string) error {
	nowMS := time.Now().UTC().UnixMilli()
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	if _, err := s.writeDB.ExecContext(ctx, `
INSERT INTO updater_state(id, state_json, updated_at)
VALUES (1, ?, ?)
ON CONFLICT(id) DO UPDATE SET
    state_json = excluded.state_json,
    updated_at = excluded.updated_at`,
		stateJSON, nowMS,
	); err != nil {
		return fmt.Errorf("store: save updater_state: %w", err)
	}
	return nil
}

// ImportUpdaterStateAtomic imports legacy updater.json once, guarded by
// markerName in import_markers inside the same transaction.
func (s *Store) ImportUpdaterStateAtomic(ctx context.Context, markerName, stateJSON string) error {
	if markerName == "" {
		return errors.New("store: empty import marker name")
	}
	nowMS := time.Now().UTC().UnixMilli()
	s.writeMu.Lock()
	defer s.writeMu.Unlock()

	tx, err := s.writeDB.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("store: begin import updater_state tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	var exists int
	if err := tx.QueryRowContext(ctx, "SELECT 1 FROM import_markers WHERE name = ? LIMIT 1", markerName).Scan(&exists); err == nil {
		return nil
	} else if !errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("store: check updater_state import marker: %w", err)
	}

	rowCount := 0
	if stateJSON != "" {
		if _, err := tx.ExecContext(ctx, `
INSERT INTO updater_state(id, state_json, updated_at)
VALUES (1, ?, ?)
ON CONFLICT(id) DO UPDATE SET
    state_json = excluded.state_json,
    updated_at = excluded.updated_at`,
			stateJSON, nowMS,
		); err != nil {
			return fmt.Errorf("store: import updater_state: %w", err)
		}
		rowCount = 1
	}
	if _, err := tx.ExecContext(ctx,
		"INSERT INTO import_markers (name, row_count, completed_at) VALUES (?, ?, ?)",
		markerName, rowCount, nowMS,
	); err != nil {
		return fmt.Errorf("store: record updater_state import marker: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("store: commit import updater_state tx: %w", err)
	}
	return nil
}

// ListMCPSessions returns all persisted MCP session mappings from the read pool.
func (s *Store) ListMCPSessions(ctx context.Context) ([]MCPSessionRecord, error) {
	rows, err := s.readDB.QueryContext(ctx, `
SELECT session_id, root, COALESCE(name, ''), COALESCE(label, ''), explicit, last_seen
FROM mcp_sessions`)
	if err != nil {
		return nil, fmt.Errorf("store: list mcp_sessions: %w", err)
	}
	defer rows.Close()

	var out []MCPSessionRecord
	for rows.Next() {
		var r MCPSessionRecord
		var exp int
		var lastSeenMS int64
		if err := rows.Scan(&r.SessionID, &r.Root, &r.Name, &r.Label, &exp, &lastSeenMS); err != nil {
			return nil, fmt.Errorf("store: scan mcp_session: %w", err)
		}
		r.Explicit = exp != 0
		r.LastSeen = time.UnixMilli(lastSeenMS).UTC()
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: iterate mcp_sessions: %w", err)
	}
	return out, nil
}

// ReplaceMCPSessionsAtomic replaces all rows in mcp_sessions in one transaction.
func (s *Store) ReplaceMCPSessionsAtomic(ctx context.Context, records []MCPSessionRecord) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()

	tx, err := s.writeDB.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("store: begin replace mcp_sessions tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	if err := replaceMCPSessionsTx(ctx, tx, records); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("store: commit replace mcp_sessions tx: %w", err)
	}
	return nil
}

// ImportMCPSessionsAtomic imports legacy mcp-sessions.json once, guarded by
// markerName in import_markers inside the same transaction.
func (s *Store) ImportMCPSessionsAtomic(ctx context.Context, markerName string, records []MCPSessionRecord) error {
	if markerName == "" {
		return errors.New("store: empty import marker name")
	}
	nowMS := time.Now().UTC().UnixMilli()
	s.writeMu.Lock()
	defer s.writeMu.Unlock()

	tx, err := s.writeDB.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("store: begin import mcp_sessions tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	var exists int
	if err := tx.QueryRowContext(ctx, "SELECT 1 FROM import_markers WHERE name = ? LIMIT 1", markerName).Scan(&exists); err == nil {
		return nil
	} else if !errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("store: check mcp_sessions import marker: %w", err)
	}

	if len(records) > 0 {
		if err := replaceMCPSessionsTx(ctx, tx, records); err != nil {
			return err
		}
	}
	if _, err := tx.ExecContext(ctx,
		"INSERT INTO import_markers (name, row_count, completed_at) VALUES (?, ?, ?)",
		markerName, len(records), nowMS,
	); err != nil {
		return fmt.Errorf("store: record mcp_sessions import marker: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("store: commit import mcp_sessions tx: %w", err)
	}
	return nil
}

func replaceMCPSessionsTx(ctx context.Context, tx *sql.Tx, records []MCPSessionRecord) error {
	if _, err := tx.ExecContext(ctx, "DELETE FROM mcp_sessions"); err != nil {
		return fmt.Errorf("store: clear mcp_sessions: %w", err)
	}
	if len(records) == 0 {
		return nil
	}
	stmt, err := tx.PrepareContext(ctx, `
INSERT INTO mcp_sessions(session_id, root, name, label, explicit, last_seen)
VALUES (?, ?, ?, ?, ?, ?)`)
	if err != nil {
		return fmt.Errorf("store: prepare mcp_sessions insert: %w", err)
	}
	defer stmt.Close()
	for _, r := range records {
		if r.SessionID == "" || r.Root == "" {
			continue
		}
		lastSeen := r.LastSeen
		if lastSeen.IsZero() {
			lastSeen = time.Now().UTC()
		}
		if _, err := stmt.ExecContext(ctx,
			r.SessionID,
			r.Root,
			nullIfEmpty(r.Name),
			nullIfEmpty(r.Label),
			boolToInt(r.Explicit),
			lastSeen.UTC().UnixMilli(),
		); err != nil {
			return fmt.Errorf("store: insert mcp_session %q: %w", r.SessionID, err)
		}
	}
	return nil
}

// DeleteExpiredMCPSessions removes mcp_sessions rows whose last_seen <= cutoff.
func (s *Store) DeleteExpiredMCPSessions(ctx context.Context, cutoff time.Time) (int64, error) {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	res, err := s.writeDB.ExecContext(ctx, "DELETE FROM mcp_sessions WHERE last_seen <= ?", cutoff.UTC().UnixMilli())
	if err != nil {
		return 0, fmt.Errorf("store: delete expired mcp_sessions: %w", err)
	}
	n, _ := res.RowsAffected()
	return n, nil
}
