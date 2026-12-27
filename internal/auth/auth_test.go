package auth

import (
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
)

func testAuth() *Authenticator {
	return New("test-token-123", "ngodingmcp_session")
}

func TestCheckCredentials(t *testing.T) {
	a := testAuth()

	for _, tc := range []struct {
		name string
		set  func(r *http.Request)
		want bool
	}{
		{"bearer valid", func(r *http.Request) { r.Header.Set("Authorization", "Bearer test-token-123") }, true},
		{"bearer case-insensitive scheme", func(r *http.Request) { r.Header.Set("Authorization", "bearer test-token-123") }, true},
		{"bearer wrong", func(r *http.Request) { r.Header.Set("Authorization", "Bearer wrong") }, false},
		{"bearer empty", func(r *http.Request) { r.Header.Set("Authorization", "Bearer ") }, false},
		{"x-api-key valid", func(r *http.Request) { r.Header.Set("X-API-Key", "test-token-123") }, true},
		{"x-api-key wrong", func(r *http.Request) { r.Header.Set("X-API-Key", "nope") }, false},
		{"cookie valid (opaque session)", func(r *http.Request) {
			id, err := a.Sessions().Create()
			if err != nil {
				t.Fatal(err)
			}
			r.AddCookie(&http.Cookie{Name: "ngodingmcp_session", Value: id})
		}, true},
		{"cookie missing", func(r *http.Request) {}, false},
		{"cookie wrong", func(r *http.Request) { r.AddCookie(&http.Cookie{Name: "ngodingmcp_session", Value: "nope"}) }, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8080/mcp", nil)
			tc.set(req)
			if got := a.Check(req); got != tc.want {
				t.Fatalf("Check = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestCheckPrefixTrap(t *testing.T) {
	a := testAuth()
	req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8080/mcp", nil)
	req.Header.Set("Authorization", "Bearer test-token")
	if a.Check(req) {
		t.Fatal("prefix of the token authenticated")
	}
	req.Header.Set("Authorization", "Bearer test-token-1234")
	if a.Check(req) {
		t.Fatal("token with an extra character authenticated")
	}
}

func TestValidateAndCookieName(t *testing.T) {
	a := testAuth()
	if !a.Validate("test-token-123") {
		t.Fatal("Validate(good) = false")
	}
	if a.Validate("nope") {
		t.Fatal("Validate(bad) = true")
	}
	if a.Validate("") {
		t.Fatal("Validate(empty) = true")
	}
	if got := a.CookieName(); got != "ngodingmcp_session" {
		t.Fatalf("CookieName = %q", got)
	}
}

func TestAPIMiddleware(t *testing.T) {
	a := testAuth()
	inner := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	})

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8080/mcp", nil)
	a.API(inner).ServeHTTP(rec, req)
	res := rec.Result()
	if res.StatusCode != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401", res.StatusCode)
	}
	if got := res.Header.Get("WWW-Authenticate"); got == "" {
		t.Fatal("missing WWW-Authenticate challenge")
	}
	if ct := res.Header.Get("Content-Type"); ct != "application/json" {
		t.Fatalf("Content-Type = %q", ct)
	}

	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8080/mcp", nil)
	req.Header.Set("Authorization", "Bearer test-token-123")
	a.API(inner).ServeHTTP(rec, req)
	if rec.Result().StatusCode != http.StatusNoContent {
		t.Fatalf("status = %d, want 204", rec.Result().StatusCode)
	}
}

func TestPageMiddlewareRedirectsToLogin(t *testing.T) {
	a := testAuth()
	inner := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	})

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8080/", nil)
	a.Page(inner).ServeHTTP(rec, req)
	res := rec.Result()
	if res.StatusCode != http.StatusSeeOther {
		t.Fatalf("status = %d, want 303", res.StatusCode)
	}
	if loc := res.Header.Get("Location"); loc != "/login" {
		t.Fatalf("Location = %q, want /login", loc)
	}

	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8080/", nil)
	req.Header.Set("Authorization", "Bearer test-token-123")
	a.Page(inner).ServeHTTP(rec, req)
	if rec.Result().StatusCode != http.StatusNoContent {
		t.Fatalf("status = %d, want 204", rec.Result().StatusCode)
	}
}

func TestMultiClientTokensMatchAndIsolateUI(t *testing.T) {
	a := testAuth()
	a.SetClientTokens([]ClientToken{
		{Label: "client-one", Token: "client-token-one-123456"},
		{Label: "client-two", Token: "client-token-two-123456"},
	})

	req1 := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:8080/mcp", nil)
	req1.Header.Set("Authorization", "Bearer client-token-one-123456")
	id1, label1, ok := a.MatchClientHeader(req1)
	if !ok || id1 == "" || label1 != "client-one" {
		t.Fatalf("client-one match = (%q, %q, %v), want non-empty id and label client-one", id1, label1, ok)
	}

	req2 := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:8080/mcp", nil)
	req2.Header.Set("X-API-Key", "client-token-two-123456")
	id2, label2, ok := a.MatchClientHeader(req2)
	if !ok || id2 == "" || label2 != "client-two" {
		t.Fatalf("client-two match = (%q, %q, %v), want non-empty id and label client-two", id2, label2, ok)
	}
	if id1 == id2 {
		t.Fatalf("expected distinct client IDs, both %q", id1)
	}

	reqMain := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:8080/mcp", nil)
	reqMain.Header.Set("Authorization", "Bearer test-token-123")
	idMain, _, ok := a.MatchClientHeader(reqMain)
	if !ok || idMain != "" {
		t.Fatalf("main token match = (%q, %v), want empty id and ok=true", idMain, ok)
	}

	if a.Validate("client-token-one-123456") {
		t.Fatal("client token must not be accepted by Validate (Web UI login)")
	}
	if got := a.ClientLabelForSession(id1); got != "client-one" {
		t.Fatalf("ClientLabelForSession(id1) = %q, want client-one", got)
	}
	if got := a.ClientLabelForSession(id2); got != "client-two" {
		t.Fatalf("ClientLabelForSession(id2) = %q, want client-two", got)
	}
	if got := a.ClientLabelForSession("tok-unknown"); got != "" {
		t.Fatalf("ClientLabelForSession(unknown) = %q, want empty", got)
	}

	a.SetClientTokens([]ClientToken{
		{Label: "client-two", Token: "client-token-two-123456"},
	})
	if a.CheckHeader(req1) {
		t.Fatal("revoked client-one token still authenticated")
	}
	if !a.CheckHeader(req2) {
		t.Fatal("remaining client-two token failed authentication")
	}
	if got := a.ClientLabelForSession(id1); got != "" {
		t.Fatalf("revoked client token still has label %q", got)
	}
}

func TestAllowsOAuthConcurrentWithSetAuthMode(t *testing.T) {
	a := testAuth()
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		for i := 0; i < 200; i++ {
			a.SetAuthMode("oauth")
			a.SetAuthMode("token")
			a.SetAuthMode("mixed")
		}
	}()
	go func() {
		defer wg.Done()
		for i := 0; i < 600; i++ {
			_ = a.AllowsOAuth()
		}
	}()
	wg.Wait()
}

