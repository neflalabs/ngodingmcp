package webui

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"ngodingmcp/internal/auth"
	"ngodingmcp/internal/workspace"
)

func TestAPIAuthorizationScopesAndClientToken(t *testing.T) {
	ws, err := workspace.New(t.TempDir(), 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	authn := auth.New("admin-token-123456789012345678901234567890", "session")
	ui := New(ws, authn, "test")
	api := ui.API()

	call := func(p auth.Principal, method, path, body string) int {
		var r *http.Request
		if body != "" {
			r = httptest.NewRequest(method, path, strings.NewReader(body))
			r.Header.Set("Content-Type", "application/json")
		} else {
			r = httptest.NewRequest(method, path, nil)
		}
		r = r.WithContext(auth.WithPrincipal(r.Context(), p))
		rec := httptest.NewRecorder()
		api.ServeHTTP(rec, r)
		return rec.Code
	}

	readOnly := auth.ReadOnlyPrincipal("k1", "ro", "api_key")
	writeOnly := auth.Principal{
		ID:     "k2",
		Name:   "rw",
		Method: "api_key",
		Scopes: map[auth.Scope]bool{auth.ScopeRead: true, auth.ScopeWrite: true},
	}
	clientTok := auth.AdminPrincipal("tok-abc", "client", "client_token")
	admin := auth.AdminPrincipal("ui", "ui", "ui_session")

	// Read-only principal: allowed GET /info, forbidden on writes & admin routes.
	if got := call(readOnly, http.MethodGet, "/info", ""); got != http.StatusOK {
		t.Fatalf("readOnly GET /info = %d, want 200", got)
	}
	for _, tc := range []struct {
		method, path, body string
	}{
		{http.MethodPut, "/file", `{"path":"a.txt","content":"x"}`},
		{http.MethodGet, "/settings", ""},
		{http.MethodPost, "/settings/reveal-token", ""},
		{http.MethodPost, "/settings/reveal-client-token", `{"label":"demo"}`},
		{http.MethodPost, "/restart", ""},
		{http.MethodPost, "/processes/foo/stop", ""},
	} {
		if got := call(readOnly, tc.method, tc.path, tc.body); got != http.StatusForbidden {
			t.Fatalf("readOnly %s %s = %d, want 403", tc.method, tc.path, got)
		}
	}

	// Write principal: allowed PUT /file, forbidden on admin routes.
	if got := call(writeOnly, http.MethodPut, "/file", `{"path":"ok.txt","content":"x"}`); got != http.StatusOK {
		t.Fatalf("writeOnly PUT /file = %d, want 200", got)
	}
	if got := call(writeOnly, http.MethodPost, "/settings/reveal-token", ""); got != http.StatusForbidden {
		t.Fatalf("writeOnly POST /settings/reveal-token = %d, want 403", got)
	}
	if got := call(writeOnly, http.MethodPost, "/settings/reveal-client-token", `{"label":"demo"}`); got != http.StatusForbidden {
		t.Fatalf("writeOnly POST /settings/reveal-client-token = %d, want 403", got)
	}
	if got := call(writeOnly, http.MethodGet, "/settings", ""); got != http.StatusForbidden {
		t.Fatalf("writeOnly GET /settings = %d, want 403", got)
	}

	// Client token: always forbidden on /api/*.
	for _, tc := range []struct {
		method, path string
	}{
		{http.MethodGet, "/info"},
		{http.MethodGet, "/settings"},
		{http.MethodPost, "/settings/reveal-token"},
		{http.MethodPost, "/settings/reveal-client-token"},
	} {
		if got := call(clientTok, tc.method, tc.path, ""); got != http.StatusForbidden {
			t.Fatalf("client_token %s %s = %d, want 403", tc.method, tc.path, got)
		}
	}

	// Admin UI session: allowed on /info and /settings.
	if got := call(admin, http.MethodGet, "/info", ""); got != http.StatusOK {
		t.Fatalf("admin GET /info = %d, want 200", got)
	}
	if got := call(admin, http.MethodGet, "/settings", ""); got != http.StatusOK {
		t.Fatalf("admin GET /settings = %d, want 200", got)
	}
}
