package app

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"time"

	"ngodingmcp/internal/store"
)

const (
	updaterStateImportMarker = "legacy_updater_json"
	mcpSessionsImportMarker  = "legacy_mcp_sessions_json"
)

type updaterStateSink struct {
	db *store.Store
}

func (s *updaterStateSink) Load() ([]byte, bool, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	raw, ok, err := s.db.GetUpdaterState(ctx)
	if err != nil || !ok {
		return nil, ok, err
	}
	return []byte(raw), true, nil
}

func (s *updaterStateSink) Save(data []byte) error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return s.db.SaveUpdaterState(ctx, string(data))
}

func importLegacyUpdaterState(db *store.Store, jsonPath string, logger *slog.Logger) {
	if db == nil || jsonPath == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	done, err := db.HasImportMarker(ctx, updaterStateImportMarker)
	if err != nil {
		if logger != nil {
			logger.Warn("check updater_state import marker failed", "err", err)
		}
		return
	}
	if done {
		return
	}

	var raw string
	data, err := os.ReadFile(jsonPath)
	switch {
	case err == nil:
		if json.Valid(data) {
			raw = string(data)
		}
	case errors.Is(err, os.ErrNotExist):
		// Record marker so a stale file placed later is not re-imported.
	default:
		if logger != nil {
			logger.Warn("read legacy updater.json failed", "err", err)
		}
		return
	}

	if err := db.ImportUpdaterStateAtomic(ctx, updaterStateImportMarker, raw); err != nil {
		if logger != nil {
			logger.Warn("import legacy updater.json failed", "err", err)
		}
		return
	}
	if raw != "" && logger != nil {
		logger.Info("imported legacy updater.json into SQLite")
	}
}

type sessionStore interface {
	Load() (map[string]persistedSession, error)
	Save(map[string]persistedSession) error
}

type mcpSessionSink struct {
	db *store.Store
}

func (s *mcpSessionSink) Load() (map[string]persistedSession, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	recs, err := s.db.ListMCPSessions(ctx)
	if err != nil {
		return nil, err
	}
	out := make(map[string]persistedSession, len(recs))
	for _, r := range recs {
		out[r.SessionID] = persistedSession{
			Root:     r.Root,
			Name:     r.Name,
			Label:    r.Label,
			Explicit: r.Explicit,
			LastSeen: r.LastSeen,
		}
	}
	return out, nil
}

func (s *mcpSessionSink) Save(sessions map[string]persistedSession) error {
	recs := make([]store.MCPSessionRecord, 0, len(sessions))
	for id, st := range sessions {
		if id == "" || st.Root == "" {
			continue
		}
		recs = append(recs, store.MCPSessionRecord{
			SessionID: id,
			Root:      st.Root,
			Name:      st.Name,
			Label:     st.Label,
			Explicit:  st.Explicit,
			LastSeen:  st.LastSeen,
		})
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return s.db.ReplaceMCPSessionsAtomic(ctx, recs)
}

func importLegacyMCPSessions(db *store.Store, jsonPath string, logger *slog.Logger) {
	if db == nil || jsonPath == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	done, err := db.HasImportMarker(ctx, mcpSessionsImportMarker)
	if err != nil {
		if logger != nil {
			logger.Warn("check mcp_sessions import marker failed", "err", err)
		}
		return
	}
	if done {
		return
	}

	var recs []store.MCPSessionRecord
	data, err := os.ReadFile(jsonPath)
	switch {
	case err == nil:
		var saved map[string]persistedSession
		if uerr := json.Unmarshal(data, &saved); uerr != nil {
			if logger != nil {
				logger.Warn("parse legacy mcp-sessions.json failed", "err", uerr)
			}
			return
		}
		for id, st := range saved {
			if id == "" || st.Root == "" {
				continue
			}
			recs = append(recs, store.MCPSessionRecord{
				SessionID: id,
				Root:      st.Root,
				Name:      st.Name,
				Label:     st.Label,
				Explicit:  st.Explicit,
				LastSeen:  st.LastSeen,
			})
		}
	case errors.Is(err, os.ErrNotExist):
		// Record marker so a stale file placed later is not re-imported.
	default:
		if logger != nil {
			logger.Warn("read legacy mcp-sessions.json failed", "err", err)
		}
		return
	}

	if err := db.ImportMCPSessionsAtomic(ctx, mcpSessionsImportMarker, recs); err != nil {
		if logger != nil {
			logger.Warn("import legacy mcp-sessions.json failed", "err", err)
		}
		return
	}
	if len(recs) > 0 && logger != nil {
		logger.Info("imported legacy mcp-sessions.json into SQLite", "count", len(recs))
	}
}
