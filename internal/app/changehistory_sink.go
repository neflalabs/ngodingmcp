package app

import (
	"context"
	"log/slog"
	"time"

	"ngodingmcp/internal/changehistory"
	"ngodingmcp/internal/store"
)

type storeChangeHistorySink struct {
	db           *store.Store
	workspaceKey string
}

func newStoreChangeHistorySink(db *store.Store, workspaceKey string) changehistory.Sink {
	return &storeChangeHistorySink{
		db:           db,
		workspaceKey: workspaceKey,
	}
}

func (s *storeChangeHistorySink) InsertChange(c changehistory.Change) (changehistory.Change, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	rec, err := s.db.InsertChangeHistory(ctx, store.ChangeHistoryRecord{
		ID:           c.ID,
		Seq:          c.Seq,
		WorkspaceKey: s.workspaceKey,
		TS:           c.Time,
		Op:           c.Op,
		Source:       c.Source,
		Path:         c.Path,
		OldPath:      c.OldPath,
		Added:        c.Added,
		Removed:      c.Removed,
		IsBinary:     c.Binary,
		Truncated:    c.Truncated,
		HasSnapshot:  c.HasSnapshot,
		Diff:         c.Diff,
	})
	if err != nil {
		return c, err
	}
	return recordToChange(rec), nil
}

func (s *storeChangeHistorySink) SetHasSnapshot(id string, has bool) error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return s.db.SetChangeHasSnapshot(ctx, id, has)
}

func (s *storeChangeHistorySink) ListChanges(limit int, opFilter, pathFilter string) ([]changehistory.Change, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	recs, err := s.db.ListChangeHistory(ctx, s.workspaceKey, limit, opFilter, pathFilter)
	if err != nil {
		return nil, err
	}
	out := make([]changehistory.Change, len(recs))
	for i, r := range recs {
		out[i] = recordToChange(r)
	}
	return out, nil
}

func (s *storeChangeHistorySink) GetChange(id string) (changehistory.Change, bool, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	rec, ok, err := s.db.GetChangeHistory(ctx, s.workspaceKey, id)
	if err != nil || !ok {
		return changehistory.Change{}, ok, err
	}
	return recordToChange(rec), true, nil
}

func (s *storeChangeHistorySink) ClearChanges() error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return s.db.ClearChangeHistory(ctx, s.workspaceKey)
}

func recordToChange(r store.ChangeHistoryRecord) changehistory.Change {
	return changehistory.Change{
		ID:          r.ID,
		Seq:         r.Seq,
		Time:        r.TS,
		Op:          r.Op,
		Source:      r.Source,
		Path:        r.Path,
		OldPath:     r.OldPath,
		Added:       r.Added,
		Removed:     r.Removed,
		Diff:        r.Diff,
		Binary:      r.IsBinary,
		Truncated:   r.Truncated,
		HasSnapshot: r.HasSnapshot,
	}
}

func legacyChangeHistoryMarker(workspaceKey string) string {
	return "legacy_change_history:" + workspaceKey
}

// importLegacyChangeHistory performs a one-shot, atomic, idempotent import of
// a workspace's legacy history/<key>.jsonl into SQLite guarded by an explicit
// completion marker. Source files are never deleted for safe rollback.
func importLegacyChangeHistory(db *store.Store, workspaceKey, jsonlPath string, logger *slog.Logger) {
	if db == nil || workspaceKey == "" || jsonlPath == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	marker := legacyChangeHistoryMarker(workspaceKey)
	done, err := db.HasImportMarker(ctx, marker)
	if err != nil {
		if logger != nil {
			logger.Warn("legacy change history marker check failed", "workspace_key", workspaceKey, "err", err)
		}
		return
	}
	if done {
		return
	}
	entries, err := changehistory.LoadJSONLFile(jsonlPath)
	if err != nil {
		if logger != nil {
			logger.Warn("legacy change history scan failed", "workspace_key", workspaceKey, "err", err)
		}
		return
	}
	recs := make([]store.ChangeHistoryRecord, len(entries))
	for i, e := range entries {
		recs[i] = store.ChangeHistoryRecord{
			ID:           e.ID,
			Seq:          e.Seq,
			WorkspaceKey: workspaceKey,
			TS:           e.Time,
			Op:           e.Op,
			Source:       e.Source,
			Path:         e.Path,
			OldPath:      e.OldPath,
			Added:        e.Added,
			Removed:      e.Removed,
			IsBinary:     e.Binary,
			Truncated:    e.Truncated,
			HasSnapshot:  e.HasSnapshot,
			Diff:         e.Diff,
		}
	}
	if err := db.ImportChangeHistoryAtomic(ctx, marker, workspaceKey, recs); err != nil {
		if logger != nil {
			logger.Warn("legacy change history import failed", "workspace_key", workspaceKey, "count", len(recs), "err", err)
		}
		return
	}
	if len(recs) > 0 && logger != nil {
		logger.Info("imported legacy change history JSONL into SQLite", "workspace_key", workspaceKey, "count", len(recs))
	}
}
