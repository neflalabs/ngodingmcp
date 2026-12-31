package webui

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"ngodingmcp/internal/auth"
	"ngodingmcp/internal/config"
	"ngodingmcp/internal/workspace"
)

func TestChangePasswordAndLegacyTokenRemoval(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	legacy := "legacy-token-12345678901234567890"
	if err := config.Update(func(c *config.Config) {
		c.Token = legacy
	}); err != nil {
		t.Fatal(err)
	}
	ws, err := workspace.New(t.TempDir(), 0)
	if err != nil {
		t.Fatal(err)
	}
	authn := auth.New(legacy, "ngodingmcp_session")
	u := New(ws, authn, "test")

	// 1. Reject removing legacy token before an admin password is set.
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPut, "http://127.0.0.1:8080/api/settings", strings.NewReader(`{"token":""}`))
	req.Header.Set("Content-Type", "application/json")
	u.handlePutSettings(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("remove legacy token without password: status=%d want 400 body=%s", rec.Code, rec.Body.String())
	}

	// 2. Reject non-ui_session principal (e.g. API key).
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "http://127.0.0.1:8080/api/settings/password", strings.NewReader(`{"currentPassword":"`+legacy+`","newPassword":"kopi hitam pagi!"}`))
	req.Header.Set("Content-Type", "application/json")
	req = req.WithContext(auth.WithPrincipal(req.Context(), auth.AdminPrincipal("key:1", "k", "api_key")))
	u.handleChangePassword(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("api key change password: status=%d want 403", rec.Code)
	}

	// 3. Succeed with ui_session, keeping active session and revoking other session.
	keepSID, _ := authn.StartSession()
	otherSID, _ := authn.StartSession()
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "http://127.0.0.1:8080/api/settings/password", strings.NewReader(`{"currentPassword":"`+legacy+`","newPassword":" kopi hitam pagi! "}`))
	req.Header.Set("Content-Type", "application/json")
	req.AddCookie(&http.Cookie{Name: "ngodingmcp_session", Value: keepSID})
	req = req.WithContext(auth.WithPrincipal(req.Context(), auth.AdminPrincipal("ui", "ui", "ui_session")))
	u.handleChangePassword(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("change password: status=%d want 200 body=%s", rec.Code, rec.Body.String())
	}
	if !authn.Sessions().Valid(keepSID) {
		t.Fatal("active session should remain valid")
	}
	if authn.Sessions().Valid(otherSID) {
		t.Fatal("other session should be revoked")
	}
	// Leading/trailing spaces must be preserved.
	if !authn.ValidateWebLogin(" kopi hitam pagi! ") {
		t.Fatal("passphrase with spaces should verify")
	}
	if authn.ValidateWebLogin("kopi hitam pagi!") {
		t.Fatal("trimmed passphrase must not verify")
	}

	// 4. Now removing legacy token is allowed.
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPut, "http://127.0.0.1:8080/api/settings", strings.NewReader(`{"token":""}`))
	req.Header.Set("Content-Type", "application/json")
	u.handlePutSettings(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("remove legacy token with password: status=%d want 200 body=%s", rec.Code, rec.Body.String())
	}
	if got := config.LoadForRead().Token; got != "" {
		t.Fatalf("expected empty token after removal, got %q", got)
	}
}
