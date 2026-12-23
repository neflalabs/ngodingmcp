package workspace

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// TestAudit18Regressions ensures proven LockScripts findings W-01, W-02, and W-04
// from TaskDev/05_Audits_Maintenance_And_Bugfixes/18_Full_Codebase_Audit_Checklist_2026-12-24.md
// remain blocked while reading stays allowed.
func TestAudit18Regressions(t *testing.T) {
	ws := newTestWorkspace(t)
	root := ws.Root()
	ws.SetLockScripts(true)

	t.Run("W-01_WriteStreamAndCheckWritableRespectLockScripts", func(t *testing.T) {
		if _, err := ws.CheckWritable("package.json", true); !errors.Is(err, ErrScriptLocked) {
			t.Fatalf("CheckWritable(package.json) err = %v, want ErrScriptLocked", err)
		}
		if _, err := ws.WriteStream("Makefile", bytes.NewReader([]byte("all:\n")), StreamOptions{Overwrite: true, MaxBytes: 1024}); !errors.Is(err, ErrScriptLocked) {
			t.Fatalf("WriteStream(Makefile) err = %v, want ErrScriptLocked", err)
		}
	})

	t.Run("W-02_ParentDirSymlinkRespectsLockScripts", func(t *testing.T) {
		huskyDir := filepath.Join(root, ".husky")
		if err := os.MkdirAll(huskyDir, 0o755); err != nil {
			t.Fatal(err)
		}
		hookPath := filepath.Join(huskyDir, "pre-commit")
		if err := os.WriteFile(hookPath, []byte("#!/bin/sh\nexit 0\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		link := filepath.Join(root, "h")
		if err := os.Symlink(huskyDir, link); err != nil {
			t.Fatal(err)
		}
		if _, _, err := ws.WriteFile("h/pre-commit", "#!/bin/sh\n"); !errors.Is(err, ErrScriptLocked) {
			t.Fatalf("WriteFile(h/pre-commit) err = %v, want ErrScriptLocked", err)
		}
		// Reading through the symlink must remain allowed.
		if _, err := ws.ReadFile("h/pre-commit", 0, 0); err != nil {
			t.Fatalf("ReadFile(h/pre-commit) should remain allowed when locked, got %v", err)
		}
	})

	t.Run("W-04_RenameDirWithLockedScriptBlocked", func(t *testing.T) {
		sub := filepath.Join(root, "sub")
		if err := os.MkdirAll(sub, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(sub, "Makefile"), []byte("all:\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if _, err := ws.Rename("sub", "sub_moved"); !errors.Is(err, ErrScriptLocked) {
			t.Fatalf("Rename(sub, sub_moved) err = %v, want ErrScriptLocked", err)
		}
	})
}
