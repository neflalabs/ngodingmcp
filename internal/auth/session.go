package auth

import (
	"crypto/rand"
	"encoding/base64"
	"log/slog"
	"sync"
	"time"
)

const (
	// DefaultSessionTTL is the maximum lifetime of a "remember me" web UI
	// session; each authenticated request using a remembered session refreshes
	// it (sliding expiration).
	DefaultSessionTTL   = 7 * 24 * time.Hour
	sessionSaveInterval = time.Minute
	maxSessions         = 4096
	sessionIDBytes      = 32
)

type sessionRecord struct {
	Exp      time.Time
	Remember bool
}

// SessionStore issues and validates opaque session IDs for the web UI.
// By default it is in-memory; calling EnableSink persists "remember me"
// sessions to SQLite (capped at DefaultSessionTTL = 7 days).
type SessionStore struct {
	mu              sync.Mutex
	m               map[string]sessionRecord
	ttl             time.Duration
	sink            SessionSink
	lastSinkTouch   map[string]time.Time // guarded by mu; throttles sliding TTL DB writes
	revokeGen       uint64
	revoked         map[string]bool // fail-closed tombstones when sink.Delete fails
	revokeAllFailed bool
	revokeAllKeep   string
}

// NewSessionStore returns an empty session store.
func NewSessionStore() *SessionStore {
	return &SessionStore{m: map[string]sessionRecord{}, ttl: DefaultSessionTTL}
}

// Create mints a new session ID and records it (not persisted across restarts).
func (s *SessionStore) Create() (string, error) {
	return s.CreateWithRemember(false)
}

// CreateWithRemember mints a new session ID. When remember is true and
// a SessionSink is attached, the session survives restarts up to DefaultSessionTTL.
func (s *SessionStore) CreateWithRemember(remember bool) (string, error) {
	b := make([]byte, sessionIDBytes)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	id := base64.RawURLEncoding.EncodeToString(b)
	s.mu.Lock()
	s.sweepLocked(time.Now())
	if len(s.m) >= maxSessions {
		// Evict the oldest entries rather than grow without bound.
		oldest, oldestExp := "", time.Time{}
		for k, rec := range s.m {
			if oldest == "" || rec.Exp.Before(oldestExp) {
				oldest, oldestExp = k, rec.Exp
			}
		}
		delete(s.m, oldest)
	}
	exp := time.Now().Add(s.ttl)
	s.m[id] = sessionRecord{Exp: exp, Remember: remember}
	sink := s.sink
	s.mu.Unlock()
	if remember && sink != nil {
		if err := sink.Put(HashSessionID(id), exp, true); err != nil {
			slog.Default().Warn("persist ui session to store failed", "err", err)
		}
	}
	return id, nil
}

// Valid reports whether id is a live session, extending its idle timeout.
func (s *SessionStore) Valid(id string) bool {
	if id == "" {
		return false
	}
	now := time.Now()
	s.mu.Lock()
	rec, ok := s.m[id]
	sink := s.sink
	if s.revoked[id] || (s.revokeAllFailed && id != s.revokeAllKeep && !ok) {
		s.mu.Unlock()
		return false
	}
	if !ok && sink != nil {
		startGen := s.revokeGen
		s.mu.Unlock()
		exp, rem, found, err := sink.Get(HashSessionID(id))
		if err != nil || !found || now.After(exp) {
			if found && now.After(exp) {
				_ = sink.Delete(HashSessionID(id))
			}
			return false
		}
		newExp := now.Add(s.ttl)
		s.mu.Lock()
		if s.revokeGen != startGen || s.revoked[id] || (s.revokeAllFailed && id != s.revokeAllKeep) {
			s.mu.Unlock()
			return false
		}
		s.m[id] = sessionRecord{Exp: newExp, Remember: rem}
		if s.lastSinkTouch == nil {
			s.lastSinkTouch = make(map[string]time.Time)
		}
		s.lastSinkTouch[id] = now
		s.mu.Unlock()
		if rem {
			_ = sink.Put(HashSessionID(id), newExp, true)
		}
		return true
	}
	if !ok || now.After(rec.Exp) {
		delete(s.m, id)
		delete(s.lastSinkTouch, id)
		s.mu.Unlock()
		if ok && rec.Remember && sink != nil {
			_ = sink.Delete(HashSessionID(id))
		}
		return false
	}
	rec.Exp = now.Add(s.ttl)
	s.m[id] = rec
	touchSink := false
	if rec.Remember && sink != nil {
		last := s.lastSinkTouch[id]
		if last.IsZero() || now.Sub(last) >= sessionSaveInterval {
			if s.lastSinkTouch == nil {
				s.lastSinkTouch = make(map[string]time.Time)
			}
			s.lastSinkTouch[id] = now
			touchSink = true
		}
	}
	s.mu.Unlock()
	if touchSink {
		_ = sink.Put(HashSessionID(id), rec.Exp, true)
	}
	return true
}

// Revoke permanently invalidates id.
func (s *SessionStore) Revoke(id string) {
	s.mu.Lock()
	sink := s.sink
	s.revokeGen++
	delete(s.m, id)
	delete(s.lastSinkTouch, id)
	if sink != nil {
		if s.revoked == nil {
			s.revoked = make(map[string]bool)
		}
		s.revoked[id] = true
	}
	s.mu.Unlock()
	if sink != nil {
		h := HashSessionID(id)
		var err error
		for i := 0; i < 3; i++ {
			if err = sink.Delete(h); err == nil {
				break
			}
		}
		if err == nil {
			s.mu.Lock()
			delete(s.revoked, id)
			s.mu.Unlock()
		} else {
			slog.Default().Warn("delete ui session from store failed; keeping tombstone", "err", err)
		}
	}
}

// RevokeAllExcept invalidates every session other than keepID and immediately
// deletes persisted rows from the backing SessionSink.
func (s *SessionStore) RevokeAllExcept(keepID string) {
	s.mu.Lock()
	sink := s.sink
	s.revokeGen++
	for id := range s.m {
		if keepID != "" && id == keepID {
			continue
		}
		delete(s.m, id)
		delete(s.lastSinkTouch, id)
	}
	if sink != nil {
		s.revokeAllFailed = true
		s.revokeAllKeep = keepID
	}
	s.mu.Unlock()
	if sink != nil {
		keepHash := ""
		if keepID != "" {
			keepHash = HashSessionID(keepID)
		}
		if err := sink.DeleteAllExcept(keepHash); err == nil {
			s.mu.Lock()
			if s.revokeAllKeep == keepID {
				s.revokeAllFailed = false
				s.revokeAllKeep = ""
			}
			s.mu.Unlock()
		} else {
			slog.Default().Warn("delete ui sessions from store failed; keeping fail-closed guard", "err", err)
		}
	}
}

// RevokeAll invalidates every session and clears persisted rows from the backing SessionSink.
func (s *SessionStore) RevokeAll() {
	s.RevokeAllExcept("")
}

// Len returns the number of live sessions.
func (s *SessionStore) Len() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sweepLocked(time.Now())
	return len(s.m)
}

func (s *SessionStore) sweepLocked(now time.Time) {
	for k, rec := range s.m {
		if now.After(rec.Exp) {
			delete(s.m, k)
		}
	}
}
