package workspace

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSearchLineAnchorsNotFooledByWholeFilePrefilter(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte("foo\nneedle\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	w, err := New(dir, 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, pattern := range []string{"^needle", "needle$", `^foo$`, `^$`} {
		matches, err := w.SearchText(".", pattern, "", 10)
		if err != nil {
			t.Fatalf("%s: %v", pattern, err)
		}
		if len(matches) != 1 {
			t.Errorf("pattern %q: got %d matches, want 1 (%v)", pattern, len(matches), matches)
		}
	}
}

func TestSearchTrailingCRAllTrimmed(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "crlf.txt"), []byte("needle\r\r\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	w, err := New(dir, 0)
	if err != nil {
		t.Fatal(err)
	}
	matches, err := w.SearchText(".", "needle", "", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(matches) != 1 || strings.HasSuffix(matches[0].Text, "\r") {
		t.Fatalf("CR not fully trimmed: %#v", matches)
	}
}

func TestStatsCountsLastLineWithoutNewline(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "one.txt"), []byte("a"), 0o644); err != nil {
		t.Fatal(err)
	}
	w, err := New(dir, 0)
	if err != nil {
		t.Fatal(err)
	}
	st, err := w.Stats()
	if err != nil {
		t.Fatal(err)
	}
	if st.TotalLines != 1 {
		t.Fatalf("TotalLines = %d, want 1", st.TotalLines)
	}
}

func TestIndexSeesExternalWritesImmediately(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte("first\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	w, err := New(dir, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.SearchText(".", "first", "", 10); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte("second\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	matches, err := w.SearchText(".", "second", "", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(matches) != 1 {
		t.Fatalf("index kept stale content: %v", matches)
	}
}

func TestIndexReusesUnchangedFiles(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte("hello\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	w, err := New(dir, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.SearchText(".", "hello", "", 10); err != nil {
		t.Fatal(err)
	}
	first, err := w.getIndex()
	if err != nil {
		t.Fatal(err)
	}
	second, err := w.getIndex()
	if err != nil {
		t.Fatal(err)
	}
	if &first.files[0].data[0] != &second.files[0].data[0] {
		t.Fatal("unchanged file was re-read instead of reused from cache")
	}
}
