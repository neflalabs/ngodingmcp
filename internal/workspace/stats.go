package workspace

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// ExtStats holds aggregate statistics for files sharing one extension.
type ExtStats struct {
	Files int   `json:"files"`
	Lines int   `json:"lines"`
	Bytes int64 `json:"bytes"`
}

// RecentFile pairs a relative path with its modification time.
type RecentFile struct {
	Path    string    `json:"path"`
	ModTime time.Time `json:"modTime"`
}

// LargestFile pairs a relative path with its line count.
type LargestFile struct {
	Path  string `json:"path"`
	Lines int    `json:"lines"`
}

// WorkspaceStats holds aggregate information about the whole workspace.
type WorkspaceStats struct {
	TotalFiles   int                 `json:"totalFiles"`
	TotalLines   int                 `json:"totalLines"`
	TotalBytes   int64               `json:"totalBytes"`
	ByExtension  map[string]ExtStats `json:"byExtension"`
	LargestFiles []LargestFile       `json:"largestFiles"`
	RecentFiles  []RecentFile        `json:"recentFiles"`
}

// statsEntry is the shared shape produced by the indexed and walk-based paths.
type statsEntry struct {
	rel   string
	ext   string
	lines int
	size  int64
	mod   time.Time
}

// aggregateStats folds entries into totals and picks the top five largest and
// most recent files. Both Stats paths use it so their ordering stays in sync.
func aggregateStats(entries []statsEntry) WorkspaceStats {
	byExt := make(map[string]ExtStats)
	var largest []LargestFile
	var recent []RecentFile
	var totalFiles, totalLines int
	var totalBytes int64
	for _, e := range entries {
		totalFiles++
		totalLines += e.lines
		totalBytes += e.size
		es := byExt[e.ext]
		es.Files++
		es.Lines += e.lines
		es.Bytes += e.size
		byExt[e.ext] = es
		largest = insertLargest(largest, LargestFile{Path: e.rel, Lines: e.lines})
		recent = insertRecent(recent, RecentFile{Path: e.rel, ModTime: e.mod})
	}
	return WorkspaceStats{
		TotalFiles:   totalFiles,
		TotalLines:   totalLines,
		TotalBytes:   totalBytes,
		ByExtension:  byExt,
		LargestFiles: largest,
		RecentFiles:  recent,
	}
}

const topStatsFiles = 5

// insertLargest keeps the top 5 files by line count (descending), then path.
func insertLargest(list []LargestFile, f LargestFile) []LargestFile {
	pos := len(list)
	for i, cur := range list {
		if f.Lines > cur.Lines || (f.Lines == cur.Lines && f.Path < cur.Path) {
			pos = i
			break
		}
	}
	if pos >= topStatsFiles {
		return list
	}
	list = append(list, LargestFile{})
	copy(list[pos+1:], list[pos:])
	list[pos] = f
	if len(list) > topStatsFiles {
		list = list[:topStatsFiles]
	}
	return list
}

// insertRecent keeps the top 5 files by modification time (newest first), then path.
func insertRecent(list []RecentFile, f RecentFile) []RecentFile {
	pos := len(list)
	for i, cur := range list {
		if f.ModTime.After(cur.ModTime) || (f.ModTime.Equal(cur.ModTime) && f.Path < cur.Path) {
			pos = i
			break
		}
	}
	if pos >= topStatsFiles {
		return list
	}
	list = append(list, RecentFile{})
	copy(list[pos+1:], list[pos:])
	list[pos] = f
	if len(list) > topStatsFiles {
		list = list[:topStatsFiles]
	}
	return list
}

// Stats walks the entire workspace and returns aggregate statistics.
// It skips .git/, binary files, and files exceeding maxRead.
func (w *Workspace) Stats() (WorkspaceStats, error) {
	if idx, err := w.getIndex(); err == nil {
		entries := make([]statsEntry, 0, len(idx.files)+len(idx.overflow))
		for _, cf := range idx.files {
			entries = append(entries, statsEntry{
				rel: cf.rel, ext: cf.ext, lines: cf.lines, size: cf.size, mod: cf.modTime,
			})
		}
		if len(idx.overflow) > 0 {
			type orec struct {
				ok    bool
				entry statsEntry
			}
			orecs := mapFiles(idx.overflow, func(p string) orec {
				data, fi, put, ok := w.readForBulkPooled(p)
				if !ok {
					return orec{}
				}
				lines := countLinesBytes(data)
				if put != nil {
					put()
				}
				rel := w.relPath(p)
				ext := filepath.Ext(rel)
				if ext == "" {
					ext = "(no ext)"
				}
				return orec{
					ok: true,
					entry: statsEntry{
						rel: rel, ext: ext, lines: lines, size: fi.Size(), mod: fi.ModTime(),
					},
				}
			})
			for _, r := range orecs {
				if r.ok {
					entries = append(entries, r.entry)
				}
			}
		}
		return aggregateStats(entries), nil
	}
	files, err := w.walkFiltered(w.Root(), nil)
	if err != nil {
		return WorkspaceStats{}, err
	}
	type rec struct {
		ok    bool
		rel   string
		ext   string
		lines int
		sz    int64
		mod   time.Time
	}
	results := mapFiles(files, func(p string) rec {
		data, fi, put, ok := w.readForBulkPooled(p)
		if !ok {
			return rec{}
		}
		lines := countLinesBytes(data)
		if put != nil {
			put()
		}
		rel := w.relPath(p)
		ext := filepath.Ext(rel)
		if ext == "" {
			ext = "(no ext)"
		}
		return rec{
			ok:    true,
			rel:   rel,
			ext:   ext,
			lines: lines,
			sz:    fi.Size(),
			mod:   fi.ModTime(),
		}
	})

	entries := make([]statsEntry, 0, len(results))
	for _, r := range results {
		if !r.ok {
			continue
		}
		entries = append(entries, statsEntry{
			rel: r.rel, ext: r.ext, lines: r.lines, size: r.sz, mod: r.mod,
		})
	}
	return aggregateStats(entries), nil
}

// TokenCount holds byte/line/token estimates for a single path.
type TokenCount struct {
	Path            string `json:"path"`
	Bytes           int64  `json:"bytes"`
	Lines           int    `json:"lines"`
	EstimatedTokens int    `json:"estimatedTokens"`
}

// CountTokens returns size/token estimates for each path in rels.
// Directories are walked recursively and aggregated into a single entry.
func (w *Workspace) CountTokens(rels []string) ([]TokenCount, error) {
	var results []TokenCount
	for _, rel := range rels {
		tc, err := w.countOne(rel)
		if err != nil {
			return nil, err
		}
		results = append(results, tc)
	}
	return results, nil
}

func (w *Workspace) countOne(rel string) (TokenCount, error) {
	full, err := w.resolve(rel)
	if err != nil {
		return TokenCount{}, err
	}
	info, err := os.Stat(full)
	if err != nil {
		return TokenCount{}, err
	}
	relp := w.relPath(full)

	if !info.IsDir() {
		return w.countFile(full, relp)
	}

	// Directory: walk recursively and aggregate.
	var totalBytes int64
	var totalLines int
	files, err := w.walkFiltered(full, nil)
	if err != nil {
		return TokenCount{}, err
	}
	type rec struct {
		sz    int64
		lines int
	}
	totals := mapFiles(files, func(p string) rec {
		// Sum sizes for all files (binary or not), count lines only for
		// text within the read limit — mirror the original sequential semantics.
		// Stat before Open so a FIFO/named pipe cannot block the walk.
		fi, err := os.Stat(p)
		if err != nil || !fi.Mode().IsRegular() {
			return rec{}
		}
		f, err := os.Open(p)
		if err != nil {
			return rec{}
		}
		sz := fi.Size()
		var lines int
		if sz <= w.MaxRead() {
			data, err := io.ReadAll(io.LimitReader(f, w.MaxRead()+1))
			if err == nil && int64(len(data)) <= w.MaxRead() && !looksBinary(data) {
				lines = countLinesBytes(data)
			}
		}
		_ = f.Close()
		return rec{sz: sz, lines: lines}
	})
	for _, r := range totals {
		totalBytes += r.sz
		totalLines += r.lines
	}
	// Ensure directory path ends with /
	if relp == "" || relp == "." {
		relp = "./"
	} else if !strings.HasSuffix(relp, "/") {
		relp += "/"
	}
	return TokenCount{
		Path:            relp,
		Bytes:           totalBytes,
		Lines:           totalLines,
		EstimatedTokens: int(totalBytes / 4),
	}, nil
}

func (w *Workspace) countFile(full, relp string) (TokenCount, error) {
	info, err := os.Stat(full)
	if err != nil {
		return TokenCount{}, err
	}
	sz := info.Size()
	var lines int
	if data, _, put, ok := w.readForBulkPooled(full); ok {
		if !looksBinary(data) {
			lines = countLinesBytes(data)
		}
		if put != nil {
			put()
		}
	}
	return TokenCount{
		Path:            relp,
		Bytes:           sz,
		Lines:           lines,
		EstimatedTokens: int(sz / 4),
	}, nil
}
