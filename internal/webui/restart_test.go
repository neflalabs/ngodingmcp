package webui

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"ngodingmcp/internal/auth"
	"ngodingmcp/internal/selfrestart"
	"ngodingmcp/internal/workspace"
)

func newRestartTestUI(t *testing.T) (*UI, http.Handler) {
	t.Helper()
	ws, err := workspace.New(t.TempDir(), 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	authn := auth.New(testToken, "session")
	ui := New(ws, authn, "test")
	mux := http.NewServeMux()
	mux.Handle("/api/", authn.API(http.StripPrefix("/api", ui.API())))
	return ui, mux
}

func TestRestartRequiresAuth(t *testing.T) {
	ui, h := newRestartTestUI(t)
	called := false
	ui.SetRestarter(func() (string, error) {
		called = true
		return "scheduled", nil
	})

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/restart", nil))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401", rec.Code)
	}
	if called {
		t.Fatal("restarter ran without authentication")
	}
}

func TestRestartEndpointResponses(t *testing.T) {
	do := func(h http.Handler, method string) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(method, "/api/restart", nil)
		req.Header.Set("Authorization", "Bearer "+testToken)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}

	t.Run("unconfigured", func(t *testing.T) {
		_, h := newRestartTestUI(t)
		rec := do(h, http.MethodPost)
		if rec.Code != http.StatusNotImplemented {
			t.Fatalf("status = %d, want 501: %s", rec.Code, rec.Body.String())
		}
		var out map[string]string
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatalf("decode: %v", err)
		}
		if out["error"] == "" {
			t.Fatalf("expected error message, got %+v", out)
		}
	})

	t.Run("conflict", func(t *testing.T) {
		ui, h := newRestartTestUI(t)
		ui.SetRestarter(func() (string, error) {
			return "", selfrestart.ErrNotService
		})
		rec := do(h, http.MethodPost)
		if rec.Code != http.StatusConflict {
			t.Fatalf("status = %d, want 409: %s", rec.Code, rec.Body.String())
		}
		var out map[string]string
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatalf("decode: %v", err)
		}
		if !strings.Contains(out["error"], "systemd") {
			t.Fatalf("error = %q, want systemd notice", out["error"])
		}
	})

	t.Run("accepted", func(t *testing.T) {
		ui, h := newRestartTestUI(t)
		calls := 0
		ui.SetRestarter(func() (string, error) {
			calls++
			return "Restart of ngodingmcp.service scheduled in 1s.", nil
		})
		rec := do(h, http.MethodPost)
		if rec.Code != http.StatusAccepted {
			t.Fatalf("status = %d, want 202: %s", rec.Code, rec.Body.String())
		}
		if ct := rec.Header().Get("Content-Type"); !strings.Contains(ct, "application/json") {
			t.Errorf("Content-Type = %q, want application/json", ct)
		}
		var out map[string]string
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatalf("decode: %v", err)
		}
		if calls != 1 || out["message"] != "Restart of ngodingmcp.service scheduled in 1s." {
			t.Fatalf("calls=%d out=%+v", calls, out)
		}
	})

	t.Run("get_not_routed", func(t *testing.T) {
		ui, h := newRestartTestUI(t)
		called := false
		ui.SetRestarter(func() (string, error) {
			called = true
			return "scheduled", nil
		})
		// Unmatched methods fall through top's "/" catch-all to filesAPI (404).
		rec := do(h, http.MethodGet)
		if rec.Code != http.StatusNotFound {
			t.Fatalf("status = %d, want 404", rec.Code)
		}
		if called {
			t.Fatal("restarter ran on GET /api/restart")
		}
	})
}
