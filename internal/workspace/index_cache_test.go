package workspace

import (
	"os"
	"path/filepath"
	"testing"
)

func TestWorkspaceIndexPopulatesAndRespectsCap(t *testing.T) {
	root := t.TempDir()
	ws, err := New(root, 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "a.txt"), []byte("hello\nworld\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "b.txt"), []byte("foo\nbar\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	snap, err := ws.getIndex()
	if err != nil {
		t.Fatal(err)
	}
	if len(snap.files) != 2 {
		t.Fatalf("len(snap.files) = %d, want 2", len(snap.files))
	}

	ws.idx.mu.Lock()
	var total int64
	for _, cf := range ws.idx.cache {
		total += cf.size
	}
	ws.idx.mu.Unlock()
	if total <= 0 || total > maxIndexCacheBytes {
		t.Fatalf("cached bytes = %d, want in (0, %d]", total, maxIndexCacheBytes)
	}
}
