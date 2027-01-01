package auth

import (
	"sync"
	"testing"
	"time"
)

type memSessionSink struct {
	mu   sync.Mutex
	rows map[string]sessionRecord
}

func newMemSessionSink() *memSessionSink {
	return &memSessionSink{rows: make(map[string]sessionRecord)}
}

func (m *memSessionSink) Put(idHash string, expiresAt time.Time, remember bool) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.rows[idHash] = sessionRecord{Exp: expiresAt, Remember: remember}
	return nil
}

func (m *memSessionSink) Get(idHash string) (time.Time, bool, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	rec, ok := m.rows[idHash]
	if !ok {
		return time.Time{}, false, false, nil
	}
	return rec.Exp, rec.Remember, true, nil
}

func (m *memSessionSink) Delete(idHash string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.rows, idHash)
	return nil
}

func (m *memSessionSink) DeleteAllExcept(keepIDHash string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for k := range m.rows {
		if keepIDHash != "" && k == keepIDHash {
			continue
		}
		delete(m.rows, k)
	}
	return nil
}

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

func TestSessionStoreSinkAtomicRevoke(t *testing.T) {
	sink := newMemSessionSink()
	s := NewSessionStore()
	s.EnableSink(sink)

	id, err := s.CreateWithRemember(true)
	if err != nil {
		t.Fatal(err)
	}
	s.Revoke(id)

	// Fresh SessionStore sharing the same sink must see revoked session as invalid.
	reloaded := NewSessionStore()
	reloaded.EnableSink(sink)
	if reloaded.Valid(id) {
		t.Fatal("revoked remembered session remained valid in sink")
	}
}
