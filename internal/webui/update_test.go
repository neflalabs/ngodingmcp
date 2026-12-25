package webui

import (
	"net/http"
	"net/http/httptest"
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

	// Non-admin principal gets 403 on both status and apply.
	for _, tc := range []struct {
		method string
		path   string
	}{
		{http.MethodGet, "/update/status"},
		{http.MethodPost, "/update/check"},
		{http.MethodPost, "/update/apply"},
		{http.MethodPut, "/update/config"},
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
