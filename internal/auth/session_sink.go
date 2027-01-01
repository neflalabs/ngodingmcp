package auth

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"time"
)

// SessionSink persists hashed Web UI sessions in a database backend (e.g.
// SQLite ui_sessions). Raw session IDs are never passed to SessionSink.
type SessionSink interface {
	Put(idHash string, exp time.Time, remember bool) error
	Get(idHash string) (exp time.Time, remember bool, ok bool, err error)
	Delete(idHash string) error
	DeleteAllExcept(keepIDHash string) error
}

// LegacySession represents a live remembered session loaded from a legacy
// ui-sessions.json file with its ID already hashed via HashSessionID.
type LegacySession struct {
	IDHash   string
	Exp      time.Time
	Remember bool
}

// HashSessionID returns the hex-encoded SHA-256 hash of a raw session ID.
func HashSessionID(rawID string) string {
	sum := sha256.Sum256([]byte(rawID))
	return hex.EncodeToString(sum[:])
}

// EnableSink switches s to persist remembered sessions synchronously via sink
// instead of writing ui-sessions.json snapshots.
func (s *SessionStore) EnableSink(sink SessionSink) {
	s.mu.Lock()
	s.sink = sink
	s.path = ""
	s.mu.Unlock()
}

// HasSink reports whether s persists sessions to a database Sink.
func (s *SessionStore) HasSink() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.sink != nil
}

// LoadLegacySessionsFile reads live remembered sessions from a legacy
// ui-sessions.json file and hashes their plaintext IDs so they can be imported
// safely into SQLite without breaking active logins.
func LoadLegacySessionsFile(path string, ttl time.Duration) ([]LegacySession, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var loaded map[string]sessionRecord
	if err := json.Unmarshal(data, &loaded); err != nil {
		return nil, err
	}
	if ttl <= 0 {
		ttl = DefaultSessionTTL
	}
	now := time.Now()
	maxExp := now.Add(ttl)
	var out []LegacySession
	for id, rec := range loaded {
		if !rec.Remember || now.After(rec.Exp) {
			continue
		}
		if rec.Exp.After(maxExp) {
			rec.Exp = maxExp
		}
		out = append(out, LegacySession{
			IDHash:   HashSessionID(id),
			Exp:      rec.Exp,
			Remember: rec.Remember,
		})
	}
	return out, nil
}
