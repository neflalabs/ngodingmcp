package webui

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"ngodingmcp/internal/auth"
	"ngodingmcp/internal/buildinfo"
	"ngodingmcp/internal/config"
	"ngodingmcp/internal/workspace"
)

// Responsive UI invariants. The layout is plain HTML/CSS/JS with no frontend
// tooling, so these guard the mobile breakpoints and modal behaviour from
// silent regressions.
func TestResponsiveUIAssets(t *testing.T) {
	ui, _, _ := setupOnboardingEnv(t, config.Config{Token: "tok", Onboarded: boolPtr(true)})

	get := func(path string) string {
		t.Helper()
		var rec *httptest.ResponseRecorder
		if strings.HasPrefix(path, "/static/") {
			rec = httptest.NewRecorder()
			ui.Static().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		} else {
			rec = httptest.NewRecorder()
			ui.Index(rec, httptest.NewRequest(http.MethodGet, path, nil))
		}
		if rec.Code != http.StatusOK {
			body, _ := io.ReadAll(rec.Body)
			t.Fatalf("GET %s = %d (%s)", path, rec.Code, body)
		}
		return rec.Body.String()
	}

	css := get("/static/style.css")

	// 100vh must appear before 100dvh so dvh wins where supported.
	if i, j := strings.Index(css, "calc(100vh - 46px)"), strings.Index(css, "calc(100dvh - 46px)"); i < 0 || j < 0 || i > j {
		t.Error("mobile .layout must declare 100vh fallback before 100dvh")
	}
	if i, j := strings.Index(css, "height: 100vh;"), strings.Index(css, "height: 100dvh;"); i < 0 || j < 0 || i > j {
		t.Error("login body missing 100dvh with 100vh fallback")
	}
	for _, want := range []string{
		"@media (max-width: 720px)",
		"@media (max-width: 480px)",
		".sidebar-backdrop { display: none; }",
		".mobile-only { display: none; }",
		".table-scroll",
		"overflow-x: auto",
		":focus-visible",
		"max-height: 85dvh",
		".hidden { display: none; }",
		"min-height: 0;",
	} {
		if !strings.Contains(css, want) {
			t.Errorf("style.css missing %q", want)
		}
	}
	if !strings.Contains(css, ".editor-container {\n  display: flex;\n  flex: 1;\n  min-height: 0;\n  overflow: hidden;") {
		t.Error(".editor-container must clip overflow so previews cannot bleed past the status bar")
	}

	appJS := get("/static/app.js")
	toolsJS := get("/static/tools.js")
	// Stats breakdown and largest files use responsive card lists (no horizontal table scroll).
	if !strings.Contains(toolsJS, `class="stats-ext-list"`) || !strings.Contains(toolsJS, `class="stats-files-list"`) {
		t.Error("tools.js missing responsive stats card lists (.stats-ext-list / .stats-files-list)")
	}
	// Every dialog.modal closes on backdrop click.
	if !strings.Contains(appJS, `querySelectorAll("dialog.modal")`) {
		t.Error("app.js lacks the generic backdrop-click close for dialogs")
	}
	// Restart confirm dialog must import uiConfirm and pass okLabel (not okText) to dialog.js.
	if !strings.Contains(appJS, `uiConfirm } from "./dialog.js?v=`) && !strings.Contains(appJS, `uiConfirm,`) {
		t.Error("app.js must import uiConfirm from dialog.js")
	}
	if !strings.Contains(appJS, `okLabel: "Restart"`) {
		t.Error("app.js restart confirm must use okLabel")
	}
	if strings.Contains(appJS, "okText:") {
		t.Error("app.js still uses deprecated okText option")
	}
	// Ensure all ES modules are served.
	for _, mod := range []string{"core.js", "tabs.js", "tree.js", "editor.js", "processes.js", "workspaces.js", "markdown.js", "icons.js", "dialog.js"} {
		_ = get("/static/" + mod)
	}
	// Ikon SVG: sprite global dipakai semua tombol, tanpa glyph Unicode campuran.
	iconsJS := get("/static/icons.js")
	for _, want := range []string{"settings:", "chart:", "zap:", "sun:", "moon:", "logout:", "refresh:", "save:", "x:", `id="i-${name}"`, "window.NGIcon"} {
		if !strings.Contains(iconsJS, want) {
			t.Errorf("icons.js missing %q", want)
		}
	}
	tabsJS := get("/static/tabs.js")
	if !strings.Contains(tabsJS, "preview: isMarkdownPath(path)") {
		t.Error("tabs.js should default Markdown tabs to preview mode")
	}
	editorJS := get("/static/editor.js")
	if !strings.Contains(editorJS, "defaultMarkdownMode(") {
		t.Error("editor.js should reset Markdown files to preview on every open")
	}
	// Dialog UI menggantikan prompt/confirm/alert bawaan browser.
	dialogJS := get("/static/dialog.js")
	for _, want := range []string{"export function uiPrompt", "export function uiConfirm", "export function uiAlert", "showModal()"} {
		if !strings.Contains(dialogJS, want) {
			t.Errorf("dialog.js missing %q", want)
		}
	}
	for _, mod := range []string{"tree.js", "tabs.js", "tools.js", "workspaces.js", "processes.js", "app.js"} {
		js := get("/static/" + mod)
		for _, native := range []string{"prompt(", "confirm(", "alert("} {
			if strings.Contains(js, native) {
				t.Errorf("%s still uses native %s", mod, native)
			}
		}
	}
	// ES module imports must be versioned so a rebuild never reuses stale JS.
	if !strings.Contains(appJS, `from "./tabs.js?v=`) {
		t.Error("app.js missing versioned import of tabs.js")
	}
	if !strings.Contains(tabsJS, `from "./markdown.js?v=`) {
		t.Error("tabs.js missing versioned import of markdown.js")
	}

	index := get("/")
	for _, want := range []string{
		`name="viewport" content="width=device-width, initial-scale=1"`,
		`name="theme-color"`,
		`id="layout"`,
		`id="sidebarBackdrop"`,
		`id="btnMdPreview" type="button" class="active"`,
		`id="uiDialog" class="modal ui-dialog"`,
		`id="uiDialogInput"`,
		`id="wsFormPicker"`,
		`id="wsRootsPicker"`,
		`id="btnWsToggleManualPath"`,
		`/static/style.css?v=`,
		`/static/icons.js?v=`,
		`/static/theme.js?v=`,
		`/static/app.js?v=`,
	} {
		if !strings.Contains(index, want) {
			t.Errorf("index.html missing %q", want)
		}
	}
}

func TestLoginPageEnhancements(t *testing.T) {
	ui, _, _ := setupOnboardingEnv(t, config.Config{Token: "tok", Onboarded: boolPtr(true)})

	rec := httptest.NewRecorder()
	ui.LoginPage(rec, httptest.NewRequest(http.MethodGet, "/login", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /login = %d", rec.Code)
	}
	page := rec.Body.String()
	for _, want := range []string{
		`/static/favicon.svg?v=`,
		`for="token"`,
		`id="btnToggleToken"`,
		`id="error" role="alert"`,
		`id="loginVersion"`,
	} {
		if !strings.Contains(page, want) {
			t.Errorf("login page missing %q", want)
		}
	}
	if strings.Contains(page, "{{VERSION}}") || strings.Contains(page, "{{BUILT}}") {
		t.Error("login page still has unexpanded build placeholders")
	}
	if v := buildinfo.Get().Version(); !strings.Contains(page, v) {
		t.Errorf("login page missing injected version %q", v)
	}

	icons := httptest.NewRecorder()
	ui.Static().ServeHTTP(icons, httptest.NewRequest(http.MethodGet, "/static/favicon.svg", nil))
	if icons.Code != http.StatusOK || !strings.Contains(icons.Body.String(), "<svg") {
		t.Errorf("GET /static/favicon.svg = %d, body %q", icons.Code, icons.Body.String())
	}

	loginJS := httptest.NewRecorder()
	ui.Static().ServeHTTP(loginJS, httptest.NewRequest(http.MethodGet, "/static/login.js", nil))
	for _, want := range []string{`#i-eyeOff`, `aria-pressed`, `is-masked`, `"Signing in…"`} {
		if !strings.Contains(loginJS.Body.String(), want) {
			t.Errorf("login.js missing %q", want)
		}
	}
}

func TestStaticAssetsRevalidateWithETag(t *testing.T) {
	ws, err := workspace.New(t.TempDir(), 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	ui := New(ws, auth.New("tok", "session"), "test")
	h := ui.Static()

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/static/style.css", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /static/style.css = %d", rec.Code)
	}
	if cc := rec.Header().Get("Cache-Control"); cc != "no-cache" {
		t.Errorf("Cache-Control = %q, want no-cache", cc)
	}
	etag := rec.Header().Get("ETag")
	if etag == "" {
		t.Fatal("ETag header is empty")
	}

	req := httptest.NewRequest(http.MethodGet, "/static/style.css", nil)
	req.Header.Set("If-None-Match", etag)
	rec2 := httptest.NewRecorder()
	h.ServeHTTP(rec2, req)
	if rec2.Code != http.StatusNotModified {
		t.Errorf("conditional GET status = %d, want 304", rec2.Code)
	}

	recJS := httptest.NewRecorder()
	h.ServeHTTP(recJS, httptest.NewRequest(http.MethodGet, "/static/app.js", nil))
	if recJS.Code != http.StatusOK {
		t.Fatalf("GET /static/app.js = %d", recJS.Code)
	}
	if jsETag := recJS.Header().Get("ETag"); jsETag == "" {
		t.Error("app.js ETag is empty")
	}
	reqJS := httptest.NewRequest(http.MethodGet, "/static/app.js", nil)
	reqJS.Header.Set("If-None-Match", recJS.Header().Get("ETag"))
	recJS2 := httptest.NewRecorder()
	h.ServeHTTP(recJS2, reqJS)
	if recJS2.Code != http.StatusNotModified {
		t.Errorf("conditional JS GET status = %d, want 304", recJS2.Code)
	}
}

func TestPWAAssets(t *testing.T) {
	ui, _, _ := setupOnboardingEnv(t, config.Config{Token: "tok", Onboarded: boolPtr(true)})
	mux := http.NewServeMux()
	ui.RegisterPWARoutes(mux)

	cases := []struct {
		path      string
		wantCT    string
		swAllowed bool
		wantSub   string
	}{
		{path: "/manifest.webmanifest", wantCT: "application/manifest+json", wantSub: `"display": "standalone"`},
		{path: "/sw.js", wantCT: "text/javascript", swAllowed: true, wantSub: "shouldBypass"},
		{path: "/icon-192.png", wantCT: "image/png", wantSub: "PNG"},
		{path: "/icon-512.png", wantCT: "image/png", wantSub: "PNG"},
		{path: "/apple-touch-icon.png", wantCT: "image/png", wantSub: "PNG"},
	}

	for _, tc := range cases {
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, tc.path, nil))
		if rec.Code != http.StatusOK {
			t.Errorf("GET %s = %d, want 200", tc.path, rec.Code)
			continue
		}
		if ct := rec.Header().Get("Content-Type"); !strings.Contains(ct, tc.wantCT) {
			t.Errorf("GET %s Content-Type = %q, want substring %q", tc.path, ct, tc.wantCT)
		}
		if cc := rec.Header().Get("Cache-Control"); cc != "no-cache" {
			t.Errorf("GET %s Cache-Control = %q, want no-cache", tc.path, cc)
		}
		if etag := rec.Header().Get("ETag"); etag == "" {
			t.Errorf("GET %s ETag is empty", tc.path)
		}
		if tc.swAllowed && rec.Header().Get("Service-Worker-Allowed") != "/" {
			t.Errorf("GET %s Service-Worker-Allowed = %q, want /", tc.path, rec.Header().Get("Service-Worker-Allowed"))
		}
		if !strings.Contains(rec.Body.String(), tc.wantSub) {
			t.Errorf("GET %s body missing %q", tc.path, tc.wantSub)
		}
	}

	// The service worker precaches the app shell with versioned static URLs
	// and serves cached "/" for offline navigation.
	swRec := httptest.NewRecorder()
	ui.PWAAsset(swRec, httptest.NewRequest(http.MethodGet, "/sw.js", nil))
	sw := swRec.Body.String()
	if strings.Contains(sw, "__PRECACHE_URLS__") {
		t.Fatal("sw.js still has unexpanded precache placeholder")
	}
	for _, want := range []string{
		`"/"`,
		`"/static/style.css?v=`,
		`"/static/app.js?v=`,
		`"/static/hljs.bundle.js?v=`,
		`request.mode === "navigate"`,
		`cache.match("/")`,
		`ignoreSearch: true`,
	} {
		if !strings.Contains(sw, want) {
			t.Errorf("sw.js missing %q", want)
		}
	}
	wantCache := `"ngodingmcp-static-` + getStaticMeta().version + `"`
	if !strings.Contains(sw, wantCache) {
		t.Errorf("sw.js cache name mismatch: want %s", wantCache)
	}
	if idx := strings.LastIndex(sw, "isStaticAsset(url)"); idx >= 0 {
		staticBlock := sw[idx:]
		if strings.Contains(staticBlock, "ignoreSearch: true") {
			t.Error("sw.js must not ignore query strings when matching static assets")
		}
	}

	// HTML pages must reference the manifest, icons, and apple-touch-icon.
	for _, pageName := range []string{"index", "login"} {
		rec := httptest.NewRecorder()
		if pageName == "index" {
			ui.Index(rec, httptest.NewRequest(http.MethodGet, "/", nil))
		} else {
			ui.LoginPage(rec, httptest.NewRequest(http.MethodGet, "/login", nil))
		}
		if rec.Code != http.StatusOK {
			t.Fatalf("%s status = %d", pageName, rec.Code)
		}
		body := rec.Body.String()
		for _, want := range []string{
			`rel="manifest" href="/manifest.webmanifest"`,
			`rel="icon" type="image/svg+xml" href="/static/favicon.svg`,
			`rel="apple-touch-icon" href="/apple-touch-icon.png"`,
		} {
			if !strings.Contains(body, want) {
				t.Errorf("%s page missing %q", pageName, want)
			}
		}
	}
}

func TestRawHTMLPreviewHeaders(t *testing.T) {
	dir := t.TempDir()
	ws, err := workspace.New(dir, 1024*1024)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := ws.WriteFileFrom("test", "mockup.html", "<!doctype html><html><body>hi</body></html>"); err != nil {
		t.Fatal(err)
	}
	ui := New(ws, nil, "test")

	// Default download behavior stays strict.
	rec := httptest.NewRecorder()
	ui.handleGetRawFile(rec, httptest.NewRequest(http.MethodGet, "/raw?path=mockup.html", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("download status = %d", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); ct != "application/octet-stream" {
		t.Errorf("download Content-Type = %q, want application/octet-stream", ct)
	}
	if disp := rec.Header().Get("Content-Disposition"); !strings.HasPrefix(disp, "attachment") {
		t.Errorf("download Content-Disposition = %q, want attachment", disp)
	}
	if csp := rec.Header().Get("Content-Security-Policy"); csp != "default-src 'none'; sandbox" {
		t.Errorf("download CSP = %q", csp)
	}

	// Explicit preview=1 renders HTML inline inside an opaque-origin sandbox.
	rec = httptest.NewRecorder()
	ui.handleGetRawFile(rec, httptest.NewRequest(http.MethodGet, "/raw?path=mockup.html&preview=1", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("preview status = %d", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/html") {
		t.Errorf("preview Content-Type = %q, want text/html", ct)
	}
	if disp := rec.Header().Get("Content-Disposition"); !strings.HasPrefix(disp, "inline") {
		t.Errorf("preview Content-Disposition = %q, want inline", disp)
	}
	csp := rec.Header().Get("Content-Security-Policy")
	if !strings.Contains(csp, "sandbox") || !strings.Contains(csp, "allow-scripts") {
		t.Errorf("preview CSP missing sandbox/allow-scripts: %q", csp)
	}
	if strings.Contains(csp, "allow-same-origin") {
		t.Errorf("preview CSP must NOT include allow-same-origin: %q", csp)
	}
	if body := rec.Body.String(); !strings.Contains(body, `id="__ngodingmcp_back"`) || !strings.Contains(body, "pointerdown") {
		t.Errorf("preview HTML missing floating draggable back button")
	}
}
