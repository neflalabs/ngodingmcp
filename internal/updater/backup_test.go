package updater

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"ngodingmcp/internal/buildinfo"
)

func TestAtomicReplaceUsesNflaPrevSuffix(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "ngodingmcp")
	staged := filepath.Join(dir, ".staged.tmp")
	if err := os.WriteFile(target, []byte("v1-bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(staged, []byte("v2-bin"), 0o600); err != nil {
		t.Fatal(err)
	}
	backup, err := AtomicReplaceWithVersion(target, staged, "v2026.12.1")
	if err != nil {
		t.Fatalf("AtomicReplaceWithVersion: %v", err)
	}
	if !strings.HasSuffix(backup, BackupSuffix) {
		t.Fatalf("backup = %q, want suffix %q", backup, BackupSuffix)
	}
	if !strings.Contains(filepath.Base(backup), "v2026.12.1") {
		t.Fatalf("backup name = %q, want version token", filepath.Base(backup))
	}
	got, _ := os.ReadFile(backup)
	if string(got) != "v1-bin" {
		t.Fatalf("backup content = %q, want v1-bin", got)
	}
}

func TestRollbackBidirectionalAndDedupe(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "ngodingmcp")
	if err := os.WriteFile(target, []byte("binary-v2"), 0o755); err != nil {
		t.Fatal(err)
	}
	b1 := filepath.Join(dir, "ngodingmcp.v2026.12.1.1700000001"+BackupSuffix)
	if err := os.WriteFile(b1, []byte("binary-v1"), 0o755); err != nil {
		t.Fatal(err)
	}

	m := New(Options{
		CurrentInfo: func() buildinfo.Info { return buildinfo.Info{Base: "v2026.12.2"} },
		ResolveExe:  func() (string, error) { return target, nil },
		InUnit:      func() bool { return false },
	})
	m.preflightExec = func(_ context.Context, binPath string) (string, error) {
		data, err := os.ReadFile(binPath)
		if err != nil {
			return "", err
		}
		if strings.Contains(string(data), "v1") {
			return "v2026.12.1", nil
		}
		return "v2026.12.2", nil
	}

	// Backward: v2 -> v1 (active v2 must be saved as a new snapshot).
	res1, err := m.Rollback(context.Background(), filepath.Base(b1))
	if err != nil {
		t.Fatalf("Rollback v2->v1: %v", err)
	}
	if res1.RestoredVer != "v2026.12.1" || res1.SavedActive == "" {
		t.Fatalf("unexpected rollback result: %+v", res1)
	}
	got, _ := os.ReadFile(target)
	if string(got) != "binary-v1" {
		t.Fatalf("target after rollback = %q, want binary-v1", got)
	}

	// Forward: v1 -> v2 (using the saved active backup).
	m.infoFn = func() buildinfo.Info { return buildinfo.Info{Base: "v2026.12.1"} }
	res2, err := m.Rollback(context.Background(), res1.SavedActive)
	if err != nil {
		t.Fatalf("Forward rollback v1->v2: %v", err)
	}
	if res2.RestoredVer != "v2026.12.2" {
		t.Fatalf("unexpected forward rollback result: %+v", res2)
	}
	got, _ = os.ReadFile(target)
	if string(got) != "binary-v2" {
		t.Fatalf("target after forward rollback = %q, want binary-v2", got)
	}

	// Deduplication: b1 (v1) and savedActive (v2) should remain 2 unique files, not duplicate copies.
	list, err := m.ListBackups()
	if err != nil {
		t.Fatalf("ListBackups: %v", err)
	}
	if len(list) != 2 {
		t.Fatalf("expected 2 deduplicated backups, got %d: %+v", len(list), list)
	}
}

func TestDeleteAndPruneBackups(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "ngodingmcp")
	_ = os.WriteFile(target, []byte("current"), 0o755)
	for i := 1; i <= 5; i++ {
		ts := time.Unix(int64(1700000000+i), 0).UTC()
		name := backupFileName(target, "v2026.12."+string(rune('0'+i)), ts)
		if err := os.WriteFile(filepath.Join(dir, name), []byte("data-"+string(rune('0'+i))), 0o755); err != nil {
			t.Fatal(err)
		}
	}

	pruned, err := PruneBackups(target, 3)
	if err != nil {
		t.Fatalf("PruneBackups: %v", err)
	}
	if len(pruned.Removed) != 2 || pruned.Remaining != 3 {
		t.Fatalf("PruneBackups = %+v, want removed=2 remaining=3", pruned)
	}
	list, _ := ListBackups(target)
	if len(list) != 3 {
		t.Fatalf("ListBackups after prune = %d, want 3", len(list))
	}
	if err := DeleteBackup(target, list[0].Name); err != nil {
		t.Fatalf("DeleteBackup: %v", err)
	}
	list, _ = ListBackups(target)
	if len(list) != 2 {
		t.Fatalf("ListBackups after delete = %d, want 2", len(list))
	}
}

func TestBackupPathTraversalAndSymlinkRejected(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "ngodingmcp")
	_ = os.WriteFile(target, []byte("active"), 0o755)
	outside := filepath.Join(t.TempDir(), "secret")
	_ = os.WriteFile(outside, []byte("secret"), 0o600)
	linkName := "ngodingmcp.v1.1700000001" + BackupSuffix
	if err := os.Symlink(outside, filepath.Join(dir, linkName)); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}

	for _, bad := range []string{"../ngodingmcp.v1.1" + BackupSuffix, "sub/ngodingmcp.v1.1" + BackupSuffix, "ngodingmcp.prev", "ngodingmcp", ""} {
		if err := DeleteBackup(target, bad); !errors.Is(err, ErrInvalidBackupName) {
			t.Errorf("DeleteBackup(%q) err = %v, want ErrInvalidBackupName", bad, err)
		}
	}
	if err := DeleteBackup(target, linkName); !errors.Is(err, ErrInvalidBackupName) {
		t.Errorf("DeleteBackup(symlink) err = %v, want ErrInvalidBackupName", err)
	}
}
