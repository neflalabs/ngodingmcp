package app

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"ngodingmcp/internal/audit"
	"ngodingmcp/internal/handoff"
	"ngodingmcp/internal/store"
)

func TestLegacyAuditImportIdempotentAndLastActivity(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "ngodingmcp.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	basePath := filepath.Join(dir, "audit.jsonl")
	root := filepath.Join(dir, "ws")
	rootKey := handoff.KeyForRoot(root)
	t0 := time.Now().UTC().Truncate(time.Millisecond)

	writeLine := func(path string, e audit.Entry) {
		b, _ := json.Marshal(e)
		if err := os.WriteFile(path, append(b, '\n'), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	writeLine(basePath+".3", audit.Entry{TS: t0, RootKey: rootKey, Tool: "write_file", Path: "oldest.go", Result: "ok", PrincipalID: "p3"})
	writeLine(basePath+".2", audit.Entry{TS: t0.Add(time.Second), RootKey: rootKey, Tool: "edit_file", Path: "mid.go", Result: "ok", PrincipalID: "p2"})
	writeLine(basePath+".1", audit.Entry{TS: t0.Add(2 * time.Second), RootKey: rootKey, Tool: "replace_text", Path: "newer.go", Result: "ok", PrincipalID: "p1"})
	writeLine(basePath, audit.Entry{TS: t0.Add(3 * time.Second), RootKey: rootKey, Tool: "read_file", Path: "ignored.go", Result: "ok"})

	importLegacyAudit(db, basePath, nil)
	// Running a second time must be a no-op (idempotent).
	importLegacyAudit(db, basePath, nil)

	// Source files must remain intact for safe downgrade.
	for _, p := range []string{basePath, basePath + ".1", basePath + ".2", basePath + ".3"} {
		if _, err := os.Stat(p); err != nil {
			t.Fatalf("expected legacy file preserved %s: %v", p, err)
		}
	}

	logger := audit.NewWithSink(newStoreAuditSink(db))
	act := handoff.LastActivityFromLogger(ctx, logger, root)
	if act == nil || act.Target != "newer.go" || act.Tool != "replace_text" {
		t.Fatalf("unexpected LastActivity after import: %+v", act)
	}

	// Synchronous write must immediately supersede imported rows.
	if err := logger.Record(audit.Entry{
		TS:          t0.Add(5 * time.Second),
		RootKey:     rootKey,
		Tool:        "edit_file",
		Path:        "live.go",
		Result:      "ok",
		PrincipalID: "live-client",
	}); err != nil {
		t.Fatal(err)
	}
	act = handoff.LastActivityFromLogger(ctx, logger, root)
	if act == nil || act.Target != "live.go" || act.FromClient != "live-client" {
		t.Fatalf("unexpected LastActivity after live write: %+v", act)
	}
}
