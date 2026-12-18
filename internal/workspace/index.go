package workspace

import (
	"io/fs"
	"os"
	"path/filepath"
	"sync"
	"time"
)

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
}

type indexSnapshot struct {
	files   []cachedFile
	entries []Entry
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
	var entries []Entry
	var rawFiles []string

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
		if !d.IsDir() && !w.walkFileSafe(p, d) {
			return nil
		}
		di, err := d.Info()
		if err != nil {
			return nil
		}
		rel := w.relPath(p)
		entries = append(entries, Entry{
			Name:  d.Name(),
			Path:  rel,
			IsDir: d.IsDir(),
			Size:  di.Size(),
		})
		if d.IsDir() {
			if d.Name() == ".git" {
				return filepath.SkipDir
			}
			return nil
		}
		rawFiles = append(rawFiles, p)
		return nil
	})
	if err != nil {
		return nil, err
	}

	type readRes struct {
		ok bool
		cf cachedFile
	}
	mapped := mapFiles(rawFiles, func(p string) readRes {
		fi, err := os.Stat(p)
		if err != nil || !fi.Mode().IsRegular() || fi.Size() > w.MaxRead() {
			return readRes{}
		}
		if cf, ok := old[p]; ok && cf.size == fi.Size() && cf.modTime.Equal(fi.ModTime()) {
			return readRes{ok: true, cf: cf}
		}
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

	files := make([]cachedFile, 0, len(mapped))
	next := make(map[string]cachedFile, len(mapped))
	for _, r := range mapped {
		if r.ok {
			files = append(files, r.cf)
			next[r.cf.full] = r.cf
		}
	}

	w.idx.cache = next
	return &indexSnapshot{files: files, entries: entries}, nil
}
