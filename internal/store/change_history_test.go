package store

import (
	"context"
	"path/filepath"
	"testing"
	"time"
)

func TestChangeHistoryInsertListGetClearAndMultiWorkspace(t *testing.T) {
	ctx := context.Background()
	s, err := Open(filepath.Join(t.TempDir(), "ngodingmcp.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	t0 := time.Now().UTC().Truncate(time.Millisecond)
	rA1, err := s.InsertChangeHistory(ctx, ChangeHistoryRecord{
		WorkspaceKey: "aaaa1111bbbb2222",
		TS:           t0,
		Op:           "create",
		Path:         "a.go",
		Added:        10,
		Diff:         "+package a",
	})
	if err != nil {
		t.Fatal(err)
	}
	if rA1.Seq != 1 || rA1.ID != "chg-aaaa1111bbbb2222-1" {
		t.Fatalf("unexpected rA1: %+v", rA1)
	}

	// Second workspace must allocate its own seq=1 with a globally unique ID.
	rB1, err := s.InsertChangeHistory(ctx, ChangeHistoryRecord{
		WorkspaceKey: "cccc3333dddd4444",
		TS:           t0.Add(time.Second),
		Op:           "edit",
		Path:         "b.go",
		Added:        2,
		Removed:      1,
		Diff:         "-old\n+new",
	})
	if err != nil {
		t.Fatal(err)
	}
	if rB1.Seq != 1 || rB1.ID != "chg-cccc3333dddd4444-1" {
		t.Fatalf("unexpected rB1: %+v", rB1)
	}

	rA2, err := s.InsertChangeHistory(ctx, ChangeHistoryRecord{
		WorkspaceKey: "aaaa1111bbbb2222",
		TS:           t0.Add(2 * time.Second),
		Op:           "edit",
		Path:         "dir/sub.go",
		Diff:         "+line",
	})
	if err != nil {
		t.Fatal(err)
	}
	if rA2.Seq != 2 {
		t.Fatalf("expected seq=2, got %d", rA2.Seq)
	}

	if err := s.SetChangeHasSnapshot(ctx, rA2.ID, true); err != nil {
		t.Fatal(err)
	}

	// List must omit Diff payloads and respect newest-first ordering.
	items, err := s.ListChangeHistory(ctx, "aaaa1111bbbb2222", 10, "", "")
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 2 {
		t.Fatalf("len = %d, want 2", len(items))
	}
	if items[0].ID != rA2.ID || !items[0].HasSnapshot || items[0].Diff != "" {
		t.Fatalf("unexpected items[0]: %+v", items[0])
	}
	if items[1].ID != rA1.ID || items[1].Diff != "" {
		t.Fatalf("unexpected items[1]: %+v", items[1])
	}

	// Filters by op and path.
	filtered, err := s.ListChangeHistory(ctx, "aaaa1111bbbb2222", 10, "edit", "SUB")
	if err != nil || len(filtered) != 1 || filtered[0].ID != rA2.ID {
		t.Fatalf("filtered = (%+v, %v)", filtered, err)
	}

	// Get must return the diff payload and enforce workspace isolation.
	got, ok, err := s.GetChangeHistory(ctx, "aaaa1111bbbb2222", rA2.ID)
	if err != nil || !ok || got.Diff != "+line" {
		t.Fatalf("GetChangeHistory = (%+v, %v, %v)", got, ok, err)
	}
	if _, ok, err := s.GetChangeHistory(ctx, "cccc3333dddd4444", rA2.ID); err != nil || ok {
		t.Fatalf("expected cross-workspace Get miss, got ok=%v err=%v", ok, err)
	}

	// Clear deletes workspace A rows and cascades change_diffs, leaving B intact.
	if err := s.ClearChangeHistory(ctx, "aaaa1111bbbb2222"); err != nil {
		t.Fatal(err)
	}
	var diffCount int
	if err := s.readDB.QueryRowContext(ctx, "SELECT COUNT(*) FROM change_diffs WHERE change_id IN (?, ?)", rA1.ID, rA2.ID).Scan(&diffCount); err != nil {
		t.Fatal(err)
	}
	if diffCount != 0 {
		t.Fatalf("expected cascaded change_diffs delete, got %d remaining", diffCount)
	}
	if _, ok, err := s.GetChangeHistory(ctx, "cccc3333dddd4444", rB1.ID); err != nil || !ok {
		t.Fatalf("expected workspace B intact, got ok=%v err=%v", ok, err)
	}
}

func TestImportChangeHistoryAtomicMarkerPreventsReimport(t *testing.T) {
	ctx := context.Background()
	s, err := Open(filepath.Join(t.TempDir(), "ngodingmcp.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	const (
		wsKey  = "1111222233334444"
		marker = "legacy_change_history:" + wsKey
	)
	t0 := time.Now().UTC().Truncate(time.Millisecond)
	recs := []ChangeHistoryRecord{
		{Seq: 1, TS: t0, Op: "create", Path: "old.go", Diff: "+old"},
		{Seq: 1, TS: t0.Add(time.Second), Op: "edit", Path: "dup-seq.go", Diff: "+dup"},
	}
	if err := s.ImportChangeHistoryAtomic(ctx, marker, wsKey, recs); err != nil {
		t.Fatal(err)
	}
	items, err := s.ListChangeHistory(ctx, wsKey, 10, "", "")
	if err != nil || len(items) != 2 {
		t.Fatalf("items = (%+v, %v), want 2", items, err)
	}

	// Simulate retention or Clear wiping change_history: marker must prevent re-import.
	if err := s.ClearChangeHistory(ctx, wsKey); err != nil {
		t.Fatal(err)
	}
	if err := s.ImportChangeHistoryAtomic(ctx, marker, wsKey, recs); err != nil {
		t.Fatal(err)
	}
	items, err = s.ListChangeHistory(ctx, wsKey, 10, "", "")
	if err != nil || len(items) != 0 {
		t.Fatalf("expected empty after marker-guarded re-import, got (%+v, %v)", items, err)
	}
}

func TestListChangeHistoryEscapesLikeWildcards(t *testing.T) {
	ctx := context.Background()
	s, err := Open(filepath.Join(t.TempDir(), "ngodingmcp.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() { _ = s.Close() }()

	const wsKey = "ws_escape_like"
	paths := []string{
		"a_b.go",
		"axb.go",
		"50%.txt",
		"500.txt",
		`dir\file.go`,
		"dirxfile.go",
	}
	t0 := time.Now().UTC().Truncate(time.Millisecond)
	for i, p := range paths {
		if _, err := s.InsertChangeHistory(ctx, ChangeHistoryRecord{
			WorkspaceKey: wsKey,
			TS:           t0.Add(time.Duration(i) * time.Second),
			Op:           "write",
			Path:         p,
			Diff:         "diff",
		}); err != nil {
			t.Fatalf("InsertChangeHistory(%q): %v", p, err)
		}
	}

	cases := []struct {
		filter string
		want   string
	}{
		{filter: "a_b", want: "a_b.go"},
		{filter: "50%", want: "50%.txt"},
		{filter: `dir\file`, want: `dir\file.go`},
	}
	for _, tc := range cases {
		items, err := s.ListChangeHistory(ctx, wsKey, 10, "", tc.filter)
		if err != nil {
			t.Fatalf("ListChangeHistory(%q): %v", tc.filter, err)
		}
		if len(items) != 1 || items[0].Path != tc.want {
			t.Fatalf("ListChangeHistory(%q) = %+v, want single item %q", tc.filter, items, tc.want)
		}
	}
}
