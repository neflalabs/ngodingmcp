package webui

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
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

func TestAudit36_R01_IsDirectLoopbackRejectsProxyHeaders(t *testing.T) {
	headers := []string{
		"X-Forwarded-For",
		"X-Forwarded-Host",
		"X-Forwarded-Proto",
		"Forwarded",
		"X-Real-IP",
		"CF-Connecting-IP",
		"True-Client-IP",
		"X-Client-IP",
		"Fastly-Client-IP",
		"Via",
	}
	for _, h := range headers {
		req := httptest.NewRequest(http.MethodGet, "/api/onboarding/status", nil)
		req.RemoteAddr = "127.0.0.1:12345"
		req.Header.Set(h, "203.0.113.10")
		if isDirectLoopback(req) {
			t.Errorf("R-01: isDirectLoopback returned true with header %s", h)
		}
	}
}

func TestAudit36_R03_LogsRequireScopeAdmin(t *testing.T) {
	for _, path := range []string{"/logs", "/logs/stream"} {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		if got := apiScope(req); got != auth.ScopeAdmin {
			t.Errorf("R-03: apiScope(%s) = %q, want %q", path, got, auth.ScopeAdmin)
		}
	}
}

type audit36FailingSaveBackend struct {
	cfg config.Config
}

func (b *audit36FailingSaveBackend) Load() (config.Config, error) { return b.cfg, nil }
func (b *audit36FailingSaveBackend) Save(c config.Config) error   { return errors.New("save failed") }
func (b *audit36FailingSaveBackend) Update(fn func(*config.Config)) error {
	return errors.New("save failed")
}

func TestAudit36_R08_InvalidRTKDoesNotPersistPartialSettings(t *testing.T) {
	cfgDir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", cfgDir)
	config.SetBackend(nil)
	if err := config.Save(config.Config{PublicURL: "https://old.example", AllowSensitive: false}); err != nil {
		t.Fatal(err)
	}
	ui := &UI{}
	body := `{"publicUrl":"https://new.example","allowSensitive":true,"rtk":{"mode":"bogus"}}`
	req := httptest.NewRequest(http.MethodPut, "/settings", bytes.NewBufferString(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	ui.handlePutSettings(rec, req)

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400, got %d: %s", rec.Code, rec.Body.String())
	}
	after := config.LoadForRead()
	if after.PublicURL != "https://old.example" || after.AllowSensitive {
		t.Fatalf("R-08: partial settings persisted on 400: publicURL=%q allowSensitive=%v", after.PublicURL, after.AllowSensitive)
	}
}

func TestAudit36_R19_OnboardingRollbackEmptyEnvFile(t *testing.T) {
	dir := t.TempDir()
	envPath := filepath.Join(dir, "env")
	if err := os.WriteFile(envPath, []byte{}, 0o600); err != nil {
		t.Fatal(err)
	}
	config.SetBackend(&audit36FailingSaveBackend{})
	defer config.SetBackend(nil)

	ws, err := workspace.New(dir, 0)
	if err != nil {
		t.Fatal(err)
	}
	ui := New(ws, auth.New("secret-token-123456", "test"), "v0")
	ui.SetEnvFile(envPath)
	payload := map[string]any{
		"password": "strong-password-123",
		"root":     dir,
		"oauth":    true,
	}
	raw, _ := json.Marshal(payload)
	req := httptest.NewRequest(http.MethodPost, "/api/onboarding/complete", bytes.NewReader(raw))
	req.RemoteAddr = "127.0.0.1:4321"
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	ui.handleOnboardingComplete(rec, req)

	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("expected 500, got %d: %s", rec.Code, rec.Body.String())
	}
	after, err := os.ReadFile(envPath)
	if err != nil {
		t.Fatal(err)
	}
	if len(after) != 0 {
		t.Fatalf("R-19: empty env file was not rolled back, got %q", string(after))
	}
}

func TestAudit36_R20_ConfigExportDoesNotLeakHostPath(t *testing.T) {
	// Point XDG_CONFIG_HOME to a regular file so bundle.Export fails with a
	// host-path OS error ("not a directory").
	blocker := filepath.Join(t.TempDir(), "host-secret-blocker-audit36")
	if err := os.WriteFile(blocker, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("XDG_CONFIG_HOME", blocker)
	ui := &UI{}
	req := httptest.NewRequest(http.MethodPost, "/config/export", nil)
	ctx := auth.WithPrincipal(context.Background(), auth.Principal{ID: "ui", Method: "ui_session", Scopes: map[auth.Scope]bool{auth.ScopeAdmin: true}})
	req = req.WithContext(ctx)
	rec := httptest.NewRecorder()
	ui.handleConfigExport(rec, req)

	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("expected 500, got %d", rec.Code)
	}
	if strings.Contains(rec.Body.String(), "host-secret-blocker-audit36") || strings.Contains(rec.Body.String(), blocker) {
		t.Fatalf("R-20: config export leaked host path: %s", rec.Body.String())
	}
}
