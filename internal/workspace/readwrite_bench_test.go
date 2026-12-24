package workspace

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func newBenchWorkspace(b *testing.B, maxRead int64) *Workspace {
	b.Helper()
	ws, err := New(b.TempDir(), maxRead)
	if err != nil {
		b.Fatal(err)
	}
	return ws
}

func BenchmarkNumberLines(b *testing.B) {
	content := strings.Repeat("line of source code with some length\n", 1500)
	b.SetBytes(int64(len(content)))
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = NumberLines(content, 1)
	}
}

func BenchmarkReadFileSlice(b *testing.B) {
	ws := newBenchWorkspace(b, 4<<20)
	var sb strings.Builder
	for i := 0; i < 40_000; i++ {
		fmt.Fprintf(&sb, "line %d with some padding content for realism\n", i)
	}
	data := []byte(sb.String())
	if err := os.WriteFile(filepath.Join(ws.Root(), "big.txt"), data, 0o644); err != nil {
		b.Fatal(err)
	}
	b.SetBytes(int64(len(data)))
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := ws.ReadFile("big.txt", 29_000, 100); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkSearchPagination(b *testing.B) {
	ws := newBenchWorkspace(b, 4<<20)
	var sb strings.Builder
	for i := 0; i < 30_000; i++ {
		sb.WriteString("match target payload line\n")
	}
	data := []byte(sb.String())
	if err := os.WriteFile(filepath.Join(ws.Root(), "many.txt"), data, 0o644); err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		res, err := ws.SearchTextWithOptions("", "match", "", SearchOptions{Offset: 9000, MaxResults: 30})
		if err != nil {
			b.Fatal(err)
		}
		if len(res.Matches) != 30 {
			b.Fatalf("matches = %d", len(res.Matches))
		}
	}
}
