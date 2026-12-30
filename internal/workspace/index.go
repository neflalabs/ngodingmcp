package workspace

import (
	"io/fs"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// maxIndexCacheBytes caps total file bytes retained in workspaceIndex.cache
// across rebuilds so huge workspaces cannot pin unbounded RAM.
const maxIndexCacheBytes int64 = 64 << 20

type cachedFile struct {
	rel     string
	full    string
	ext     string
	size    int64
	modTime time.Time
	lines   int
	data    []byte
}

type workspaceIndex struct {
	mu    sync.Mutex
	cache map[string]cachedFile
	snap  *indexSnapshot
	// neg remembers files rejected by readForBulk (binary, unreadable) by
	// size and mtime so they are not re-read on every rescan.
	neg map[string]cachedFile
	// gen is bumped by clearIndex so a rebuild that started before a
	// workspace switch cannot publish a stale snapshot afterwards.
	gen uint64
}

type indexSnapshot struct {
	files    []cachedFile
	overflow []string // regular files beyond maxIndexCacheBytes, read on-demand
}

func (w *Workspace) clearIndex() {
	w.idx.mu.Lock()
	w.idx.cache = nil
	w.idx.snap = nil
	w.idx.neg = nil
	w.idx.gen++
	w.idx.mu.Unlock()
}

// cachedFileData returns the cached bytes for full if present in the current
// index cache without triggering a rescan.
func (w *Workspace) cachedFileData(full string) ([]byte, bool) {
	w.idx.mu.Lock()
	cf, ok := w.idx.cache[full]
	w.idx.mu.Unlock()
	if !ok || len(cf.data) == 0 {
		return nil, false
	}
	return cf.data, true
}

// getIndex rescans the workspace tree so additions, deletions and edits made
// outside this package are always visible. Unchanged files reuse their cached
// contents (matched by path, size and mtime) so search/stats do not re-read
// the whole workspace on every call. Snapshots are immutable: a rebuild
// publishes a new struct and fresh slices instead of mutating old ones.
//
// The walk and file reads run outside w.idx.mu so concurrent searches and
// stats do not serialize on disk I/O; only the cache swap is locked.
func (w *Workspace) getIndex() (*indexSnapshot, error) {
	w.idx.mu.Lock()
	old := w.idx.cache
	oldNeg := w.idx.neg
	oldSnap := w.idx.snap
	gen := w.idx.gen
	w.idx.mu.Unlock()

	root := w.Root()
	type rawFile struct {
		path      string
		info      fs.FileInfo
		isSymlink bool
	}
	var rawFiles []rawFile

	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if skip, err := w.skipBlocked(root, p, d); skip {
			return err
		}
		if skipHeavy(root, p, d) {
			return filepath.SkipDir
		}
		if p == root {
			return nil
		}
		if d.IsDir() {
			if d.Name() == ".git" {
				return filepath.SkipDir
			}
			return nil
		}
		if !w.walkFileSafe(p, d) {
			return nil
		}
		di, err := d.Info()
		if err != nil {
			return nil
		}
		rawFiles = append(rawFiles, rawFile{
			path:      p,
			info:      di,
			isSymlink: d.Type()&fs.ModeSymlink != 0,
		})
		return nil
	})
	if err != nil {
		return nil, err
	}

	maxRead := w.MaxRead()
	type readRes struct {
		ok bool
		cf cachedFile
	}
	// Separate cache hits from files that need reading or symlink statting so
	// unchanged regular files incur zero extra map allocations or goroutine work.
	// Keep slots aligned with rawFiles so cache hits and loads stay in the
	// lexical WalkDir order regardless of which files missed the cache.
	slots := make([]cachedFile, len(rawFiles))
	haveSlot := make([]bool, len(rawFiles))
	next := make(map[string]cachedFile, len(rawFiles))
	nextNeg := make(map[string]cachedFile)
	var cachedBytes int64
	var toLoad []string
	var toLoadSlots []int
	for i, rf := range rawFiles {
		fi := rf.info
		if rf.isSymlink {
			var statErr error
			fi, statErr = os.Stat(rf.path)
			if statErr != nil {
				continue
			}
		}
		if !fi.Mode().IsRegular() || fi.Size() > maxRead {
			continue
		}
		if cf, ok := old[rf.path]; ok && cf.size == fi.Size() && cf.modTime.Equal(fi.ModTime()) {
			slots[i] = cf
			haveSlot[i] = true
			if cachedBytes+cf.size <= maxIndexCacheBytes {
				next[cf.full] = cf
				cachedBytes += cf.size
			}
			continue
		}
		if n, ok := oldNeg[rf.path]; ok && n.size == fi.Size() && n.modTime.Equal(fi.ModTime()) {
			nextNeg[rf.path] = n
			continue
		}
		toLoad = append(toLoad, rf.path)
		toLoadSlots = append(toLoadSlots, i)
	}
	if len(toLoad) > 0 {
		mapped := mapFiles(toLoad, func(p string) readRes {
			data, fi, ok := w.readForBulk(p)
			if !ok {
				return readRes{}
			}
			rel := w.relPath(p)
			ext := filepath.Ext(rel)
			if ext == "" {
				ext = "(no ext)"
			}
			return readRes{
				ok: true,
				cf: cachedFile{
					rel:     rel,
					full:    p,
					ext:     ext,
					size:    fi.Size(),
					modTime: fi.ModTime(),
					lines:   countLinesBytes(data),
					data:    data,
				},
			}
		})
		for j, r := range mapped {
			if r.ok {
				cf := r.cf
				slots[toLoadSlots[j]] = cf
				haveSlot[toLoadSlots[j]] = true
				if cachedBytes+cf.size <= maxIndexCacheBytes {
					next[cf.full] = cf
					cachedBytes += cf.size
				}
			}
		}
	}
	files := make([]cachedFile, 0, len(rawFiles))
	var overflow []string
	var snapBytes int64
	for i, cf := range slots {
		if !haveSlot[i] {
			continue
		}
		if snapBytes+cf.size <= maxIndexCacheBytes {
			files = append(files, cf)
			snapBytes += cf.size
		} else {
			overflow = append(overflow, cf.full)
		}
	}

	w.idx.mu.Lock()
	defer w.idx.mu.Unlock()
	if w.idx.gen != gen {
		// A workspace switch cleared the index while this rebuild was in
		// flight; do not publish a snapshot for the old root.
		if w.idx.snap != nil {
			return w.idx.snap, nil
		}
		return &indexSnapshot{}, nil
	}
	if len(toLoad) == 0 && len(overflow) == 0 && oldSnap != nil && len(files) == len(old) && len(oldSnap.files) == len(old) {
		return oldSnap, nil
	}
	w.idx.cache = next
	w.idx.neg = nextNeg
	snap := &indexSnapshot{files: files, overflow: overflow}
	w.idx.snap = snap
	return snap, nil
}
