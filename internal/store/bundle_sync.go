package store

import (
	"context"
	"errors"
	"fmt"
	"time"
)

// BundleSyncInput holds the tables replaced atomically during a portable bundle import.
type BundleSyncInput struct {
	ConfigKey       string
	ConfigValueJSON string
	Workspaces      []WorkspaceRecord
	ClientTokens    []ClientTokenRecord

	ReplaceAPIKeys bool
	APIKeys        []APIKeyRecord

	ReplaceOAuthTokens bool
	OAuthLive          []OAuthRefreshTokenRecord
	OAuthConsumed      []OAuthConsumedTokenRecord

	Markers []string
}

// SyncBundleAtomic updates config, optional api_keys, optional oauth tokens,
// and import_markers inside a single SQLite transaction.
func (s *Store) SyncBundleAtomic(ctx context.Context, in BundleSyncInput, now time.Time) error {
	if in.ConfigKey == "" {
		return errors.New("store: empty config key")
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	nowMS := now.UTC().UnixMilli()

	s.writeMu.Lock()
	defer s.writeMu.Unlock()

	tx, err := s.writeDB.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("store: begin bundle sync tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	if err := writeConfigTx(ctx, tx, in.ConfigKey, in.ConfigValueJSON, in.Workspaces, in.ClientTokens, nowMS); err != nil {
		return err
	}
	if in.ReplaceAPIKeys {
		if _, err := tx.ExecContext(ctx, "DELETE FROM api_keys"); err != nil {
			return fmt.Errorf("store: clear api_keys: %w", err)
		}
		if err := insertAPIKeysTx(ctx, tx, in.APIKeys, false); err != nil {
			return err
		}
	}
	if in.ReplaceOAuthTokens {
		if _, err := tx.ExecContext(ctx, "DELETE FROM oauth_refresh_tokens"); err != nil {
			return fmt.Errorf("store: clear oauth_refresh_tokens: %w", err)
		}
		if _, err := tx.ExecContext(ctx, "DELETE FROM oauth_replay_consumed"); err != nil {
			return fmt.Errorf("store: clear oauth_replay_consumed: %w", err)
		}
		if err := insertOAuthTokensTx(ctx, tx, in.OAuthLive, in.OAuthConsumed, now); err != nil {
			return err
		}
	}
	for _, m := range in.Markers {
		if m == "" {
			continue
		}
		if _, err := tx.ExecContext(ctx,
			"INSERT OR IGNORE INTO import_markers(name, row_count, completed_at) VALUES (?, 0, ?)",
			m, nowMS,
		); err != nil {
			return fmt.Errorf("store: record import marker %s: %w", m, err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("store: commit bundle sync tx: %w", err)
	}
	return nil
}
