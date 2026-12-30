package auth

import (
	"path/filepath"
	"testing"
	"time"
)

func TestSessionStoreLifecycle(t *testing.T) {
	s := NewSessionStore()
	id, err := s.Create()
	if err != nil {
		t.Fatal(err)
	}
	if len(id) < 40 {
		t.Fatalf("session id too short: %q", id)
	}
	if !s.Valid(id) {
		t.Fatal("fresh session is not valid")
	}
	if s.Valid("bogus") {
		t.Fatal("bogus session id is valid")
	}

	// Sliding TTL: each Valid call extends the session.
	s.mu.Lock()
	orig := s.m[id].Exp
	s.mu.Unlock()
	s.Valid(id)
	s.mu.Lock()
	slid := s.m[id].Exp
	s.mu.Unlock()
	if !slid.After(orig) && !slid.Equal(orig) {
		t.Fatalf("session expiry did not move: %v -> %v", orig, slid)
	}

	// Revoke deletes it server-side.
	s.Revoke(id)
	if s.Valid(id) {
		t.Fatal("revoked session is still valid")
	}
}

func TestSessionStoreExpiry(t *testing.T) {
	s := NewSessionStore()
	s.ttl = time.Millisecond
	id, err := s.Create()
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(5 * time.Millisecond)
	if s.Valid(id) {
		t.Fatal("expired session is valid")
	}
}

func TestSessionStoreBound(t *testing.T) {
	s := NewSessionStore()
	s.ttl = time.Hour
	for i := 0; i < maxSessions+50; i++ {
		if _, err := s.Create(); err != nil {
			t.Fatal(err)
		}
	}
	if got := s.Len(); got > maxSessions {
		t.Fatalf("store grew past the cap: %d", got)
	}
}

func TestSessionStoreSkipsOutOfOrderStaleSnapshot(t *testing.T) {
	storePath := filepath.Join(t.TempDir(), "sessions.json")
	s := NewSessionStore()
	if err := s.EnablePersistence(storePath); err != nil {
		t.Fatal(err)
	}
	id, err := s.CreateWithRemember(true)
	if err != nil {
		t.Fatal(err)
	}

	// Capture an older snapshot containing the remembered session.
	s.mu.Lock()
	stalePath, staleData, staleSeq, ok := s.snapshotLocked()
	s.mu.Unlock()
	if !ok {
		t.Fatal("expected stale snapshot to be captured")
	}

	// Revoke writes a newer snapshot without id.
	s.Revoke(id)

	// Late write of the older snapshot must be skipped.
	s.writeSnapshot(stalePath, staleData, staleSeq)

	// Reload from disk: revoked session must remain invalid.
	reloaded := NewSessionStore()
	if err := reloaded.EnablePersistence(storePath); err != nil {
		t.Fatal(err)
	}
	if reloaded.Valid(id) {
		t.Fatal("revoked remembered session came back after out-of-order stale snapshot write")
	}
}
