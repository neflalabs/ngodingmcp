package app

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestHTTPServerTimeouts(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	srv, err := New(Config{Root: t.TempDir(), Addr: "127.0.0.1:0", Version: "test", Token: testToken, OAuthDisabled: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = srv.Shutdown(ctx)
	})
	if srv.http.ReadHeaderTimeout != 10*time.Second || srv.http.ReadTimeout != 30*time.Second || srv.http.IdleTimeout != 120*time.Second {
		t.Fatalf("timeouts = header %s read %s idle %s", srv.http.ReadHeaderTimeout, srv.http.ReadTimeout, srv.http.IdleTimeout)
	}
}

func TestTrustedProxySettingsApplyLiveToAuthThrottle(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	srv, err := New(Config{
		Root:           t.TempDir(),
		Addr:           "127.0.0.1:0",
		Version:        "test",
		Token:          testToken,
		OAuthDisabled:  true,
		TrustedProxies: []string{"loopback"},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = srv.Shutdown(ctx)
	})

	do := func(method, path, body, remote, xff, auth string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, "http://127.0.0.1:8080"+path, strings.NewReader(body))
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		if auth != "" {
			req.Header.Set("Authorization", auth)
		}
		req.RemoteAddr = remote
		if xff != "" {
			req.Header.Set("X-Forwarded-For", xff)
		}
		rec := httptest.NewRecorder()
		srv.http.Handler.ServeHTTP(rec, req)
		return rec
	}

	rec := do(http.MethodPut, "/api/settings", `{"trustedProxies":["none"]}`, "127.0.0.1:1111", "", "Bearer "+testToken)
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT settings = %d: %s", rec.Code, rec.Body.String())
	}

	// After switching trustedProxies to none at runtime, distinct
	// X-Forwarded-For values no longer split the throttle bucket.
	for i := 0; i < 5; i++ {
		rec := do(http.MethodGet, "/api/info", "", "127.0.0.1:2222", "198.51.100."+strconv.Itoa(i+1), "Bearer wrong-token")
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("bad auth %d: status %d, want 401", i, rec.Code)
		}
	}
	rec = do(http.MethodGet, "/api/info", "", "127.0.0.1:2222", "198.51.100.99", "Bearer wrong-token")
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("auth after live proxy change = %d, want 429", rec.Code)
	}
}

func TestTrustedProxySettingsApplyLiveToOAuthIssuer(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	srv, err := New(Config{
		Root:           t.TempDir(),
		Addr:           "127.0.0.1:0",
		Version:        "test",
		Token:          testToken,
		TrustedProxies: []string{"loopback"},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = srv.Shutdown(ctx)
	})
	metadataIssuer := func() string {
		req := httptest.NewRequest(http.MethodGet, "http://mcp.example.test/.well-known/oauth-authorization-server", nil)
		req.Host = "mcp.example.test"
		req.RemoteAddr = "127.0.0.1:1234"
		req.Header.Set("X-Forwarded-Proto", "https")
		rec := httptest.NewRecorder()
		srv.http.Handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("metadata status = %d: %s", rec.Code, rec.Body.String())
		}
		var body map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatal(err)
		}
		iss, _ := body["issuer"].(string)
		return iss
	}
	if got := metadataIssuer(); got != "https://mcp.example.test" {
		t.Fatalf("initial issuer = %q, want https", got)
	}
	req := httptest.NewRequest(http.MethodPut, "http://127.0.0.1:8080/api/settings", strings.NewReader(`{"trustedProxies":["none"]}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+testToken)
	rec := httptest.NewRecorder()
	srv.http.Handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT settings = %d: %s", rec.Code, rec.Body.String())
	}
	if got := metadataIssuer(); got != "http://mcp.example.test" {
		t.Fatalf("issuer after live update = %q, want http", got)
	}
}
