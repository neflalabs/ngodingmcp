package webui

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"ngodingmcp/internal/auth"
	"ngodingmcp/internal/buildinfo"
	"ngodingmcp/internal/updater"
)

func TestUpdateEndpointsAuthzAndStatus(t *testing.T) {
	ui := newTestUI(t)
	ui.SetUpdater(updater.New(updater.Options{
		CurrentInfo: func() buildinfo.Info { return buildinfo.Info{Base: "v2026.12.25-dev", Commit: "abc1234", Dirty: true} },
		InUnit:      func() bool { return false },
	}))
	api := ui.API()

	// Admin principal can read update status.
	req := httptest.NewRequest(http.MethodGet, "/update/status", nil)
	req = req.WithContext(auth.WithPrincipal(req.Context(), auth.Principal{
		Method: "session",
		Scopes: map[auth.Scope]bool{auth.ScopeAdmin: true, auth.ScopeRead: true, auth.ScopeWrite: true},
	}))
	rec := httptest.NewRecorder()
	api.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /update/status (admin) = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), `"isDevBuild":true`) {
		t.Fatalf("expected isDevBuild:true, got %s", rec.Body.String())
	}

	// Non-admin principal gets 403 on status, apply, and backup endpoints.
	for _, tc := range []struct {
		method string
		path   string
	}{
		{http.MethodGet, "/update/status"},
		{http.MethodPost, "/update/check"},
		{http.MethodPost, "/update/apply"},
		{http.MethodPut, "/update/config"},
		{http.MethodGet, "/update/backups"},
		{http.MethodPost, "/update/rollback"},
		{http.MethodDelete, "/update/backups/ngodingmcp.v1.1.nfla.prev"},
		{http.MethodPost, "/update/backups/prune"},
	} {
		r := httptest.NewRequest(tc.method, tc.path, nil)
		r = r.WithContext(auth.WithPrincipal(r.Context(), auth.Principal{
			Method: "api_key",
			Scopes: map[auth.Scope]bool{auth.ScopeRead: true, auth.ScopeWrite: true},
		}))
		w := httptest.NewRecorder()
		api.ServeHTTP(w, r)
		if w.Code != http.StatusForbidden {
			t.Errorf("%s %s (non-admin) = %d, want 403", tc.method, tc.path, w.Code)
		}
	}

	// Client token is rejected across /api/*.
	rc := httptest.NewRequest(http.MethodGet, "/update/status", nil)
	rc = rc.WithContext(auth.WithPrincipal(rc.Context(), auth.Principal{
		Method: "client_token",
		Scopes: map[auth.Scope]bool{auth.ScopeAdmin: true},
	}))
	wc := httptest.NewRecorder()
	api.ServeHTTP(wc, rc)
	if wc.Code != http.StatusForbidden {
		t.Fatalf("GET /update/status (client_token) = %d, want 403", wc.Code)
	}
}

func TestUpdateBackupsListDeleteAndPrune(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "ngodingmcp")
	if err := os.WriteFile(target, []byte("current"), 0o755); err != nil {
		t.Fatal(err)
	}
	names := []string{
		"ngodingmcp.v2026.12.1.1700000001.nfla.prev",
		"ngodingmcp.v2026.12.2.1700000002.nfla.prev",
		"ngodingmcp.v2026.12.3.1700000003.nfla.prev",
		"ngodingmcp.v2026.12.4.1700000004.nfla.prev",
	}
	for _, n := range names {
		if err := os.WriteFile(filepath.Join(dir, n), []byte(n), 0o755); err != nil {
			t.Fatal(err)
		}
	}

	ui := newTestUI(t)
	ui.SetUpdater(updater.New(updater.Options{
		CurrentInfo: func() buildinfo.Info { return buildinfo.Info{Base: "v2026.12.5"} },
		ResolveExe:  func() (string, error) { return target, nil },
		InUnit:      func() bool { return false },
	}))
	api := ui.API()
	admin := auth.Principal{
		Method: "session",
		Scopes: map[auth.Scope]bool{auth.ScopeAdmin: true, auth.ScopeRead: true, auth.ScopeWrite: true},
	}

	// List
	req := httptest.NewRequest(http.MethodGet, "/update/backups", nil)
	req = req.WithContext(auth.WithPrincipal(req.Context(), admin))
	rec := httptest.NewRecorder()
	api.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /update/backups = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	var listResp struct {
		Backups  []updater.BackupEntry `json:"backups"`
		KeepLast int                   `json:"keepLast"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &listResp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(listResp.Backups) != 4 || listResp.KeepLast != updater.DefaultBackupKeepLast {
		t.Fatalf("unexpected list response: %+v", listResp)
	}

	// Reject malformed JSON and wrong Content-Type before pruning anything.
	bad := httptest.NewRequest(http.MethodPost, "/update/backups/prune", strings.NewReader(`{"keepLast":"bad"}`))
	bad.Header.Set("Content-Type", "application/json")
	bad = bad.WithContext(auth.WithPrincipal(bad.Context(), admin))
	bw := httptest.NewRecorder()
	api.ServeHTTP(bw, bad)
	if bw.Code != http.StatusBadRequest {
		t.Fatalf("POST malformed /update/backups/prune = %d, want 400: %s", bw.Code, bw.Body.String())
	}
	wrongCT := httptest.NewRequest(http.MethodPost, "/update/backups/prune", strings.NewReader(`{}`))
	wrongCT.Header.Set("Content-Type", "text/plain")
	wrongCT = wrongCT.WithContext(auth.WithPrincipal(wrongCT.Context(), admin))
	wcw := httptest.NewRecorder()
	api.ServeHTTP(wcw, wrongCT)
	if wcw.Code != http.StatusUnsupportedMediaType {
		t.Fatalf("POST wrong Content-Type /update/backups/prune = %d, want 415: %s", wcw.Code, wcw.Body.String())
	}

	// Prune default (3)
	pr := httptest.NewRequest(http.MethodPost, "/update/backups/prune", strings.NewReader(`{}`))
	pr.Header.Set("Content-Type", "application/json")
	pr = pr.WithContext(auth.WithPrincipal(pr.Context(), admin))
	pw := httptest.NewRecorder()
	api.ServeHTTP(pw, pr)
	if pw.Code != http.StatusOK {
		t.Fatalf("POST /update/backups/prune = %d, want 200: %s", pw.Code, pw.Body.String())
	}
	var pruneResp updater.PruneResult
	if err := json.Unmarshal(pw.Body.Bytes(), &pruneResp); err != nil {
		t.Fatalf("decode prune: %v", err)
	}
	if len(pruneResp.Removed) != 1 || pruneResp.Remaining != 3 {
		t.Fatalf("unexpected pruneResp: %+v", pruneResp)
	}

	// Delete one
	dr := httptest.NewRequest(http.MethodDelete, "/update/backups/"+names[3], nil)
	dr = dr.WithContext(auth.WithPrincipal(dr.Context(), admin))
	dw := httptest.NewRecorder()
	api.ServeHTTP(dw, dr)
	if dw.Code != http.StatusOK {
		t.Fatalf("DELETE /update/backups/%s = %d, want 200: %s", names[3], dw.Code, dw.Body.String())
	}
}
