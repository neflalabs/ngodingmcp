package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// OAuthRefreshTokenRecord stores a hashed live OAuth refresh token.
type OAuthRefreshTokenRecord struct {
	TokenHash string
	ClientID  string
	Scope     string
	FamilyID  string
	Resource  string
	SessionID string
	ExpiresAt time.Time
}

// OAuthConsumedTokenRecord stores a hashed rotated refresh token for RFC 6819
// replay detection.
type OAuthConsumedTokenRecord struct {
	TokenHash string
	FamilyID  string
	ExpiresAt time.Time
}

// LoadOAuthTokens loads all unexpired live and consumed refresh tokens.
func (s *Store) LoadOAuthTokens(ctx context.Context, now time.Time) ([]OAuthRefreshTokenRecord, []OAuthConsumedTokenRecord, error) {
	nowMS := now.UnixMilli()

	liveRows, err := s.readDB.QueryContext(ctx, `
SELECT token_hash, client_id, scope, family_id, COALESCE(resource, ''), COALESCE(session_id, ''), expires_at
FROM oauth_refresh_tokens
WHERE expires_at > ?`, nowMS)
	if err != nil {
		return nil, nil, fmt.Errorf("store: load oauth_refresh_tokens: %w", err)
	}
	defer liveRows.Close()

	var live []OAuthRefreshTokenRecord
	for liveRows.Next() {
		var r OAuthRefreshTokenRecord
		var expMS int64
		if err := liveRows.Scan(&r.TokenHash, &r.ClientID, &r.Scope, &r.FamilyID, &r.Resource, &r.SessionID, &expMS); err != nil {
			return nil, nil, fmt.Errorf("store: scan oauth_refresh_tokens: %w", err)
		}
		r.ExpiresAt = time.UnixMilli(expMS).UTC()
		live = append(live, r)
	}
	if err := liveRows.Err(); err != nil {
		return nil, nil, fmt.Errorf("store: oauth_refresh_tokens rows: %w", err)
	}

	consRows, err := s.readDB.QueryContext(ctx, `
SELECT token_hash, family_id, expires_at
FROM oauth_replay_consumed
WHERE expires_at > ?`, nowMS)
	if err != nil {
		return nil, nil, fmt.Errorf("store: load oauth_replay_consumed: %w", err)
	}
	defer consRows.Close()

	var consumed []OAuthConsumedTokenRecord
	for consRows.Next() {
		var r OAuthConsumedTokenRecord
		var expMS int64
		if err := consRows.Scan(&r.TokenHash, &r.FamilyID, &expMS); err != nil {
			return nil, nil, fmt.Errorf("store: scan oauth_replay_consumed: %w", err)
		}
		r.ExpiresAt = time.UnixMilli(expMS).UTC()
		consumed = append(consumed, r)
	}
	if err := consRows.Err(); err != nil {
		return nil, nil, fmt.Errorf("store: oauth_replay_consumed rows: %w", err)
	}
	return live, consumed, nil
}

// ReplaceOAuthTokensAtomic replaces both oauth_refresh_tokens and
// oauth_replay_consumed in a single transaction so token rotation and replay
// detection never drift apart.
func (s *Store) ReplaceOAuthTokensAtomic(ctx context.Context, live []OAuthRefreshTokenRecord, consumed []OAuthConsumedTokenRecord, now time.Time) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()

	tx, err := s.writeDB.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("store: begin replace oauth tokens: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	if _, err := tx.ExecContext(ctx, "DELETE FROM oauth_refresh_tokens"); err != nil {
		return fmt.Errorf("store: clear oauth_refresh_tokens: %w", err)
	}
	if _, err := tx.ExecContext(ctx, "DELETE FROM oauth_replay_consumed"); err != nil {
		return fmt.Errorf("store: clear oauth_replay_consumed: %w", err)
	}
	if err := insertOAuthTokensTx(ctx, tx, live, consumed, now); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("store: commit replace oauth tokens: %w", err)
	}
	return nil
}

// ImportOAuthTokensAtomic imports legacy oauth.json refresh and consumed token
// hashes in one transaction guarded by import_markers.
func (s *Store) ImportOAuthTokensAtomic(ctx context.Context, markerName string, live []OAuthRefreshTokenRecord, consumed []OAuthConsumedTokenRecord, now time.Time) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()

	tx, err := s.writeDB.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("store: begin oauth tokens import: %w", err)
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

	if err := insertOAuthTokensTx(ctx, tx, live, consumed, now); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx,
		"INSERT INTO import_markers(name, row_count, completed_at) VALUES (?, ?, ?)",
		markerName, len(live)+len(consumed), now.UnixMilli(),
	); err != nil {
		return fmt.Errorf("store: record import marker %s: %w", markerName, err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("store: commit oauth tokens import: %w", err)
	}
	return nil
}

// DeleteExpiredOAuthTokens removes expired rows from both OAuth token tables.
func (s *Store) DeleteExpiredOAuthTokens(ctx context.Context, now time.Time) (int64, error) {
	nowMS := now.UnixMilli()
	s.writeMu.Lock()
	defer s.writeMu.Unlock()

	var total int64
	res1, err := s.writeDB.ExecContext(ctx, "DELETE FROM oauth_refresh_tokens WHERE expires_at <= ?", nowMS)
	if err != nil {
		return 0, fmt.Errorf("store: delete expired oauth_refresh_tokens: %w", err)
	}
	n1, _ := res1.RowsAffected()
	total += n1

	res2, err := s.writeDB.ExecContext(ctx, "DELETE FROM oauth_replay_consumed WHERE expires_at <= ?", nowMS)
	if err != nil {
		return total, fmt.Errorf("store: delete expired oauth_replay_consumed: %w", err)
	}
	n2, _ := res2.RowsAffected()
	total += n2
	return total, nil
}

func insertOAuthTokensTx(ctx context.Context, tx *sql.Tx, live []OAuthRefreshTokenRecord, consumed []OAuthConsumedTokenRecord, now time.Time) error {
	nowMS := now.UnixMilli()
	if len(live) > 0 {
		stmt, err := tx.PrepareContext(ctx, `
INSERT INTO oauth_refresh_tokens(token_hash, client_id, scope, family_id, resource, session_id, expires_at)
VALUES (?, ?, ?, ?, ?, ?, ?)
ON CONFLICT(token_hash) DO NOTHING`)
		if err != nil {
			return fmt.Errorf("store: prepare oauth_refresh_tokens: %w", err)
		}
		defer stmt.Close()
		for _, r := range live {
			expMS := r.ExpiresAt.UnixMilli()
			if r.TokenHash == "" || r.ClientID == "" || r.FamilyID == "" || expMS <= nowMS {
				continue
			}
			if _, err := stmt.ExecContext(ctx, r.TokenHash, r.ClientID, r.Scope, r.FamilyID, nullIfEmpty(r.Resource), nullIfEmpty(r.SessionID), expMS); err != nil {
				return fmt.Errorf("store: insert oauth_refresh_token: %w", err)
			}
		}
	}
	if len(consumed) > 0 {
		stmt, err := tx.PrepareContext(ctx, `
INSERT INTO oauth_replay_consumed(token_hash, family_id, expires_at)
VALUES (?, ?, ?)
ON CONFLICT(token_hash) DO NOTHING`)
		if err != nil {
			return fmt.Errorf("store: prepare oauth_replay_consumed: %w", err)
		}
		defer stmt.Close()
		for _, r := range consumed {
			expMS := r.ExpiresAt.UnixMilli()
			if r.TokenHash == "" || r.FamilyID == "" || expMS <= nowMS {
				continue
			}
			if _, err := stmt.ExecContext(ctx, r.TokenHash, r.FamilyID, expMS); err != nil {
				return fmt.Errorf("store: insert oauth_replay_consumed: %w", err)
			}
		}
	}
	return nil
}
