package updater

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const stateVersion = 1

type persistedState struct {
	Version      int            `json:"version"`
	ETag         string         `json:"etag,omitempty"`
	Latest       *githubRelease `json:"latest,omitempty"`
	CheckedAt    time.Time      `json:"checkedAt,omitempty"`
	LastError    string         `json:"lastError,omitempty"`
	BlockedUntil time.Time      `json:"blockedUntil,omitempty"`
}

// DefaultStatePath returns the per-user updater state file location.
func DefaultStatePath() (string, error) {
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "ngodingmcp", "updater.json"), nil
}

func (m *Manager) loadState() {
	var data []byte
	var err error
	if m.stateStore != nil {
		var ok bool
		data, ok, err = m.stateStore.Load()
		if err != nil {
			m.logger.Warn("load updater state failed", "err", err)
			return
		}
		if !ok || len(data) == 0 {
			return
		}
	} else {
		if m.statePath == "" {
			return
		}
		data, err = os.ReadFile(m.statePath)
		if err != nil {
			if !os.IsNotExist(err) {
				m.logger.Warn("load updater state failed", "err", err)
			}
			return
		}
	}
	var st persistedState
	if err := json.Unmarshal(data, &st); err != nil {
		m.logger.Warn("parse updater state failed", "err", err)
		return
	}
	if st.Version != stateVersion {
		return
	}
	// Drop cached release metadata if its tag fails strict validation.
	if st.Latest != nil {
		if _, ok := ParseReleaseTag(strings.TrimSpace(st.Latest.TagName)); !ok {
			m.logger.Warn("ignoring cached updater release with invalid tag", "tag", st.Latest.TagName)
			st.Latest = nil
		}
	}
	m.mu.Lock()
	m.etag = st.ETag
	m.latest = st.Latest
	m.checkedAt = st.CheckedAt
	m.lastErr = st.LastError
	m.blockedUntil = st.BlockedUntil
	m.mu.Unlock()
}

func (m *Manager) saveState() {
	if m.stateStore == nil && m.statePath == "" {
		return
	}
	m.mu.RLock()
	st := persistedState{
		Version:      stateVersion,
		ETag:         m.etag,
		Latest:       m.latest,
		CheckedAt:    m.checkedAt,
		LastError:    m.lastErr,
		BlockedUntil: m.blockedUntil,
	}
	m.mu.RUnlock()
	data, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		m.logger.Warn("marshal updater state failed", "err", err)
		return
	}
	data = append(data, '\n')
	if m.stateStore != nil {
		if err := m.stateStore.Save(data); err != nil {
			m.logger.Warn("save updater state failed", "err", err)
		}
		return
	}
	dir := filepath.Dir(m.statePath)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		m.logger.Warn("create updater state dir failed", "err", err)
		return
	}
	tmp, err := os.CreateTemp(dir, ".updater-state-*.tmp")
	if err != nil {
		m.logger.Warn("create updater state temp failed", "err", err)
		return
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpName)
		}
	}()
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		m.logger.Warn("chmod updater state failed", "err", err)
		return
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		m.logger.Warn("write updater state failed", "err", err)
		return
	}
	if err := tmp.Close(); err != nil {
		m.logger.Warn("close updater state failed", "err", err)
		return
	}
	if err := os.Rename(tmpName, m.statePath); err != nil {
		m.logger.Warn("replace updater state failed", "err", err)
		return
	}
	cleanup = false
}

func (m *Manager) recordCheckFailure(err error) {
	now := time.Now()
	m.mu.Lock()
	m.checkedAt = now
	m.lastErr = err.Error()
	m.progress = Progress{Phase: "error", Message: err.Error()}
	var rl *rateLimitError
	if errors.As(err, &rl) {
		until := rl.Reset
		if until.IsZero() || !until.After(now) {
			until = now.Add(time.Minute)
		}
		m.blockedUntil = until
	}
	m.mu.Unlock()
	m.saveState()
}
