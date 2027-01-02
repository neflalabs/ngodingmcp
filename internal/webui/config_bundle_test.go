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
	"ngodingmcp/internal/bundle"
	"ngodingmcp/internal/config"
	"ngodingmcp/internal/store"
)

func TestConfigBundleRoutesRequireAdmin(t *testing.T) {
	if got := apiScope(httptest.NewRequest(http.MethodPost, "/config/export", nil)); got != auth.ScopeAdmin {
		t.Fatalf("POST /config/export scope = %s, want admin", got)
	}
	if got := apiScope(httptest.NewRequest(http.MethodPost, "/config/import", nil)); got != auth.ScopeAdmin {
		t.Fatalf("POST /config/import scope = %s, want admin", got)
	}
	if got := apiScope(httptest.NewRequest(http.MethodPost, "/config/inspect", nil)); got != auth.ScopeAdmin {
		t.Fatalf("POST /config/inspect scope = %s, want admin", got)
	}
}

func TestConfigExportAndImportLiveConflict(t *testing.T) {
	xdg := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", xdg)
	cfgDir := filepath.Join(xdg, "ngodingmcp")
	if err := os.MkdirAll(cfgDir, 0o700); err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(config.Config{Root: "/local/root", Token: "tok-secret"})
	if err := os.WriteFile(filepath.Join(cfgDir, "config.json"), raw, 0o600); err != nil {
		t.Fatal(err)
	}

	u := &UI{}
	mux := http.NewServeMux()
	u.addConfigBundleRoutes(mux)

	uiAdmin := auth.Principal{
		ID:     "admin-ui",
		Method: "ui_session",
		Scopes: map[auth.Scope]bool{auth.ScopeAdmin: true},
	}

	// Non-ui_session principal (e.g. API key) must be rejected.
	apiKeyReq := httptest.NewRequest(http.MethodPost, "/config/export", nil)
	apiKeyReq = apiKeyReq.WithContext(auth.WithPrincipal(apiKeyReq.Context(), auth.Principal{
		ID:     "key-admin",
		Method: "api_key",
		Scopes: map[auth.Scope]bool{auth.ScopeAdmin: true},
	}))
	apiKeyRec := httptest.NewRecorder()
	mux.ServeHTTP(apiKeyRec, apiKeyReq)
	if apiKeyRec.Code != http.StatusForbidden {
		t.Fatalf("api_key export status = %d, want 403", apiKeyRec.Code)
	}

	// Cross-origin export must be rejected.
	crossReq := httptest.NewRequest(http.MethodPost, "http://localhost:8080/config/export", nil)
	crossReq.Header.Set("Origin", "https://evil.example")
	crossReq = crossReq.WithContext(auth.WithPrincipal(crossReq.Context(), uiAdmin))
	crossRec := httptest.NewRecorder()
	mux.ServeHTTP(crossRec, crossReq)
	if crossRec.Code != http.StatusForbidden {
		t.Fatalf("cross-origin export status = %d, want 403", crossRec.Code)
	}

	expReq := httptest.NewRequest(http.MethodPost, "/config/export", nil)
	expReq = expReq.WithContext(auth.WithPrincipal(expReq.Context(), uiAdmin))
	expRec := httptest.NewRecorder()
	mux.ServeHTTP(expRec, expReq)
	if expRec.Code != http.StatusOK {
		t.Fatalf("export status = %d, body = %s", expRec.Code, expRec.Body.String())
	}
	if ct := expRec.Header().Get("Content-Type"); ct != "application/gzip" {
		t.Fatalf("unexpected Content-Type: %q", ct)
	}
	if cc := expRec.Header().Get("Cache-Control"); cc != "no-store" {
		t.Fatalf("unexpected Cache-Control: %q", cc)
	}
	archive := filepath.Join(t.TempDir(), "dl.tar.gz")
	if err := os.WriteFile(archive, expRec.Body.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := bundle.Inspect(archive); err != nil {
		t.Fatalf("downloaded bundle failed Inspect: %v", err)
	}

	impReq := httptest.NewRequest(http.MethodPost, "/config/import", nil)
	impRec := httptest.NewRecorder()
	mux.ServeHTTP(impRec, impReq)
	if impRec.Code != http.StatusConflict {
		t.Fatalf("import while running status = %d, want 409", impRec.Code)
	}
	if !strings.Contains(impRec.Body.String(), "stop it before importing") {
		t.Fatalf("unexpected conflict body: %s", impRec.Body.String())
	}
}

func TestConfigExportSnapshotV2AndInspect(t *testing.T) {
	xdg := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", xdg)
	cfgDir := filepath.Join(xdg, "ngodingmcp")
	st, err := store.Open(filepath.Join(cfgDir, store.DefaultDBFile))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	if err := st.SaveConfigAtomic(t.Context(), "config", `{"addr":"127.0.0.1:8080"}`, []store.WorkspaceRecord{{Name: "ws-ui", Path: "/tmp/ws-ui"}}, nil); err != nil {
		t.Fatal(err)
	}

	u := New(nil, nil, "test")
	u.SetStore(st)
	mux := http.NewServeMux()
	u.addConfigBundleRoutes(mux)

	uiAdmin := auth.Principal{
		ID:     "admin-ui",
		Method: "ui_session",
		Scopes: map[auth.Scope]bool{auth.ScopeAdmin: true},
	}

	expReq := httptest.NewRequest(http.MethodPost, "/config/export?mode=full", nil)
	expReq = expReq.WithContext(auth.WithPrincipal(expReq.Context(), uiAdmin))
	expRec := httptest.NewRecorder()
	mux.ServeHTTP(expRec, expReq)
	if expRec.Code != http.StatusOK {
		t.Fatalf("export mode=full status = %d, body = %s", expRec.Code, expRec.Body.String())
	}

	// Inspect must require ui_session and sameOrigin.
	badInspect := httptest.NewRequest(http.MethodPost, "/config/inspect", bytes.NewReader(expRec.Body.Bytes()))
	badInspect = badInspect.WithContext(auth.WithPrincipal(badInspect.Context(), auth.Principal{
		ID:     "key-admin",
		Method: "api_key",
		Scopes: map[auth.Scope]bool{auth.ScopeAdmin: true},
	}))
	badRec := httptest.NewRecorder()
	mux.ServeHTTP(badRec, badInspect)
	if badRec.Code != http.StatusForbidden {
		t.Fatalf("api_key inspect status = %d, want 403", badRec.Code)
	}

	insReq := httptest.NewRequest(http.MethodPost, "/config/inspect", bytes.NewReader(expRec.Body.Bytes()))
	insReq = insReq.WithContext(auth.WithPrincipal(insReq.Context(), uiAdmin))
	insRec := httptest.NewRecorder()
	mux.ServeHTTP(insRec, insReq)
	if insRec.Code != http.StatusOK {
		t.Fatalf("inspect status = %d, body = %s", insRec.Code, insRec.Body.String())
	}
	var rep bundle.InspectReport
	if err := json.Unmarshal(insRec.Body.Bytes(), &rep); err != nil {
		t.Fatalf("decode inspect report: %v", err)
	}
	if !rep.CanFull || rep.Mode != bundle.ModeFull || rep.Workspaces != 1 {
		t.Fatalf("unexpected inspect report: %+v", rep)
	}

	// Full restore while running must return 409 Conflict.
	fullImpReq := httptest.NewRequest(http.MethodPost, "/config/import?mode=full", bytes.NewReader(expRec.Body.Bytes()))
	fullImpReq = fullImpReq.WithContext(auth.WithPrincipal(fullImpReq.Context(), uiAdmin))
	fullImpRec := httptest.NewRecorder()
	mux.ServeHTTP(fullImpRec, fullImpReq)
	if fullImpRec.Code != http.StatusConflict {
		t.Fatalf("live full import status = %d, want 409: %s", fullImpRec.Code, fullImpRec.Body.String())
	}

	// Portable restore while running must succeed atomically and preserve local workspace.
	portImpReq := httptest.NewRequest(http.MethodPost, "/config/import?mode=portable&keep_local_auth=1&include_env=0", bytes.NewReader(expRec.Body.Bytes()))
	portImpReq = portImpReq.WithContext(auth.WithPrincipal(portImpReq.Context(), uiAdmin))
	portImpRec := httptest.NewRecorder()
	mux.ServeHTTP(portImpRec, portImpReq)
	if portImpRec.Code != http.StatusOK {
		t.Fatalf("live portable import status = %d, want 200: %s", portImpRec.Code, portImpRec.Body.String())
	}
	var impRep bundle.ImportReport
	if err := json.Unmarshal(portImpRec.Body.Bytes(), &impRep); err != nil {
		t.Fatalf("decode import report: %v", err)
	}
	if impRep.Mode != bundle.ModePortable || len(impRep.Imported) == 0 {
		t.Fatalf("unexpected import report: %+v", impRep)
	}
}
