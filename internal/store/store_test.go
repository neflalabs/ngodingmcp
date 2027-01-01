package store

import (
	"context"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

func TestOpenPragmasPermsAndIdempotentMigrate(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "cfg")
	dbPath := filepath.Join(dir, "ngodingmcp.db")

	s, err := Open(dbPath)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer s.Close()

	dirInfo, err := os.Stat(dir)
	if err != nil {
		t.Fatal(err)
	}
	if perm := dirInfo.Mode().Perm(); perm != 0o700 {
		t.Fatalf("dir perm = %o, want 700", perm)
	}
	dbInfo, err := os.Stat(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	if perm := dbInfo.Mode().Perm(); perm != 0o600 {
		t.Fatalf("db perm = %o, want 600", perm)
	}

	var mode string
	if err := s.writeDB.QueryRow("PRAGMA journal_mode").Scan(&mode); err != nil {
		t.Fatal(err)
	}
	if mode != "wal" {
		t.Fatalf("journal_mode = %q, want wal", mode)
	}
	var fk, ts, sd int
	if err := s.writeDB.QueryRow("PRAGMA foreign_keys").Scan(&fk); err != nil {
		t.Fatal(err)
	}
	if err := s.writeDB.QueryRow("PRAGMA trusted_schema").Scan(&ts); err != nil {
		t.Fatal(err)
	}
	if err := s.writeDB.QueryRow("PRAGMA secure_delete").Scan(&sd); err != nil {
		t.Fatal(err)
	}
	if fk != 1 || ts != 0 || sd != 1 {
		t.Fatalf("unexpected pragmas: foreign_keys=%d trusted_schema=%d secure_delete=%d", fk, ts, sd)
	}

	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	// Re-open must be idempotent.
	s2, err := Open(dbPath)
	if err != nil {
		t.Fatalf("re-Open: %v", err)
	}
	defer s2.Close()
}

func TestSystemLogsPersistWithoutSeqCollision(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "ngodingmcp.db")

	s, err := Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().Truncate(time.Millisecond)
	if err := s.InsertSystemLogs(ctx, []SystemLogRecord{
		{Seq: 1, Time: now, Level: "info", Category: "mcp", Msg: "first", Attrs: map[string]any{"tool": "read_file"}},
		{Seq: 2, Time: now.Add(time.Millisecond), Level: "warn", Category: "oauth", Msg: "second"},
	}); err != nil {
		t.Fatal(err)
	}
	// Deliberately insert duplicate seq=1 (simulating restart without seeded counter).
	if err := s.InsertSystemLogs(ctx, []SystemLogRecord{
		{Seq: 1, Time: now.Add(2 * time.Millisecond), Level: "error", Category: "system", Msg: "third"},
	}); err != nil {
		t.Fatalf("expected duplicate seq to be accepted without UNIQUE error: %v", err)
	}
	_ = s.Close()

	s2, err := Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer s2.Close()

	maxSeq, err := s2.MaxSystemLogSeq(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if maxSeq != 2 {
		t.Fatalf("maxSeq = %d, want 2", maxSeq)
	}
	got, err := s2.LoadRecentSystemLogs(ctx, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 {
		t.Fatalf("len = %d, want 3", len(got))
	}
	if got[0].Msg != "first" || got[1].Msg != "second" || got[2].Msg != "third" {
		t.Fatalf("unexpected order: %+v", got)
	}
}

func TestConcurrentReadWriteAndBackup(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "ngodingmcp.db")
	backupPath := filepath.Join(dir, "backup.db")

	s, err := Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	var wg sync.WaitGroup
	for w := 0; w < 4; w++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for i := 0; i < 20; i++ {
				_ = s.InsertSystemLogs(ctx, []SystemLogRecord{{
					Seq:      uint64(id*100 + i + 1),
					Time:     time.Now(),
					Level:    "info",
					Category: "mcp",
					Msg:      "concurrent write",
				}})
			}
		}(w)
	}
	for r := 0; r < 4; r++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 20; i++ {
				if _, err := s.LoadRecentSystemLogs(ctx, 20); err != nil {
					t.Errorf("concurrent read failed: %v", err)
				}
			}
		}()
	}
	wg.Wait()

	if err := s.BackupTo(ctx, backupPath); err != nil {
		t.Fatalf("BackupTo: %v", err)
	}
	info, err := os.Stat(backupPath)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("backup perm = %o, want 600", info.Mode().Perm())
	}
	bs, err := Open(backupPath)
	if err != nil {
		t.Fatalf("open backup: %v", err)
	}
	defer bs.Close()
	got, err := bs.LoadRecentSystemLogs(ctx, 200)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 80 {
		t.Fatalf("backup rows = %d, want 80", len(got))
	}
}

func TestRetentionChunked(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "ngodingmcp.db")
	s, err := Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	old := time.Now().Add(-10 * 24 * time.Hour)
	now := time.Now()
	if err := s.InsertSystemLogs(ctx, []SystemLogRecord{
		{Seq: 1, Time: old, Level: "info", Category: "system", Msg: "old1"},
		{Seq: 2, Time: old, Level: "info", Category: "system", Msg: "old2"},
		{Seq: 3, Time: old, Level: "info", Category: "system", Msg: "old3"},
		{Seq: 4, Time: now, Level: "info", Category: "system", Msg: "fresh"},
	}); err != nil {
		t.Fatal(err)
	}
	rep, err := s.RunRetention(ctx, RetentionOptions{
		SystemLogsMaxAge: 24 * time.Hour,
		ChunkSize:        2,
	})
	if err != nil {
		t.Fatal(err)
	}
	if rep.SystemLogsDeleted != 3 {
		t.Fatalf("deleted = %d, want 3", rep.SystemLogsDeleted)
	}
	got, err := s.LoadRecentSystemLogs(ctx, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Msg != "fresh" {
		t.Fatalf("unexpected remaining rows: %+v", got)
	}
}
