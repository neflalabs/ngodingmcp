package app

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"ngodingmcp/internal/auth"
	"ngodingmcp/internal/config"
)

func TestMCPRejectsUISessionCookieWhenOAuthDisabled(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	config.SetBackend(nil)
	t.Cleanup(func() { config.SetBackend(nil) })
	const adminPassword = "admin-password-test"
	adminHash, err := auth.HashPassword(adminPassword)
	if err != nil {
		t.Fatal(err)
	}
	if err := config.Update(func(c *config.Config) {
		c.AdminPasswordHash = adminHash
	}); err != nil {
		t.Fatal(err)
	}
	srv, err := New(Config{
		Root:              t.TempDir(),
		Addr:              "127.0.0.1:0",
		Version:           "test",
		Token:             testToken,
		AdminPasswordHash: adminHash,
		OAuthDisabled:     true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := srv.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(ctx)
	})
	base := srv.BaseURL()
	client := &http.Client{
		Timeout: 15 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}

	form := url.Values{"token": {adminPassword}}
	req, err := http.NewRequest(http.MethodPost, base+"/login", strings.NewReader(form.Encode()))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	res, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	var session *http.Cookie
	for _, c := range res.Cookies() {
		if c.Name == "ngodingmcp_session" {
			session = c
		}
	}
	if session == nil {
		t.Fatalf("no session cookie in login response: %v", res.Header.Get("Set-Cookie"))
	}

	body := `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`
	mcpReq := func() *http.Request {
		r, err := http.NewRequest(http.MethodPost, base+"/mcp", strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		r.Header.Set("Content-Type", "application/json")
		return r
	}

	withCookie := mcpReq()
	withCookie.AddCookie(session)
	res, err = client.Do(withCookie)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusUnauthorized {
		t.Fatalf("/mcp with UI cookie status = %d, want 401", res.StatusCode)
	}

	withToken := mcpReq()
	withToken.Header.Set("Authorization", "Bearer "+testToken)
	res, err = client.Do(withToken)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode == http.StatusUnauthorized {
		t.Fatal("/mcp rejected a valid static token")
	}
}

func TestMultiClientTokensOnMCP(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())

	tok1 := "client-token-alpha-0123456789"
	tok2 := "client-token-beta-0123456789"

	for _, oauthDisabled := range []bool{true, false} {
		srv, err := New(Config{
			Root:          t.TempDir(),
			Addr:          "127.0.0.1:0",
			Version:       "test",
			Token:         testToken,
			OAuthDisabled: oauthDisabled,
		})
		if err != nil {
			t.Fatal(err)
		}
		if err := srv.Start(); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			_ = srv.Shutdown(ctx)
		})

		if err := config.Update(func(c *config.Config) {
			c.ClientTokens = []config.ClientToken{
				{Label: "client-alpha", Token: tok1},
				{Label: "client-beta", Token: tok2},
			}
		}); err != nil {
			t.Fatal(err)
		}
		base := srv.BaseURL()

		httpClient := &http.Client{Timeout: 2 * time.Second}
		body := `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`

		for name, tok := range map[string]string{"client1": tok1, "client2": tok2} {
			req, err := http.NewRequest(http.MethodPost, base+"/mcp", strings.NewReader(body))
			if err != nil {
				t.Fatal(err)
			}
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Authorization", "Bearer "+tok)
			res, err := httpClient.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			res.Body.Close()
			if res.StatusCode == http.StatusUnauthorized {
				t.Fatalf("oauthDisabled=%v %s: configured token rejected with 401", oauthDisabled, name)
			}
		}

		noRedirect := &http.Client{
			Timeout: 2 * time.Second,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		}
		form := url.Values{"token": {tok1}}
		loginReq, err := http.NewRequest(http.MethodPost, base+"/login", strings.NewReader(form.Encode()))
		if err != nil {
			t.Fatal(err)
		}
		loginReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		loginRes, err := noRedirect.Do(loginReq)
		if err != nil {
			t.Fatal(err)
		}
		loginRes.Body.Close()
		if loginRes.StatusCode == http.StatusSeeOther {
			for _, c := range loginRes.Cookies() {
				if c.Name == "ngodingmcp_session" {
					t.Fatal("client token unexpectedly created a Web UI session")
				}
			}
		}
	}
}
