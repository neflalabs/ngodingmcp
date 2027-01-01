package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// UISessionRecord stores a hashed Web UI session row. Raw session IDs are
// never written to SQLite.
type UISessionRecord struct {
	IDHash    string
	ExpiresAt time.Time
	Remember  bool
}

// UpsertUISession inserts or updates a single hashed session row.
func (s *Store) UpsertUISession(ctx context.Context, idHash string, expiresAt time.Time, remember bool) error {
	if idHash == "" {
		return errors.New("store: empty session id_hash")
	}
	nowMS := time.Now().UnixMilli()
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	if _, err := s.writeDB.ExecContext(ctx, `
INSERT INTO ui_sessions(id_hash, expires_at, remember, updated_at)
VALUES (?, ?, ?, ?)
ON CONFLICT(id_hash) DO UPDATE SET
    expires_at = excluded.expires_at,
    remember   = excluded.remember,
    updated_at = excluded.updated_at`,
		idHash, expiresAt.UnixMilli(), boolToInt(remember), nowMS,
	); err != nil {
		return fmt.Errorf("store: upsert ui_session: %w", err)
	}
	return nil
}

// GetUISession fetches a single hashed session row from the read pool.
func (s *Store) GetUISession(ctx context.Context, idHash string) (time.Time, bool, bool, error) {
	if idHash == "" {
		return time.Time{}, false, false, nil
	}
	var expMS int64
	var rem int
	err := s.readDB.QueryRowContext(ctx,
		"SELECT expires_at, remember FROM ui_sessions WHERE id_hash = ?",
		idHash,
	).Scan(&expMS, &rem)
	if errors.Is(err, sql.ErrNoRows) {
		return time.Time{}, false, false, nil
	}
	if err != nil {
		return time.Time{}, false, false, fmt.Errorf("store: get ui_session: %w", err)
	}
	return time.UnixMilli(expMS), rem != 0, true, nil
}

// DeleteUISession deletes a single session row atomically without overwriting
// other live sessions.
func (s *Store) DeleteUISession(ctx context.Context, idHash string) error {
	if idHash == "" {
		return nil
	}
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	if _, err := s.writeDB.ExecContext(ctx, "DELETE FROM ui_sessions WHERE id_hash = ?", idHash); err != nil {
		return fmt.Errorf("store: delete ui_session: %w", err)
	}
	return nil
}

// DeleteUISessionsExcept deletes all sessions except keepIDHash (or all rows
// when keepIDHash is empty).
func (s *Store) DeleteUISessionsExcept(ctx context.Context, keepIDHash string) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	var err error
	if keepIDHash == "" {
		_, err = s.writeDB.ExecContext(ctx, "DELETE FROM ui_sessions")
	} else {
		_, err = s.writeDB.ExecContext(ctx, "DELETE FROM ui_sessions WHERE id_hash <> ?", keepIDHash)
	}
	if err != nil {
		return fmt.Errorf("store: delete ui_sessions: %w", err)
	}
	return nil
}

// DeleteExpiredUISessions removes sessions whose expires_at <= now.
func (s *Store) DeleteExpiredUISessions(ctx context.Context, now time.Time) (int64, error) {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	res, err := s.writeDB.ExecContext(ctx, "DELETE FROM ui_sessions WHERE expires_at <= ?", now.UnixMilli())
	if err != nil {
		return 0, fmt.Errorf("store: delete expired ui_sessions: %w", err)
	}
	n, _ := res.RowsAffected()
	return n, nil
}

// ImportUISessionsAtomic imports hashed legacy remembered sessions in a single
// transaction guarded by an import_markers row.
func (s *Store) ImportUISessionsAtomic(ctx context.Context, markerName string, records []UISessionRecord) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()

	tx, err := s.writeDB.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("store: begin ui_sessions import: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	var exists int
	err = tx.QueryRowContext(ctx, "SELECT 1 FROM import_markers WHERE name = ?", markerName).Scan(&exists)
	if err == nil {
		return nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("store: check import marker %s: %w", markerName, err)
	}

	nowMS := time.Now().UnixMilli()
	stmt, err := tx.PrepareContext(ctx, `
INSERT INTO ui_sessions(id_hash, expires_at, remember, updated_at)
VALUES (?, ?, ?, ?)
ON CONFLICT(id_hash) DO NOTHING`)
	if err != nil {
		return fmt.Errorf("store: prepare ui_sessions import: %w", err)
	}
	defer stmt.Close()

	for _, r := range records {
		if r.IDHash == "" {
			continue
		}
		if _, err := stmt.ExecContext(ctx, r.IDHash, r.ExpiresAt.UnixMilli(), boolToInt(r.Remember), nowMS); err != nil {
			return fmt.Errorf("store: insert imported ui_session: %w", err)
		}
	}

	if _, err := tx.ExecContext(ctx,
		"INSERT INTO import_markers(name, row_count, completed_at) VALUES (?, ?, ?)",
		markerName, len(records), nowMS,
	); err != nil {
		return fmt.Errorf("store: record import marker %s: %w", markerName, err)
	}

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("store: commit ui_sessions import: %w", err)
	}
	return nil
}
