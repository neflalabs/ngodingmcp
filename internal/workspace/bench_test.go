package workspace

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func setupBenchWorkspace(b *testing.B, numFiles int) *Workspace {
	b.Helper()
	dir := b.TempDir()
	line := strings.Repeat("func exampleFunction(x int) int { return x + 1 } // comment\n", 40)
	for i := 0; i < numFiles; i++ {
		sub := filepath.Join(dir, fmt.Sprintf("pkg%d", i%10))
		if err := os.MkdirAll(sub, 0o755); err != nil {
			b.Fatal(err)
		}
		content := line
		if i%20 == 0 {
			content += "func TargetMatchSymbol() string { return \"needle\" }\n"
		}
		p := filepath.Join(sub, fmt.Sprintf("file_%d.go", i))
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			b.Fatal(err)
		}
	}
	w, err := New(dir, 0)
	if err != nil {
		b.Fatal(err)
	}
	return w
}

func BenchmarkSearchText(b *testing.B) {
	w := setupBenchWorkspace(b, 200)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		matches, err := w.SearchText(".", "TargetMatchSymbol", "*.go", 100)
		if err != nil {
			b.Fatal(err)
		}
		if len(matches) == 0 {
			b.Fatal("expected matches")
		}
	}
}

func BenchmarkSearchReplaceDryRun(b *testing.B) {
	w := setupBenchWorkspace(b, 200)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		res, err := w.SearchReplace(".", "TargetMatchSymbol", "ReplacedSymbol", "*.go", true, 50)
		if err != nil {
			b.Fatal(err)
		}
		if res.FilesChanged == 0 {
			b.Fatal("expected matches")
		}
	}
}

func BenchmarkStats(b *testing.B) {
	w := setupBenchWorkspace(b, 200)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		st, err := w.Stats()
		if err != nil {
			b.Fatal(err)
		}
		if st.TotalFiles != 200 {
			b.Fatalf("got %d files", st.TotalFiles)
		}
	}
}

func BenchmarkSearchTextNoMatch(b *testing.B) {
	w := setupBenchWorkspace(b, 200)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		matches, err := w.SearchText(".", "NonExistentSymbolXYZ123", "*.go", 100)
		if err != nil {
			b.Fatal(err)
		}
		if len(matches) != 0 {
			b.Fatalf("expected 0 matches, got %d", len(matches))
		}
	}
}

func BenchmarkListFilesRecursive(b *testing.B) {
	w := setupBenchWorkspace(b, 200)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		entries, _, err := w.ListFiles(".", true)
		if err != nil {
			b.Fatal(err)
		}
		if len(entries) < 200 {
			b.Fatalf("got %d entries", len(entries))
		}
	}
}
