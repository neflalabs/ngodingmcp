package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

// SystemLogRecord maps 1:1 to a row in system_logs.
type SystemLogRecord struct {
	Seq      uint64
	Time     time.Time
	Level    string
	Category string
	Msg      string
	Attrs    map[string]any
}

func normalizeLogLevel(level string) string {
	switch strings.ToLower(strings.TrimSpace(level)) {
	case "debug", "info", "warn", "error":
		return strings.ToLower(strings.TrimSpace(level))
	default:
		return "info"
	}
}

// InsertSystemLogs writes a batch of redacted log records in one transaction.
func (s *Store) InsertSystemLogs(ctx context.Context, records []SystemLogRecord) error {
	if len(records) == 0 {
		return nil
	}
	s.writeMu.Lock()
	defer s.writeMu.Unlock()

	tx, err := s.writeDB.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("store: begin system_logs tx: %w", err)
	}
	stmt, err := tx.PrepareContext(ctx,
		`INSERT INTO system_logs (seq, ts, level, category, msg, attrs_json) VALUES (?, ?, ?, ?, ?, ?)`,
	)
	if err != nil {
		_ = tx.Rollback()
		return fmt.Errorf("store: prepare system_logs insert: %w", err)
	}
	defer stmt.Close()

	for _, r := range records {
		ts := r.Time
		if ts.IsZero() {
			ts = time.Now()
		}
		var attrsJSON sql.NullString
		if len(r.Attrs) > 0 {
			b, err := json.Marshal(r.Attrs)
			if err == nil {
				attrsJSON = sql.NullString{String: string(b), Valid: true}
			}
		}
		if _, err := stmt.ExecContext(ctx,
			r.Seq,
			ts.UnixMilli(),
			normalizeLogLevel(r.Level),
			r.Category,
			r.Msg,
			attrsJSON,
		); err != nil {
			_ = tx.Rollback()
			return fmt.Errorf("store: insert system_log: %w", err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("store: commit system_logs tx: %w", err)
	}
	return nil
}

// LoadRecentSystemLogs returns up to limit most recent entries in chronological
// order (oldest first), ordered by autoincrement id so restarts with reset seq
// never misorder entries.
func (s *Store) LoadRecentSystemLogs(ctx context.Context, limit int) ([]SystemLogRecord, error) {
	if limit <= 0 {
		limit = 300
	}
	rows, err := s.readDB.QueryContext(ctx, `
SELECT seq, ts, level, category, msg, attrs_json
FROM (
    SELECT id, seq, ts, level, category, msg, attrs_json
    FROM system_logs
    ORDER BY id DESC
    LIMIT ?
)
ORDER BY id ASC`, limit)
	if err != nil {
		return nil, fmt.Errorf("store: load system_logs: %w", err)
	}
	defer rows.Close()

	var out []SystemLogRecord
	for rows.Next() {
		var r SystemLogRecord
		var tsMS int64
		var attrsJSON sql.NullString
		if err := rows.Scan(&r.Seq, &tsMS, &r.Level, &r.Category, &r.Msg, &attrsJSON); err != nil {
			return nil, fmt.Errorf("store: scan system_log: %w", err)
		}
		r.Time = time.UnixMilli(tsMS)
		if attrsJSON.Valid && attrsJSON.String != "" {
			var m map[string]any
			if err := json.Unmarshal([]byte(attrsJSON.String), &m); err == nil {
				r.Attrs = m
			}
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: iterate system_logs: %w", err)
	}
	return out, nil
}

// MaxSystemLogSeq returns the highest persisted seq value (0 when empty).
func (s *Store) MaxSystemLogSeq(ctx context.Context) (uint64, error) {
	var maxSeq sql.NullInt64
	if err := s.readDB.QueryRowContext(ctx, "SELECT MAX(seq) FROM system_logs").Scan(&maxSeq); err != nil {
		return 0, err
	}
	if !maxSeq.Valid || maxSeq.Int64 <= 0 {
		return 0, nil
	}
	return uint64(maxSeq.Int64), nil
}
