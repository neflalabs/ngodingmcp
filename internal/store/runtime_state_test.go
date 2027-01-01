package store

import (
	"context"
	"path/filepath"
	"testing"
	"time"
)

func TestUpdaterStateCRUDAndIdempotentImport(t *testing.T) {
	ctx := context.Background()
	st, err := Open(filepath.Join(t.TempDir(), DefaultDBFile))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()

	if _, ok, err := st.GetUpdaterState(ctx); err != nil || ok {
		t.Fatalf("expected empty updater_state, got ok=%v err=%v", ok, err)
	}

	const legacy = `{"version":1,"etag":"\"abc\""}`
	if err := st.ImportUpdaterStateAtomic(ctx, "legacy_updater_json", legacy); err != nil {
		t.Fatalf("import updater_state: %v", err)
	}
	// Second import must be a no-op.
	if err := st.ImportUpdaterStateAtomic(ctx, "legacy_updater_json", `{"version":1,"etag":"\"other\""}`); err != nil {
		t.Fatalf("re-import updater_state: %v", err)
	}
	got, ok, err := st.GetUpdaterState(ctx)
	if err != nil || !ok || got != legacy {
		t.Fatalf("unexpected updater_state: ok=%v got=%q err=%v", ok, got, err)
	}

	const updated = `{"version":1,"etag":"\"xyz\""}`
	if err := st.SaveUpdaterState(ctx, updated); err != nil {
		t.Fatalf("save updater_state: %v", err)
	}
	got, ok, err = st.GetUpdaterState(ctx)
	if err != nil || !ok || got != updated {
		t.Fatalf("unexpected updated updater_state: ok=%v got=%q err=%v", ok, got, err)
	}
}

func TestMCPSessionsCRUDImportAndExpiry(t *testing.T) {
	ctx := context.Background()
	st, err := Open(filepath.Join(t.TempDir(), DefaultDBFile))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()

	now := time.Now().UTC().Truncate(time.Millisecond)
	oldTS := now.Add(-3 * time.Hour)
	recs := []MCPSessionRecord{
		{SessionID: "s-old", Root: "/tmp/a", Name: "a", Label: "client1", Explicit: true, LastSeen: oldTS},
		{SessionID: "s-new", Root: "/tmp/b", Name: "b", Label: "client2", Explicit: false, LastSeen: now},
	}
	if err := st.ImportMCPSessionsAtomic(ctx, "legacy_mcp_sessions_json", recs); err != nil {
		t.Fatalf("import mcp_sessions: %v", err)
	}
	// Second import must be a no-op.
	if err := st.ImportMCPSessionsAtomic(ctx, "legacy_mcp_sessions_json", nil); err != nil {
		t.Fatalf("re-import mcp_sessions: %v", err)
	}
	listed, err := st.ListMCPSessions(ctx)
	if err != nil || len(listed) != 2 {
		t.Fatalf("expected 2 mcp_sessions, got len=%d err=%v", len(listed), err)
	}

	deleted, err := st.DeleteExpiredMCPSessions(ctx, now.Add(-2*time.Hour))
	if err != nil || deleted != 1 {
		t.Fatalf("expected 1 deleted session, got deleted=%d err=%v", deleted, err)
	}
	listed, err = st.ListMCPSessions(ctx)
	if err != nil || len(listed) != 1 || listed[0].SessionID != "s-new" {
		t.Fatalf("unexpected remaining sessions: %+v err=%v", listed, err)
	}

	if err := st.ReplaceMCPSessionsAtomic(ctx, []MCPSessionRecord{
		{SessionID: "s-rep", Root: "/tmp/c", LastSeen: now},
	}); err != nil {
		t.Fatalf("replace mcp_sessions: %v", err)
	}
	listed, err = st.ListMCPSessions(ctx)
	if err != nil || len(listed) != 1 || listed[0].SessionID != "s-rep" {
		t.Fatalf("unexpected replaced sessions: %+v err=%v", listed, err)
	}
}
