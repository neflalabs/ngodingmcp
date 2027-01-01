package auth

import (
	"testing"
)

func TestWebLoginSeparationAndEmptyTokenSafety(t *testing.T) {
	legacy := "legacy-shared-token-1234567890123456"
	client := "client-machine-token-1234567890123456"
	a := New(legacy, "ngodingmcp_session")
	a.SetClientTokens([]ClientToken{{Label: "c1", Token: client}})

	// Legacy token and client token are NEVER accepted for Web UI login.
	if a.ValidateWebLogin(legacy) {
		t.Fatal("legacy token must never work for web login")
	}
	if a.ValidateWebLogin(client) {
		t.Fatal("client token must never work for web login")
	}

	hash, err := hashPasswordWithIter("kopi hi1", minPBKDF2Iter)
	if err != nil {
		t.Fatal(err)
	}
	a.SetAdminPasswordHash(hash)

	// Once hash is set, only admin password works for web login.
	if !a.ValidateWebLogin("kopi hi1") {
		t.Fatal("admin password must verify for web login")
	}
	if a.ValidateWebLogin(legacy) {
		t.Fatal("legacy token must be rejected for web login once adminPasswordHash is set")
	}
	if a.ValidateWebLogin(client) {
		t.Fatal("client token must be rejected for web login once adminPasswordHash is set")
	}
	// Human password must be rejected on /mcp.
	if _, _, ok := a.MatchToken("kopi hi1"); ok {
		t.Fatal("human admin password must be rejected by MatchToken")
	}
	// Empty token safety when cfg.Token is empty and hash is active.
	a.SetToken("")
	if a.Validate("") || a.equal("") {
		t.Fatal("empty token must never validate when Token is empty")
	}
}

func TestSessionRevokeAllExceptFlushesRemembered(t *testing.T) {
	sink := newMemSessionSink()

	s := NewSessionStore()
	s.EnableSink(sink)
	keepID, err := s.CreateWithRemember(true)
	if err != nil {
		t.Fatal(err)
	}
	otherID, err := s.CreateWithRemember(true)
	if err != nil {
		t.Fatal(err)
	}
	s.RevokeAllExcept(keepID)

	if !s.Valid(keepID) {
		t.Fatal("kept session should remain valid")
	}
	if s.Valid(otherID) {
		t.Fatal("other session should be revoked")
	}

	// Reload via fresh SessionStore sharing sink to confirm atomic revoke.
	reloaded := NewSessionStore()
	reloaded.EnableSink(sink)
	if !reloaded.Valid(keepID) {
		t.Fatal("kept remembered session missing from sink")
	}
	if reloaded.Valid(otherID) {
		t.Fatal("revoked remembered session reappeared from sink")
	}

	reloaded.RevokeAll()
	afterAll := NewSessionStore()
	afterAll.EnableSink(sink)
	if afterAll.Valid(keepID) {
		t.Fatal("RevokeAll should delete all sessions from sink")
	}
}
