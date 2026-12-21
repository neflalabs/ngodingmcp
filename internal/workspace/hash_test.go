package workspace

import (
	"errors"
	"strings"
	"testing"
)

func TestFileHashAndCheckHash(t *testing.T) {
	ws, err := New(t.TempDir(), 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := ws.WriteFile("a.txt", "hello world\n"); err != nil {
		t.Fatal(err)
	}
	res, err := ws.ReadFile("a.txt", 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	h, err := ws.FileHash("a.txt")
	if err != nil {
		t.Fatal(err)
	}
	if h != res.Hash {
		t.Fatalf("FileHash = %q, ReadResult.Hash = %q", h, res.Hash)
	}
	if err := ws.CheckHash("a.txt", ""); err != nil {
		t.Fatalf("empty expected_hash should be no-op, got %v", err)
	}
	if err := ws.CheckHash("a.txt", h); err != nil {
		t.Fatalf("matching hash failed: %v", err)
	}
	if err := ws.CheckHash("a.txt", strings.ToUpper(h)); err != nil {
		t.Fatalf("case-insensitive matching hash failed: %v", err)
	}
	err = ws.CheckHash("a.txt", "0000000000000000")
	if !errors.Is(err, ErrHashMismatch) {
		t.Fatalf("mismatch expected ErrHashMismatch, got %v", err)
	}
}
