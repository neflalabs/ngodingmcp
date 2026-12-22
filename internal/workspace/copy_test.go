package workspace

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestCopyFileAndDir(t *testing.T) {
	root := t.TempDir()
	ws, err := New(root, 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := ws.WriteFile("src/a.txt", "hello"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := ws.WriteFile("src/sub/b.txt", "world"); err != nil {
		t.Fatal(err)
	}

	// Copy single file into a new directory.
	got, err := ws.CopyFrom("webui", "src/a.txt", "dst/a-copy.txt")
	if err != nil {
		t.Fatalf("CopyFrom file failed: %v", err)
	}
	if got != "dst/a-copy.txt" {
		t.Fatalf("unexpected path: %q", got)
	}
	data, err := os.ReadFile(filepath.Join(root, "dst/a-copy.txt"))
	if err != nil || string(data) != "hello" {
		t.Fatalf("copied file content mismatch: %q err=%v", data, err)
	}

	// Refuse overwrite.
	if _, err := ws.CopyFrom("webui", "src/a.txt", "dst/a-copy.txt"); !errors.Is(err, ErrRenameExists) {
		t.Fatalf("expected ErrRenameExists, got %v", err)
	}

	// Copy directory recursively.
	got, err = ws.CopyFrom("webui", "src", "src-copy")
	if err != nil {
		t.Fatalf("CopyFrom dir failed: %v", err)
	}
	if got != "src-copy" {
		t.Fatalf("unexpected dir path: %q", got)
	}
	sub, err := os.ReadFile(filepath.Join(root, "src-copy/sub/b.txt"))
	if err != nil || string(sub) != "world" {
		t.Fatalf("copied dir content mismatch: %q err=%v", sub, err)
	}

	// Refuse copying directory into itself.
	if _, err := ws.CopyFrom("webui", "src", "src/nested"); err == nil {
		t.Fatal("expected error copying dir into itself")
	}

	// Refuse copying directory containing sensitive file when allowSensitive=false.
	if err := os.WriteFile(filepath.Join(root, "src/.env"), []byte("SECRET=1"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := ws.CopyFrom("webui", "src", "src-leak"); !errors.Is(err, ErrSensitive) {
		t.Fatalf("expected ErrSensitive, got %v", err)
	}
}
