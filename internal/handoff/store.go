package handoff

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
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
	sf, _, err := s.SaveWithWarnings(canonicalRoot, note, scrubber, isSensitive)
	return sf, err
}

// SaveWithWarnings behaves like Save and returns truncation, drop, and slot
// eviction warnings so callers can surface them instead of failing silently.
func (s *Store) SaveWithWarnings(canonicalRoot string, note HandoffNote, scrubber func(string) string, isSensitive func(string) bool) (StoreFile, []string, error) {
	norm, warnings, err := NormalizeNoteWithWarnings(note, scrubber, isSensitive)
	if err != nil {
		return StoreFile{}, nil, err
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	target := s.PathForKey(KeyForRoot(canonicalRoot))
	var saved StoreFile
	var evicted []string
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

		// §2.1: When marking done without task_ref, close the newest active
		// note belonging to the same principal instead of leaving a zombie slot.
		if norm.TaskRef == "" && norm.Status == StatusDone {
			hasActiveOwnSlot := false
			for _, existing := range sf.Notes {
				if existing.Slot == norm.Slot && existing.Status != StatusDone {
					hasActiveOwnSlot = true
					break
				}
			}
			if !hasActiveOwnSlot {
				for _, existing := range sf.Notes {
					if existing.Status != StatusDone && samePrincipal(existing.FromClient, norm.FromClient) {
						norm.Slot = existing.Slot
						norm.TaskRef = existing.TaskRef
						break
					}
				}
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
		next, evicted = evictSlotsWithReport(next, MaxSlots)
		sf.Version = StoreVersion
		sf.Workspace = canonicalRoot
		sf.Notes = next

		if err := writeJSONAtomic(target, sf); err != nil {
			return err
		}
		saved = sf
		return nil
	}); err != nil {
		return StoreFile{}, nil, err
	}
	for _, slot := range evicted {
		warnings = append(warnings, "evicted:"+slot)
	}
	return saved, warnings, nil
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

// ClearSlot removes only the matching slot from canonicalRoot's store file.
// If the file becomes empty after removal, the store file itself is deleted.
// Returns (true, nil) when a slot was removed.
func (s *Store) ClearSlot(canonicalRoot, slot string) (bool, error) {
	slot = strings.TrimSpace(slot)
	if slot == "" {
		return false, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	target := s.PathForKey(KeyForRoot(canonicalRoot))
	removed := false
	err := config.WithFileLock(target, func() error {
		sf, exists, loadErr := s.loadLocked(canonicalRoot)
		if loadErr != nil {
			return loadErr
		}
		if !exists {
			return nil
		}
		next := make([]HandoffNote, 0, len(sf.Notes))
		for _, n := range sf.Notes {
			if n.Slot == slot {
				removed = true
				continue
			}
			next = append(next, n)
		}
		if !removed {
			return nil
		}
		if len(next) == 0 {
			if rmErr := os.Remove(target); rmErr != nil && !errors.Is(rmErr, os.ErrNotExist) {
				return rmErr
			}
			return nil
		}
		sf.Notes = next
		return writeJSONAtomic(target, sf)
	})
	return removed, err
}

// MarkSlotDone marks the matching slot as StatusDone and updates its timestamp.
// Returns (true, nil) when a matching slot was updated.
func (s *Store) MarkSlotDone(canonicalRoot, slot string) (bool, error) {
	slot = strings.TrimSpace(slot)
	if slot == "" {
		return false, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	target := s.PathForKey(KeyForRoot(canonicalRoot))
	updated := false
	err := config.WithFileLock(target, func() error {
		sf, exists, loadErr := s.loadLocked(canonicalRoot)
		if loadErr != nil {
			return loadErr
		}
		if !exists {
			return nil
		}
		for i := range sf.Notes {
			if sf.Notes[i].Slot == slot {
				sf.Notes[i].Status = StatusDone
				sf.Notes[i].UpdatedAt = time.Now().UTC()
				updated = true
				break
			}
		}
		if !updated {
			return nil
		}
		return writeJSONAtomic(target, sf)
	})
	return updated, err
}

func samePrincipal(a, b string) bool {
	pa := principalPrefix(a)
	pb := principalPrefix(b)
	return pa != "" && pa == pb
}

func principalPrefix(fromClient string) string {
	s := strings.TrimSpace(fromClient)
	if idx := strings.Index(s, " ("); idx > 0 {
		s = strings.TrimSpace(s[:idx])
	}
	return s
}

// evictSlots trims notes (newest first) to maxSlots, removing the oldest done
// slot first and otherwise the oldest slot overall.
func evictSlotsWithReport(notes []HandoffNote, maxSlots int) ([]HandoffNote, []string) {
	var evicted []string
	for len(notes) > maxSlots {
		dropIdx := len(notes) - 1
		for i := len(notes) - 1; i >= 0; i-- {
			if notes[i].Status == StatusDone {
				dropIdx = i
				break
			}
		}
		evicted = append(evicted, notes[dropIdx].Slot)
		notes = append(notes[:dropIdx], notes[dropIdx+1:]...)
	}
	return notes, evicted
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
