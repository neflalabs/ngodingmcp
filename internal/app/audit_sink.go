package app

import (
	"context"
	"log/slog"
	"time"

	"ngodingmcp/internal/audit"
	"ngodingmcp/internal/store"
)

type storeAuditSink struct {
	db *store.Store
}

func newStoreAuditSink(db *store.Store) audit.Sink {
	return &storeAuditSink{db: db}
}

func (s *storeAuditSink) RecordAuditEvent(e audit.Entry) error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return s.db.InsertAuditEvent(ctx, store.AuditEventRecord{
		TS:          e.TS,
		PrincipalID: e.PrincipalID,
		AuthMethod:  e.AuthMethod,
		Session:     e.Session,
		Workspace:   e.Workspace,
		RootKey:     e.RootKey,
		Tool:        e.Tool,
		Path:        e.Path,
		DryRun:      e.DryRun,
		Yolo:        e.Yolo,
		Result:      e.Result,
		Error:       e.Error,
	})
}

func (s *storeAuditSink) LatestMutatingEvent(ctx context.Context, rootKey string, tools []string) (*audit.Entry, error) {
	rec, err := s.db.LatestMutatingAuditEvent(ctx, rootKey, tools)
	if err != nil || rec == nil {
		return nil, err
	}
	return &audit.Entry{
		TS:          rec.TS,
		PrincipalID: rec.PrincipalID,
		AuthMethod:  rec.AuthMethod,
		Session:     rec.Session,
		Workspace:   rec.Workspace,
		RootKey:     rec.RootKey,
		Tool:        rec.Tool,
		Path:        rec.Path,
		DryRun:      rec.DryRun,
		Yolo:        rec.Yolo,
		Result:      rec.Result,
		Error:       rec.Error,
	}, nil
}

// importLegacyAudit performs a one-shot, idempotent import of audit.jsonl and
// rotated siblings (.3 down to .1) when audit_events is empty. Source files
// are never deleted so downgrade/rollback remains safe.
func importLegacyAudit(db *store.Store, basePath string, logger *slog.Logger) {
	if db == nil || basePath == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	has, err := db.HasAnyAuditEvents(ctx)
	if err != nil || has {
		return
	}
	n, err := audit.ImportJSONLFiles(basePath, 3, func(batch []audit.Entry) error {
		recs := make([]store.AuditEventRecord, len(batch))
		for i, e := range batch {
			recs[i] = store.AuditEventRecord{
				TS:          e.TS,
				PrincipalID: e.PrincipalID,
				AuthMethod:  e.AuthMethod,
				Session:     e.Session,
				Workspace:   e.Workspace,
				RootKey:     e.RootKey,
				Tool:        e.Tool,
				Path:        e.Path,
				DryRun:      e.DryRun,
				Yolo:        e.Yolo,
				Result:      e.Result,
				Error:       e.Error,
			}
		}
		return db.InsertAuditEventsBatch(ctx, recs)
	})
	if err != nil {
		if logger != nil {
			logger.Warn("legacy audit import failed", "imported", n, "err", err)
		}
		return
	}
	if n > 0 && logger != nil {
		logger.Info("imported legacy audit.jsonl entries into SQLite", "count", n)
	}
}
