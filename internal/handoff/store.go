package handoff

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"

	"ngodingmcp/internal/config"
)

// Store manages per-workspace handoff JSON files outside workspace repos.
// mu is a leaf lock: gather external facts before calling Store methods.
type Store struct {
	dir string
	mu  sync.Mutex
}

// NewStore creates a Store rooted at dir (created on write with mode 0700).
func NewStore(dir string) *Store {
	return &Store{dir: dir}
}

// DefaultDir returns ~/.config/ngodingmcp/handoffs (sibling of config.json).
func DefaultDir() (string, error) {
	cfgPath, err := config.Path()
	if err != nil {
		return "", err
	}
	return filepath.Join(filepath.Dir(cfgPath), "handoffs"), nil
}

// Dir returns the store directory path.
func (s *Store) Dir() string { return s.dir }

// PathForKey returns the JSON file path for a workspace key.
func (s *Store) PathForKey(key string) string {
	return filepath.Join(s.dir, key+".json")
}

// Load reads the persisted StoreFile for canonicalRoot. Missing files return
// (empty, false, nil); corrupt JSON returns ErrCorruptStore; workspace mismatch
// returns ErrWorkspaceCollision.
func (s *Store) Load(canonicalRoot string) (StoreFile, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.loadLocked(canonicalRoot)
}

func (s *Store) loadLocked(canonicalRoot string) (StoreFile, bool, error) {
	target := s.PathForKey(KeyForRoot(canonicalRoot))
	data, err := os.ReadFile(target)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return StoreFile{Version: StoreVersion, Workspace: canonicalRoot}, false, nil
		}
		return StoreFile{}, false, err
	}
	var sf StoreFile
	if err := json.Unmarshal(data, &sf); err != nil {
		return StoreFile{}, false, fmt.Errorf("%w: %v", ErrCorruptStore, err)
	}
	if sf.Workspace != "" && sf.Workspace != canonicalRoot {
		return StoreFile{}, false, ErrWorkspaceCollision
	}
	if sf.Version == 0 {
		sf.Version = StoreVersion
	}
	if sf.Workspace == "" {
		sf.Workspace = canonicalRoot
	}
	return sf, true, nil
}

// Save atomically replaces note.Slot inside canonicalRoot's store file while
// preserving all other slots (capped at MaxSlots). On corrupt JSON, the broken
// file is moved to .bak before writing a fresh store.
func (s *Store) Save(canonicalRoot string, note HandoffNote, scrubber func(string) string, isSensitive func(string) bool) (StoreFile, error) {
	norm, err := NormalizeNote(note, scrubber, isSensitive)
	if err != nil {
		return StoreFile{}, err
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	target := s.PathForKey(KeyForRoot(canonicalRoot))
	var saved StoreFile
	if err := config.WithFileLock(target, func() error {
		sf, _, loadErr := s.loadLocked(canonicalRoot)
		if loadErr != nil {
			if errors.Is(loadErr, ErrCorruptStore) {
				_ = os.Rename(target, target+".bak")
				sf = StoreFile{Version: StoreVersion, Workspace: canonicalRoot}
			} else {
				return loadErr
			}
		}

		next := make([]HandoffNote, 0, len(sf.Notes)+1)
		next = append(next, norm)
		for _, existing := range sf.Notes {
			if existing.Slot == norm.Slot {
				continue
			}
			next = append(next, existing)
		}
		next = evictSlots(next, MaxSlots)
		sf.Version = StoreVersion
		sf.Workspace = canonicalRoot
		sf.Notes = next

		if err := writeJSONAtomic(target, sf); err != nil {
			return err
		}
		saved = sf
		return nil
	}); err != nil {
		return StoreFile{}, err
	}
	return saved, nil
}

// Clear removes canonicalRoot's store file. It refuses to remove a file whose
// stored Workspace does not match canonicalRoot.
func (s *Store) Clear(canonicalRoot string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	target := s.PathForKey(KeyForRoot(canonicalRoot))
	return config.WithFileLock(target, func() error {
		_, exists, err := s.loadLocked(canonicalRoot)
		if err != nil && !errors.Is(err, ErrCorruptStore) {
			return err
		}
		if !exists && err == nil {
			return nil
		}
		if rmErr := os.Remove(target); rmErr != nil && !errors.Is(rmErr, os.ErrNotExist) {
			return rmErr
		}
		return nil
	})
}

// evictSlots trims notes (newest first) to maxSlots, removing the oldest done
// slot first and otherwise the oldest slot overall.
func evictSlots(notes []HandoffNote, maxSlots int) []HandoffNote {
	for len(notes) > maxSlots {
		dropIdx := len(notes) - 1
		for i := len(notes) - 1; i >= 0; i-- {
			if notes[i].Status == StatusDone {
				dropIdx = i
				break
			}
		}
		notes = append(notes[:dropIdx], notes[dropIdx+1:]...)
	}
	return notes
}

// SelectActiveNote prefers the newest in_progress/blocked note and falls back
// to the newest done note only when no active note exists. Other notes are
// formatted as compact older_notes summaries truncated to MaxOlderSummaryRunes.
func SelectActiveNote(notes []HandoffNote) (*HandoffNote, []string) {
	if len(notes) == 0 {
		return nil, nil
	}
	activeIdx := 0
	for i, n := range notes {
		if n.Status != StatusDone {
			activeIdx = i
			break
		}
	}
	chosen := notes[activeIdx]
	var older []string
	for i, n := range notes {
		if i == activeIdx {
			continue
		}
		ts := n.UpdatedAt.UTC().Format(time.RFC3339)
		sum := TruncateRunes(n.Summary, MaxOlderSummaryRunes)
		older = append(older, fmt.Sprintf("%s [%s] %s (%s): %s", n.Slot, n.Status, ts, n.FromClient, sum))
	}
	return &chosen, older
}

func writeJSONAtomic(path string, v any) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')

	tmp, err := os.CreateTemp(dir, ".handoff-*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	cleanup := func() {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
	}
	if err := tmp.Chmod(0o600); err != nil {
		cleanup()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		cleanup()
		return err
	}
	if err := tmp.Sync(); err != nil {
		cleanup()
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	return os.Rename(tmpName, path)
}
