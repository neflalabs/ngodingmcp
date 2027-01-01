package store

import (
	"context"
	"path/filepath"
	"testing"
	"time"
)

func TestAuditEventsInsertAndLatestMutating(t *testing.T) {
	ctx := context.Background()
	s, err := Open(filepath.Join(t.TempDir(), "ngodingmcp.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	has, err := s.HasAnyAuditEvents(ctx)
	if err != nil || has {
		t.Fatalf("HasAnyAuditEvents = (%v, %v), want (false, nil)", has, err)
	}

	t0 := time.Now().UTC().Truncate(time.Millisecond)
	if err := s.InsertAuditEventsBatch(ctx, []AuditEventRecord{
		{TS: t0, RootKey: "rootA", Tool: "write_file", Path: "a.go", Result: "ok", PrincipalID: "p1"},
		{TS: t0.Add(time.Second), RootKey: "rootA", Tool: "read_file", Path: "b.go", Result: "ok"},
		{TS: t0.Add(2 * time.Second), RootKey: "rootA", Tool: "edit_file", Path: "c.go", DryRun: true, Result: "ok"},
		{TS: t0.Add(3 * time.Second), RootKey: "rootB", Tool: "edit_file", Path: "d.go", Result: "ok"},
	}); err != nil {
		t.Fatal(err)
	}

	has, err = s.HasAnyAuditEvents(ctx)
	if err != nil || !has {
		t.Fatalf("HasAnyAuditEvents = (%v, %v), want (true, nil)", has, err)
	}

	got, err := s.LatestMutatingAuditEvent(ctx, "rootA", []string{"write_file", "edit_file"})
	if err != nil {
		t.Fatal(err)
	}
	if got == nil || got.Path != "a.go" || got.Tool != "write_file" {
		t.Fatalf("unexpected latest mutating event: %+v", got)
	}

	// Synchronous insert must be immediately visible.
	if err := s.InsertAuditEvent(ctx, AuditEventRecord{
		TS: t0.Add(4 * time.Second), RootKey: "rootA", Tool: "edit_file", Path: "latest.go", Result: "ok", PrincipalID: "p2",
	}); err != nil {
		t.Fatal(err)
	}
	got, err = s.LatestMutatingAuditEvent(ctx, "rootA", []string{"write_file", "edit_file"})
	if err != nil {
		t.Fatal(err)
	}
	if got == nil || got.Path != "latest.go" || got.PrincipalID != "p2" {
		t.Fatalf("expected latest.go, got %+v", got)
	}
}
