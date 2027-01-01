package app

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"ngodingmcp/internal/changehistory"
	"ngodingmcp/internal/store"
)

func TestLegacyChangeHistoryImportAndSnapshotFallback(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "ngodingmcp.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	wsRoot := filepath.Join(dir, "ws")
	wsKey := changehistory.WorkspaceKey(wsRoot)
	jsonlPath := filepath.Join(dir, wsKey+".jsonl")
	snapDir := filepath.Join(dir, "snaps")
	if err := os.MkdirAll(snapDir, 0o700); err != nil {
		t.Fatal(err)
	}

	t0 := time.Now().UTC().Truncate(time.Millisecond)
	entry := changehistory.Change{
		ID:          "chg-1",
		Seq:         1,
		Time:        t0,
		Op:          "edit",
		Source:      "mcp",
		Path:        "main.go",
		Added:       1,
		Removed:     1,
		Diff:        "-old\n+new",
		HasSnapshot: true,
	}
	raw, _ := json.Marshal(entry)
	if err := os.WriteFile(jsonlPath, append(raw, '\n'), 0o600); err != nil {
		t.Fatal(err)
	}
	// Legacy snapshot file saved under old ID chg-1.bak.
	if err := os.WriteFile(filepath.Join(snapDir, "chg-1.bak"), []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}

	importLegacyChangeHistory(db, wsKey, jsonlPath, nil)
	// Second run must be a no-op.
	importLegacyChangeHistory(db, wsKey, jsonlPath, nil)

	// Source JSONL file must remain intact.
	if _, err := os.Stat(jsonlPath); err != nil {
		t.Fatalf("expected legacy JSONL preserved: %v", err)
	}

	buf := changehistory.NewWithSink(newStoreChangeHistorySink(db, wsKey), wsKey, snapDir, 20)
	list := buf.List(10, "", "")
	if len(list) != 1 || list[0].Path != "main.go" || list[0].Diff != "" {
		t.Fatalf("unexpected list: %+v", list)
	}

	full, ok := buf.Get(list[0].ID)
	if !ok || full.Diff != "-old\n+new" {
		t.Fatalf("unexpected full change: (%+v, %v)", full, ok)
	}

	// Undo snapshot written before upgrade must still load via fallback.
	snap, ok := buf.LoadSnapshot(full.ID)
	if !ok || string(snap) != "old" {
		t.Fatalf("expected legacy snapshot fallback 'old', got (%q, %v)", string(snap), ok)
	}

	// New record must allocate seq=2 and write snapshot under globally unique ID.
	live := buf.RecordWithSnapshot(changehistory.Change{
		Op:   "edit",
		Path: "live.go",
		Diff: "+live",
	}, []byte("pre-live"))
	if live.Seq != 2 || live.ID != "chg-"+wsKey+"-2" || !live.HasSnapshot {
		t.Fatalf("unexpected live change: %+v", live)
	}
	liveSnap, ok := buf.LoadSnapshot(live.ID)
	if !ok || string(liveSnap) != "pre-live" {
		t.Fatalf("expected live snapshot 'pre-live', got (%q, %v)", string(liveSnap), ok)
	}

	// Completion marker must be recorded.
	done, err := db.HasImportMarker(ctx, legacyChangeHistoryMarker(wsKey))
	if err != nil || !done {
		t.Fatalf("HasImportMarker = (%v, %v), want (true, nil)", done, err)
	}
}

func TestLoadJSONLFileReturnsErrorOnOversizedLine(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "huge.jsonl")
	big := make([]byte, (2<<20)+1024)
	for i := range big {
		big[i] = 'x'
	}
	content := append([]byte(`{"op":"edit","path":"`+string(big)+`"}`), '\n')
	if err := os.WriteFile(p, content, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := changehistory.LoadJSONLFile(p); err == nil {
		t.Fatal("expected scanner error for line > 2 MiB, got nil")
	}
}
