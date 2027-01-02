package webui

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"ngodingmcp/internal/auth"
	"ngodingmcp/internal/config"
	"ngodingmcp/internal/workspace"
)

func setupOnboardingEnv(t *testing.T, initial config.Config) (*UI, string, string) {
	t.Helper()
	cfgDir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", cfgDir)
	t.Setenv("HOME", cfgDir)

	if initial.Token != "" || initial.Onboarded != nil || initial.Root != "" {
		if err := config.Save(initial); err != nil {
			t.Fatalf("config.Save: %v", err)
		}
	}

	wsDir := t.TempDir()
	ws, err := workspace.New(wsDir, 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	a := auth.New(initial.Token, "ngodingmcp_session")
	ui := New(ws, a, "v2026.12-test")
	envPath := filepath.Join(cfgDir, "ngodingmcp", "env")
	if err := os.MkdirAll(filepath.Dir(envPath), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(envPath, []byte("# header\nNGODINGMCP_TOKEN="+initial.Token+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	ui.SetEnvFile(envPath)
	return ui, wsDir, envPath
}

func boolPtr(v bool) *bool { return &v }

func TestConfigNeedsOnboardingLifecycle(t *testing.T) {
	cases := []struct {
		name string
		cfg  config.Config
		want bool
	}{
		{"fresh empty config", config.Config{}, true},
		{"fresh install with generated token and explicit false", config.Config{Token: "generated123456", Onboarded: boolPtr(false)}, true},
		{"legacy upgrade with token and nil onboarded", config.Config{Token: "legacy-token-123"}, false},
		{"completed install", config.Config{Token: "tok-1234567890", Onboarded: boolPtr(true)}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.cfg.NeedsOnboarding(); got != tc.want {
				t.Errorf("NeedsOnboarding() = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestOnboardingRedirects(t *testing.T) {
	ui, _, _ := setupOnboardingEnv(t, config.Config{Token: "initial-generated-tok", Onboarded: boolPtr(false)})

	for _, path := range []string{"/", "/login"} {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.RemoteAddr = "127.0.0.1:54321"
		rec := httptest.NewRecorder()
		if path == "/" {
			ui.Index(rec, req)
		} else {
			ui.LoginPage(rec, req)
		}
		if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/onboarding" {
			t.Fatalf("GET %s = %d (Location=%q), want 303 /onboarding", path, rec.Code, rec.Header().Get("Location"))
		}
	}

	// Mark onboarded -> /onboarding redirects to /login (unauthenticated).
	if err := config.Update(func(c *config.Config) { c.Onboarded = boolPtr(true) }); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodGet, "/onboarding", nil)
	req.RemoteAddr = "127.0.0.1:54321"
	rec := httptest.NewRecorder()
	ui.OnboardingPage(rec, req)
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/login" {
		t.Fatalf("GET /onboarding after complete = %d (Location=%q), want 303 /login", rec.Code, rec.Header().Get("Location"))
	}
}

func TestOnboardingAuthorizationAndBootstrap(t *testing.T) {
	ui, _, _ := setupOnboardingEnv(t, config.Config{Token: "initial-generated-tok", Onboarded: boolPtr(false)})

	// Remote IP without bootstrap -> 403.
	req := httptest.NewRequest(http.MethodGet, "/onboarding", nil)
	req.RemoteAddr = "203.0.113.10:12345"
	rec := httptest.NewRecorder()
	ui.OnboardingPage(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("remote /onboarding without bootstrap = %d, want 403", rec.Code)
	}

	// Loopback with X-Forwarded-For without bootstrap -> 403.
	req = httptest.NewRequest(http.MethodGet, "/onboarding", nil)
	req.RemoteAddr = "127.0.0.1:12345"
	req.Header.Set("X-Forwarded-For", "203.0.113.10")
	rec = httptest.NewRecorder()
	ui.OnboardingPage(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("proxied loopback /onboarding without bootstrap = %d, want 403", rec.Code)
	}

	// Remote IP with valid bootstrap token -> 200 and sets cookie.
	bt, err := ui.EnsureBootstrapToken()
	if err != nil {
		t.Fatal(err)
	}
	req = httptest.NewRequest(http.MethodGet, "/onboarding?bootstrap="+bt, nil)
	req.RemoteAddr = "203.0.113.10:12345"
	rec = httptest.NewRecorder()
	ui.OnboardingPage(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("remote /onboarding with bootstrap = %d, want 200", rec.Code)
	}
	if !strings.Contains(rec.Header().Get("Set-Cookie"), onboardingBootstrapCookie+"="+bt) {
		t.Fatalf("expected bootstrap cookie to be set")
	}

	// Cross-origin POST -> 403.
	post := httptest.NewRequest(http.MethodPost, "/api/onboarding/complete", bytes.NewBufferString(`{}`))
	post.RemoteAddr = "127.0.0.1:12345"
	post.Host = "127.0.0.1:8080"
	post.Header.Set("Origin", "https://evil.example")
	post.Header.Set("Content-Type", "application/json")
	prec := httptest.NewRecorder()
	ui.handleOnboardingComplete(prec, post)
	if prec.Code != http.StatusForbidden {
		t.Fatalf("cross-origin complete = %d, want 403", prec.Code)
	}
}

func TestOnboardingCompleteValidationAndAtomicFlow(t *testing.T) {
	ui, wsDir, envPath := setupOnboardingEnv(t, config.Config{Token: "initial-generated-tok", Onboarded: boolPtr(false)})
	restarted := 0
	ui.SetRestarter(func() (string, error) {
		restarted++
		return "scheduled", nil
	})

	doPost := func(payload map[string]any) *httptest.ResponseRecorder {
		b, _ := json.Marshal(payload)
		req := httptest.NewRequest(http.MethodPost, "/api/onboarding/complete", bytes.NewReader(b))
		req.RemoteAddr = "127.0.0.1:54321"
		req.Host = "127.0.0.1:8080"
		req.Header.Set("Origin", "http://127.0.0.1:8080")
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		ui.handleOnboardingComplete(rec, req)
		return rec
	}

	// Short custom token rejected.
	if rec := doPost(map[string]any{"tokenMode": "custom", "customToken": "short", "root": wsDir}); rec.Code != http.StatusBadRequest {
		t.Fatalf("short token = %d, want 400", rec.Code)
	}
	// Invalid PublicURL rejected.
	if rec := doPost(map[string]any{"tokenMode": "keep", "root": wsDir, "publicUrl": "ftp://bad.example"}); rec.Code != http.StatusBadRequest {
		t.Fatalf("bad publicUrl = %d, want 400", rec.Code)
	}
	// Missing Root without createRootIfMissing rejected.
	missingRoot := filepath.Join(wsDir, "new-workspace")
	if rec := doPost(map[string]any{"tokenMode": "keep", "root": missingRoot, "createRootIfMissing": false}); rec.Code != http.StatusBadRequest {
		t.Fatalf("missing root = %d, want 400", rec.Code)
	}

	// Happy path with custom token, created root, domain, and basic toggles.
	rec := doPost(map[string]any{
		"tokenMode":           "custom",
		"customToken":         "my-super-secret-token-2026",
		"root":                missingRoot,
		"createRootIfMissing": true,
		"workspaceRoots":      []string{wsDir, wsDir},
		"publicUrl":           "https://mcp.example.com/",
		"oauth":               false,
		"allowSensitive":      false,
		"lockScripts":         true,
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("complete = %d, body=%s", rec.Code, rec.Body.String())
	}
	var resp onboardingCompleteResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if !resp.OK || !resp.RestartRequired || !resp.Restarted || restarted != 1 {
		t.Fatalf("unexpected response %+v (restarted=%d)", resp, restarted)
	}

	// Config persisted with Onboarded=true and trimmed/deduped values.
	cfg := config.Load()
	if cfg.NeedsOnboarding() {
		t.Fatalf("expected NeedsOnboarding() == false after complete")
	}
	if !strings.HasPrefix(cfg.AdminPasswordHash, "$pbkdf2-sha256$") {
		t.Fatalf("adminPasswordHash = %q, want pbkdf2 hash", cfg.AdminPasswordHash)
	}
	if cfg.Token == "my-super-secret-token-2026" {
		t.Fatalf("config token must not store plaintext custom password")
	}
	if cfg.PublicURL != "https://mcp.example.com" {
		t.Fatalf("publicUrl = %q, want trimmed URL", cfg.PublicURL)
	}
	if len(cfg.WorkspaceRoots) != 1 || cfg.WorkspaceRoots[0] != wsDir {
		t.Fatalf("workspaceRoots = %v, want [%s]", cfg.WorkspaceRoots, wsDir)
	}
	if cfg.OAuth == nil || *cfg.OAuth != false || !cfg.LockScripts {
		t.Fatalf("unexpected security toggles: oauth=%v lock=%v", cfg.OAuth, cfg.LockScripts)
	}

	// Env file must NOT contain the plaintext human password.
	envBytes, err := os.ReadFile(envPath)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(envBytes), "my-super-secret-token-2026") {
		t.Fatalf("env file must not contain plaintext human password: %q", string(envBytes))
	}
	if info, err := os.Stat(envPath); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("env file mode = %v, err = %v; want 0600", info.Mode().Perm(), err)
	}

	// Live authenticator updated immediately: Web UI accepts the password hash
	// and rejects the legacy token, while /mcp rejects the human password.
	if !ui.auth.ValidateWebLogin("my-super-secret-token-2026") {
		t.Fatalf("live authenticator did not accept new admin password")
	}
	if ui.auth.ValidateWebLogin("initial-generated-tok") {
		t.Fatalf("live authenticator still accepted old token for Web UI login")
	}
	if _, _, ok := ui.auth.MatchToken("my-super-secret-token-2026"); ok {
		t.Fatalf("machine auth must reject human admin password")
	}

	// Second call to /api/onboarding/complete must return 403.
	if second := doPost(map[string]any{"tokenMode": "keep", "root": wsDir}); second.Code != http.StatusForbidden {
		t.Fatalf("second complete = %d, want 403", second.Code)
	}
}

func TestOnboardingPairingPINFlow(t *testing.T) {
	ui, wsDir, envPath := setupOnboardingEnv(t, config.Config{Token: "secret-install-token-999", Onboarded: boolPtr(false)})
	pinDir := filepath.Dir(envPath)
	pin, err := config.GenerateOnboardingPIN(pinDir)
	if err != nil {
		t.Fatalf("GenerateOnboardingPIN: %v", err)
	}

	// Remote GET /onboarding serves HTML (200) when a valid pairing PIN exists.
	req := httptest.NewRequest(http.MethodGet, "/onboarding", nil)
	req.RemoteAddr = "10.0.12.50:55000"
	rec := httptest.NewRecorder()
	ui.OnboardingPage(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("remote /onboarding with active PIN = %d, want 200", rec.Code)
	}

	// Status reports pairingRequired=true and leaks no secrets.
	req = httptest.NewRequest(http.MethodGet, "/api/onboarding/status", nil)
	req.RemoteAddr = "10.0.12.50:55000"
	rec = httptest.NewRecorder()
	ui.handleOnboardingStatus(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	var st onboardingStatusResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &st); err != nil {
		t.Fatal(err)
	}
	if st.Authorized || !st.PairingRequired || st.GeneratedToken != "" {
		t.Fatalf("unexpected unauthorized status: %+v", st)
	}

	doPair := func(body string, origin string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodPost, "/api/onboarding/pair", bytes.NewBufferString(body))
		r.RemoteAddr = "10.0.12.50:55000"
		r.Host = "10.0.12.18:8080"
		r.Header.Set("Origin", origin)
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		ui.handleOnboardingPair(w, r)
		return w
	}

	// Cross-origin blocked.
	if w := doPair(`{"pin":"`+pin+`"}`, "https://evil.example"); w.Code != http.StatusForbidden {
		t.Fatalf("cross-origin pair = %d, want 403", w.Code)
	}
	// Invalid format rejected with 400.
	if w := doPair(`{"pin":"abc"}`, "http://10.0.12.18:8080"); w.Code != http.StatusBadRequest {
		t.Fatalf("malformed PIN = %d, want 400", w.Code)
	}

	// Wrong PIN fails 4 times with 401, 5th locks out with 429.
	wrong := "000000"
	if wrong == pin {
		wrong = "111111"
	}
	for i := 1; i <= onboardingPairMaxFailures-1; i++ {
		if w := doPair(`{"pin":"`+wrong+`"}`, "http://10.0.12.18:8080"); w.Code != http.StatusUnauthorized {
			t.Fatalf("attempt %d = %d, want 401", i, w.Code)
		}
	}
	if w := doPair(`{"pin":"`+wrong+`"}`, "http://10.0.12.18:8080"); w.Code != http.StatusTooManyRequests {
		t.Fatalf("lockout attempt = %d, want 429", w.Code)
	}
	// Even the valid PIN is rejected while locked out.
	if w := doPair(`{"pin":"`+pin+`"}`, "http://10.0.12.18:8080"); w.Code != http.StatusTooManyRequests {
		t.Fatalf("valid PIN during lockout = %d, want 429", w.Code)
	}

	// Regenerating the pairing PIN resets an active 5-minute lockout automatically.
	newPin, err := config.GenerateOnboardingPIN(pinDir)
	if err != nil {
		t.Fatalf("regenerate GenerateOnboardingPIN: %v", err)
	}
	pairRec := doPair(`{"pin":"`+newPin+`"}`, "http://10.0.12.18:8080")
	if pairRec.Code != http.StatusOK {
		t.Fatalf("valid pair after PIN regeneration = %d, body=%s", pairRec.Code, pairRec.Body.String())
	}
	cookies := pairRec.Result().Cookies()
	if len(cookies) == 0 || cookies[0].Name != onboardingBootstrapCookie || !cookies[0].HttpOnly {
		t.Fatalf("expected HttpOnly %s cookie, got %+v", onboardingBootstrapCookie, cookies)
	}

	// Cookie unlocks /api/onboarding/status.
	req = httptest.NewRequest(http.MethodGet, "/api/onboarding/status", nil)
	req.RemoteAddr = "10.0.12.50:55000"
	req.AddCookie(cookies[0])
	rec = httptest.NewRecorder()
	ui.handleOnboardingStatus(rec, req)
	if err := json.Unmarshal(rec.Body.Bytes(), &st); err != nil {
		t.Fatal(err)
	}
	if !st.Authorized || st.GeneratedToken != "secret-install-token-999" {
		t.Fatalf("paired status = %+v, want authorized with token", st)
	}

	// Completing onboarding clears the pairing PIN file.
	payload, _ := json.Marshal(map[string]any{"tokenMode": "keep", "root": wsDir})
	comp := httptest.NewRequest(http.MethodPost, "/api/onboarding/complete", bytes.NewReader(payload))
	comp.RemoteAddr = "10.0.12.50:55000"
	comp.Host = "10.0.12.18:8080"
	comp.Header.Set("Origin", "http://10.0.12.18:8080")
	comp.Header.Set("Content-Type", "application/json")
	comp.AddCookie(cookies[0])
	compRec := httptest.NewRecorder()
	ui.handleOnboardingComplete(compRec, comp)
	if compRec.Code != http.StatusOK {
		t.Fatalf("complete with paired cookie = %d, body=%s", compRec.Code, compRec.Body.String())
	}
	if config.HasValidOnboardingPIN(pinDir) {
		t.Fatalf("expected pairing PIN cleared after onboarding complete")
	}
}

func TestOnboardingResolveDirAndWorkspaceRoots(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)

	// Invalid inputs rejected by resolveOnboardingDir.
	regularFile := filepath.Join(home, "not-a-dir.txt")
	if err := os.WriteFile(regularFile, []byte("hi"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name string
		path string
	}{
		{"empty", "   "},
		{"relative", "projects/app"},
		{"other user tilde", "~otheruser/projects"},
		{"filesystem root", "/"},
		{"regular file", regularFile},
	} {
		if _, err := resolveOnboardingDir(tc.path, true); err == nil {
			t.Errorf("resolveOnboardingDir(%s=%q) succeeded, want error", tc.name, tc.path)
		}
	}

	// Setup onboarding UI with empty prev.Root and active u.ws.Root().
	ui, wsDir, _ := setupOnboardingEnv(t, config.Config{Token: "initial-generated-tok", Onboarded: boolPtr(false)})
	// Override HOME to a separate temp home dir so ~/ expansion tests are explicit.
	t.Setenv("HOME", home)

	doPost := func(payload map[string]any) *httptest.ResponseRecorder {
		b, _ := json.Marshal(payload)
		req := httptest.NewRequest(http.MethodPost, "/api/onboarding/complete", bytes.NewReader(b))
		req.RemoteAddr = "127.0.0.1:54321"
		req.Host = "127.0.0.1:8080"
		req.Header.Set("Origin", "http://127.0.0.1:8080")
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		ui.handleOnboardingComplete(rec, req)
		return rec
	}

	// Missing discovery root rejected when createRootIfMissing is false, naming the path.
	missingDisc := filepath.Join(home, "missing-disc")
	rec := doPost(map[string]any{
		"tokenMode":           "keep",
		"root":                wsDir,
		"createRootIfMissing": false,
		"workspaceRoots":      []string{missingDisc},
		"oauth":               true,
	})
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), missingDisc) {
		t.Fatalf("missing workspaceRoot = %d body=%s, want 400 naming path", rec.Code, rec.Body.String())
	}

	// Regular file in workspaceRoots rejected.
	if rec := doPost(map[string]any{
		"tokenMode":           "keep",
		"root":                wsDir,
		"createRootIfMissing": true,
		"workspaceRoots":      []string{regularFile},
		"oauth":               true,
	}); rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), regularFile) {
		t.Fatalf("file workspaceRoot = %d body=%s, want 400 naming path", rec.Code, rec.Body.String())
	}

	// Happy path: keep active wsDir (prev.Root == "") -> restartRequired must be false;
	// expand ~/ for workspaceRoots, auto-create missing dir, and deduplicate via symlink.
	projAbs := filepath.Join(home, "projects")
	if err := os.MkdirAll(projAbs, 0o755); err != nil {
		t.Fatal(err)
	}
	symProj := filepath.Join(home, "projects-link")
	if err := os.Symlink(projAbs, symProj); err != nil {
		t.Fatal(err)
	}

	rec = doPost(map[string]any{
		"tokenMode":           "keep",
		"root":                wsDir,
		"createRootIfMissing": true,
		"workspaceRoots":      []string{"~/projects", "~/projects/", projAbs, symProj, "~/auto-created"},
		"oauth":               true,
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("complete = %d body=%s", rec.Code, rec.Body.String())
	}
	var resp onboardingCompleteResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if !resp.OK || resp.RestartRequired {
		t.Fatalf("unexpected response %+v, want OK=true RestartRequired=false", resp)
	}

	wantProj, err := workspace.ResolveRoot(projAbs)
	if err != nil {
		t.Fatal(err)
	}
	wantAuto, err := workspace.ResolveRoot(filepath.Join(home, "auto-created"))
	if err != nil {
		t.Fatalf("expected ~/auto-created to exist: %v", err)
	}
	cfg := config.Load()
	if len(cfg.WorkspaceRoots) != 2 || cfg.WorkspaceRoots[0] != wantProj || cfg.WorkspaceRoots[1] != wantAuto {
		t.Fatalf("workspaceRoots = %v, want [%s %s]", cfg.WorkspaceRoots, wantProj, wantAuto)
	}
}

func TestCleanupUnusedDefaultRoot(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	defaultRoot := config.DefaultRoot()
	chosenRoot := filepath.Join(home, "custom-ws")
	if err := os.MkdirAll(chosenRoot, 0o755); err != nil {
		t.Fatal(err)
	}

	// 1. Empty default root removed when user chooses a different root on fresh install.
	if err := os.MkdirAll(defaultRoot, 0o755); err != nil {
		t.Fatal(err)
	}
	resolvedDefault, err := workspace.ResolveRoot(defaultRoot)
	if err != nil {
		t.Fatal(err)
	}
	cleanupUnusedDefaultRoot("", resolvedDefault, chosenRoot)
	if _, err := os.Stat(resolvedDefault); !os.IsNotExist(err) {
		t.Fatalf("expected empty default root to be removed, stat err=%v", err)
	}

	// 2. Non-empty default root is preserved.
	if err := os.MkdirAll(defaultRoot, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(defaultRoot, "keep.txt"), []byte("data"), 0o644); err != nil {
		t.Fatal(err)
	}
	cleanupUnusedDefaultRoot("", resolvedDefault, chosenRoot)
	if _, err := os.Stat(resolvedDefault); err != nil {
		t.Fatalf("expected non-empty default root to be kept, stat err=%v", err)
	}

	// 3. Empty default root preserved if user keeps it or if prev.Root was explicitly saved.
	_ = os.Remove(filepath.Join(defaultRoot, "keep.txt"))
	cleanupUnusedDefaultRoot("", resolvedDefault, resolvedDefault)
	if _, err := os.Stat(resolvedDefault); err != nil {
		t.Fatalf("expected default root to be kept when chosen, stat err=%v", err)
	}
	cleanupUnusedDefaultRoot(resolvedDefault, resolvedDefault, chosenRoot)
	if _, err := os.Stat(resolvedDefault); err != nil {
		t.Fatalf("expected default root to be kept when previously persisted, stat err=%v", err)
	}

	// 4. Empty non-default directory is never removed.
	otherEmpty := filepath.Join(home, "other-empty")
	if err := os.MkdirAll(otherEmpty, 0o755); err != nil {
		t.Fatal(err)
	}
	cleanupUnusedDefaultRoot("", otherEmpty, chosenRoot)
	if _, err := os.Stat(otherEmpty); err != nil {
		t.Fatalf("expected non-default empty root to be kept, stat err=%v", err)
	}
}
