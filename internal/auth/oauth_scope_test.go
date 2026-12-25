package auth

import "testing"

func TestMapOAuthScope(t *testing.T) {
	cases := []struct {
		scope string
		want  map[Scope]bool
	}{
		{"mcp", map[Scope]bool{ScopeRead: true, ScopeWrite: true, ScopeRun: true}},
		{"mcp workspace:admin", map[Scope]bool{ScopeRead: true, ScopeWrite: true, ScopeRun: true, ScopeAdmin: true}},
		{"workspace:admin", map[Scope]bool{ScopeRead: true, ScopeWrite: true, ScopeRun: true, ScopeAdmin: true}},
		{"workspace:read", map[Scope]bool{ScopeRead: true}},
		{"workspace:write workspace:run", map[Scope]bool{ScopeWrite: true, ScopeRun: true}},
		{"unknown", map[Scope]bool{}},
	}
	for _, tc := range cases {
		got := MapOAuthScope(tc.scope)
		for _, s := range []Scope{ScopeRead, ScopeWrite, ScopeRun, ScopeAdmin} {
			if got[s] != tc.want[s] {
				t.Errorf("MapOAuthScope(%q)[%s] = %v, want %v", tc.scope, s, got[s], tc.want[s])
			}
		}
	}
	if IsOAuthScopeToken("mcp") != true || !IsOAuthScopeToken("workspace:admin") {
		t.Fatal("canonical OAuth scope token rejected")
	}
	for _, bad := range []string{"", "read", "admin", "workspace:root"} {
		if IsOAuthScopeToken(bad) {
			t.Errorf("IsOAuthScopeToken(%q) = true, want false", bad)
		}
	}
}
