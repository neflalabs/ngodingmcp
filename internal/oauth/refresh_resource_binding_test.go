package oauth

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

func TestRefreshTokenRejectsDifferentOrigin(t *testing.T) {
	cfg := testConfig(t)
	cfg.PublicURL = ""
	s, err := New(cfg)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	s.clients["cli-1"] = registeredClient{ClientID: "cli-1", RedirectURIs: []string{"http://localhost/cb"}}

	pair, err := s.issueTokenPairFor("http://lan.local:8080", "cli-1", "mcp", "", "http://lan.local:8080/mcp", "")
	if err != nil {
		t.Fatalf("issueTokenPairFor: %v", err)
	}

	postRefresh := func(targetURL, proto, resource, refreshTok string) *httptest.ResponseRecorder {
		form := url.Values{
			"grant_type":    {"refresh_token"},
			"client_id":     {"cli-1"},
			"refresh_token": {refreshTok},
			"resource":      {resource},
		}
		req := httptest.NewRequest(http.MethodPost, targetURL, strings.NewReader(form.Encode()))
		req.RemoteAddr = "127.0.0.1:43210"
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		if proto != "" {
			req.Header.Set("X-Forwarded-Proto", proto)
		}
		rec := httptest.NewRecorder()
		s.handleToken(rec, req)
		return rec
	}

	rec := postRefresh("http://abc-xyz.trycloudflare.com/oauth/token", "https", "https://abc-xyz.trycloudflare.com/mcp", pair.RefreshToken)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("cross-origin refresh status = %d, want 400: %s", rec.Code, rec.Body.String())
	}
	var errResp map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &errResp); err != nil {
		t.Fatalf("decode error response: %v", err)
	}
	if errResp["error"] != "invalid_target" {
		t.Fatalf("cross-origin refresh error = %v, want invalid_target", errResp["error"])
	}

	// Token must remain usable on its original origin/resource.
	rec = postRefresh("http://lan.local:8080/oauth/token", "", "http://lan.local:8080/mcp", pair.RefreshToken)
	if rec.Code != http.StatusOK {
		t.Fatalf("same-origin refresh status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
}
