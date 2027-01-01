package webui

import (
	"context"
	"encoding/csv"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"ngodingmcp/internal/store"
)

func TestDBAuditListAndCSV(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(filepath.Join(t.TempDir(), store.DefaultDBFile))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()

	base := time.Now().UTC().Add(-2 * time.Minute).Truncate(time.Millisecond)
	if err := st.InsertAuditEvent(ctx, store.AuditEventRecord{
		TS:          base,
		PrincipalID: "admin",
		AuthMethod:  "session",
		Workspace:   "proj-a",
		RootKey:     "rk-a",
		Tool:        "write_file",
		Path:        "a.go",
		Result:      "ok",
	}); err != nil {
		t.Fatalf("insert event 1: %v", err)
	}
	if err := st.InsertAuditEvent(ctx, store.AuditEventRecord{
		TS:          base.Add(time.Minute),
		PrincipalID: "admin",
		AuthMethod:  "api_key",
		Workspace:   "proj-b",
		RootKey:     "rk-b",
		Tool:        "delete_path",
		Path:        "b.go",
		Result:      "error",
		Error:       "permission denied",
	}); err != nil {
		t.Fatalf("insert event 2: %v", err)
	}

	ui := New(nil, nil, "test")
	ui.SetStore(st)
	mux := http.NewServeMux()
	ui.addStoreRoutes(mux)

	// JSON filter by workspace
	req := httptest.NewRequest(http.MethodGet, "/db/audit?workspace=proj-a", nil)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	var payload struct {
		Events []store.AuditEventRecord `json:"events"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
		t.Fatalf("decode json: %v", err)
	}
	if len(payload.Events) != 1 || payload.Events[0].Tool != "write_file" {
		t.Fatalf("unexpected filtered events: %+v", payload.Events)
	}

	// CSV export
	reqCSV := httptest.NewRequest(http.MethodGet, "/db/audit?format=csv", nil)
	recCSV := httptest.NewRecorder()
	mux.ServeHTTP(recCSV, reqCSV)
	if recCSV.Code != http.StatusOK {
		t.Fatalf("expected 200 for csv, got %d", recCSV.Code)
	}
	if ct := recCSV.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/csv") {
		t.Fatalf("unexpected content-type: %q", ct)
	}
	rows, err := csv.NewReader(recCSV.Body).ReadAll()
	if err != nil {
		t.Fatalf("read csv: %v", err)
	}
	if len(rows) != 3 { // header + 2 rows
		t.Fatalf("expected 3 csv rows, got %d", len(rows))
	}
	if rows[0][0] != "ts" || rows[1][6] != "delete_path" {
		t.Fatalf("unexpected csv content: %+v", rows)
	}
}

func TestDBBackupDownloadAndRestore(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(filepath.Join(t.TempDir(), store.DefaultDBFile))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()

	if err := st.InsertAuditEvent(ctx, store.AuditEventRecord{
		TS:        time.Now().UTC(),
		Workspace: "backup-ws",
		Tool:      "edit_file",
		Result:    "ok",
	}); err != nil {
		t.Fatalf("insert event: %v", err)
	}

	ui := New(nil, nil, "test")
	ui.SetStore(st)
	mux := http.NewServeMux()
	ui.addStoreRoutes(mux)

	req := httptest.NewRequest(http.MethodGet, "/db/backup", nil)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	if cd := rec.Header().Get("Content-Disposition"); !strings.Contains(cd, "ngodingmcp-backup-") {
		t.Fatalf("unexpected content-disposition: %q", cd)
	}

	restoredPath := filepath.Join(t.TempDir(), store.DefaultDBFile)
	if err := os.WriteFile(restoredPath, rec.Body.Bytes(), 0o600); err != nil {
		t.Fatalf("write restored db: %v", err)
	}
	restored, err := store.Open(restoredPath)
	if err != nil {
		t.Fatalf("open restored db: %v", err)
	}
	defer restored.Close()

	events, err := restored.ListAuditEvents(ctx, store.AuditFilter{Workspace: "backup-ws"})
	if err != nil {
		t.Fatalf("list restored events: %v", err)
	}
	if len(events) != 1 || events[0].Tool != "edit_file" {
		t.Fatalf("unexpected restored events: %+v", events)
	}
}
