package store

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"
)

func TestAudit36_R13_OpenDoesNotChmodExistingParentDir(t *testing.T) {
	shared := t.TempDir()
	if err := os.Chmod(shared, 0o755); err != nil {
		t.Fatal(err)
	}
	st, err := Open(filepath.Join(shared, "ngodingmcp.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()
	fi, err := os.Stat(shared)
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm() != 0o755 {
		t.Fatalf("R-13: existing parent dir perm changed from 0755 to %04o", fi.Mode().Perm())
	}
}

func TestAudit36_R14_ConcurrentOpenFreshDB(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "concurrent.db")
	const n = 12
	var wg sync.WaitGroup
	errs := make(chan error, n)
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			st, err := Open(dbPath)
			if err != nil {
				errs <- err
				return
			}
			_ = st.Close()
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("R-14: concurrent Open failed: %v", err)
	}
}

func TestAudit36_R16_BackupToPreservesExistingOnCancel(t *testing.T) {
	dir := t.TempDir()
	st, err := Open(filepath.Join(dir, "src.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	dest := filepath.Join(dir, "backup.db")
	if err := os.WriteFile(dest, []byte("good-backup"), 0o600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := st.BackupTo(ctx, dest); err == nil {
		t.Fatalf("expected error on canceled BackupTo")
	}
	got, err := os.ReadFile(dest)
	if err != nil {
		t.Fatalf("R-16: existing backup was deleted after failed BackupTo: %v", err)
	}
	if string(got) != "good-backup" {
		t.Fatalf("R-16: existing backup contents changed: %q", string(got))
	}
}

func TestAudit36_R09_SaveConfigCAS(t *testing.T) {
	dir := t.TempDir()
	st, err := Open(filepath.Join(dir, "cas.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := context.Background()

	if err := st.SaveConfigCAS(ctx, "app_config", 0, `{"addr":":1"}`, nil, nil); err != nil {
		t.Fatalf("initial SaveConfigCAS: %v", err)
	}
	if err := st.SaveConfigCAS(ctx, "app_config", 0, `{"addr":":2"}`, nil, nil); !errors.Is(err, ErrVersionConflict) {
		t.Fatalf("R-09: expected ErrVersionConflict on stale version 0, got %v", err)
	}
	if err := st.SaveConfigCAS(ctx, "app_config", 1, `{"addr":":2"}`, nil, nil); err != nil {
		t.Fatalf("expected version 1 update to succeed, got %v", err)
	}
	if err := st.SaveConfigCAS(ctx, "app_config", 1, `{"addr":":3"}`, nil, nil); !errors.Is(err, ErrVersionConflict) {
		t.Fatalf("R-09: expected ErrVersionConflict on stale version 1, got %v", err)
	}
}
