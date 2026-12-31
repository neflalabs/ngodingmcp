package auth

import (
	"path/filepath"
	"testing"
)

func TestWebLoginSeparationAndEmptyTokenSafety(t *testing.T) {
	legacy := "legacy-shared-token-1234567890123456"
	client := "client-machine-token-1234567890123456"
	a := New(legacy, "ngodingmcp_session")
	a.SetClientTokens([]ClientToken{{Label: "c1", Token: client}})

	// Before admin password hash is set, legacy token works for web login, client token does not.
	if !a.ValidateWebLogin(legacy) {
		t.Fatal("legacy token should work for web login before adminPasswordHash is set")
	}
	if a.ValidateWebLogin(client) {
		t.Fatal("client token must never work for web login")
	}

	hash, err := hashPasswordWithIter("kopi hitam 1", minPBKDF2Iter)
	if err != nil {
		t.Fatal(err)
	}
	a.SetAdminPasswordHash(hash)

	// Once hash is set, only admin password works for web login.
	if !a.ValidateWebLogin("kopi hitam 1") {
		t.Fatal("admin password must verify for web login")
	}
	if a.ValidateWebLogin(legacy) {
		t.Fatal("legacy token must be rejected for web login once adminPasswordHash is set")
	}
	if a.ValidateWebLogin(client) {
		t.Fatal("client token must be rejected for web login once adminPasswordHash is set")
	}
	// Human password must be rejected on /mcp.
	if _, _, ok := a.MatchToken("kopi hitam 1"); ok {
		t.Fatal("human admin password must be rejected by MatchToken")
	}
	// Empty token safety when cfg.Token is empty and hash is active.
	a.SetToken("")
	if a.Validate("") || a.equal("") {
		t.Fatal("empty token must never validate when Token is empty")
	}
}

func TestSessionRevokeAllExceptFlushesRemembered(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "ui-sessions.json")

	s := NewSessionStore()
	if err := s.EnablePersistence(path); err != nil {
		t.Fatal(err)
	}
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

	// Reload from disk to confirm immediate flush.
	reloaded := NewSessionStore()
	if err := reloaded.EnablePersistence(path); err != nil {
		t.Fatal(err)
	}
	if !reloaded.Valid(keepID) {
		t.Fatal("kept remembered session missing after reload")
	}
	if reloaded.Valid(otherID) {
		t.Fatal("revoked remembered session reappeared after reload")
	}

	reloaded.RevokeAll()
	afterAll := NewSessionStore()
	if err := afterAll.EnablePersistence(path); err != nil {
		t.Fatal(err)
	}
	if afterAll.Valid(keepID) {
		t.Fatal("RevokeAll should flush empty state to disk")
	}
}
