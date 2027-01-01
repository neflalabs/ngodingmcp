package app

import (
	"context"
	"log/slog"
	"time"

	"ngodingmcp/internal/auth"
	"ngodingmcp/internal/store"
)

type storeSessionSink struct {
	db *store.Store
}

func newStoreSessionSink(db *store.Store) auth.SessionSink {
	return &storeSessionSink{db: db}
}

func (s *storeSessionSink) Put(idHash string, exp time.Time, remember bool) error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return s.db.UpsertUISession(ctx, idHash, exp, remember)
}

func (s *storeSessionSink) Get(idHash string) (time.Time, bool, bool, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return s.db.GetUISession(ctx, idHash)
}

func (s *storeSessionSink) Delete(idHash string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return s.db.DeleteUISession(ctx, idHash)
}

func (s *storeSessionSink) DeleteAllExcept(keepIDHash string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return s.db.DeleteUISessionsExcept(ctx, keepIDHash)
}

const legacyUISessionsMarker = "legacy_ui_sessions_json"

// importLegacyUISessions migrates live remembered sessions from
// ui-sessions.json into ui_sessions once, hashing raw IDs with SHA-256 so
// active logins survive upgrade without storing plaintext IDs in SQLite.
// The source file is never deleted for safe rollback.
func importLegacyUISessions(db *store.Store, jsonPath string, logger *slog.Logger) {
	if db == nil || jsonPath == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	done, err := db.HasImportMarker(ctx, legacyUISessionsMarker)
	if err != nil {
		if logger != nil {
			logger.Warn("legacy ui sessions marker check failed", "err", err)
		}
		return
	}
	if done {
		return
	}
	legacy, err := auth.LoadLegacySessionsFile(jsonPath, auth.DefaultSessionTTL)
	if err != nil {
		if logger != nil {
			logger.Warn("legacy ui sessions load failed", "err", err)
		}
		return
	}
	recs := make([]store.UISessionRecord, len(legacy))
	for i, s := range legacy {
		recs[i] = store.UISessionRecord{
			IDHash:    s.IDHash,
			ExpiresAt: s.Exp,
			Remember:  s.Remember,
		}
	}
	if err := db.ImportUISessionsAtomic(ctx, legacyUISessionsMarker, recs); err != nil {
		if logger != nil {
			logger.Warn("legacy ui sessions import failed", "count", len(recs), "err", err)
		}
		return
	}
	if len(recs) > 0 && logger != nil {
		logger.Info("imported legacy ui-sessions.json into SQLite", "count", len(recs))
	}
}
