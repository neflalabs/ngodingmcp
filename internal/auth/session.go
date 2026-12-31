package auth

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"log/slog"
	"os"
	"path/filepath"
	"sync"
	"time"
)

const (
	// DefaultSessionTTL is the idle timeout for UI sessions; accessing a
	// session refreshes it (sliding expiration).
	DefaultSessionTTL   = 7 * 24 * time.Hour
	sessionSaveInterval = time.Minute
	maxSessions         = 4096
	sessionIDBytes      = 32
)

type sessionRecord struct {
	Exp      time.Time `json:"exp"`
	Remember bool      `json:"remember,omitempty"`
}

// SessionStore issues and validates opaque session IDs for the web UI.
// By default it is in-memory; calling EnablePersistence persists "remember me"
// sessions to disk (capped at DefaultSessionTTL = 7 days).
type SessionStore struct {
	mu             sync.Mutex
	saveMu         sync.Mutex
	m              map[string]sessionRecord
	ttl            time.Duration
	path           string
	lastSave       time.Time
	snapSeq        uint64 // guarded by mu; bumped on each snapshotLocked call
	lastWrittenSeq uint64 // guarded by saveMu; skips out-of-order stale snapshots
}

// NewSessionStore returns an empty session store.
func NewSessionStore() *SessionStore {
	return &SessionStore{m: map[string]sessionRecord{}, ttl: DefaultSessionTTL}
}

// EnablePersistence loads any live remembered sessions from path and saves
// subsequent changes atomically with 0600 permissions.
func (s *SessionStore) EnablePersistence(path string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.path = path
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	var loaded map[string]sessionRecord
	if err := json.Unmarshal(data, &loaded); err != nil {
		return err
	}
	now := time.Now()
	maxExp := now.Add(s.ttl)
	for id, rec := range loaded {
		if len(s.m) >= maxSessions {
			break
		}
		if !rec.Remember || now.After(rec.Exp) {
			continue
		}
		if rec.Exp.After(maxExp) {
			rec.Exp = maxExp
		}
		s.m[id] = rec
	}
	return nil
}

func (s *SessionStore) snapshotLocked() (string, []byte, uint64, bool) {
	if s.path == "" {
		return "", nil, 0, false
	}
	persist := make(map[string]sessionRecord)
	now := time.Now()
	for id, rec := range s.m {
		if rec.Remember && now.Before(rec.Exp) {
			persist[id] = rec
		}
	}
	s.lastSave = now
	data, err := json.Marshal(persist)
	if err != nil {
		slog.Default().Warn("marshal web sessions failed", "err", err)
		return "", nil, 0, false
	}
	s.snapSeq++
	return s.path, data, s.snapSeq, true
}

func (s *SessionStore) writeSnapshot(path string, data []byte, seq uint64) {
	s.saveMu.Lock()
	defer s.saveMu.Unlock()
	if seq <= s.lastWrittenSeq {
		return
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		slog.Default().Warn("create web sessions dir failed", "path", dir, "err", err)
		return
	}
	tmpFile, err := os.CreateTemp(dir, ".sessions-*.tmp")
	if err != nil {
		slog.Default().Warn("create web sessions temp file failed", "path", path, "err", err)
		return
	}
	tmp := tmpFile.Name()
	if _, err := tmpFile.Write(data); err != nil {
		_ = tmpFile.Close()
		_ = os.Remove(tmp)
		slog.Default().Warn("write web sessions temp file failed", "path", path, "err", err)
		return
	}
	if err := tmpFile.Sync(); err != nil {
		_ = tmpFile.Close()
		_ = os.Remove(tmp)
		slog.Default().Warn("sync web sessions temp file failed", "path", path, "err", err)
		return
	}
	if err := tmpFile.Close(); err != nil {
		_ = os.Remove(tmp)
		slog.Default().Warn("close web sessions temp file failed", "path", path, "err", err)
		return
	}
	if err := os.Chmod(tmp, 0o600); err != nil {
		_ = os.Remove(tmp)
		slog.Default().Warn("chmod web sessions temp file failed", "path", path, "err", err)
		return
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		slog.Default().Warn("persist web sessions failed", "path", path, "err", err)
		return
	}
	s.lastWrittenSeq = seq
}

// Create mints a new session ID and records it (not persisted across restarts).
func (s *SessionStore) Create() (string, error) {
	return s.CreateWithRemember(false)
}

// CreateWithRemember mints a new session ID. When remember is true and
// persistence is enabled, the session survives restarts up to DefaultSessionTTL.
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
	s.m[id] = sessionRecord{Exp: time.Now().Add(s.ttl), Remember: remember}
	var savePath string
	var saveData []byte
	var saveSeq uint64
	var shouldSave bool
	if remember {
		savePath, saveData, saveSeq, shouldSave = s.snapshotLocked()
	}
	s.mu.Unlock()
	if shouldSave {
		s.writeSnapshot(savePath, saveData, saveSeq)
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
	if !ok || now.After(rec.Exp) {
		delete(s.m, id)
		var savePath string
		var saveData []byte
		var saveSeq uint64
		var shouldSave bool
		if ok && rec.Remember {
			savePath, saveData, saveSeq, shouldSave = s.snapshotLocked()
		}
		s.mu.Unlock()
		if shouldSave {
			s.writeSnapshot(savePath, saveData, saveSeq)
		}
		return false
	}
	rec.Exp = now.Add(s.ttl)
	s.m[id] = rec
	var savePath string
	var saveData []byte
	var saveSeq uint64
	var shouldSave bool
	if rec.Remember && (s.lastSave.IsZero() || now.Sub(s.lastSave) >= sessionSaveInterval) {
		savePath, saveData, saveSeq, shouldSave = s.snapshotLocked()
	}
	s.mu.Unlock()
	if shouldSave {
		s.writeSnapshot(savePath, saveData, saveSeq)
	}
	return true
}

// Revoke permanently invalidates id.
func (s *SessionStore) Revoke(id string) {
	s.mu.Lock()
	rec, existed := s.m[id]
	delete(s.m, id)
	var savePath string
	var saveData []byte
	var saveSeq uint64
	var shouldSave bool
	if existed && rec.Remember {
		savePath, saveData, saveSeq, shouldSave = s.snapshotLocked()
	}
	s.mu.Unlock()
	if shouldSave {
		s.writeSnapshot(savePath, saveData, saveSeq)
	}
}

// RevokeAllExcept invalidates every session other than keepID and immediately
// flushes persisted state when any remembered session was removed.
func (s *SessionStore) RevokeAllExcept(keepID string) {
	s.mu.Lock()
	removedRemembered := false
	for id, rec := range s.m {
		if keepID != "" && id == keepID {
			continue
		}
		if rec.Remember {
			removedRemembered = true
		}
		delete(s.m, id)
	}
	var savePath string
	var saveData []byte
	var saveSeq uint64
	var shouldSave bool
	if removedRemembered {
		savePath, saveData, saveSeq, shouldSave = s.snapshotLocked()
	}
	s.mu.Unlock()
	if shouldSave {
		s.writeSnapshot(savePath, saveData, saveSeq)
	}
}

// RevokeAll invalidates every session and immediately flushes persisted state
// when any remembered session was removed.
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
