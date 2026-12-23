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
	w.idx.mu.Unlock()
}

// getIndex rescans the workspace tree so additions, deletions and edits made
// outside this package are always visible. Unchanged files reuse their cached
// contents (matched by path, size and mtime) so search/stats do not re-read
// the whole workspace on every call. Snapshots are immutable: a rebuild
// publishes a new struct and fresh slices instead of mutating old ones.
func (w *Workspace) getIndex() (*indexSnapshot, error) {
	w.idx.mu.Lock()
	defer w.idx.mu.Unlock()

	old := w.idx.cache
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
		if n, ok := w.idx.neg[rf.path]; ok && n.size == fi.Size() && n.modTime.Equal(fi.ModTime()) {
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
			if !r.ok {
				if fi, err := os.Stat(toLoad[j]); err == nil {
					if w.idx.neg == nil {
						w.idx.neg = map[string]cachedFile{}
					}
					w.idx.neg[toLoad[j]] = cachedFile{size: fi.Size(), modTime: fi.ModTime()}
				}
			}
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

	if len(toLoad) == 0 && len(overflow) == 0 && w.idx.snap != nil && len(rawFiles) == len(old) && len(w.idx.snap.files) == len(old) {
		return w.idx.snap, nil
	}
	w.idx.cache = next
	snap := &indexSnapshot{files: files, overflow: overflow}
	w.idx.snap = snap
	return snap, nil
}
