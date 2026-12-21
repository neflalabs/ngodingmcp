package workspace

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestBatch1ProjectTreeGitSymlinkFiltered(t *testing.T) {
	dir := t.TempDir()
	outside := t.TempDir()
	secret := filepath.Join(outside, "secret.txt")
	if err := os.WriteFile(secret, []byte("top-secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(secret, filepath.Join(dir, "escape-link")); err != nil {
		t.Skipf("symlink unsupported: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".env"), []byte("KEY=1"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(dir, ".env"), filepath.Join(dir, "env-link")); err != nil {
		t.Skipf("symlink unsupported: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "ok.txt"), []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("git", "init")
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git init failed: %v\n%s", err, out)
	}

	ws, err := New(dir, 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	tree, err := ws.ProjectTree("", 4, 200)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(tree, "escape-link") {
		t.Fatalf("ProjectTree leaked symlink escaping root:\n%s", tree)
	}
	if strings.Contains(tree, "env-link") {
		t.Fatalf("ProjectTree leaked symlink pointing to .env:\n%s", tree)
	}
	if !strings.Contains(tree, "ok.txt") {
		t.Fatalf("ProjectTree missing regular file ok.txt:\n%s", tree)
	}
}
