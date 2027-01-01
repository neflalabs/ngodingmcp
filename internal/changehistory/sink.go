package changehistory

import (
	"bufio"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// Sink persists workspace change history in a database backend (e.g. SQLite store).
type Sink interface {
	InsertChange(c Change) (Change, error)
	SetHasSnapshot(id string, has bool) error
	ListChanges(limit int, opFilter, pathFilter string) ([]Change, error)
	GetChange(id string) (Change, bool, error)
	ClearChanges() error
}

// WorkspaceKey returns the stable 16-hex-char SHA-256 key for workspaceRoot.
func WorkspaceKey(workspaceRoot string) string {
	abs, err := filepath.Abs(workspaceRoot)
	if err != nil {
		abs = workspaceRoot
	}
	sum := sha256.Sum256([]byte(abs))
	return hex.EncodeToString(sum[:8])
}

// NewWithSink returns a Buffer backed synchronously by sink for metadata/diffs
// while keeping pre-edit undo snapshots on disk in snapshotDir (if non-empty).
func NewWithSink(sink Sink, workspaceKey, snapshotDir string, capacity int) *Buffer {
	if capacity <= 0 {
		capacity = DefaultCapacity
	}
	return &Buffer{
		entries:      make([]Change, capacity),
		capacity:     capacity,
		snapshotDir:  snapshotDir,
		snapshots:    make(map[string][]byte),
		sink:         sink,
		workspaceKey: workspaceKey,
	}
}

// LoadJSONLFile reads all Change entries from a legacy JSONL history file.
// Scanner errors (such as a line exceeding 2 MiB) are returned rather than
// silently stopping the read. Source files are never deleted.
func LoadJSONLFile(path string) ([]Change, error) {
	if path == "" {
		return nil, nil
	}
	f, err := os.Open(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	defer f.Close()

	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64<<10), 2<<20)
	var out []Change
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		var c Change
		if err := json.Unmarshal([]byte(line), &c); err != nil {
			continue
		}
		out = append(out, c)
	}
	if err := sc.Err(); err != nil {
		return out, fmt.Errorf("changehistory: scan %s: %w", path, err)
	}
	return out, nil
}

// HasSink reports whether b persists changes to a database Sink instead of JSONL.
func (b *Buffer) HasSink() bool {
	if b == nil {
		return false
	}
	b.mu.RLock()
	defer b.mu.RUnlock()
	return b.sink != nil
}
