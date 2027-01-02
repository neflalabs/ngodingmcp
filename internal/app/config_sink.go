package app

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"sync"
	"time"

	"ngodingmcp/internal/config"
	"ngodingmcp/internal/store"
)

const (
	configSettingKey   = "app_config"
	configImportMarker = "legacy_config_json"
)

type workspaceExtraSettings struct {
	AllowSensitive *bool    `json:"allowSensitive,omitempty"`
	MaxFileBytes   int64    `json:"maxFileBytes,omitempty"`
	RunTier        string   `json:"runTier,omitempty"`
	CustomAllow    []string `json:"customAllow,omitempty"`
	CustomDeny     []string `json:"customDeny,omitempty"`
}

func splitConfigForStore(c config.Config) (string, []store.WorkspaceRecord, []store.ClientTokenRecord, error) {
	base := c
	base.Workspaces = nil
	base.ClientTokens = nil
	data, err := json.Marshal(base)
	if err != nil {
		return "", nil, nil, err
	}

	wsRecs := make([]store.WorkspaceRecord, 0, len(c.Workspaces))
	for _, w := range c.Workspaces {
		if w.Name == "" || w.Path == "" {
			continue
		}
		extra := workspaceExtraSettings{
			AllowSensitive: w.AllowSensitive,
			MaxFileBytes:   w.MaxFileBytes,
			RunTier:        w.RunTier,
			CustomAllow:    w.CustomAllow,
			CustomDeny:     w.CustomDeny,
		}
		extraJSON, err := json.Marshal(extra)
		if err != nil {
			return "", nil, nil, err
		}
		wsRecs = append(wsRecs, store.WorkspaceRecord{
			Name:         w.Name,
			Path:         w.Path,
			SettingsJSON: string(extraJSON),
		})
	}

	tokRecs := make([]store.ClientTokenRecord, 0, len(c.ClientTokens))
	for _, t := range c.ClientTokens {
		if t.Label == "" {
			continue
		}
		tokRecs = append(tokRecs, store.ClientTokenRecord{
			Label:      t.Label,
			TokenValue: t.Token,
		})
	}
	return string(data), wsRecs, tokRecs, nil
}

func joinConfigFromStore(valueJSON string, wsRecs []store.WorkspaceRecord, tokRecs []store.ClientTokenRecord) (config.Config, error) {
	var c config.Config
	if valueJSON != "" {
		if err := json.Unmarshal([]byte(valueJSON), &c); err != nil {
			return config.Config{}, err
		}
	}
	if len(wsRecs) > 0 {
		c.Workspaces = make([]config.SavedWorkspace, 0, len(wsRecs))
		for _, r := range wsRecs {
			sw := config.SavedWorkspace{
				Name: r.Name,
				Path: r.Path,
			}
			if r.SettingsJSON != "" {
				var extra workspaceExtraSettings
				if err := json.Unmarshal([]byte(r.SettingsJSON), &extra); err == nil {
					sw.AllowSensitive = extra.AllowSensitive
					sw.MaxFileBytes = extra.MaxFileBytes
					sw.RunTier = extra.RunTier
					sw.CustomAllow = extra.CustomAllow
					sw.CustomDeny = extra.CustomDeny
				}
			}
			c.Workspaces = append(c.Workspaces, sw)
		}
	}
	if len(tokRecs) > 0 {
		c.ClientTokens = make([]config.ClientToken, 0, len(tokRecs))
		for _, t := range tokRecs {
			c.ClientTokens = append(c.ClientTokens, config.ClientToken{
				Label: t.Label,
				Token: t.TokenValue,
			})
		}
	}
	return c, nil
}

type storeConfigBackend struct {
	db *store.Store
	mu sync.Mutex
}

func newStoreConfigBackend(db *store.Store) config.Backend {
	return &storeConfigBackend{db: db}
}

func (b *storeConfigBackend) loadWithVersionLocked() (config.Config, int64, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	rec, ok, err := b.db.GetSetting(ctx, configSettingKey)
	if err != nil {
		return config.Config{}, 0, err
	}
	wsRecs, err := b.db.ListWorkspaces(ctx)
	if err != nil {
		return config.Config{}, 0, err
	}
	tokRecs, err := b.db.ListClientTokens(ctx)
	if err != nil {
		return config.Config{}, 0, err
	}
	if !ok && len(wsRecs) == 0 && len(tokRecs) == 0 {
		return config.Config{}, 0, nil
	}
	c, err := joinConfigFromStore(rec.ValueJSON, wsRecs, tokRecs)
	if err != nil {
		return config.Config{}, 0, err
	}
	return c, rec.Version, nil
}

func (b *storeConfigBackend) loadLocked() (config.Config, error) {
	c, _, err := b.loadWithVersionLocked()
	return c, err
}

func (b *storeConfigBackend) Load() (config.Config, error) {
	return b.loadLocked()
}

func (b *storeConfigBackend) Save(c config.Config) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.saveLocked(c)
}

func (b *storeConfigBackend) saveLocked(c config.Config) error {
	valJSON, wsRecs, tokRecs, err := splitConfigForStore(c)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return b.db.SaveConfigAtomic(ctx, configSettingKey, valJSON, wsRecs, tokRecs)
}

func (b *storeConfigBackend) UpdateE(fn func(*config.Config) error) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	for attempt := 0; attempt < 8; attempt++ {
		c, ver, err := b.loadWithVersionLocked()
		if err != nil {
			return err
		}
		if err := fn(&c); err != nil {
			return err
		}
		valJSON, wsRecs, tokRecs, err := splitConfigForStore(c)
		if err != nil {
			return err
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		err = b.db.SaveConfigCAS(ctx, configSettingKey, ver, valJSON, wsRecs, tokRecs)
		cancel()
		if errors.Is(err, store.ErrVersionConflict) {
			continue
		}
		return err
	}
	return store.ErrVersionConflict
}

func (b *storeConfigBackend) Update(fn func(*config.Config)) error {
	return b.UpdateE(func(c *config.Config) error {
		fn(c)
		return nil
	})
}

// NewConfigBackend exposes the SQLite-backed config.Backend for CLI tools.
func NewConfigBackend(db *store.Store) config.Backend {
	return newStoreConfigBackend(db)
}

// ImportLegacyConfig performs a one-shot, atomic, idempotent import of
// config.json into SQLite. Unlike the earlier best-effort helper, it returns
// errors so callers can fail closed instead of mounting an empty config.
func ImportLegacyConfig(db *store.Store, jsonPath string, logger *slog.Logger) error {
	return importLegacyConfig(db, jsonPath, logger)
}

// LoadConfigFromStore reads the unified config snapshot from db.
func LoadConfigFromStore(ctx context.Context, db *store.Store) (config.Config, bool, error) {
	rec, ok, err := db.GetSetting(ctx, configSettingKey)
	if err != nil {
		return config.Config{}, false, err
	}
	wsRecs, err := db.ListWorkspaces(ctx)
	if err != nil {
		return config.Config{}, false, err
	}
	tokRecs, err := db.ListClientTokens(ctx)
	if err != nil {
		return config.Config{}, false, err
	}
	if !ok && len(wsRecs) == 0 && len(tokRecs) == 0 {
		return config.Config{}, false, nil
	}
	c, err := joinConfigFromStore(rec.ValueJSON, wsRecs, tokRecs)
	return c, true, err
}

// SaveConfigToStore writes the unified config snapshot to db atomically.
func SaveConfigToStore(ctx context.Context, db *store.Store, c config.Config) error {
	valJSON, wsRecs, tokRecs, err := splitConfigForStore(c)
	if err != nil {
		return err
	}
	return db.SaveConfigAtomic(ctx, configSettingKey, valJSON, wsRecs, tokRecs)
}

// importLegacyConfig performs a one-shot, atomic, idempotent import of
// config.json into settings, workspaces, and client_tokens without deleting
// the legacy file on disk. It returns an error on any read, parse, encode, or
// database failure so callers fail closed instead of mounting an empty config.
func importLegacyConfig(db *store.Store, jsonPath string, logger *slog.Logger) error {
	if db == nil || jsonPath == "" {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	done, err := db.HasImportMarker(ctx, configImportMarker)
	if err != nil {
		return err
	}
	if done {
		return nil
	}

	var valJSON string
	var wsRecs []store.WorkspaceRecord
	var tokRecs []store.ClientTokenRecord

	data, err := os.ReadFile(jsonPath)
	switch {
	case err == nil:
		var c config.Config
		if uerr := json.Unmarshal(data, &c); uerr != nil {
			return uerr
		}
		var serr error
		valJSON, wsRecs, tokRecs, serr = splitConfigForStore(c)
		if serr != nil {
			return serr
		}
	case errors.Is(err, os.ErrNotExist):
		// Record marker even when no legacy file exists so we never re-import
		// a stale file placed later.
	default:
		return err
	}

	if err := db.ImportConfigAtomic(ctx, configImportMarker, configSettingKey, valJSON, wsRecs, tokRecs); err != nil {
		return err
	}
	if logger != nil && valJSON != "" {
		logger.Info("imported legacy config.json into SQLite", "workspaces", len(wsRecs), "client_tokens", len(tokRecs))
	}
	return nil
}
