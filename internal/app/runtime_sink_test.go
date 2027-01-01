package app

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"ngodingmcp/internal/store"
)

func TestRuntimeSinksImportAndNoLegacyWrite(t *testing.T) {
	dir := t.TempDir()
	st, err := store.Open(filepath.Join(dir, store.DefaultDBFile))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()

	// Legacy updater.json import preserves source file and routes subsequent saves to SQLite.
	legacyUpd := filepath.Join(dir, "updater.json")
	if err := os.WriteFile(legacyUpd, []byte(`{"version":1,"etag":"\"v1\""}`), 0o600); err != nil {
		t.Fatalf("write legacy updater.json: %v", err)
	}
	importLegacyUpdaterState(st, legacyUpd, nil)
	if _, err := os.Stat(legacyUpd); err != nil {
		t.Fatalf("expected legacy updater.json preserved: %v", err)
	}
	uSink := &updaterStateSink{db: st}
	raw, ok, err := uSink.Load()
	if err != nil || !ok || string(raw) != `{"version":1,"etag":"\"v1\""}` {
		t.Fatalf("unexpected loaded updater state: ok=%v raw=%q err=%v", ok, string(raw), err)
	}
	if err := uSink.Save([]byte(`{"version":1,"etag":"\"v2\""}`)); err != nil {
		t.Fatalf("save updater state: %v", err)
	}
	raw, ok, err = uSink.Load()
	if err != nil || !ok || string(raw) != `{"version":1,"etag":"\"v2\""}` {
		t.Fatalf("unexpected updated updater state: ok=%v raw=%q err=%v", ok, string(raw), err)
	}

	// Legacy mcp-sessions.json import preserves source file and routes subsequent saves to SQLite.
	legacySess := filepath.Join(dir, "mcp-sessions.json")
	now := time.Now().UTC().Truncate(time.Second)
	if err := os.WriteFile(legacySess, []byte(`{"sess-1":{"root":"/tmp/p1","name":"p1","explicit":true,"lastSeen":"`+now.Format(time.RFC3339)+`"}}`), 0o600); err != nil {
		t.Fatalf("write legacy mcp-sessions.json: %v", err)
	}
	importLegacyMCPSessions(st, legacySess, nil)
	if _, err := os.Stat(legacySess); err != nil {
		t.Fatalf("expected legacy mcp-sessions.json preserved: %v", err)
	}
	reg := newSessionRegistry()
	reg.setStore(&mcpSessionSink{db: st})
	if err := reg.load(); err != nil {
		t.Fatalf("load session registry: %v", err)
	}
	reg.set("sess-2", "/tmp/p2", "p2", "", false)
	reg.mu.Lock()
	snap := reg.snapshotLocked()
	reg.mu.Unlock()
	if err := reg.writeSnapshot(snap); err != nil {
		t.Fatalf("write snapshot to sqlite: %v", err)
	}

	sSink := &mcpSessionSink{db: st}
	got, err := sSink.Load()
	if err != nil {
		t.Fatalf("reload sessions from sqlite: %v", err)
	}
	if len(got) != 2 || got["sess-1"].Root != "/tmp/p1" || got["sess-2"].Root != "/tmp/p2" {
		t.Fatalf("unexpected sqlite sessions: %+v", got)
	}
}
