package webui

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"ngodingmcp/internal/auth"
	"ngodingmcp/internal/workspace"
)

func TestLoginSubmitWrongTokenThrottles(t *testing.T) {
	ws, err := workspace.New(t.TempDir(), 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	authn := auth.New("tok", "session")
	pwHash := mustHashPasswordForTest(t, "admin-pass")
	authn.SetAdminPasswordHash(pwHash)
	ui := New(ws, authn, "test")

	post := func(ip, token string) *httptest.ResponseRecorder {
		body := url.Values{"token": {token}}.Encode()
		req := httptest.NewRequest(http.MethodPost, "/login", strings.NewReader(body))
		req.RemoteAddr = ip + ":12345"
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		rec := httptest.NewRecorder()
		ui.LoginSubmit(rec, req)
		return rec
	}

	ip := "203.0.113.7"

	// Failed logins redirect to /login?error=1, never panic.
	for i := 0; i < loginMaxFailures; i++ {
		rec := post(ip, "wrong")
		if rec.Code != http.StatusSeeOther {
			t.Fatalf("attempt %d: status = %d, want %d", i+1, rec.Code, http.StatusSeeOther)
		}
		if loc := rec.Header().Get("Location"); loc != "/login?error=1" {
			t.Fatalf("attempt %d: Location = %q, want /login?error=1", i+1, loc)
		}
	}

	// The next failure is throttled before the token is checked.
	if rec := post(ip, "wrong"); rec.Code != http.StatusTooManyRequests {
		t.Fatalf("throttled status = %d, want %d", rec.Code, http.StatusTooManyRequests)
	}

	// Even the correct password from the throttled IP must be rejected with 429.
	if rec := post(ip, "admin-pass"); rec.Code != http.StatusTooManyRequests {
		t.Fatalf("throttled valid password status = %d, want %d", rec.Code, http.StatusTooManyRequests)
	}

	// A correct password from another address still works and sets a cookie.
	rec := post("203.0.113.8", "admin-pass")
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("valid login: status = %d, want %d", rec.Code, http.StatusSeeOther)
	}
	if cookies := rec.Result().Cookies(); len(cookies) == 0 {
		t.Fatal("valid login did not set a session cookie")
	}
}

func TestLoginSubmitTrustedProxyPrioritizesCFConnectingIP(t *testing.T) {
	ws, err := workspace.New(t.TempDir(), 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	authn := auth.New("tok", "session")
	authn.SetAdminPasswordHash(mustHashPasswordForTest(t, "admin-pass"))
	ui := New(ws, authn, "test")
	if err := ui.SetTrustedProxies([]string{"127.0.0.1/32"}); err != nil {
		t.Fatal(err)
	}

	post := func(cfIP, xff, token string) *httptest.ResponseRecorder {
		body := url.Values{"token": {token}}.Encode()
		req := httptest.NewRequest(http.MethodPost, "/login", strings.NewReader(body))
		req.RemoteAddr = "127.0.0.1:43210"
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		if cfIP != "" {
			req.Header.Set("CF-Connecting-IP", cfIP)
		}
		if xff != "" {
			req.Header.Set("X-Forwarded-For", xff)
		}
		rec := httptest.NewRecorder()
		ui.LoginSubmit(rec, req)
		return rec
	}

	const realClient = "198.51.100.42"
	for i := 0; i < loginMaxFailures; i++ {
		spoofedXFF := fmt.Sprintf("203.0.113.%d", i+1)
		rec := post(realClient, spoofedXFF, "wrong")
		if rec.Code != http.StatusSeeOther {
			t.Fatalf("attempt %d: status = %d, want %d", i+1, rec.Code, http.StatusSeeOther)
		}
	}

	// Changing X-Forwarded-For must NOT bypass throttling when CF-Connecting-IP is constant.
	rec := post(realClient, "203.0.113.250", "wrong")
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("spoofed XFF bypass: status = %d, want %d", rec.Code, http.StatusTooManyRequests)
	}

	// A different CF-Connecting-IP is not throttled.
	rec = post("198.51.100.99", "203.0.113.251", "admin-pass")
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("other CF-Connecting-IP: status = %d, want %d", rec.Code, http.StatusSeeOther)
	}
}

func TestUIClientIP(t *testing.T) {
	ws, err := workspace.New(t.TempDir(), 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	authn := auth.New("tok", "session")
	ui := New(ws, authn, "test")
	if err := ui.SetTrustedProxies([]string{"127.0.0.1/32"}); err != nil {
		t.Fatal(err)
	}

	tests := []struct {
		name       string
		remoteAddr string
		cfIP       string
		xff        string
		xri        string
		want       string
	}{
		{
			name:       "trusted prefers CF-Connecting-IP over XFF and XRI",
			remoteAddr: "127.0.0.1:1234",
			cfIP:       "198.51.100.10",
			xff:        "203.0.113.1, 10.0.0.1",
			xri:        "203.0.113.2",
			want:       "198.51.100.10",
		},
		{
			name:       "trusted falls back to XFF when CF-Connecting-IP is invalid",
			remoteAddr: "127.0.0.1:1234",
			cfIP:       "not-an-ip",
			xff:        "203.0.113.1, 10.0.0.1",
			xri:        "203.0.113.2",
			want:       "203.0.113.1",
		},
		{
			name:       "trusted falls back to X-Real-IP when CF and XFF absent",
			remoteAddr: "127.0.0.1:1234",
			xri:        "203.0.113.2",
			want:       "203.0.113.2",
		},
		{
			name:       "untrusted ignores all forwarding headers",
			remoteAddr: "192.0.2.55:1234",
			cfIP:       "198.51.100.10",
			xff:        "203.0.113.1",
			xri:        "203.0.113.2",
			want:       "192.0.2.55",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, "/login", nil)
			req.RemoteAddr = tc.remoteAddr
			if tc.cfIP != "" {
				req.Header.Set("CF-Connecting-IP", tc.cfIP)
			}
			if tc.xff != "" {
				req.Header.Set("X-Forwarded-For", tc.xff)
			}
			if tc.xri != "" {
				req.Header.Set("X-Real-IP", tc.xri)
			}
			if got := ui.clientIP(req); got != tc.want {
				t.Fatalf("clientIP() = %q, want %q", got, tc.want)
			}
		})
	}
}
