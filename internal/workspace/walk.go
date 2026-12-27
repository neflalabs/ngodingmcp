package workspace

import (
	"context"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"sync/atomic"
)

var bulkBufPool = sync.Pool{
	New: func() any {
		b := make([]byte, 32*1024)
		return &b
	},
}

// walkFiltered walks base like filepath.WalkDir with the standard bulk-walker
// rules (blocked entries, heavy dirs, .git, symlink escapes) and returns the
// regular files in lexical order — the order WalkDir yields. pred, when set,
// sees each file's slash-separated path relative to the root and lets the
// caller apply extra filters (e.g. an anchored glob).
func (w *Workspace) walkFiltered(base string, pred func(relp string) bool) ([]string, error) {
	return w.walkFilteredContext(context.Background(), base, pred)
}

func (w *Workspace) walkFilteredContext(ctx context.Context, base string, pred func(relp string) bool) ([]string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	var files []string
	err := filepath.WalkDir(base, func(p string, d fs.DirEntry, walkErr error) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if walkErr != nil {
			return walkErr
		}
		if skip, err := w.skipBlocked(base, p, d); skip {
			return err
		}
		if skipHeavy(base, p, d) {
			return filepath.SkipDir
		}
		if !d.IsDir() && !w.walkFileSafe(p, d) {
			return nil // symlink escaping the root (or broken link)
		}
		if d.IsDir() {
			if d.Name() == ".git" {
				return filepath.SkipDir
			}
			return nil
		}
		if pred != nil && !pred(w.relPath(p)) {
			return nil
		}
		files = append(files, p)
		return nil
	})
	return files, err
}

// readForBulk opens path exactly once and returns its contents plus the
// FileInfo from that same handle, so callers can enforce MaxRead and detect
// binary files without a second stat. ok=false means skip: the file is
// unreadable, larger than MaxRead, or binary.
func (w *Workspace) readForBulk(path string) ([]byte, fs.FileInfo, bool) {
	data, fi, put, ok := w.readForBulkPooled(path)
	if !ok {
		return nil, nil, false
	}
	if put != nil {
		out := make([]byte, len(data))
		copy(out, data)
		put()
		data = out
	}
	return data, fi, true
}

// readForBulkPooled is like readForBulk but may return a pooled buffer.
// Callers must invoke put() (when non-nil) once they are done reading data.
func (w *Workspace) readForBulkPooled(path string) ([]byte, fs.FileInfo, func(), bool) {
	// Walkers see paths directly and never call resolve. Stat first so a
	// FIFO cannot block the open while search or stats scans the tree.
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() {
		return nil, nil, nil, false
	}
	size := info.Size()
	if size > w.MaxRead() {
		return nil, nil, nil, false
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, nil, nil, false
	}
	if fi, serr := f.Stat(); serr == nil && fi.Mode().IsRegular() {
		info = fi
		size = fi.Size()
		if size > w.MaxRead() {
			_ = f.Close()
			return nil, nil, nil, false
		}
	}
	maxRead := w.MaxRead()
	var buf []byte
	var put func()
	if size > 0 && size <= 32*1024 {
		bp := bulkBufPool.Get().(*[]byte)
		buf = (*bp)[:size]
		put = func() { bulkBufPool.Put(bp) }
		n, err := io.ReadFull(f, buf)
		grown := false
		if err == nil {
			// The file may have grown since Stat; read one more byte so a
			// grown file is not silently truncated.
			var extra [1]byte
			if m, _ := f.Read(extra[:]); m > 0 {
				grown = true
			}
		}
		if !grown {
			_ = f.Close()
			if err != nil && err != io.EOF && err != io.ErrUnexpectedEOF {
				put()
				return nil, nil, nil, false
			}
			data := buf[:n]
			if n == 0 {
				put()
				return nil, info, nil, true
			}
			if looksBinary(data) {
				put()
				return nil, nil, nil, false
			}
			return data, info, put, true
		}
		put()
		if _, err := f.Seek(0, io.SeekStart); err != nil {
			_ = f.Close()
			return nil, nil, nil, false
		}
	}
	data, err := io.ReadAll(io.LimitReader(f, maxRead+1))
	_ = f.Close()
	if err != nil || int64(len(data)) > maxRead {
		return nil, nil, nil, false
	}
	if len(data) == 0 {
		return nil, info, nil, true
	}
	if looksBinary(data) {
		return nil, nil, nil, false
	}
	return data, info, nil, true
}

// chunkRanges splits n items into contiguous ranges for a worker pool of at
// most 16 workers. Ranges are filled in input order, so workers see and
// produce output in input order.
func chunkRanges(n int) [][2]int {
	if n == 0 {
		return nil
	}
	workers := runtime.NumCPU()
	if workers > n {
		workers = n
	}
	if workers > 16 {
		workers = 16
	}
	chunk := (n + workers - 1) / workers
	var out [][2]int
	for start := 0; start < n; start += chunk {
		end := start + chunk
		if end > n {
			end = n
		}
		out = append(out, [2]int{start, end})
	}
	return out
}

// mapFiles runs fn on each file concurrently and returns the results in the
// same order as files, using statically partitioned chunks so no locks are
// needed.
func mapFiles[T any](files []string, fn func(fullPath string) T) []T {
	results := make([]T, len(files))
	var wg sync.WaitGroup
	for _, r := range chunkRanges(len(files)) {
		r := r
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := r[0]; i < r[1]; i++ {
				results[i] = fn(files[i])
			}
		}()
	}
	wg.Wait()
	return results
}

// mapFilesUntil scans files concurrently under one shared global budget: fn
// receives the remaining budget and returns both its result and how many
// budget units it consumed (e.g. matches found, or 1 when the file matched).
// Files are processed in lexical batches so early files keep priority, each
// batch never runs more callbacks than the remaining budget, and scanning
// stops as soon as the budget is exhausted. Output order is deterministic and
// at most budget non-zero result entries are returned.
func mapFilesUntil[T any](files []string, budget int, fn func(fullPath string, budget int) (T, int)) []T {
	results, _ := mapFilesUntilEx(files, budget, fn)
	return results
}

// mapFilesUntilEx is mapFilesUntil and also reports whether scanning stopped
// early with files still unprocessed (used for SearchReplace's truncated flag).
func mapFilesUntilEx[T any](files []string, budget int, fn func(fullPath string, budget int) (T, int)) ([]T, bool) {
	results := make([]T, len(files))
	if budget <= 0 || len(files) == 0 {
		return results, false
	}
	workers := runtime.NumCPU()
	if workers < 1 {
		workers = 1
	}
	if workers > 16 {
		workers = 16
	}
	if workers > budget {
		workers = budget
	}
	if workers > len(files) {
		workers = len(files)
	}
	usedAll := make([]int, len(files))
	var nextIdx atomic.Int64
	var remBudget atomic.Int64
	remBudget.Store(int64(budget))
	var inFlight atomic.Int64
	var truncatedAtomic atomic.Bool

	var wg sync.WaitGroup
	wg.Add(workers)
	for w := 0; w < workers; w++ {
		go func() {
			defer wg.Done()
			for {
				rem := int(remBudget.Load())
				if rem <= 0 {
					if int(nextIdx.Load()) < len(files) {
						truncatedAtomic.Store(true)
					}
					return
				}
				// Reserve one slot before calling fn so total concurrent+completed
				// callbacks never exceed the remaining budget when each uses >= 1.
				if int(inFlight.Add(1)) > rem {
					inFlight.Add(-1)
					return
				}
				idx := int(nextIdx.Add(1) - 1)
				if idx >= len(files) {
					inFlight.Add(-1)
					return
				}
				v, n := fn(files[idx], rem)
				if n < 0 {
					n = 0
				}
				results[idx] = v
				usedAll[idx] = n
				if n > 0 {
					remBudget.Add(-int64(n))
				}
				inFlight.Add(-1)
			}
		}()
	}
	wg.Wait()
	truncated := truncatedAtomic.Load()
	// Defensive cap: concurrent callbacks in a batch may over-generate when
	// the final file(s) use more than one unit; keep at most budget non-zero
	// entries in lexical order.
	kept := 0
	for i := range results {
		if usedAll[i] == 0 {
			continue
		}
		if kept >= budget {
			var zero T
			results[i] = zero
			truncated = true
			continue
		}
		kept++
	}
	return results, truncated
}
