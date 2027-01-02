package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// ErrVersionConflict is returned by UpdateSettingOptimistic when expectedVersion
// does not match the current row version in settings.
var ErrVersionConflict = errors.New("store: settings version conflict")

// SettingRecord mirrors a row in settings.
type SettingRecord struct {
	Key       string
	ValueJSON string
	Version   int64
	UpdatedAt time.Time
}

// WorkspaceRecord mirrors a row in workspaces.
type WorkspaceRecord struct {
	Name         string
	Path         string
	RootKey      string
	SettingsJSON string
	UpdatedAt    time.Time
}

// ClientTokenRecord mirrors a row in client_tokens.
type ClientTokenRecord struct {
	Label      string
	TokenValue string
	UpdatedAt  time.Time
}

// GetSetting fetches a single settings row from the read pool.
func (s *Store) GetSetting(ctx context.Context, key string) (SettingRecord, bool, error) {
	var r SettingRecord
	var updatedMS int64
	err := s.readDB.QueryRowContext(ctx,
		"SELECT key, value_json, version, updated_at FROM settings WHERE key = ?",
		key,
	).Scan(&r.Key, &r.ValueJSON, &r.Version, &updatedMS)
	if errors.Is(err, sql.ErrNoRows) {
		return SettingRecord{}, false, nil
	}
	if err != nil {
		return SettingRecord{}, false, fmt.Errorf("store: get setting %q: %w", key, err)
	}
	r.UpdatedAt = time.UnixMilli(updatedMS).UTC()
	return r, true, nil
}

// UpsertSettingOptimistic inserts a new key when expectedVersion == 0, or
// updates an existing key only when its stored version matches expectedVersion.
// Returns the new version on success, or ErrVersionConflict on stale write.
func (s *Store) UpsertSettingOptimistic(ctx context.Context, key, valueJSON string, expectedVersion int64) (int64, error) {
	if key == "" {
		return 0, errors.New("store: empty setting key")
	}
	nowMS := time.Now().UTC().UnixMilli()
	s.writeMu.Lock()
	defer s.writeMu.Unlock()

	if expectedVersion == 0 {
		if _, err := s.writeDB.ExecContext(ctx,
			"INSERT INTO settings(key, value_json, version, updated_at) VALUES (?, ?, 1, ?)",
			key, valueJSON, nowMS,
		); err != nil {
			// If a row already exists, surface ErrVersionConflict instead of raw constraint error.
			var cur int64
			if qerr := s.writeDB.QueryRowContext(ctx, "SELECT version FROM settings WHERE key = ?", key).Scan(&cur); qerr == nil {
				return cur, ErrVersionConflict
			}
			return 0, fmt.Errorf("store: insert setting %q: %w", key, err)
		}
		return 1, nil
	}

	res, err := s.writeDB.ExecContext(ctx,
		"UPDATE settings SET value_json = ?, version = version + 1, updated_at = ? WHERE key = ? AND version = ?",
		valueJSON, nowMS, key, expectedVersion,
	)
	if err != nil {
		return 0, fmt.Errorf("store: update setting %q: %w", key, err)
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return 0, ErrVersionConflict
	}
	return expectedVersion + 1, nil
}

// UpsertWorkspace inserts or updates a workspace record keyed by name.
func (s *Store) UpsertWorkspace(ctx context.Context, r WorkspaceRecord) error {
	if r.Name == "" || r.Path == "" {
		return errors.New("store: workspace name and path are required")
	}
	nowMS := time.Now().UTC().UnixMilli()
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	if _, err := s.writeDB.ExecContext(ctx, `
INSERT INTO workspaces(name, path, root_key, settings_json, updated_at)
VALUES (?, ?, ?, ?, ?)
ON CONFLICT(name) DO UPDATE SET
    path          = excluded.path,
    root_key      = excluded.root_key,
    settings_json = excluded.settings_json,
    updated_at    = excluded.updated_at`,
		r.Name, r.Path, nullIfEmpty(r.RootKey), nullIfEmpty(r.SettingsJSON), nowMS,
	); err != nil {
		return fmt.Errorf("store: upsert workspace %q: %w", r.Name, err)
	}
	return nil
}

// ListWorkspaces returns all saved workspace rows ordered by name.
func (s *Store) ListWorkspaces(ctx context.Context) ([]WorkspaceRecord, error) {
	rows, err := s.readDB.QueryContext(ctx,
		"SELECT name, path, COALESCE(root_key, ''), COALESCE(settings_json, ''), updated_at FROM workspaces ORDER BY name ASC",
	)
	if err != nil {
		return nil, fmt.Errorf("store: list workspaces: %w", err)
	}
	defer rows.Close()
	var out []WorkspaceRecord
	for rows.Next() {
		var r WorkspaceRecord
		var updatedMS int64
		if err := rows.Scan(&r.Name, &r.Path, &r.RootKey, &r.SettingsJSON, &updatedMS); err != nil {
			return nil, fmt.Errorf("store: scan workspace: %w", err)
		}
		r.UpdatedAt = time.UnixMilli(updatedMS).UTC()
		out = append(out, r)
	}
	return out, rows.Err()
}

// DeleteWorkspace removes a workspace row by name.
func (s *Store) DeleteWorkspace(ctx context.Context, name string) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	if _, err := s.writeDB.ExecContext(ctx, "DELETE FROM workspaces WHERE name = ?", name); err != nil {
		return fmt.Errorf("store: delete workspace %q: %w", name, err)
	}
	return nil
}

// ListClientTokens returns all client token rows ordered by label.
func (s *Store) ListClientTokens(ctx context.Context) ([]ClientTokenRecord, error) {
	rows, err := s.readDB.QueryContext(ctx,
		"SELECT label, token_value, updated_at FROM client_tokens ORDER BY label ASC",
	)
	if err != nil {
		return nil, fmt.Errorf("store: list client_tokens: %w", err)
	}
	defer rows.Close()
	var out []ClientTokenRecord
	for rows.Next() {
		var r ClientTokenRecord
		var updatedMS int64
		if err := rows.Scan(&r.Label, &r.TokenValue, &updatedMS); err != nil {
			return nil, fmt.Errorf("store: scan client_token: %w", err)
		}
		r.UpdatedAt = time.UnixMilli(updatedMS).UTC()
		out = append(out, r)
	}
	return out, rows.Err()
}

// ReplaceClientTokensAtomic replaces all client_tokens rows in a single transaction.
func (s *Store) ReplaceClientTokensAtomic(ctx context.Context, tokens []ClientTokenRecord) error {
	nowMS := time.Now().UTC().UnixMilli()
	s.writeMu.Lock()
	defer s.writeMu.Unlock()

	tx, err := s.writeDB.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("store: begin replace client_tokens: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	if _, err := tx.ExecContext(ctx, "DELETE FROM client_tokens"); err != nil {
		return fmt.Errorf("store: clear client_tokens: %w", err)
	}
	if len(tokens) > 0 {
		stmt, err := tx.PrepareContext(ctx,
			"INSERT INTO client_tokens(label, token_value, updated_at) VALUES (?, ?, ?)",
		)
		if err != nil {
			return fmt.Errorf("store: prepare client_tokens insert: %w", err)
		}
		defer stmt.Close()
		for _, t := range tokens {
			if t.Label == "" {
				continue
			}
			if _, err := stmt.ExecContext(ctx, t.Label, t.TokenValue, nowMS); err != nil {
				return fmt.Errorf("store: insert client_token %q: %w", t.Label, err)
			}
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("store: commit replace client_tokens: %w", err)
	}
	return nil
}

// SaveConfigAtomic writes settings[configKey], replaces workspaces, and replaces
// client_tokens inside a single transaction.
func (s *Store) SaveConfigAtomic(ctx context.Context, configKey, valueJSON string, workspaces []WorkspaceRecord, tokens []ClientTokenRecord) error {
	if configKey == "" {
		return errors.New("store: empty config key")
	}
	nowMS := time.Now().UTC().UnixMilli()
	s.writeMu.Lock()
	defer s.writeMu.Unlock()

	tx, err := s.writeDB.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("store: begin save config tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	if err := writeConfigTx(ctx, tx, configKey, valueJSON, workspaces, tokens, nowMS); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("store: commit save config tx: %w", err)
	}
	return nil
}

// SaveConfigCAS writes settings[configKey], replaces workspaces, and replaces
// client_tokens inside a single transaction only if settings[configKey].version
// equals expectedVersion (0 expects no existing row). Returns ErrVersionConflict
// on stale writes.
func (s *Store) SaveConfigCAS(ctx context.Context, configKey string, expectedVersion int64, valueJSON string, workspaces []WorkspaceRecord, tokens []ClientTokenRecord) error {
	if configKey == "" {
		return errors.New("store: empty config key")
	}
	nowMS := time.Now().UTC().UnixMilli()
	s.writeMu.Lock()
	defer s.writeMu.Unlock()

	tx, err := s.writeDB.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("store: begin save config cas tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	var curVersion int64
	scanErr := tx.QueryRowContext(ctx, "SELECT version FROM settings WHERE key = ?", configKey).Scan(&curVersion)
	if errors.Is(scanErr, sql.ErrNoRows) {
		if expectedVersion != 0 {
			return ErrVersionConflict
		}
	} else if scanErr != nil {
		return fmt.Errorf("store: check config version: %w", scanErr)
	} else if curVersion != expectedVersion {
		return ErrVersionConflict
	}

	if err := writeConfigTx(ctx, tx, configKey, valueJSON, workspaces, tokens, nowMS); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("store: commit save config cas tx: %w", err)
	}
	return nil
}

// ImportConfigAtomic imports settings, workspaces, and client_tokens once,
// guarded by markerName in import_markers inside the same transaction.
func (s *Store) ImportConfigAtomic(ctx context.Context, markerName, configKey, valueJSON string, workspaces []WorkspaceRecord, tokens []ClientTokenRecord) error {
	if markerName == "" || configKey == "" {
		return errors.New("store: marker name and config key are required")
	}
	nowMS := time.Now().UTC().UnixMilli()
	s.writeMu.Lock()
	defer s.writeMu.Unlock()

	tx, err := s.writeDB.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("store: begin import config tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	var exists int
	if err := tx.QueryRowContext(ctx, "SELECT 1 FROM import_markers WHERE name = ? LIMIT 1", markerName).Scan(&exists); err == nil {
		return nil
	} else if !errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("store: check config import marker: %w", err)
	}

	if valueJSON != "" {
		if err := writeConfigTx(ctx, tx, configKey, valueJSON, workspaces, tokens, nowMS); err != nil {
			return err
		}
	}
	if _, err := tx.ExecContext(ctx,
		"INSERT INTO import_markers (name, row_count, completed_at) VALUES (?, ?, ?)",
		markerName, 1+len(workspaces)+len(tokens), nowMS,
	); err != nil {
		return fmt.Errorf("store: record config import marker: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("store: commit import config tx: %w", err)
	}
	return nil
}

func writeConfigTx(ctx context.Context, tx *sql.Tx, configKey, valueJSON string, workspaces []WorkspaceRecord, tokens []ClientTokenRecord, nowMS int64) error {
	if _, err := tx.ExecContext(ctx, `
INSERT INTO settings(key, value_json, version, updated_at)
VALUES (?, ?, 1, ?)
ON CONFLICT(key) DO UPDATE SET
    value_json = excluded.value_json,
    version    = settings.version + 1,
    updated_at = excluded.updated_at`,
		configKey, valueJSON, nowMS,
	); err != nil {
		return fmt.Errorf("store: upsert config setting %q: %w", configKey, err)
	}

	if _, err := tx.ExecContext(ctx, "DELETE FROM workspaces"); err != nil {
		return fmt.Errorf("store: clear workspaces: %w", err)
	}
	if len(workspaces) > 0 {
		stmt, err := tx.PrepareContext(ctx,
			"INSERT INTO workspaces(name, path, root_key, settings_json, updated_at) VALUES (?, ?, ?, ?, ?)",
		)
		if err != nil {
			return fmt.Errorf("store: prepare workspaces insert: %w", err)
		}
		defer stmt.Close()
		for _, w := range workspaces {
			if w.Name == "" || w.Path == "" {
				continue
			}
			if _, err := stmt.ExecContext(ctx, w.Name, w.Path, nullIfEmpty(w.RootKey), nullIfEmpty(w.SettingsJSON), nowMS); err != nil {
				return fmt.Errorf("store: insert workspace %q: %w", w.Name, err)
			}
		}
	}

	if _, err := tx.ExecContext(ctx, "DELETE FROM client_tokens"); err != nil {
		return fmt.Errorf("store: clear client_tokens: %w", err)
	}
	if len(tokens) > 0 {
		stmt, err := tx.PrepareContext(ctx,
			"INSERT INTO client_tokens(label, token_value, updated_at) VALUES (?, ?, ?)",
		)
		if err != nil {
			return fmt.Errorf("store: prepare client_tokens insert: %w", err)
		}
		defer stmt.Close()
		for _, t := range tokens {
			if t.Label == "" {
				continue
			}
			if _, err := stmt.ExecContext(ctx, t.Label, t.TokenValue, nowMS); err != nil {
				return fmt.Errorf("store: insert client_token %q: %w", t.Label, err)
			}
		}
	}
	return nil
}
