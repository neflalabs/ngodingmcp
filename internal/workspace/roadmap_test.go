package workspace

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"ngodingmcp/internal/changehistory"
)

func TestUndoFileEditAndCreate(t *testing.T) {
	root := t.TempDir()
	ws, err := New(root, 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	snapDir := filepath.Join(t.TempDir(), "snapshots")
	ch, err := changehistory.New(changehistory.Options{SnapshotDir: snapDir})
	if err != nil {
		t.Fatal(err)
	}
	ws.SetChangeHistory(ch)

	// Create a new file and undo -> removed.
	if _, _, err := ws.WriteFile("new.txt", "hello\n"); err != nil {
		t.Fatal(err)
	}
	res, err := ws.UndoFile("new.txt", "")
	if err != nil {
		t.Fatalf("UndoFile create: %v", err)
	}
	if res.Op != "removed" {
		t.Fatalf("Op = %q, want removed", res.Op)
	}
	if _, err := os.Stat(filepath.Join(root, "new.txt")); !os.IsNotExist(err) {
		t.Fatalf("new.txt should be removed after undo")
	}

	// Write + edit a file, then undo -> exact byte restore.
	orig := "line1\nline2\nline3\n"
	if _, _, err := ws.WriteFile("a.txt", orig); err != nil {
		t.Fatal(err)
	}
	if _, _, err := ws.ReplaceText("a.txt", "line2", "CHANGED", false); err != nil {
		t.Fatal(err)
	}
	hist, err := ws.ListHistory("a.txt", 10)
	if err != nil || len(hist) == 0 {
		t.Fatalf("ListHistory: %v, len=%d", err, len(hist))
	}
	if _, err := ws.UndoFile("a.txt", ""); err != nil {
		t.Fatalf("UndoFile edit: %v", err)
	}
	got, err := os.ReadFile(filepath.Join(root, "a.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != orig {
		t.Fatalf("got %q, want %q", string(got), orig)
	}
}

func TestRenameIfHash(t *testing.T) {
	root := t.TempDir()
	ws, err := New(root, 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := ws.WriteFile("src.txt", "abc"); err != nil {
		t.Fatal(err)
	}
	rf, err := ws.ReadFile("src.txt", 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ws.RenameIfHash("src.txt", "dst.txt", "deadbeef"); err == nil {
		t.Fatal("expected hash mismatch error")
	}
	if _, err := ws.RenameIfHash("src.txt", "dst.txt", rf.Hash); err != nil {
		t.Fatalf("RenameIfHash with valid hash: %v", err)
	}
}

func TestProjectTreeGitignore(t *testing.T) {
	root := t.TempDir()
	if err := exec.Command("git", "init", root).Run(); err != nil {
		t.Skip("git not available")
	}
	_ = os.WriteFile(filepath.Join(root, ".gitignore"), []byte("ignored.log\n"), 0o644)
	_ = os.WriteFile(filepath.Join(root, "ignored.log"), []byte("secret"), 0o644)
	_ = os.WriteFile(filepath.Join(root, "main.go"), []byte("package main\n"), 0o644)

	ws, err := New(root, 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	tree, err := ws.ProjectTree("", 4, 100)
	if err != nil {
		t.Fatalf("ProjectTree: %v", err)
	}
	if strings.Contains(tree, "ignored.log") {
		t.Fatalf("tree should exclude gitignored file:\n%s", tree)
	}
	if !strings.Contains(tree, "main.go") {
		t.Fatalf("tree should include main.go:\n%s", tree)
	}
}

func TestSearchTextPaginationAndContext(t *testing.T) {
	root := t.TempDir()
	ws, err := New(root, 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	content := "alpha\nhit1\nbeta\nhit2\ngamma\nhit3\ndelta\n"
	if _, _, err := ws.WriteFile("notes.txt", content); err != nil {
		t.Fatal(err)
	}
	res1, err := ws.SearchTextWithOptions("", `hit\d`, "", SearchOptions{MaxResults: 2, Offset: 0, Context: 1})
	if err != nil {
		t.Fatal(err)
	}
	if len(res1.Matches) != 2 || !res1.Truncated || res1.NextOffset != 2 {
		t.Fatalf("unexpected page 1: %+v", res1)
	}
	if len(res1.Matches[0].Before) != 1 || res1.Matches[0].Before[0] != "alpha" {
		t.Fatalf("unexpected before context: %+v", res1.Matches[0].Before)
	}
	if len(res1.Matches[0].After) != 1 || res1.Matches[0].After[0] != "beta" {
		t.Fatalf("unexpected after context: %+v", res1.Matches[0].After)
	}

	res2, err := ws.SearchTextWithOptions("", `hit\d`, "", SearchOptions{MaxResults: 2, Offset: res1.NextOffset})
	if err != nil {
		t.Fatal(err)
	}
	if len(res2.Matches) != 1 || res2.Truncated || res2.Matches[0].Text != "hit3" {
		t.Fatalf("unexpected page 2: %+v", res2)
	}
}
