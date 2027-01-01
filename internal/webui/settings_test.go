package webui

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strings"
	"testing"

	"ngodingmcp/internal/auth"
	"ngodingmcp/internal/config"
	"ngodingmcp/internal/workspace"
)

func isolateConfigDir(t *testing.T) {
	t.Helper()
	if runtime.GOOS != "linux" {
		t.Skip("XDG_CONFIG_HOME override is Linux-specific")
	}
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
}

func TestSettingsRoundTrip(t *testing.T) {
	isolateConfigDir(t)
	root := t.TempDir()
	ws, err := workspace.New(root, 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	u := New(ws, auth.New("tok", "session"), "test")

	// Defaults: empty addr/token, OAuth enabled, loopback proxies.
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8080/api/settings", nil)
	u.handleGetSettings(rec, req)
	var got settingsResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.PublicURL != "" || !got.OAuth || len(got.TrustedProxies) != 1 || got.TrustedProxies[0] != "loopback" {
		t.Fatalf("defaults = %+v", got)
	}

	// Put invalid values: public URL, proxies, addr and token are validated.
	for _, body := range []string{
		`{"publicUrl":"https://x/path"}`,
		`{"trustedProxies":["bogus"]}`,
		`{"trustedProxies":["10.0.0.0/33"]}`,
		`{"addr":"not-an-addr"}`,
		`{"addr":"127.0.0.1:99999"}`,
		`{"addr":"127.0.0.1:0"}`,
		`{"token":"has;semicolon"}`,
		`{"token":"with space"}`,
		`{"disableTools":["bogus"]}`,
	} {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPut, "http://127.0.0.1:8080/api/settings", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		u.handlePutSettings(rec, req)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("body %s: status %d, want 400", body, rec.Code)
		}
	}

	// Valid update persists and reports restart required.
	body := `{"publicUrl":"https://mcp.example.com/","oauth":false,"trustedProxies":["10.0.0.0/8","203.0.113.7"],"addr":"0.0.0.0:9000","token":"test-token-for-settings-roundtrip-0123456789","runEnabled":true,"allowSensitive":true,"allowDownload":true,"disableTools":["INSPECT","git_remote","inspect"]}`
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPut, "http://127.0.0.1:8080/api/settings", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	u.handlePutSettings(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT: status %d: %s", rec.Code, rec.Body.String())
	}
	var out settingsResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if out.PublicURL != "https://mcp.example.com" {
		t.Fatalf("publicUrl = %q (trailing slash not normalized)", out.PublicURL)
	}
	if out.OAuth {
		t.Fatal("oauth should be false")
	}
	if out.Addr != "0.0.0.0:9000" || out.Token != maskedTokenPlaceholder {
		t.Fatalf("addr/token = %q/%q (want masked token)", out.Addr, out.Token)
	}
	if !out.RunEnabled || !out.AllowSensitive || !out.AllowDownload {
		t.Fatalf("runEnabled/sensitive/download = %v/%v/%v", out.RunEnabled, out.AllowSensitive, out.AllowDownload)
	}
	if len(out.DisableTools) != 2 || out.DisableTools[0] != "inspect" || out.DisableTools[1] != "git_remote" {
		t.Fatalf("disableTools = %v, want [inspect git_remote]", out.DisableTools)
	}
	if !out.RestartRequired {
		t.Fatal("restartRequired must be true")
	}

	saved := config.Load()
	if saved.PublicURL != "https://mcp.example.com" || saved.OAuth == nil || *saved.OAuth {
		t.Fatalf("saved = %+v", saved)
	}
	if saved.Addr != "0.0.0.0:9000" || saved.Token != "test-token-for-settings-roundtrip-0123456789" {
		t.Fatalf("saved addr/token = %q/%q", saved.Addr, saved.Token)
	}
	if !saved.Run.Enabled || !saved.AllowSensitive || !saved.AllowDownload {
		t.Fatalf("saved run/sensitive/download = %v/%v/%v", saved.Run.Enabled, saved.AllowSensitive, saved.AllowDownload)
	}
	if len(saved.DisableTools) != 2 || saved.DisableTools[0] != "inspect" || saved.DisableTools[1] != "git_remote" {
		t.Fatalf("saved disableTools = %v, want [inspect git_remote]", saved.DisableTools)
	}

	// The sensitive-file guard is applied live, not only at restart.
	if !ws.AllowSensitive() {
		t.Fatal("allowSensitive not applied live to the workspace")
	}
}

func TestSettingsKeepsLegacyShortToken(t *testing.T) {
	isolateConfigDir(t)
	ws, err := workspace.New(t.TempDir(), 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	if err := config.Update(func(c *config.Config) { c.Token = "short" }); err != nil {
		t.Fatal(err)
	}
	u := New(ws, auth.New("short", "session"), "test")

	put := func(body string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPut, "http://127.0.0.1:8080/api/settings", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		u.handlePutSettings(rec, req)
		return rec
	}

	// The Web UI always sends every field, including the unchanged token.
	body := `{"publicUrl":"","oauth":true,"trustedProxies":["loopback"],"addr":"127.0.0.1:9000","token":"short","runEnabled":true,"allowSensitive":true,"allowDownload":true}`
	if rec := put(body); rec.Code != http.StatusOK {
		t.Fatalf("PUT with legacy token: status %d: %s", rec.Code, rec.Body.String())
	}
	if got := config.Load().Token; got != "short" {
		t.Fatalf("saved token = %q, want unchanged %q", got, "short")
	}
	if !ws.AllowSensitive() {
		t.Fatal("unrelated setting was not applied")
	}

	// A newly entered short token must still be rejected.
	if rec := put(`{"token":"brand-new-short"}`); rec.Code != http.StatusBadRequest {
		t.Fatalf("PUT with new short token: status %d, want 400", rec.Code)
	}
}

func TestSettingsPutThroughAPIDoesNotDeadlock(t *testing.T) {
	isolateConfigDir(t)
	root := t.TempDir()
	ws, err := workspace.New(root, 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	u := New(ws, auth.New("tok", "session"), "test")

	// API() wraps the file API in holdWorkspace, which pins the workspace
	// gate for the whole request; the settings handler must not try to
	// take that same gate again (it used to deadlock the whole server).
	api := u.API()

	// api is mounted under /api/ with the prefix stripped before it reaches
	// the mux, so paths here are relative to /api.
	do := func(method, path, body string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		var req *http.Request
		if body != "" {
			req = httptest.NewRequest(method, "http://127.0.0.1:8080"+path, strings.NewReader(body))
			req.Header.Set("Content-Type", "application/json")
		} else {
			req = httptest.NewRequest(method, "http://127.0.0.1:8080"+path, nil)
		}
		req.Header.Set("Authorization", "Bearer tok")
		api.ServeHTTP(rec, req)
		return rec
	}

	if rec := do(http.MethodGet, "/settings", ""); rec.Code != http.StatusOK {
		t.Fatalf("GET /settings = %d: %s", rec.Code, rec.Body.String())
	}
	if rec := do(http.MethodPut, "/settings", `{"allowSensitive":true}`); rec.Code != http.StatusOK {
		t.Fatalf("PUT /settings = %d: %s", rec.Code, rec.Body.String())
	}
	if !ws.AllowSensitive() {
		t.Fatal("allowSensitive not applied live through the API")
	}
	if rec := do(http.MethodPut, "/settings", `{"allowSensitive":false}`); rec.Code != http.StatusOK {
		t.Fatalf("PUT /settings restore = %d: %s", rec.Code, rec.Body.String())
	}
	if ws.AllowSensitive() {
		t.Fatal("allowSensitive not restored live through the API")
	}
}

func TestToggleSensitiveAndBackLive(t *testing.T) {
	isolateConfigDir(t)
	root := t.TempDir()
	ws, err := workspace.New(root, 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	u := New(ws, auth.New("tok", "session"), "test")

	setBool := func(key string, v bool) {
		bin, _ := json.Marshal(map[string]bool{key: v})
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPut, "http://127.0.0.1:8080/api/settings", bytes.NewReader(bin))
		req.Header.Set("Content-Type", "application/json")
		u.handlePutSettings(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("PUT %s=%v: status %d: %s", key, v, rec.Code, rec.Body.String())
		}
	}

	if ws.AllowSensitive() {
		t.Fatal("guard should start on")
	}
	setBool("allowSensitive", true)
	if !ws.AllowSensitive() {
		t.Fatal("guard should be off after PUT true")
	}
	setBool("allowSensitive", false)
	if ws.AllowSensitive() {
		t.Fatal("guard should be on after PUT false")
	}
}

func TestSettingsRunTierAndCustomRules(t *testing.T) {
	isolateConfigDir(t)
	ws, err := workspace.New(t.TempDir(), 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	u := New(ws, auth.New("tok", "session"), "test")

	get := func() settingsResponse {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8080/api/settings", nil)
		u.handleGetSettings(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET: status %d: %s", rec.Code, rec.Body.String())
		}
		var out settingsResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		return out
	}

	put := func(body string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPut, "http://127.0.0.1:8080/api/settings", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		u.handlePutSettings(rec, req)
		return rec
	}

	// Defaults: ops tier with empty custom rule lists.
	def := get()
	if def.RunTier != "ops" || len(def.RunCustomAllow) != 0 || len(def.RunCustomDeny) != 0 {
		t.Fatalf("defaults = tier:%q allow:%v deny:%v", def.RunTier, def.RunCustomAllow, def.RunCustomDeny)
	}

	// Invalid tier and custom rules must be rejected with 400.
	for _, body := range []string{
		`{"runTier":"admin"}`,
		`{"runCustomAllow":["*"]}`,
		`{"runCustomAllow":["pnpm * build"]}`,
		`{"runCustomAllow":["make lint && whoami"]}`,
		`{"runCustomDeny":["docker compose down; id"]}`,
	} {
		if rec := put(body); rec.Code != http.StatusBadRequest {
			t.Fatalf("body %s: status %d, want 400 (%s)", body, rec.Code, rec.Body.String())
		}
	}

	// Valid update normalizes tier casing, trims blanks, and deduplicates rules.
	rec := put(`{"runTier":"BUILD","runCustomAllow":[" pnpm run db:* ","","make lint","pnpm run db:*"],"runCustomDeny":["docker compose down"," docker compose down "]}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT valid: status %d: %s", rec.Code, rec.Body.String())
	}
	var out settingsResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if out.RunTier != "build" {
		t.Fatalf("runTier = %q, want %q", out.RunTier, "build")
	}
	if len(out.RunCustomAllow) != 2 || out.RunCustomAllow[0] != "pnpm run db:*" || out.RunCustomAllow[1] != "make lint" {
		t.Fatalf("runCustomAllow = %v", out.RunCustomAllow)
	}
	if len(out.RunCustomDeny) != 1 || out.RunCustomDeny[0] != "docker compose down" {
		t.Fatalf("runCustomDeny = %v", out.RunCustomDeny)
	}

	saved := config.Load()
	if saved.Run.Tier != "build" || len(saved.Run.CustomAllow) != 2 || len(saved.Run.CustomDeny) != 1 {
		t.Fatalf("saved.Run = %+v", saved.Run)
	}

	// Empty runTier resets to ops.
	if rec := put(`{"runTier":""}`); rec.Code != http.StatusOK {
		t.Fatalf("PUT empty tier: status %d: %s", rec.Code, rec.Body.String())
	}
	if got := get().RunTier; got != "ops" {
		t.Fatalf("runTier after empty reset = %q, want %q", got, "ops")
	}
}

func TestRevealClientToken(t *testing.T) {
	isolateConfigDir(t)
	ws, err := workspace.New(t.TempDir(), 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	const rawTok = "0123456789abcdef0123456789abcdef0123456789abcdef"
	if err := config.Save(config.Config{
		ClientTokens: []config.ClientToken{{Label: "Gemini-Web", Token: rawTok}},
	}); err != nil {
		t.Fatal(err)
	}
	u := New(ws, auth.New("tok", "session"), "test")
	api := u.API()

	// GET /settings must keep client token masked.
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/settings", nil)
	api.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /settings = %d: %s", rec.Code, rec.Body.String())
	}
	var gotSettings settingsResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &gotSettings); err != nil {
		t.Fatal(err)
	}
	if len(gotSettings.ClientTokens) != 1 || gotSettings.ClientTokens[0].Token != maskedTokenPlaceholder {
		t.Fatalf("expected masked client token in GET /settings, got %+v", gotSettings.ClientTokens)
	}

	reveal := func(body string) *httptest.ResponseRecorder {
		r := httptest.NewRecorder()
		q := httptest.NewRequest(http.MethodPost, "/settings/reveal-client-token", strings.NewReader(body))
		q.Header.Set("Content-Type", "application/json")
		q = q.WithContext(auth.WithPrincipal(q.Context(), auth.AdminPrincipal("ui", "ui", "ui_session")))
		api.ServeHTTP(r, q)
		return r
	}

	// Non-ui_session principal -> 403.
	{
		r := httptest.NewRecorder()
		q := httptest.NewRequest(http.MethodPost, "/settings/reveal-client-token", strings.NewReader(`{"label":"gemini-web"}`))
		q.Header.Set("Content-Type", "application/json")
		q = q.WithContext(auth.WithPrincipal(q.Context(), auth.AdminPrincipal("key:1", "k", "api_key")))
		api.ServeHTTP(r, q)
		if r.Code != http.StatusForbidden {
			t.Fatalf("non-ui_session status = %d, want 403 (%s)", r.Code, r.Body.String())
		}
	}

	// Empty label -> 400.
	if r := reveal(`{"label":"   "}`); r.Code != http.StatusBadRequest {
		t.Fatalf("empty label status = %d, want 400 (%s)", r.Code, r.Body.String())
	}
	// Unknown label -> 404.
	if r := reveal(`{"label":"unknown"}`); r.Code != http.StatusNotFound {
		t.Fatalf("unknown label status = %d, want 404 (%s)", r.Code, r.Body.String())
	}
	// Matching label (case-insensitive) -> 200 with plaintext token and no-store.
	r := reveal(`{"label":"gemini-web"}`)
	if r.Code != http.StatusOK {
		t.Fatalf("reveal status = %d, want 200 (%s)", r.Code, r.Body.String())
	}
	if cc := r.Header().Get("Cache-Control"); cc != "no-store" {
		t.Fatalf("Cache-Control = %q, want no-store", cc)
	}
	var payload map[string]string
	if err := json.Unmarshal(r.Body.Bytes(), &payload); err != nil {
		t.Fatal(err)
	}
	if payload["token"] != rawTok {
		t.Fatalf("revealed token = %q, want %q", payload["token"], rawTok)
	}
}

func TestTrustedProxiesApplyLive(t *testing.T) {
	isolateConfigDir(t)
	ws, err := workspace.New(t.TempDir(), 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	u := New(ws, auth.New("tok", "session"), "test")
	if err := u.SetTrustedProxies([]string{"loopback"}); err != nil {
		t.Fatal(err)
	}
	var callback []string
	u.SetOnTrustedProxies(func(list []string) { callback = append([]string(nil), list...) })

	req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8080/api/info", nil)
	req.RemoteAddr = "203.0.113.9:1234"
	req.Header.Set("X-Forwarded-For", "198.51.100.7")
	if got := u.clientIP(req); got != "203.0.113.9" {
		t.Fatalf("clientIP before update = %q, want direct peer", got)
	}

	rec := httptest.NewRecorder()
	put := httptest.NewRequest(http.MethodPut, "http://127.0.0.1:8080/api/settings", strings.NewReader(`{"trustedProxies":["203.0.113.9"]}`))
	put.Header.Set("Content-Type", "application/json")
	u.handlePutSettings(rec, put)
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT settings = %d: %s", rec.Code, rec.Body.String())
	}
	if len(callback) != 1 || callback[0] != "203.0.113.9" {
		t.Fatalf("OnTrustedProxies callback = %v", callback)
	}
	if got := u.clientIP(req); got != "198.51.100.7" {
		t.Fatalf("clientIP after update = %q, want forwarded IP", got)
	}
}
