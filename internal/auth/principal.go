package auth

import (
	"context"
	"errors"
	"strings"
)

// Scope represents a workspace capability granted to a Principal.
type Scope string

const (
	ScopeRead  Scope = "workspace:read"
	ScopeWrite Scope = "workspace:write"
	ScopeRun   Scope = "workspace:run"
	ScopeAdmin Scope = "workspace:admin"
)

// ErrInsufficientScope is returned when a principal lacks the required scope.
var ErrInsufficientScope = errors.New("insufficient_scope")

// AllScopes returns a fresh map containing every defined workspace scope.
func AllScopes() map[Scope]bool {
	return map[Scope]bool{
		ScopeRead:  true,
		ScopeWrite: true,
		ScopeRun:   true,
		ScopeAdmin: true,
	}
}

// ParseScopes parses a comma- or space-separated list of scope strings.
// Unknown scopes are ignored; valid scopes are returned as a slice.
func ParseScopes(raw string) []Scope {
	fields := strings.FieldsFunc(raw, func(r rune) bool {
		return r == ',' || r == ' ' || r == '\t'
	})
	seen := make(map[Scope]bool, len(fields))
	var out []Scope
	for _, f := range fields {
		s := normalizeScope(f)
		if s == "" || seen[s] {
			continue
		}
		seen[s] = true
		out = append(out, s)
	}
	return out
}

func normalizeScope(s string) Scope {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "workspace:read", "read":
		return ScopeRead
	case "workspace:write", "write":
		return ScopeWrite
	case "workspace:run", "run":
		return ScopeRun
	case "workspace:admin", "admin":
		return ScopeAdmin
	default:
		return ""
	}
}

// ScopesMap converts a slice of scopes into a lookup map.
func ScopesMap(scopes []Scope) map[Scope]bool {
	m := make(map[Scope]bool, len(scopes))
	for _, s := range scopes {
		if ns := normalizeScope(string(s)); ns != "" {
			m[ns] = true
		}
	}
	return m
}

// MapOAuthScope converts an OAuth scope string into internal scopes. The
// legacy "mcp" token grants read, write, and run but not workspace:admin;
// admin tools require the explicit workspace:admin scope.
func MapOAuthScope(scopeStr string) map[Scope]bool {
	fields := strings.Fields(scopeStr)
	m := make(map[Scope]bool)
	for _, f := range fields {
		if f == "mcp" {
			m[ScopeRead] = true
			m[ScopeWrite] = true
			m[ScopeRun] = true
			continue
		}
		if s := normalizeScope(f); s != "" {
			m[s] = true
		}
	}
	if m[ScopeAdmin] {
		m[ScopeRead] = true
		m[ScopeWrite] = true
		m[ScopeRun] = true
	}
	return m
}

// OAuthScopesSupported returns the scope tokens accepted and advertised by the
// embedded OAuth authorization server.
func OAuthScopesSupported() []string {
	return []string{"mcp", string(ScopeRead), string(ScopeWrite), string(ScopeRun), string(ScopeAdmin)}
}

// IsOAuthScopeToken reports whether tok is a canonical scope accepted by the
// OAuth authorization endpoint.
func IsOAuthScopeToken(tok string) bool {
	switch tok {
	case "mcp", string(ScopeRead), string(ScopeWrite), string(ScopeRun), string(ScopeAdmin):
		return true
	}
	return false
}

// Principal represents an authenticated caller across all auth methods.
type Principal struct {
	ID     string
	Name   string
	Method string // "shared_token" | "client_token" | "api_key" | "oauth" | "ui_session"
	Scopes map[Scope]bool
}

// Has reports whether p holds scope s.
func (p Principal) Has(s Scope) bool {
	if len(p.Scopes) == 0 {
		return false
	}
	return p.Scopes[s]
}

// AdminPrincipal builds a Principal with all workspace scopes.
func AdminPrincipal(id, name, method string) Principal {
	return Principal{ID: id, Name: name, Method: method, Scopes: AllScopes()}
}

// ReadOnlyPrincipal builds a Principal with only workspace:read.
func ReadOnlyPrincipal(id, name, method string) Principal {
	return Principal{
		ID:     id,
		Name:   name,
		Method: method,
		Scopes: map[Scope]bool{ScopeRead: true},
	}
}

type principalContextKey struct{}

// WithPrincipal attaches p to ctx.
func WithPrincipal(ctx context.Context, p Principal) context.Context {
	return context.WithValue(ctx, principalContextKey{}, p)
}

// PrincipalFrom extracts the Principal from ctx, if present.
func PrincipalFrom(ctx context.Context) (Principal, bool) {
	if ctx == nil {
		return Principal{}, false
	}
	p, ok := ctx.Value(principalContextKey{}).(Principal)
	return p, ok
}
