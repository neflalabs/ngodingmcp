package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
)

// ChangeHistoryRecord mirrors a change_history row plus its optional
// change_diffs payload.
type ChangeHistoryRecord struct {
	ID           string
	Seq          uint64
	WorkspaceKey string
	TS           time.Time
	Op           string
	Source       string
	Path         string
	OldPath      string
	Added        int
	Removed      int
	IsBinary     bool
	Truncated    bool
	HasSnapshot  bool
	Diff         string
}

// InsertChangeHistory atomically allocates the next per-workspace seq inside a
// write transaction, assigns a globally unique snapshot-safe ID
// ("chg-<workspace_key>-<seq>") when rec.ID is empty, and writes metadata to
// change_history plus optional diff text to change_diffs.
func (s *Store) InsertChangeHistory(ctx context.Context, rec ChangeHistoryRecord) (ChangeHistoryRecord, error) {
	if rec.WorkspaceKey == "" {
		return rec, errors.New("store: empty workspace_key")
	}
	if rec.TS.IsZero() {
		rec.TS = time.Now().UTC()
	}
	if rec.Source == "" {
		rec.Source = "mcp"
	}

	s.writeMu.Lock()
	defer s.writeMu.Unlock()

	tx, err := s.writeDB.BeginTx(ctx, nil)
	if err != nil {
		return rec, fmt.Errorf("store: begin change_history insert: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	var nextSeq uint64
	if err := tx.QueryRowContext(ctx,
		"SELECT COALESCE(MAX(seq), 0) + 1 FROM change_history WHERE workspace_key = ?",
		rec.WorkspaceKey,
	).Scan(&nextSeq); err != nil {
		return rec, fmt.Errorf("store: allocate change_history seq: %w", err)
	}
	rec.Seq = nextSeq
	if rec.ID == "" {
		rec.ID = fmt.Sprintf("chg-%s-%d", rec.WorkspaceKey, rec.Seq)
	}

	if _, err := tx.ExecContext(ctx, `
INSERT INTO change_history(
    id, seq, workspace_key, ts, op, source, path, old_path,
    added, removed, is_binary, truncated, has_snapshot
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		rec.ID,
		rec.Seq,
		rec.WorkspaceKey,
		rec.TS.UnixMilli(),
		rec.Op,
		nullIfEmpty(rec.Source),
		rec.Path,
		nullIfEmpty(rec.OldPath),
		rec.Added,
		rec.Removed,
		boolToInt(rec.IsBinary),
		boolToInt(rec.Truncated),
		boolToInt(rec.HasSnapshot),
	); err != nil {
		return rec, fmt.Errorf("store: insert change_history: %w", err)
	}

	if rec.Diff != "" {
		if _, err := tx.ExecContext(ctx,
			"INSERT INTO change_diffs(change_id, diff) VALUES (?, ?)",
			rec.ID, rec.Diff,
		); err != nil {
			return rec, fmt.Errorf("store: insert change_diffs: %w", err)
		}
	}

	if err := tx.Commit(); err != nil {
		return rec, fmt.Errorf("store: commit change_history: %w", err)
	}
	return rec, nil
}

// SetChangeHasSnapshot updates has_snapshot for a single change_history row
// after its undo snapshot file has been written to disk.
func (s *Store) SetChangeHasSnapshot(ctx context.Context, id string, has bool) error {
	if id == "" {
		return nil
	}
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	if _, err := s.writeDB.ExecContext(ctx,
		"UPDATE change_history SET has_snapshot = ? WHERE id = ?",
		boolToInt(has), id,
	); err != nil {
		return fmt.Errorf("store: update has_snapshot: %w", err)
	}
	return nil
}

// ListChangeHistory returns up to limit recent changes for workspaceKey in
// reverse-chronological order (newest first) without loading change_diffs.
func escapeLike(s string) string {
	return strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(s)
}

func (s *Store) ListChangeHistory(ctx context.Context, workspaceKey string, limit int, opFilter, pathFilter string) ([]ChangeHistoryRecord, error) {
	if limit <= 0 {
		limit = 50
	}
	clauses := []string{"workspace_key = ?"}
	args := []any{workspaceKey}

	opFilter = strings.ToLower(strings.TrimSpace(opFilter))
	if opFilter != "" && opFilter != "all" {
		clauses = append(clauses, "LOWER(op) = ?")
		args = append(args, opFilter)
	}

	pathFilter = strings.ToLower(strings.TrimSpace(pathFilter))
	if pathFilter != "" {
		like := "%" + escapeLike(pathFilter) + "%"
		clauses = append(clauses, `(LOWER(path) LIKE ? ESCAPE '\' OR LOWER(COALESCE(old_path, '')) LIKE ? ESCAPE '\')`)
		args = append(args, like, like)
	}

	args = append(args, limit)
	query := fmt.Sprintf(`
SELECT id, seq, workspace_key, ts, op, COALESCE(source, ''), path, COALESCE(old_path, ''),
       added, removed, is_binary, truncated, has_snapshot
FROM change_history
WHERE %s
ORDER BY ts DESC, seq DESC
LIMIT ?`, strings.Join(clauses, " AND "))

	rows, err := s.readDB.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("store: list change_history: %w", err)
	}
	defer rows.Close()

	out := make([]ChangeHistoryRecord, 0, min(limit, 32))
	for rows.Next() {
		var r ChangeHistoryRecord
		var tsMS int64
		var isBin, trunc, hasSnap int
		if err := rows.Scan(
			&r.ID, &r.Seq, &r.WorkspaceKey, &tsMS, &r.Op, &r.Source, &r.Path, &r.OldPath,
			&r.Added, &r.Removed, &isBin, &trunc, &hasSnap,
		); err != nil {
			return nil, fmt.Errorf("store: scan change_history: %w", err)
		}
		r.TS = time.UnixMilli(tsMS).UTC()
		r.IsBinary = isBin != 0
		r.Truncated = trunc != 0
		r.HasSnapshot = hasSnap != 0
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: list change_history rows: %w", err)
	}
	return out, nil
}

// GetChangeHistory returns a single change record (including its diff text)
// scoped to workspaceKey. Returns (zero, false, nil) when not found.
func (s *Store) GetChangeHistory(ctx context.Context, workspaceKey, id string) (ChangeHistoryRecord, bool, error) {
	var r ChangeHistoryRecord
	var tsMS int64
	var isBin, trunc, hasSnap int
	err := s.readDB.QueryRowContext(ctx, `
SELECT h.id, h.seq, h.workspace_key, h.ts, h.op, COALESCE(h.source, ''), h.path, COALESCE(h.old_path, ''),
       h.added, h.removed, h.is_binary, h.truncated, h.has_snapshot, COALESCE(d.diff, '')
FROM change_history h
LEFT JOIN change_diffs d ON d.change_id = h.id
WHERE h.workspace_key = ? AND h.id = ?`,
		workspaceKey, id,
	).Scan(
		&r.ID, &r.Seq, &r.WorkspaceKey, &tsMS, &r.Op, &r.Source, &r.Path, &r.OldPath,
		&r.Added, &r.Removed, &isBin, &trunc, &hasSnap, &r.Diff,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return ChangeHistoryRecord{}, false, nil
	}
	if err != nil {
		return ChangeHistoryRecord{}, false, fmt.Errorf("store: get change_history: %w", err)
	}
	r.TS = time.UnixMilli(tsMS).UTC()
	r.IsBinary = isBin != 0
	r.Truncated = trunc != 0
	r.HasSnapshot = hasSnap != 0
	return r, true, nil
}

// ClearChangeHistory deletes all change_history rows for workspaceKey.
// Matching change_diffs rows are removed automatically via ON DELETE CASCADE.
func (s *Store) ClearChangeHistory(ctx context.Context, workspaceKey string) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	if _, err := s.writeDB.ExecContext(ctx,
		"DELETE FROM change_history WHERE workspace_key = ?",
		workspaceKey,
	); err != nil {
		return fmt.Errorf("store: clear change_history: %w", err)
	}
	return nil
}

// ImportChangeHistoryAtomic imports legacy JSONL change entries for a single
// workspace in one transaction guarded by an import_markers entry. If the
// marker already exists, it is a no-op even if change_history was later cleared
// or pruned by retention.
func (s *Store) ImportChangeHistoryAtomic(ctx context.Context, markerName, workspaceKey string, records []ChangeHistoryRecord) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()

	tx, err := s.writeDB.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("store: begin change_history import: %w", err)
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

	var maxSeq uint64
	if err := tx.QueryRowContext(ctx,
		"SELECT COALESCE(MAX(seq), 0) FROM change_history WHERE workspace_key = ?",
		workspaceKey,
	).Scan(&maxSeq); err != nil {
		return fmt.Errorf("store: max change_history seq: %w", err)
	}

	stmtHist, err := tx.PrepareContext(ctx, `
INSERT INTO change_history(
    id, seq, workspace_key, ts, op, source, path, old_path,
    added, removed, is_binary, truncated, has_snapshot
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`)
	if err != nil {
		return fmt.Errorf("store: prepare change_history import: %w", err)
	}
	defer stmtHist.Close()

	stmtDiff, err := tx.PrepareContext(ctx,
		"INSERT INTO change_diffs(change_id, diff) VALUES (?, ?)",
	)
	if err != nil {
		return fmt.Errorf("store: prepare change_diffs import: %w", err)
	}
	defer stmtDiff.Close()

	seenSeq := make(map[uint64]bool, len(records))
	for _, r := range records {
		seq := r.Seq
		if seq == 0 || seenSeq[seq] || seq <= maxSeq {
			maxSeq++
			seq = maxSeq
		} else if seq > maxSeq {
			maxSeq = seq
		}
		seenSeq[seq] = true

		id := fmt.Sprintf("chg-%s-%d", workspaceKey, seq)
		ts := r.TS
		if ts.IsZero() {
			ts = time.Now().UTC()
		}
		source := r.Source
		if source == "" {
			source = "mcp"
		}
		if _, err := stmtHist.ExecContext(ctx,
			id,
			seq,
			workspaceKey,
			ts.UnixMilli(),
			r.Op,
			nullIfEmpty(source),
			r.Path,
			nullIfEmpty(r.OldPath),
			r.Added,
			r.Removed,
			boolToInt(r.IsBinary),
			boolToInt(r.Truncated),
			boolToInt(r.HasSnapshot),
		); err != nil {
			return fmt.Errorf("store: insert imported change_history: %w", err)
		}
		if r.Diff != "" {
			if _, err := stmtDiff.ExecContext(ctx, id, r.Diff); err != nil {
				return fmt.Errorf("store: insert imported change_diffs: %w", err)
			}
		}
	}

	if _, err := tx.ExecContext(ctx,
		"INSERT INTO import_markers(name, row_count, completed_at) VALUES (?, ?, ?)",
		markerName, len(records), time.Now().UnixMilli(),
	); err != nil {
		return fmt.Errorf("store: record import marker %s: %w", markerName, err)
	}

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("store: commit change_history import: %w", err)
	}
	return nil
}

func nullIfEmpty(s string) any {
	if s == "" {
		return nil
	}
	return s
}
