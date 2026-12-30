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
	"ngodingmcp/internal/bundle"
	"ngodingmcp/internal/config"
)

func TestConfigBundleRoutesRequireAdmin(t *testing.T) {
	if got := apiScope(httptest.NewRequest(http.MethodPost, "/config/export", nil)); got != auth.ScopeAdmin {
		t.Fatalf("POST /config/export scope = %s, want admin", got)
	}
	if got := apiScope(httptest.NewRequest(http.MethodPost, "/config/import", nil)); got != auth.ScopeAdmin {
		t.Fatalf("POST /config/import scope = %s, want admin", got)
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

	expReq := httptest.NewRequest(http.MethodPost, "/config/export", nil)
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
