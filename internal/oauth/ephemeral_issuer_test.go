package oauth

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestEphemeralIssuerOverride(t *testing.T) {
	cfg := testConfig(t)
	cfg.PublicURL = "https://mcp.example.com"
	s, err := New(cfg)
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	reqFor := func(host, proto string) *http.Request {
		r := httptest.NewRequest(http.MethodGet, "http://"+host+"/.well-known/oauth-authorization-server", nil)
		r.RemoteAddr = "127.0.0.1:43210"
		if proto != "" {
			r.Header.Set("X-Forwarded-Proto", proto)
		}
		return r
	}

	if got := s.Issuer(reqFor("abc-xyz.trycloudflare.com", "https")); got != "https://mcp.example.com" {
		t.Fatalf("before override: got %q, want static PublicURL", got)
	}

	s.SetEphemeralIssuer("abc-xyz.trycloudflare.com", "https://abc-xyz.trycloudflare.com/")
	if got := s.Issuer(reqFor("ABC-XYZ.trycloudflare.com", "https")); got != "https://abc-xyz.trycloudflare.com" {
		t.Fatalf("matching tunnel host: got %q, want ephemeral URL", got)
	}
	if got := s.Issuer(reqFor("other.example.com", "https")); got != "https://mcp.example.com" {
		t.Fatalf("non-matching host: got %q, want static PublicURL", got)
	}
	if got := s.Issuer(reqFor("sub.abc-xyz.trycloudflare.com", "https")); got != "https://mcp.example.com" {
		t.Fatalf("subdomain host: got %q, want static PublicURL", got)
	}

	s.SetEphemeralIssuer("", "")
	if got := s.Issuer(reqFor("abc-xyz.trycloudflare.com", "https")); got != "https://mcp.example.com" {
		t.Fatalf("after clear: got %q, want static PublicURL", got)
	}
}

func TestIssuerForwardedProtoCaseInsensitive(t *testing.T) {
	cfg := testConfig(t)
	cfg.PublicURL = ""
	s, err := New(cfg)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	r := httptest.NewRequest(http.MethodGet, "http://demo.example.com/.well-known/oauth-authorization-server", nil)
	r.RemoteAddr = "127.0.0.1:43210"
	r.Header.Set("X-Forwarded-Proto", "HTTPS")
	if got := s.Issuer(r); got != "https://demo.example.com" {
		t.Fatalf("case-insensitive X-Forwarded-Proto: got %q, want https://demo.example.com", got)
	}
}
