package app

import (
	"context"
	"log/slog"
	"time"

	"ngodingmcp/internal/auth"
	"ngodingmcp/internal/store"
)

type storeKeySink struct {
	db *store.Store
}

func newStoreKeySink(db *store.Store) auth.KeySink {
	return &storeKeySink{db: db}
}

func (s *storeKeySink) Insert(rec auth.APIKey) error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	scopes := make([]string, len(rec.Scopes))
	for i, sc := range rec.Scopes {
		scopes[i] = string(sc)
	}
	return s.db.InsertAPIKey(ctx, store.APIKeyRecord{
		ID:        rec.ID,
		Name:      rec.Name,
		Prefix:    rec.Prefix,
		KeyHash:   rec.Hash,
		Scopes:    scopes,
		CreatedAt: rec.CreatedAt,
		ExpiresAt: rec.ExpiresAt,
		RevokedAt: rec.RevokedAt,
	})
}

func (s *storeKeySink) List() ([]auth.APIKey, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	recs, err := s.db.ListAPIKeys(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]auth.APIKey, len(recs))
	for i, r := range recs {
		scopes := make([]auth.Scope, len(r.Scopes))
		for j, sc := range r.Scopes {
			scopes[j] = auth.Scope(sc)
		}
		out[i] = auth.APIKey{
			ID:        r.ID,
			Name:      r.Name,
			Prefix:    r.Prefix,
			Hash:      r.KeyHash,
			Scopes:    scopes,
			CreatedAt: r.CreatedAt,
			ExpiresAt: r.ExpiresAt,
			RevokedAt: r.RevokedAt,
		}
	}
	return out, nil
}

func (s *storeKeySink) Revoke(idOrPrefix string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return s.db.RevokeAPIKey(ctx, idOrPrefix)
}

const legacyAPIKeysMarker = "legacy_keys_json"

// importLegacyAPIKeys performs a one-shot, atomic, idempotent import of
// keys.json into api_keys guarded by import_markers. Source files are never
// deleted so downgrade/rollback remains safe.
func importLegacyAPIKeys(db *store.Store, jsonPath string, logger *slog.Logger) {
	if db == nil || jsonPath == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	done, err := db.HasImportMarker(ctx, legacyAPIKeysMarker)
	if err != nil {
		if logger != nil {
			logger.Warn("legacy api keys marker check failed", "err", err)
		}
		return
	}
	if done {
		return
	}
	keys, err := auth.LoadLegacyKeysFile(jsonPath)
	if err != nil {
		if logger != nil {
			logger.Warn("legacy api keys load failed", "err", err)
		}
		return
	}
	recs := make([]store.APIKeyRecord, len(keys))
	for i, k := range keys {
		scopes := make([]string, len(k.Scopes))
		for j, sc := range k.Scopes {
			scopes[j] = string(sc)
		}
		recs[i] = store.APIKeyRecord{
			ID:        k.ID,
			Name:      k.Name,
			Prefix:    k.Prefix,
			KeyHash:   k.Hash,
			Scopes:    scopes,
			CreatedAt: k.CreatedAt,
			ExpiresAt: k.ExpiresAt,
			RevokedAt: k.RevokedAt,
		}
	}
	if err := db.ImportAPIKeysAtomic(ctx, legacyAPIKeysMarker, recs); err != nil {
		if logger != nil {
			logger.Warn("legacy api keys import failed", "count", len(recs), "err", err)
		}
		return
	}
	if len(recs) > 0 && logger != nil {
		logger.Info("imported legacy keys.json into SQLite", "count", len(recs))
	}
}
