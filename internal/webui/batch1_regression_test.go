package webui

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"ngodingmcp/internal/auth"
	"ngodingmcp/internal/workspace"
)

func TestBatch1ProcessEndpointsNoPanicWhenDisabled(t *testing.T) {
	ws, err := workspace.New(t.TempDir(), 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	ui := New(ws, auth.New("tok", "session"), "test")

	cases := []struct {
		name    string
		method  string
		path    string
		handler func(http.ResponseWriter, *http.Request)
		param   string
	}{
		{"stop", http.MethodPost, "/api/processes/foo/stop", ui.handleStopProcess, "foo"},
		{"logs", http.MethodGet, "/api/processes/foo/logs", ui.handleProcessLogs, "foo"},
		{"restart", http.MethodPost, "/api/processes/foo/restart", ui.handleRestartProcess, "foo"},
		{"stop-all", http.MethodPost, "/api/processes/stop-all", ui.handleStopAllProcesses, ""},
		{"remove", http.MethodDelete, "/api/processes/foo", ui.handleRemoveProcess, "foo"},
		{"clear-exited", http.MethodPost, "/api/processes/clear-exited", ui.handleClearExitedProcesses, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(tc.method, tc.path, nil)
			if tc.param != "" {
				req.SetPathValue("name", tc.param)
			}
			rec := httptest.NewRecorder()
			tc.handler(rec, req)
			if rec.Code != http.StatusNotImplemented {
				t.Fatalf("status = %d, want %d; body=%s", rec.Code, http.StatusNotImplemented, rec.Body.String())
			}
		})
	}
}

func TestBatch1LoginSubmitTrustedProxyForSecureCookie(t *testing.T) {
	ws, err := workspace.New(t.TempDir(), 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	authn := auth.New("secret-tok", "session")
	pwHash, err := auth.HashPassword("secret-tok")
	if err != nil {
		t.Fatal(err)
	}
	authn.SetAdminPasswordHash(pwHash)
	ui := New(ws, authn, "test")
	if err := ui.SetTrustedProxies([]string{"10.0.0.1/32"}); err != nil {
		t.Fatal(err)
	}

	post := func(remoteAddr string) bool {
		body := url.Values{"token": {"secret-tok"}}.Encode()
		req := httptest.NewRequest(http.MethodPost, "/login", strings.NewReader(body))
		req.RemoteAddr = remoteAddr
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("X-Forwarded-Proto", "https")
		rec := httptest.NewRecorder()
		ui.LoginSubmit(rec, req)
		for _, c := range rec.Result().Cookies() {
			if c.Name == "session" {
				return c.Secure
			}
		}
		t.Fatalf("missing session cookie for %s (status=%d)", remoteAddr, rec.Code)
		return false
	}

	if post("203.0.113.9:5555") {
		t.Fatal("untrusted peer with X-Forwarded-Proto: https must NOT set Secure cookie")
	}
	if !post("10.0.0.1:5555") {
		t.Fatal("trusted proxy with X-Forwarded-Proto: https MUST set Secure cookie")
	}
}
