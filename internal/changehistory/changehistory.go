// Package changehistory stores a bounded, chronological history of workspace
// code mutations (create, edit, delete, rename, move, copy, mkdir) with compact unified
// diffs and optional append-only JSONL persistence outside the workspace repo.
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
	"sync"
	"time"
)

const (
	// DefaultCapacity is the default number of recent changes kept in memory.
	DefaultCapacity = 100
	// DefaultMaxFileEntries triggers atomic compaction when JSONL exceeds this many lines.
	DefaultMaxFileEntries = 200
	// DefaultMaxFileBytes triggers atomic compaction when JSONL exceeds this size.
	DefaultMaxFileBytes = 4 << 20 // 4 MiB
)

// Change represents a single recorded workspace mutation.
type Change struct {
	ID          string    `json:"id"`
	Seq         uint64    `json:"seq"`
	Time        time.Time `json:"time"`
	Op          string    `json:"op"`               // create, edit, delete, rename, move, copy, mkdir
	Source      string    `json:"source,omitempty"` // mcp, webui
	Path        string    `json:"path"`
	OldPath     string    `json:"oldPath,omitempty"`
	Added       int       `json:"added"`
	Removed     int       `json:"removed"`
	Diff        string    `json:"diff,omitempty"`
	Binary      bool      `json:"binary,omitempty"`
	Truncated   bool      `json:"truncated,omitempty"`
	HasSnapshot bool      `json:"hasSnapshot,omitempty"`
}

// Summary returns a shallow copy without the Diff payload for lightweight list endpoints.
func (c Change) Summary() Change {
	c.Diff = ""
	return c
}

// Options configures a Buffer.
type Options struct {
	Capacity       int
	Path           string // optional JSONL persistence file path
	SnapshotDir    string // optional directory for pre-edit undo snapshots
	MaxFileEntries int
	MaxFileBytes   int64
}

// Buffer is a thread-safe FIFO ring buffer of Changes with optional JSONL persistence.
type Buffer struct {
	mu               sync.RWMutex
	ioMu             sync.Mutex // serializes disk snapshot/append/compaction I/O without holding mu
	entries          []Change
	head             int
	count            int
	capacity         int
	nextSeq          uint64
	path             string
	snapshotDir      string
	snapshots        map[string][]byte // in-memory fallback when snapshotDir == ""
	pendingSnapshots map[string]bool   // snapshot IDs being written before entering entries
	maxFileEntries   int
	maxFileBytes     int64
	fileEntries      int
	fileBytes        int64
	sink             Sink
	workspaceKey     string
}

// DefaultHistoryPath returns ~/.config/ngodingmcp/history/<sha256(root)[:16]>.jsonl.
func DefaultHistoryPath(workspaceRoot string) (string, error) {
	cfgDir, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	abs, err := filepath.Abs(workspaceRoot)
	if err != nil {
		abs = workspaceRoot
	}
	sum := sha256.Sum256([]byte(abs))
	name := hex.EncodeToString(sum[:8]) + ".jsonl"
	return filepath.Join(cfgDir, "ngodingmcp", "history", name), nil
}

// DefaultSnapshotDir returns ~/.config/ngodingmcp/snapshots/<sha256(root)[:16]>.
func DefaultSnapshotDir(workspaceRoot string) (string, error) {
	cfgDir, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	abs, err := filepath.Abs(workspaceRoot)
	if err != nil {
		abs = workspaceRoot
	}
	sum := sha256.Sum256([]byte(abs))
	name := hex.EncodeToString(sum[:8])
	return filepath.Join(cfgDir, "ngodingmcp", "snapshots", name), nil
}

// New creates a Buffer and loads existing entries from opts.Path if configured.
func New(opts Options) (*Buffer, error) {
	capVal := opts.Capacity
	if capVal <= 0 {
		capVal = DefaultCapacity
	}
	maxEntries := opts.MaxFileEntries
	if maxEntries <= 0 {
		maxEntries = DefaultMaxFileEntries
	}
	maxBytes := opts.MaxFileBytes
	if maxBytes <= 0 {
		maxBytes = DefaultMaxFileBytes
	}
	b := &Buffer{
		entries:        make([]Change, capVal),
		capacity:       capVal,
		path:           opts.Path,
		snapshotDir:    opts.SnapshotDir,
		snapshots:      make(map[string][]byte),
		maxFileEntries: maxEntries,
		maxFileBytes:   maxBytes,
	}
	if b.path != "" {
		if err := b.load(); err != nil {
			return nil, err
		}
	}
	return b, nil
}

// Record assigns a monotonic Seq and ID, appends c to the ring buffer, and
// persists it to the JSONL file if configured.
func (b *Buffer) Record(c Change) Change {
	return b.RecordWithSnapshot(c, nil)
}

// RecordWithSnapshot records c and stores preImage (when non-nil) for undo.
// Disk I/O (snapshot writes, eviction, JSONL append/compaction) runs without
// holding b.mu so concurrent readers and writers are never blocked on disk.
func (b *Buffer) RecordWithSnapshot(c Change, preImage []byte) Change {
	if c.Time.IsZero() {
		c.Time = time.Now()
	}
	if c.Source == "" {
		c.Source = "mcp"
	}
	wantSnap := preImage != nil && (c.Op == "edit" || c.Op == "delete")

	b.mu.RLock()
	sink := b.sink
	snapshotDir := b.snapshotDir
	logPath := b.path
	capacity := b.capacity
	b.mu.RUnlock()

	if sink != nil {
		inserted, err := sink.InsertChange(c)
		if err != nil {
			fmt.Fprintf(os.Stderr, "changehistory: store insert failed: %v\n", err)
		} else {
			c = inserted
		}
		if wantSnap && snapshotDir == "" {
			b.mu.Lock()
			if b.saveSnapshotMemLocked(c.ID, preImage) {
				c.HasSnapshot = true
			}
			b.mu.Unlock()
			if c.HasSnapshot && err == nil {
				_ = sink.SetHasSnapshot(c.ID, true)
			}
		} else if wantSnap && snapshotDir != "" && c.ID != "" && !strings.ContainsAny(c.ID, `/\.`) {
			if b.writeSnapshotFile(snapshotDir, c.ID, preImage, capacity) {
				c.HasSnapshot = true
				if err == nil {
					if serr := sink.SetHasSnapshot(c.ID, true); serr != nil {
						fmt.Fprintf(os.Stderr, "changehistory: update has_snapshot failed: %v\n", serr)
					}
				}
			}
		}
		b.mu.Lock()
		if c.Seq > b.nextSeq {
			b.nextSeq = c.Seq
		}
		b.insertRingLocked(c)
		b.mu.Unlock()
		return c
	}

	b.mu.Lock()
	b.nextSeq++
	c.Seq = b.nextSeq
	if c.ID == "" {
		c.ID = fmt.Sprintf("chg-%d", c.Seq)
	}
	if wantSnap && snapshotDir == "" {
		if b.saveSnapshotMemLocked(c.ID, preImage) {
			c.HasSnapshot = true
		}
	} else if wantSnap && snapshotDir != "" && c.ID != "" && !strings.ContainsAny(c.ID, `/\.`) {
		if b.pendingSnapshots == nil {
			b.pendingSnapshots = make(map[string]bool)
		}
		b.pendingSnapshots[c.ID] = true
	}
	b.mu.Unlock()

	if wantSnap && snapshotDir != "" && c.ID != "" && !strings.ContainsAny(c.ID, `/\.`) {
		if b.writeSnapshotFile(snapshotDir, c.ID, preImage, capacity) {
			c.HasSnapshot = true
		}
	}

	b.mu.Lock()
	delete(b.pendingSnapshots, c.ID)
	b.insertRingLocked(c)
	b.mu.Unlock()

	if logPath != "" {
		b.appendAndMaybeCompact(logPath, c)
	}
	return c
}

func (b *Buffer) insertRingLocked(c Change) {
	cur := b.head
	b.entries[cur] = c
	b.head = (b.head + 1) % b.capacity
	if b.count < b.capacity {
		b.count++
	}
	// Keep ring entries ordered by Seq when concurrent disk snapshot writes
	// finish out of order.
	for i := 1; i < b.count; i++ {
		prev := (cur - 1 + b.capacity) % b.capacity
		if b.entries[prev].Seq <= b.entries[cur].Seq {
			break
		}
		b.entries[prev], b.entries[cur] = b.entries[cur], b.entries[prev]
		cur = prev
	}
}

func (b *Buffer) saveSnapshotMemLocked(id string, data []byte) bool {
	if id == "" || strings.ContainsAny(id, `/\.`) {
		return false
	}
	cp := make([]byte, len(data))
	copy(cp, data)
	b.snapshots[id] = cp
	if len(b.snapshots) > b.capacity {
		// Evict oldest snapshot not in current ring buffer, always keeping id.
		keep := make(map[string]bool, b.count+1)
		keep[id] = true
		start := (b.head - b.count + b.capacity) % b.capacity
		for i := 0; i < b.count; i++ {
			keep[b.entries[(start+i)%b.capacity].ID] = true
		}
		for k := range b.snapshots {
			if !keep[k] {
				delete(b.snapshots, k)
			}
		}
	}
	return true
}

func (b *Buffer) writeSnapshotFile(snapshotDir, id string, data []byte, capacity int) bool {
	b.ioMu.Lock()
	defer b.ioMu.Unlock()
	if err := os.MkdirAll(snapshotDir, 0o700); err != nil {
		return false
	}
	p := filepath.Join(snapshotDir, id+".bak")
	tmp, err := os.CreateTemp(snapshotDir, ".snap-tmp-*")
	if err != nil {
		return false
	}
	tmpName := tmp.Name()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return false
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return false
	}
	if err := os.Chmod(tmpName, 0o600); err != nil {
		_ = os.Remove(tmpName)
		return false
	}
	if err := os.Rename(tmpName, p); err != nil {
		_ = os.Remove(tmpName)
		return false
	}
	// Evict snapshot files no longer referenced by the ring buffer.
	if ents, err := os.ReadDir(snapshotDir); err == nil && len(ents) > capacity {
		b.mu.RLock()
		keep := make(map[string]bool, b.count+len(b.pendingSnapshots)+1)
		keep[id+".bak"] = true
		for pid := range b.pendingSnapshots {
			keep[pid+".bak"] = true
		}
		start := (b.head - b.count + b.capacity) % b.capacity
		for i := 0; i < b.count; i++ {
			keep[b.entries[(start+i)%b.capacity].ID+".bak"] = true
		}
		b.mu.RUnlock()
		for _, ent := range ents {
			if !ent.IsDir() && strings.HasSuffix(ent.Name(), ".bak") && !keep[ent.Name()] {
				_ = os.Remove(filepath.Join(snapshotDir, ent.Name()))
			}
		}
	}
	return true
}

// LoadSnapshot returns the pre-edit bytes for change id, if available.
func (b *Buffer) LoadSnapshot(id string) ([]byte, bool) {
	b.mu.RLock()
	dir := b.snapshotDir
	wsKey := b.workspaceKey
	mem, ok := b.snapshots[id]
	b.mu.RUnlock()
	if ok {
		cp := make([]byte, len(mem))
		copy(cp, mem)
		return cp, true
	}
	if dir != "" && !strings.ContainsAny(id, "/\\.") {
		data, err := os.ReadFile(filepath.Join(dir, id+".bak"))
		if err == nil {
			return data, true
		}
		// Fallback for legacy pre-SQLite snapshot files named chg-<seq>.bak.
		if wsKey != "" {
			prefix := "chg-" + wsKey + "-"
			if strings.HasPrefix(id, prefix) {
				legacyID := "chg-" + strings.TrimPrefix(id, prefix)
				if !strings.ContainsAny(legacyID, "/\\.") {
					if data, err := os.ReadFile(filepath.Join(dir, legacyID+".bak")); err == nil {
						return data, true
					}
				}
			}
		}
	}
	return nil, false
}

// List returns up to limit recent changes in reverse-chronological (newest first)
// order without diff payloads.
func (b *Buffer) List(limit int, opFilter, pathFilter string) []Change {
	b.mu.RLock()
	sink := b.sink
	b.mu.RUnlock()
	if sink != nil {
		items, err := sink.ListChanges(limit, opFilter, pathFilter)
		if err == nil {
			return items
		}
		fmt.Fprintf(os.Stderr, "changehistory: store list failed: %v\n", err)
	}

	b.mu.RLock()
	defer b.mu.RUnlock()

	if b.count == 0 {
		return []Change{}
	}
	if limit <= 0 || limit > b.count {
		limit = b.count
	}
	opFilter = strings.ToLower(strings.TrimSpace(opFilter))
	pathFilter = strings.ToLower(strings.TrimSpace(pathFilter))

	out := make([]Change, 0, limit)
	for i := 0; i < b.count && len(out) < limit; i++ {
		idx := (b.head - 1 - i + b.capacity) % b.capacity
		c := b.entries[idx]
		if opFilter != "" && opFilter != "all" && strings.ToLower(c.Op) != opFilter {
			continue
		}
		if pathFilter != "" && !strings.Contains(strings.ToLower(c.Path), pathFilter) && !strings.Contains(strings.ToLower(c.OldPath), pathFilter) {
			continue
		}
		out = append(out, c.Summary())
	}
	return out
}

// Get returns a single Change (including its Diff) by ID.
func (b *Buffer) Get(id string) (Change, bool) {
	b.mu.RLock()
	sink := b.sink
	b.mu.RUnlock()
	if sink != nil {
		chg, ok, err := sink.GetChange(id)
		if err == nil {
			return chg, ok
		}
		fmt.Fprintf(os.Stderr, "changehistory: store get failed: %v\n", err)
	}

	b.mu.RLock()
	defer b.mu.RUnlock()

	for i := 0; i < b.count; i++ {
		idx := (b.head - 1 - i + b.capacity) % b.capacity
		if b.entries[idx].ID == id {
			return b.entries[idx], true
		}
	}
	return Change{}, false
}

// Len returns the number of buffered changes.
func (b *Buffer) Len() int {
	b.mu.RLock()
	defer b.mu.RUnlock()
	return b.count
}

// Clear empties the in-memory buffer, deletes backing SQLite rows (when a Sink
// is attached), and truncates the legacy JSONL file if set.
func (b *Buffer) Clear() error {
	b.ioMu.Lock()
	defer b.ioMu.Unlock()
	b.mu.Lock()
	sink := b.sink
	b.entries = make([]Change, b.capacity)
	b.head = 0
	b.count = 0
	b.fileEntries = 0
	b.fileBytes = 0
	b.snapshots = make(map[string][]byte)
	snapDir := b.snapshotDir
	logPath := b.path
	b.mu.Unlock()

	if snapDir != "" {
		if ents, err := os.ReadDir(snapDir); err == nil {
			for _, ent := range ents {
				if !ent.IsDir() && strings.HasSuffix(ent.Name(), ".bak") {
					_ = os.Remove(filepath.Join(snapDir, ent.Name()))
				}
			}
		}
	}

	if sink != nil {
		return sink.ClearChanges()
	}

	if logPath == "" {
		return nil
	}
	if err := os.Truncate(logPath, 0); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

func (b *Buffer) load() error {
	f, err := os.Open(b.path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	defer f.Close()

	if info, err := f.Stat(); err == nil {
		b.fileBytes = info.Size()
	}

	sc := bufio.NewScanner(f)
	// Allow lines larger than bufio's 64 KiB default (diffs can be up to 64 KiB + JSON overhead).
	sc.Buffer(make([]byte, 64<<10), 2<<20)
	entries := 0
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		var c Change
		if err := json.Unmarshal([]byte(line), &c); err != nil {
			// Skip corrupt/partial lines gracefully.
			continue
		}
		entries++
		if c.Seq > b.nextSeq {
			b.nextSeq = c.Seq
		}
		b.entries[b.head] = c
		b.head = (b.head + 1) % b.capacity
		if b.count < b.capacity {
			b.count++
		}
	}
	if err := sc.Err(); err != nil {
		return err
	}
	b.fileEntries = entries
	return nil
}

func (b *Buffer) appendAndMaybeCompact(path string, c Change) {
	data, err := json.Marshal(c)
	if err != nil {
		return
	}
	data = append(data, '\n')

	b.ioMu.Lock()
	defer b.ioMu.Unlock()

	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return
	}
	n, werr := f.Write(data)
	cerr := f.Close()
	if werr != nil || cerr != nil {
		return
	}

	b.mu.Lock()
	b.fileEntries++
	b.fileBytes += int64(n)
	needCompact := b.fileEntries > b.maxFileEntries || b.fileBytes > b.maxFileBytes
	var snap []Change
	if needCompact {
		snap = make([]Change, b.count)
		start := (b.head - b.count + b.capacity) % b.capacity
		for i := 0; i < b.count; i++ {
			snap[i] = b.entries[(start+i)%b.capacity]
		}
	}
	b.mu.Unlock()

	if needCompact {
		if written, ok := b.compactEntries(path, snap); ok {
			b.mu.Lock()
			b.fileEntries = len(snap)
			b.fileBytes = written
			b.mu.Unlock()
		}
	}
}

func (b *Buffer) compactEntries(path string, entries []Change) (int64, bool) {
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, ".history-*.tmp")
	if err != nil {
		return 0, false
	}
	tmpName := tmp.Name()
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return 0, false
	}

	w := bufio.NewWriter(tmp)
	var written int64
	for _, c := range entries {
		line, err := json.Marshal(c)
		if err != nil {
			continue
		}
		n, _ := w.Write(line)
		_ = w.WriteByte('\n')
		written += int64(n + 1)
	}
	if err := w.Flush(); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return 0, false
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return 0, false
	}
	if err := os.Rename(tmpName, path); err != nil {
		_ = os.Remove(tmpName)
		return 0, false
	}
	return written, true
}
