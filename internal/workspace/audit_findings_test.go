package workspace

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"

	"ngodingmcp/internal/changehistory"
)

func TestApplyFilePatchNewFileNoNewline(t *testing.T) {
	patch := "--- /dev/null\n+++ b/new.txt\n@@ -0,0 +1,2 @@\n+one\n+two\n\\ No newline at end of file\n"
	files, err := ParseUnifiedDiff(patch)
	if err != nil {
		t.Fatal(err)
	}
	if !files[0].Hunks[0].NoNewlineNew {
		t.Fatal("parser did not record NoNewlineNew")
	}
	got, err := ApplyFilePatch("", files[0])
	if err != nil {
		t.Fatal(err)
	}
	const want = "one\ntwo"
	if got != want {
		t.Fatalf("ApplyFilePatch = %q, want %q", got, want)
	}
	dir := t.TempDir()
	ws, err := New(dir, 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ws.ApplyPatch(patch, false, nil); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(dir, "new.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != want {
		t.Fatalf("ApplyPatch on disk = %q, want %q", data, want)
	}

	// Existing-file no-newline markers still work in both directions.
	before := "one\ntwo"
	files, err = ParseUnifiedDiff("--- a/f.txt\n+++ b/f.txt\n@@ -1,2 +1,2 @@\n-one\n-two\n\\ No newline at end of file\n+one\n+TWO\n\\ No newline at end of file\n")
	if err != nil {
		t.Fatal(err)
	}
	got, err = ApplyFilePatch(before, files[0])
	if err != nil {
		t.Fatal(err)
	}
	if got != "one\nTWO" {
		t.Fatalf("existing no-newline edit = %q, want %q", got, "one\nTWO")
	}
}

func TestMapFilesUntilGlobalBudget(t *testing.T) {
	const n = 1000
	const budget = 10
	files := make([]string, n)
	for i := range files {
		files[i] = "f"
	}
	workers := runtime.NumCPU()
	if workers < 1 {
		workers = 1
	}
	if workers > 16 {
		workers = 16
	}
	var calls atomic.Int64
	results := mapFilesUntil(files, budget, func(string, int) (int, int) {
		calls.Add(1)
		return 1, 1
	})
	if got := calls.Load(); got > budget {
		t.Fatalf("mapFilesUntil executed %d callbacks for budget %d (workers=%d)", got, budget, workers)
	}
	nonZero := 0
	for i, v := range results {
		if v != 0 {
			if i >= budget {
				t.Fatalf("non-zero result at index %d beyond budget %d", i, budget)
			}
			nonZero++
		}
	}
	if nonZero != budget {
		t.Fatalf("non-zero results = %d, want exactly budget %d", nonZero, budget)
	}

	// Zero-consuming callbacks scan past skipped files, but still stop once a
	// later matching callback exhausts the budget.
	var zeroCalls atomic.Int64
	results = mapFilesUntil(files, 1, func(_ string, _ int) (int, int) {
		n := zeroCalls.Add(1)
		if n == 50 {
			return 1, 1
		}
		return 0, 0
	})
	if got := zeroCalls.Load(); got != 50 {
		t.Fatalf("early stop callbacks = %d, want 50", got)
	}
	for i, v := range results {
		if v != 0 && i != 49 {
			t.Fatalf("unexpected non-zero result at %d", i)
		}
	}
}

func matchPaths(ms []Match) []string {
	out := make([]string, len(ms))
	for i, m := range ms {
		out[i] = m.Path
	}
	return out
}

func TestSearchIndexOrderAfterEdit(t *testing.T) {
	ws, err := New(t.TempDir(), 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"a.txt", "b.txt", "c.txt"} {
		if _, _, err := ws.WriteFile(name, "needle "+name+"\n"); err != nil {
			t.Fatal(err)
		}
	}
	first, err := ws.SearchText("", "needle", "", 10)
	if err != nil {
		t.Fatal(err)
	}
	if got := matchPaths(first); strings.Join(got, ",") != "a.txt,b.txt,c.txt" {
		t.Fatalf("first search order = %v, want lexical", got)
	}
	// Grow a.txt so it misses the cache while b.txt and c.txt remain hits.
	if _, _, err := ws.WriteFile("a.txt", "needle a.txt updated longer\n"); err != nil {
		t.Fatal(err)
	}
	second, err := ws.SearchText("", "needle", "", 10)
	if err != nil {
		t.Fatal(err)
	}
	if got := matchPaths(second); strings.Join(got, ",") != "a.txt,b.txt,c.txt" {
		t.Fatalf("search order after edit = %v, want lexical", got)
	}
	if _, _, err := ws.WriteFile("a.txt", "needle a.txt updated yet longer\n"); err != nil {
		t.Fatal(err)
	}
	top1, err := ws.SearchText("", "needle", "", 1)
	if err != nil {
		t.Fatal(err)
	}
	if len(top1) != 1 || top1[0].Path != "a.txt" {
		t.Fatalf("maxResults=1 returned %v, want a.txt", matchPaths(top1))
	}
}

func TestFlatListFiltersUnsafeSymlinks(t *testing.T) {
	root := t.TempDir()
	outsideDir := t.TempDir()
	outsideFile := filepath.Join(outsideDir, "secret.txt")
	if err := os.WriteFile(outsideFile, []byte("top secret outside\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	ws, err := New(root, 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "real.txt"), []byte("hello\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, ".env"), []byte("SECRET=1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outsideFile, filepath.Join(root, "escape-link")); err != nil {
		t.Skipf("symlink unsupported: %v", err)
	}
	if err := os.Symlink(filepath.Join(root, ".env"), filepath.Join(root, "env-link")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(root, "real.txt"), filepath.Join(root, "internal-link")); err != nil {
		t.Fatal(err)
	}
	flat, _, err := ws.ListFilesWithOptions("", ListOptions{})
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range flat {
		names = append(names, e.Name)
	}
	joined := strings.Join(names, ",")
	if strings.Contains(joined, "escape-link") || strings.Contains(joined, "env-link") {
		t.Fatalf("flat listing leaked unsafe symlink: %v", names)
	}
	if !strings.Contains(joined, "real.txt") || !strings.Contains(joined, "internal-link") {
		t.Fatalf("flat listing omitted safe entries: %v", names)
	}
}

func TestWriteStreamRecordsHistory(t *testing.T) {
	root := t.TempDir()
	ws, err := New(root, 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	h, err := changehistory.New(changehistory.Options{Capacity: 10})
	if err != nil {
		t.Fatal(err)
	}
	ws.SetChangeHistory(h)
	if _, _, err := ws.WriteFile("normal.txt", "one\n"); err != nil {
		t.Fatal(err)
	}
	if _, err := ws.WriteStream("streamed.txt", strings.NewReader("two\n"), StreamOptions{MaxBytes: 1024}); err != nil {
		t.Fatal(err)
	}
	if _, err := ws.WriteStream("normal.txt", strings.NewReader("one changed\n"), StreamOptions{MaxBytes: 1024, Overwrite: true, Source: "webui"}); err != nil {
		t.Fatal(err)
	}
	changes := h.List(10, "", "")
	if len(changes) != 3 {
		t.Fatalf("history entries = %d, want 3", len(changes))
	}
	if c := changes[0]; c.Path != "normal.txt" || c.Op != "edit" || c.Source != "webui" {
		t.Fatalf("latest change = %+v, want normal.txt edit/webui", c)
	}
	if c := changes[1]; c.Path != "streamed.txt" || c.Op != "create" || c.Source != "mcp" {
		t.Fatalf("streamed create = %+v, want create/mcp", c)
	}
	if c := changes[2]; c.Path != "normal.txt" || c.Op != "create" || c.Source != "mcp" {
		t.Fatalf("initial create = %+v, want create/mcp", c)
	}
}
