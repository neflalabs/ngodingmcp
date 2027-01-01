package store

import (
	"context"
	"path/filepath"
	"testing"
	"time"
)

func TestUISessionsCRUDAndAtomicRevoke(t *testing.T) {
	ctx := context.Background()
	s, err := Open(filepath.Join(t.TempDir(), "ngodingmcp.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	now := time.Now().UTC().Truncate(time.Millisecond)
	if err := s.UpsertUISession(ctx, "hash-a", now.Add(time.Hour), true); err != nil {
		t.Fatal(err)
	}
	if err := s.UpsertUISession(ctx, "hash-b", now.Add(time.Hour), true); err != nil {
		t.Fatal(err)
	}
	if err := s.UpsertUISession(ctx, "hash-expired", now.Add(-time.Minute), true); err != nil {
		t.Fatal(err)
	}

	exp, rem, ok, err := s.GetUISession(ctx, "hash-a")
	if err != nil || !ok || !rem || !exp.Equal(now.Add(time.Hour)) {
		t.Fatalf("GetUISession(hash-a) = (%v, %v, %v, %v)", exp, rem, ok, err)
	}

	// Single-row delete must leave sibling sessions intact.
	if err := s.DeleteUISession(ctx, "hash-a"); err != nil {
		t.Fatal(err)
	}
	if _, _, ok, err := s.GetUISession(ctx, "hash-a"); err != nil || ok {
		t.Fatalf("expected hash-a deleted, got ok=%v err=%v", ok, err)
	}
	if _, _, ok, err := s.GetUISession(ctx, "hash-b"); err != nil || !ok {
		t.Fatalf("expected hash-b intact, got ok=%v err=%v", ok, err)
	}

	// Cleanup expired rows.
	n, err := s.DeleteExpiredUISessions(ctx, now)
	if err != nil || n != 1 {
		t.Fatalf("DeleteExpiredUISessions = (%d, %v), want (1, nil)", n, err)
	}

	// DeleteUISessionsExcept("") clears everything.
	if err := s.DeleteUISessionsExcept(ctx, ""); err != nil {
		t.Fatal(err)
	}
	if _, _, ok, err := s.GetUISession(ctx, "hash-b"); err != nil || ok {
		t.Fatalf("expected hash-b cleared, got ok=%v err=%v", ok, err)
	}
}
