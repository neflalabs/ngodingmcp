package workspace

import (
	"errors"
	"testing"
)

func TestConditionalMutationsRejectStaleHash(t *testing.T) {
	ws, err := New(t.TempDir(), 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := ws.WriteFile("a.txt", "alpha beta\ngamma\n"); err != nil {
		t.Fatal(err)
	}
	stale, err := ws.FileHash("a.txt")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := ws.WriteFile("a.txt", "alpha BETA\ngamma\n"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := ws.WriteFileIfHash("a.txt", "x\n", stale); !errors.Is(err, ErrHashMismatch) {
		t.Fatalf("WriteFileIfHash stale err = %v, want ErrHashMismatch", err)
	}
	if _, _, err := ws.ReplaceTextIfHash("a.txt", "alpha", "delta", false, stale); !errors.Is(err, ErrHashMismatch) {
		t.Fatalf("ReplaceTextIfHash stale err = %v, want ErrHashMismatch", err)
	}
	if _, err := ws.EditFileIfHash("a.txt", []Edit{{Old: "alpha", New: "delta"}}, false, stale); !errors.Is(err, ErrHashMismatch) {
		t.Fatalf("EditFileIfHash stale err = %v, want ErrHashMismatch", err)
	}
	if _, err := ws.InsertTextIfHash("a.txt", 1, "new", stale); !errors.Is(err, ErrHashMismatch) {
		t.Fatalf("InsertTextIfHash stale err = %v, want ErrHashMismatch", err)
	}
	if _, _, err := ws.DeleteLinesIfHash("a.txt", 1, 1, stale); !errors.Is(err, ErrHashMismatch) {
		t.Fatalf("DeleteLinesIfHash stale err = %v, want ErrHashMismatch", err)
	}
	if _, _, err := ws.ReplaceLinesIfHash("a.txt", 1, 1, "x\n", stale); !errors.Is(err, ErrHashMismatch) {
		t.Fatalf("ReplaceLinesIfHash stale err = %v, want ErrHashMismatch", err)
	}
	if err := ws.DeleteIfHash("a.txt", false, stale); !errors.Is(err, ErrHashMismatch) {
		t.Fatalf("DeleteIfHash stale err = %v, want ErrHashMismatch", err)
	}
	got, err := ws.ReadFile("a.txt", 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	if got.Content != "alpha BETA\ngamma\n" {
		t.Fatalf("stale conditional mutation changed file: %q", got.Content)
	}
}
