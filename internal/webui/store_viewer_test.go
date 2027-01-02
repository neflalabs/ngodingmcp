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

	"ngodingmcp/internal/auth"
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

	// Invalid since timestamp must be rejected with 400.
	badSinceReq := httptest.NewRequest(http.MethodGet, "/db/audit?since=not-a-timestamp", nil)
	badSinceRec := httptest.NewRecorder()
	mux.ServeHTTP(badSinceRec, badSinceReq)
	if badSinceRec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for invalid since, got %d: %s", badSinceRec.Code, badSinceRec.Body.String())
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
	if cc := recCSV.Header().Get("Cache-Control"); cc != "no-store" {
		t.Fatalf("expected Cache-Control: no-store, got %q", cc)
	}
	if nosniff := recCSV.Header().Get("X-Content-Type-Options"); nosniff != "nosniff" {
		t.Fatalf("expected X-Content-Type-Options: nosniff, got %q", nosniff)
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
	admin := auth.Principal{
		ID:     "admin-ui",
		Method: "ui_session",
		Scopes: map[auth.Scope]bool{auth.ScopeAdmin: true},
	}
	req = req.WithContext(auth.WithPrincipal(req.Context(), admin))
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

func TestDBRoutesRequireAdminScope(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), store.DefaultDBFile))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()

	ui := New(nil, nil, "test")
	ui.SetStore(st)
	handler := ui.API()

	for _, path := range []string{"/db/audit", "/db/backup"} {
		if got := apiScope(httptest.NewRequest(http.MethodGet, path, nil)); got != auth.ScopeAdmin {
			t.Fatalf("apiScope(%s) = %q, want %q", path, got, auth.ScopeAdmin)
		}

		// Read/Write API key without ScopeAdmin must be rejected.
		readOnly := auth.Principal{
			ID:     "key-ro",
			Method: "api_key",
			Scopes: map[auth.Scope]bool{auth.ScopeRead: true, auth.ScopeWrite: true},
		}
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req = req.WithContext(auth.WithPrincipal(req.Context(), readOnly))
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("non-admin GET %s = %d, want 403: %s", path, rec.Code, rec.Body.String())
		}

		// Admin principal via ui_session must be allowed.
		admin := auth.Principal{
			ID:     "admin-ui",
			Method: "ui_session",
			Scopes: map[auth.Scope]bool{auth.ScopeAdmin: true},
		}
		reqOK := httptest.NewRequest(http.MethodGet, path, nil)
		reqOK = reqOK.WithContext(auth.WithPrincipal(reqOK.Context(), admin))
		recOK := httptest.NewRecorder()
		handler.ServeHTTP(recOK, reqOK)
		if recOK.Code != http.StatusOK {
			t.Fatalf("admin GET %s = %d, want 200: %s", path, recOK.Code, recOK.Body.String())
		}
	}

	// /db/backup must reject admin API keys (requires ui_session) and cross-origin requests.
	apiAdmin := auth.Principal{
		ID:     "key-admin",
		Method: "api_key",
		Scopes: map[auth.Scope]bool{auth.ScopeAdmin: true},
	}
	apiReq := httptest.NewRequest(http.MethodGet, "/db/backup", nil)
	apiReq = apiReq.WithContext(auth.WithPrincipal(apiReq.Context(), apiAdmin))
	apiRec := httptest.NewRecorder()
	handler.ServeHTTP(apiRec, apiReq)
	if apiRec.Code != http.StatusForbidden {
		t.Fatalf("api_key admin GET /db/backup = %d, want 403: %s", apiRec.Code, apiRec.Body.String())
	}

	uiAdmin := auth.Principal{
		ID:     "admin-ui",
		Method: "ui_session",
		Scopes: map[auth.Scope]bool{auth.ScopeAdmin: true},
	}
	crossReq := httptest.NewRequest(http.MethodGet, "http://localhost:8080/db/backup", nil)
	crossReq.Header.Set("Origin", "https://evil.example")
	crossReq = crossReq.WithContext(auth.WithPrincipal(crossReq.Context(), uiAdmin))
	crossRec := httptest.NewRecorder()
	handler.ServeHTTP(crossRec, crossReq)
	if crossRec.Code != http.StatusForbidden {
		t.Fatalf("cross-origin GET /db/backup = %d, want 403: %s", crossRec.Code, crossRec.Body.String())
	}
}
