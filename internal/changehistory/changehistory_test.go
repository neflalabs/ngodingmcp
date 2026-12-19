package changehistory

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestComputeDiffEditCreateDelete(t *testing.T) {
	// Edit
	diff, added, removed, trunc := ComputeDiff("a.txt", "a.txt",
		[]byte("line1\nline2\nline3\n"),
		[]byte("line1\nline2-mod\nline3\nline4\n"),
	)
	if trunc {
		t.Fatal("unexpected truncation")
	}
	if added != 2 || removed != 1 {
		t.Fatalf("added=%d removed=%d, want 2/1", added, removed)
	}
	if !strings.Contains(diff, "-line2\n") || !strings.Contains(diff, "+line2-mod\n") || !strings.Contains(diff, "+line4\n") {
		t.Fatalf("unexpected diff:\n%s", diff)
	}

	// Create
	diff, added, removed, _ = ComputeDiff("", "new.txt", nil, []byte("hello\nworld\n"))
	if added != 2 || removed != 0 {
		t.Fatalf("create added=%d removed=%d, want 2/0", added, removed)
	}
	if !strings.Contains(diff, "--- /dev/null") || !strings.Contains(diff, "+hello\n") {
		t.Fatalf("unexpected create diff:\n%s", diff)
	}

	// Delete
	diff, added, removed, _ = ComputeDiff("old.txt", "", []byte("bye\n"), nil)
	if added != 0 || removed != 1 {
		t.Fatalf("delete added=%d removed=%d, want 0/1", added, removed)
	}
	if !strings.Contains(diff, "+++ /dev/null") || !strings.Contains(diff, "-bye\n") {
		t.Fatalf("unexpected delete diff:\n%s", diff)
	}
}

func TestComputeDiffBinaryAndTruncation(t *testing.T) {
	diff, added, removed, trunc := ComputeDiff("img.bin", "img.bin", []byte{1, 0, 2}, []byte{1, 0, 3})
	if diff != "" || added != 0 || removed != 0 || trunc {
		t.Fatalf("expected empty diff for binary, got diff=%q added=%d removed=%d trunc=%v", diff, added, removed, trunc)
	}

	meta := ComputeDiffWithMeta("img.bin", "img.bin", []byte{1, 0, 2}, []byte{1, 0, 3})
	if !meta.Binary || meta.Diff != "" || meta.Added != 0 || meta.Removed != 0 || meta.Truncated {
		t.Fatalf("expected Binary=true metadata, got %+v", meta)
	}

	metaNewBin := ComputeDiffWithMeta("a.txt", "a.txt", []byte("text\n"), []byte{0})
	if !metaNewBin.Binary {
		t.Fatalf("expected Binary=true when new snapshot is binary, got %+v", metaNewBin)
	}

	big := []byte(strings.Repeat("a\n", MaxSnapshotBytes))
	metaBig := ComputeDiffWithMeta("big.txt", "big.txt", nil, big)
	if !metaBig.Truncated || metaBig.Binary {
		t.Fatalf("expected truncation without binary flag for oversized snapshot, got %+v", metaBig)
	}
}

func TestBufferFIFOAndFiltering(t *testing.T) {
	buf, err := New(Options{Capacity: 3})
	if err != nil {
		t.Fatal(err)
	}
	buf.Record(Change{Op: "create", Source: "mcp", Path: "a.go", Diff: "+a"})
	buf.Record(Change{Op: "edit", Source: "webui", Path: "b.go", Diff: "+b"})
	buf.Record(Change{Op: "delete", Source: "mcp", Path: "c.go", Diff: "-c"})
	buf.Record(Change{Op: "edit", Source: "mcp", Path: "d.go", Diff: "+d"})

	if buf.Len() != 3 {
		t.Fatalf("len=%d, want 3", buf.Len())
	}
	list := buf.List(0, "", "")
	if len(list) != 3 || list[0].Path != "d.go" || list[1].Path != "c.go" || list[2].Path != "b.go" {
		t.Fatalf("unexpected order: %+v", list)
	}
	if list[0].Diff != "" {
		t.Fatal("List() should strip Diff payload")
	}
	full, ok := buf.Get(list[0].ID)
	if !ok || full.Diff != "+d" {
		t.Fatalf("Get(%s) failed: %+v ok=%v", list[0].ID, full, ok)
	}

	edits := buf.List(0, "edit", "")
	if len(edits) != 2 {
		t.Fatalf("edits len=%d, want 2", len(edits))
	}
}

func TestJSONLPersistenceCompactionAndClear(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "history", "ws.jsonl")

	buf, err := New(Options{
		Capacity:       3,
		Path:           path,
		MaxFileEntries: 4,
	})
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 6; i++ {
		buf.Record(Change{Op: "edit", Source: "mcp", Path: "file.go", Diff: "+x"})
	}

	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat jsonl: %v", err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Fatalf("perm=%o, want 600", perm)
	}

	// Reload into a fresh Buffer instance.
	reloaded, err := New(Options{Capacity: 3, Path: path})
	if err != nil {
		t.Fatalf("reload: %v", err)
	}
	if reloaded.Len() != 3 {
		t.Fatalf("reloaded len=%d, want 3", reloaded.Len())
	}
	if reloaded.List(0, "", "")[0].Seq != 6 {
		t.Fatalf("expected latest seq 6, got %d", reloaded.List(0, "", "")[0].Seq)
	}

	if err := reloaded.Clear(); err != nil {
		t.Fatalf("clear: %v", err)
	}
	if reloaded.Len() != 0 {
		t.Fatalf("expected empty after clear, got %d", reloaded.Len())
	}
	info, err = os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Size() != 0 {
		t.Fatalf("expected truncated file size 0, got %d", info.Size())
	}
}
