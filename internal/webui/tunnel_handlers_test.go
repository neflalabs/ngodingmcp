package webui

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"ngodingmcp/internal/auth"
	"ngodingmcp/internal/config"
	"ngodingmcp/internal/tunnel"
	"ngodingmcp/internal/workspace"
)

type fakeTunnel struct {
	status   tunnel.Status
	warnings []string
	startErr error
	stopErr  error
	starts   int
	stops    int
}

func (f *fakeTunnel) Status() tunnel.Status { return f.status }
func (f *fakeTunnel) Warnings() []string    { return f.warnings }
func (f *fakeTunnel) Start() (tunnel.Status, error) {
	f.starts++
	if f.startErr != nil {
		return f.status, f.startErr
	}
	now := time.Now().UTC()
	f.status.State = tunnel.StateRunning
	f.status.URL = "https://demo-tunnel.trycloudflare.com"
	f.status.MCPURL = f.status.URL + "/mcp"
	f.status.StartedAt = &now
	return f.status, nil
}
func (f *fakeTunnel) Stop() error {
	f.stops++
	if f.stopErr != nil {
		return f.stopErr
	}
	f.status.State = tunnel.StateStopped
	f.status.URL = ""
	f.status.MCPURL = ""
	f.status.StartedAt = nil
	return nil
}
func (f *fakeTunnel) DownloadBinary(ctx context.Context) (tunnel.Status, error) {
	f.status.Available = true
	f.status.Source = "managed"
	f.status.ManagedVersion = tunnel.PinnedVersion
	f.status.BinaryPath = "/tmp/ngodingmcp/bin/cloudflared"
	return f.status, nil
}
func (f *fakeTunnel) DeleteBinary() (tunnel.Status, error) {
	if f.status.State == tunnel.StateRunning || f.status.State == tunnel.StateStarting {
		return f.status, tunnel.ErrAlreadyRunning
	}
	if f.status.Source != "managed" {
		return f.status, tunnel.ErrNotManaged
	}
	f.status.Available = false
	f.status.Source = ""
	f.status.ManagedVersion = ""
	f.status.BinaryPath = ""
	return f.status, nil
}
func (f *fakeTunnel) CheckLatest(ctx context.Context) (tunnel.Status, error) {
	f.status.LatestCheck = &tunnel.ReleaseInfo{
		Version:   "2027.1.0",
		AssetName: "cloudflared-linux-amd64",
		Source:    "github",
		CheckedAt: time.Now().UTC(),
	}
	return f.status, nil
}

func newTunnelTestUI(t *testing.T, ft TunnelController, onboarding bool) (*UI, http.Handler) {
	t.Helper()
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	onboarded := !onboarding
	if err := config.Save(config.Config{
		Token:     "secret-token-for-tunnel-test",
		Onboarded: &onboarded,
	}); err != nil {
		t.Fatalf("config.Save: %v", err)
	}
	ws, err := workspace.New(t.TempDir(), 1<<20)
	if err != nil {
		t.Fatalf("workspace.New: %v", err)
	}
	a := auth.New("secret-token-for-tunnel-test", "session")
	u := New(ws, a, "test")
	u.SetTunnel(ft)
	return u, u.API()
}

func withPrincipal(r *http.Request, method string, scopes ...auth.Scope) *http.Request {
	scopeMap := make(map[auth.Scope]bool, len(scopes))
	for _, s := range scopes {
		scopeMap[s] = true
	}
	return r.WithContext(auth.WithPrincipal(r.Context(), auth.Principal{
		Method: method,
		Scopes: scopeMap,
	}))
}

func TestTunnelEndpointsRequireUISessionAndSameOrigin(t *testing.T) {
	ft := &fakeTunnel{status: tunnel.Status{Available: true, State: tunnel.StateStopped}}
	_, api := newTunnelTestUI(t, ft, false)

	cases := []struct {
		name   string
		method string
		path   string
		pMeth  string
		scopes []auth.Scope
		origin string
		want   int
	}{
		{"get api_key rejected", http.MethodGet, "/tunnel", "api_key", []auth.Scope{auth.ScopeAdmin}, "http://example.com", http.StatusForbidden},
		{"get read scope rejected", http.MethodGet, "/tunnel", "ui_session", []auth.Scope{auth.ScopeRead}, "http://example.com", http.StatusForbidden},
		{"get cross-origin rejected", http.MethodGet, "/tunnel", "ui_session", []auth.Scope{auth.ScopeAdmin}, "https://evil.example", http.StatusForbidden},
		{"get ui_session allowed", http.MethodGet, "/tunnel", "ui_session", []auth.Scope{auth.ScopeAdmin}, "http://example.com", http.StatusOK},
		{"start api_key rejected", http.MethodPost, "/tunnel/start", "api_key", []auth.Scope{auth.ScopeAdmin}, "http://example.com", http.StatusForbidden},
		{"start cross-origin rejected", http.MethodPost, "/tunnel/start", "ui_session", []auth.Scope{auth.ScopeAdmin}, "https://evil.example", http.StatusForbidden},
		{"stop api_key rejected", http.MethodPost, "/tunnel/stop", "api_key", []auth.Scope{auth.ScopeAdmin}, "http://example.com", http.StatusForbidden},
		{"stop cross-origin rejected", http.MethodPost, "/tunnel/stop", "ui_session", []auth.Scope{auth.ScopeAdmin}, "https://evil.example", http.StatusForbidden},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(tc.method, tc.path, nil)
			req.Host = "example.com"
			if tc.origin != "" {
				req.Header.Set("Origin", tc.origin)
			}
			req = withPrincipal(req, tc.pMeth, tc.scopes...)
			rec := httptest.NewRecorder()
			api.ServeHTTP(rec, req)
			if rec.Code != tc.want {
				t.Fatalf("got status %d, want %d (body: %s)", rec.Code, tc.want, rec.Body.String())
			}
		})
	}
}

func TestTunnelStartStopFlowAndWarnings(t *testing.T) {
	ft := &fakeTunnel{
		status:   tunnel.Status{Available: true, BinaryPath: "/usr/bin/cloudflared", State: tunnel.StateStopped},
		warnings: []string{"AllowSensitive is enabled"},
	}
	_, api := newTunnelTestUI(t, ft, false)

	// Start (ignores arbitrary request body params).
	startReq := httptest.NewRequest(http.MethodPost, "/tunnel/start", strings.NewReader(`{"url":"https://evil.example","args":["--bad"]}`))
	startReq.Host = "example.com"
	startReq.Header.Set("Origin", "http://example.com")
	startReq = withPrincipal(startReq, "ui_session", auth.ScopeAdmin)
	startRec := httptest.NewRecorder()
	api.ServeHTTP(startRec, startReq)
	if startRec.Code != http.StatusOK {
		t.Fatalf("start status = %d, body = %s", startRec.Code, startRec.Body.String())
	}
	var st tunnel.Status
	if err := json.Unmarshal(startRec.Body.Bytes(), &st); err != nil {
		t.Fatalf("decode start response: %v", err)
	}
	if st.State != tunnel.StateRunning || st.URL != "https://demo-tunnel.trycloudflare.com" || st.MCPURL != "https://demo-tunnel.trycloudflare.com/mcp" {
		t.Fatalf("unexpected start status: %+v", st)
	}
	if len(st.Warnings) != 1 || st.Warnings[0] != "AllowSensitive is enabled" {
		t.Fatalf("unexpected warnings: %+v", st.Warnings)
	}

	// Stop is idempotent.
	for i := 0; i < 2; i++ {
		stopReq := httptest.NewRequest(http.MethodPost, "/tunnel/stop", nil)
		stopReq.Host = "example.com"
		stopReq.Header.Set("Origin", "http://example.com")
		stopReq = withPrincipal(stopReq, "ui_session", auth.ScopeAdmin)
		stopRec := httptest.NewRecorder()
		api.ServeHTTP(stopRec, stopReq)
		if stopRec.Code != http.StatusOK {
			t.Fatalf("stop #%d status = %d, body = %s", i+1, stopRec.Code, stopRec.Body.String())
		}
	}
	if ft.starts != 1 || ft.stops != 2 {
		t.Fatalf("starts=%d stops=%d, want 1/2", ft.starts, ft.stops)
	}
}

func TestTunnelStartBlockedDuringOnboarding(t *testing.T) {
	ft := &fakeTunnel{status: tunnel.Status{Available: true, State: tunnel.StateStopped}}
	_, api := newTunnelTestUI(t, ft, true)

	req := httptest.NewRequest(http.MethodPost, "/tunnel/start", nil)
	req.Host = "example.com"
	req.Header.Set("Origin", "http://example.com")
	req = withPrincipal(req, "ui_session", auth.ScopeAdmin)
	rec := httptest.NewRecorder()
	api.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("got status %d, want 403 during onboarding (body: %s)", rec.Code, rec.Body.String())
	}
	if ft.starts != 0 {
		t.Fatalf("expected tunnel Start not to be called during onboarding")
	}
}

func TestTunnelStartMissingBinary(t *testing.T) {
	ft := &fakeTunnel{
		status:   tunnel.Status{Available: false, State: tunnel.StateStopped},
		startErr: tunnel.ErrBinaryNotFound,
	}
	_, api := newTunnelTestUI(t, ft, false)

	req := httptest.NewRequest(http.MethodPost, "/tunnel/start", nil)
	req.Host = "example.com"
	req.Header.Set("Origin", "http://example.com")
	req = withPrincipal(req, "ui_session", auth.ScopeAdmin)
	rec := httptest.NewRecorder()
	api.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("got status %d, want 400 when binary missing (body: %s)", rec.Code, rec.Body.String())
	}
}
