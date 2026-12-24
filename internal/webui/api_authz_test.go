package webui

import (
	"encoding/json"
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
	ui.SetWorkspaces(&stubWorkspacesList{
		list: WorkspaceList{
			ActiveName:     "proj",
			ActiveRoot:     "/secret/host/path/proj",
			WorkspaceRoots: []string{"/secret/host/path"},
			Workspaces: []WorkspaceItem{
				{Name: "proj", Path: "/secret/host/path/proj", Active: true},
			},
			ActiveSessions: []ActiveSessionItem{
				{ShortID: "s1", Root: "/secret/host/path/proj"},
			},
		},
	})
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
	for _, tc := range []struct {
		method, path, body string
	}{
		{http.MethodPost, "/settings/reveal-token", ""},
		{http.MethodPost, "/settings/reveal-client-token", `{"label":"demo"}`},
		{http.MethodGet, "/settings", ""},
		{http.MethodPost, "/workspaces", `{"name":"x","path":"/tmp/x"}`},
		{http.MethodPut, "/workspaces/roots", `{"workspaceRoots":["/tmp"]}`},
		{http.MethodPost, "/workspaces/foo/activate", ""},
		{http.MethodDelete, "/workspaces/foo", ""},
		{http.MethodDelete, "/changes", ""},
	} {
		if got := call(writeOnly, tc.method, tc.path, tc.body); got != http.StatusForbidden {
			t.Fatalf("writeOnly %s %s = %d, want 403", tc.method, tc.path, got)
		}
	}

	// Read-only principal on GET /workspaces must have host paths redacted.
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/workspaces", nil)
	req = req.WithContext(auth.WithPrincipal(req.Context(), readOnly))
	api.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("readOnly GET /workspaces = %d, want 200", rec.Code)
	}
	var gotList WorkspaceList
	if err := json.Unmarshal(rec.Body.Bytes(), &gotList); err != nil {
		t.Fatalf("decode GET /workspaces: %v", err)
	}
	if gotList.ActiveRoot != "proj" {
		t.Fatalf("readOnly ActiveRoot = %q, want %q", gotList.ActiveRoot, "proj")
	}
	if len(gotList.WorkspaceRoots) != 0 {
		t.Fatalf("readOnly WorkspaceRoots = %v, want empty", gotList.WorkspaceRoots)
	}
	if len(gotList.Workspaces) != 1 || gotList.Workspaces[0].Path != "proj" {
		t.Fatalf("readOnly Workspaces = %+v, want path %q", gotList.Workspaces, "proj")
	}
	if len(gotList.ActiveSessions) != 1 || gotList.ActiveSessions[0].Root != "proj" {
		t.Fatalf("readOnly ActiveSessions = %+v, want root %q", gotList.ActiveSessions, "proj")
	}

	// Admin UI session still sees full host paths.
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/workspaces", nil)
	req = req.WithContext(auth.WithPrincipal(req.Context(), admin))
	api.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("admin GET /workspaces = %d, want 200", rec.Code)
	}
	gotList = WorkspaceList{}
	if err := json.Unmarshal(rec.Body.Bytes(), &gotList); err != nil {
		t.Fatalf("decode admin GET /workspaces: %v", err)
	}
	if gotList.ActiveRoot != "/secret/host/path/proj" || len(gotList.WorkspaceRoots) != 1 {
		t.Fatalf("admin GET /workspaces unexpectedly redacted: %+v", gotList)
	}
	if len(gotList.ActiveSessions) != 1 || gotList.ActiveSessions[0].Root != "/secret/host/path/proj" {
		t.Fatalf("admin ActiveSessions unexpectedly redacted: %+v", gotList.ActiveSessions)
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
