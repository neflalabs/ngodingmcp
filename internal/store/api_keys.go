package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

// APIKeyRecord mirrors a row in api_keys. Raw ngm_* secrets are never stored.
type APIKeyRecord struct {
	ID        string
	Name      string
	Prefix    string
	KeyHash   string
	Scopes    []string
	CreatedAt time.Time
	ExpiresAt *time.Time
	RevokedAt *time.Time
}

// InsertAPIKey inserts a single API key record.
func (s *Store) InsertAPIKey(ctx context.Context, r APIKeyRecord) error {
	if r.ID == "" || r.KeyHash == "" {
		return errors.New("store: api key id and key_hash are required")
	}
	scopesJSON, err := json.Marshal(r.Scopes)
	if err != nil {
		return fmt.Errorf("store: marshal api key scopes: %w", err)
	}
	if r.CreatedAt.IsZero() {
		r.CreatedAt = time.Now().UTC()
	}
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	if _, err := s.writeDB.ExecContext(ctx, `
INSERT INTO api_keys(id, name, prefix, key_hash, scopes_json, created_at, expires_at, revoked_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		r.ID,
		r.Name,
		r.Prefix,
		r.KeyHash,
		string(scopesJSON),
		r.CreatedAt.UnixMilli(),
		nullableTimeMS(r.ExpiresAt),
		nullableTimeMS(r.RevokedAt),
	); err != nil {
		return fmt.Errorf("store: insert api_key: %w", err)
	}
	return nil
}

// ListAPIKeys returns all API key rows including key_hash (callers exposing
// records to UI/CLI must clear KeyHash before returning).
func (s *Store) ListAPIKeys(ctx context.Context) ([]APIKeyRecord, error) {
	rows, err := s.readDB.QueryContext(ctx, `
SELECT id, name, prefix, key_hash, scopes_json, created_at, expires_at, revoked_at
FROM api_keys
ORDER BY created_at ASC, id ASC`)
	if err != nil {
		return nil, fmt.Errorf("store: list api_keys: %w", err)
	}
	defer rows.Close()

	var out []APIKeyRecord
	for rows.Next() {
		var r APIKeyRecord
		var scopesJSON string
		var createdMS int64
		var expMS, revMS sql.NullInt64
		if err := rows.Scan(&r.ID, &r.Name, &r.Prefix, &r.KeyHash, &scopesJSON, &createdMS, &expMS, &revMS); err != nil {
			return nil, fmt.Errorf("store: scan api_key: %w", err)
		}
		if scopesJSON != "" {
			_ = json.Unmarshal([]byte(scopesJSON), &r.Scopes)
		}
		r.CreatedAt = time.UnixMilli(createdMS).UTC()
		if expMS.Valid {
			t := time.UnixMilli(expMS.Int64).UTC()
			r.ExpiresAt = &t
		}
		if revMS.Valid {
			t := time.UnixMilli(revMS.Int64).UTC()
			r.RevokedAt = &t
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: list api_keys rows: %w", err)
	}
	return out, nil
}

// RevokeAPIKey marks the key matching idOrPrefix as revoked atomically.
func (s *Store) RevokeAPIKey(ctx context.Context, idOrPrefix string) error {
	idOrPrefix = strings.TrimSpace(idOrPrefix)
	if idOrPrefix == "" {
		return errors.New("key id is required")
	}
	s.writeMu.Lock()
	defer s.writeMu.Unlock()

	tx, err := s.writeDB.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("store: begin revoke api_key: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	var targetID string
	var revokedMS sql.NullInt64
	err = tx.QueryRowContext(ctx, "SELECT id, revoked_at FROM api_keys WHERE id = ?", idOrPrefix).Scan(&targetID, &revokedMS)
	if errors.Is(err, sql.ErrNoRows) {
		rows, qerr := tx.QueryContext(ctx, "SELECT id, revoked_at FROM api_keys WHERE prefix = ?", idOrPrefix)
		if qerr != nil {
			return fmt.Errorf("store: lookup api_key prefix: %w", qerr)
		}
		type match struct {
			id  string
			rev sql.NullInt64
		}
		var matches []match
		for rows.Next() {
			var m match
			if serr := rows.Scan(&m.id, &m.rev); serr != nil {
				_ = rows.Close()
				return fmt.Errorf("store: scan api_key prefix: %w", serr)
			}
			matches = append(matches, m)
		}
		_ = rows.Close()
		if len(matches) == 0 {
			return fmt.Errorf("api key %q not found", idOrPrefix)
		}
		if len(matches) > 1 {
			return fmt.Errorf("api key prefix %q is ambiguous (%d matches); use full key ID", idOrPrefix, len(matches))
		}
		targetID = matches[0].id
		revokedMS = matches[0].rev
	} else if err != nil {
		return fmt.Errorf("store: lookup api_key: %w", err)
	}

	if revokedMS.Valid {
		return nil
	}
	if _, err := tx.ExecContext(ctx, "UPDATE api_keys SET revoked_at = ? WHERE id = ?", time.Now().UTC().UnixMilli(), targetID); err != nil {
		return fmt.Errorf("store: revoke api_key: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("store: commit revoke api_key: %w", err)
	}
	return nil
}

// ImportAPIKeysAtomic imports legacy keys.json records in a single transaction
// guarded by an import_markers entry.
func (s *Store) ImportAPIKeysAtomic(ctx context.Context, markerName string, records []APIKeyRecord) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()

	tx, err := s.writeDB.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("store: begin api_keys import: %w", err)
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

	if err := insertAPIKeysTx(ctx, tx, records, true); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx,
		"INSERT INTO import_markers(name, row_count, completed_at) VALUES (?, ?, ?)",
		markerName, len(records), time.Now().UnixMilli(),
	); err != nil {
		return fmt.Errorf("store: record import marker %s: %w", markerName, err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("store: commit api_keys import: %w", err)
	}
	return nil
}

// ReplaceAPIKeysAtomic replaces all api_keys rows in a single transaction
// (used when importing a portable configuration bundle).
func (s *Store) ReplaceAPIKeysAtomic(ctx context.Context, records []APIKeyRecord) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()

	tx, err := s.writeDB.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("store: begin replace api_keys: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	if _, err := tx.ExecContext(ctx, "DELETE FROM api_keys"); err != nil {
		return fmt.Errorf("store: clear api_keys: %w", err)
	}
	if err := insertAPIKeysTx(ctx, tx, records, false); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("store: commit replace api_keys: %w", err)
	}
	return nil
}

func insertAPIKeysTx(ctx context.Context, tx *sql.Tx, records []APIKeyRecord, ignoreConflict bool) error {
	query := `
INSERT INTO api_keys(id, name, prefix, key_hash, scopes_json, created_at, expires_at, revoked_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?)`
	if ignoreConflict {
		query += " ON CONFLICT DO NOTHING"
	}
	stmt, err := tx.PrepareContext(ctx, query)
	if err != nil {
		return fmt.Errorf("store: prepare api_keys insert: %w", err)
	}
	defer stmt.Close()

	for _, r := range records {
		if r.ID == "" || r.KeyHash == "" {
			continue
		}
		scopesJSON, err := json.Marshal(r.Scopes)
		if err != nil {
			return fmt.Errorf("store: marshal api key scopes: %w", err)
		}
		created := r.CreatedAt
		if created.IsZero() {
			created = time.Now().UTC()
		}
		if _, err := stmt.ExecContext(ctx,
			r.ID,
			r.Name,
			r.Prefix,
			r.KeyHash,
			string(scopesJSON),
			created.UnixMilli(),
			nullableTimeMS(r.ExpiresAt),
			nullableTimeMS(r.RevokedAt),
		); err != nil {
			return fmt.Errorf("store: insert api_key %s: %w", r.ID, err)
		}
	}
	return nil
}

func nullableTimeMS(t *time.Time) any {
	if t == nil || t.IsZero() {
		return nil
	}
	return t.UTC().UnixMilli()
}
