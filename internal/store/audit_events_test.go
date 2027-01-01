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

func TestImportAuditEventsAtomicMarkerAndRedaction(t *testing.T) {
	ctx := context.Background()
	s, err := Open(filepath.Join(t.TempDir(), "ngodingmcp.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	t0 := time.Now().UTC().Truncate(time.Millisecond)
	const marker = "legacy_audit_jsonl"
	done, err := s.HasImportMarker(ctx, marker)
	if err != nil || done {
		t.Fatalf("HasImportMarker = (%v, %v), want (false, nil)", done, err)
	}

	recs := []AuditEventRecord{
		{
			TS:      t0,
			RootKey: "r1",
			Tool:    "edit_file",
			Path:    "https://example.com/cb?token=secret123&ok=1",
			Result:  "err",
			Error:   "auth failed Bearer eyJhbGciOi.abc key=ngm_1234567890abcdef",
		},
	}
	if err := s.ImportAuditEventsAtomic(ctx, marker, recs); err != nil {
		t.Fatal(err)
	}
	done, err = s.HasImportMarker(ctx, marker)
	if err != nil || !done {
		t.Fatalf("HasImportMarker = (%v, %v), want (true, nil)", done, err)
	}

	got, err := s.LatestMutatingAuditEvent(ctx, "r1", []string{"edit_file"})
	if err != nil || got == nil {
		t.Fatalf("LatestMutatingAuditEvent = (%+v, %v)", got, err)
	}
	if got.Path != "https://example.com/cb?token=[REDACTED]&ok=1" {
		t.Fatalf("unredacted Path: %q", got.Path)
	}
	if got.Error != "auth failed Bearer [REDACTED] key=[REDACTED]" {
		t.Fatalf("unredacted Error: %q", got.Error)
	}

	// Simulate retention emptying audit_events: marker must prevent re-import.
	if _, err := s.writeDB.ExecContext(ctx, "DELETE FROM audit_events"); err != nil {
		t.Fatal(err)
	}
	if err := s.ImportAuditEventsAtomic(ctx, marker, recs); err != nil {
		t.Fatal(err)
	}
	has, err := s.HasAnyAuditEvents(ctx)
	if err != nil || has {
		t.Fatalf("expected table to stay empty after marker-guarded re-import, got (%v, %v)", has, err)
	}
}
