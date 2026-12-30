package workspace

import (
	"bytes"
	"errors"
	"fmt"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"unicode/utf8"
)

// globToRegexp converts a glob into a regexp. `*` matches within a path
// segment, `?` matches one non-separator character, and `**` matches across
// segments (with `**/` also matching zero directories).
func globToRegexp(glob string) (*regexp.Regexp, error) {
	var b strings.Builder
	b.WriteString("^")
	for i := 0; i < len(glob); i++ {
		c := glob[i]
		switch c {
		case '*':
			if i+2 < len(glob) && glob[i+1] == '*' && glob[i+2] == '/' {
				b.WriteString("(?:.*/)?")
				i += 2
			} else if i+1 < len(glob) && glob[i+1] == '*' {
				b.WriteString(".*")
				i++
			} else {
				b.WriteString("[^/]*")
			}
		case '?':
			b.WriteString("[^/]")
		case '.', '+', '(', ')', '|', '^', '$', '{', '}', '[', ']', '\\':
			b.WriteByte('\\')
			b.WriteByte(c)
		default:
			b.WriteByte(c)
		}
	}
	b.WriteString("$")
	return regexp.Compile(b.String())
}

// Match is a single search hit.
type Match struct {
	Path   string   `json:"path"`
	Line   int      `json:"line"`
	Text   string   `json:"text"`
	Before []string `json:"before,omitempty"`
	After  []string `json:"after,omitempty"`
}

// SearchOptions configures paginated, contextual search.
type SearchOptions struct {
	MaxResults int
	Offset     int
	Context    int
}

// SearchResult holds paginated matches and the next cursor offset if truncated.
type SearchResult struct {
	Matches    []Match `json:"matches"`
	NextOffset int     `json:"next_offset,omitempty"`
	Truncated  bool    `json:"truncated,omitempty"`
}

// MaxMatchTextBytes caps the text of a single search hit. Minified bundles and
// source maps have lines of hundreds of kilobytes; without a cap a handful of
// hits can produce megabytes of output.
const MaxMatchTextBytes = 300

// clipAroundMatch shortens line to roughly max bytes, keeping the first match
// of re visible and marking cut ends with an ellipsis. Short lines are
// returned unchanged. Cuts prefer rune boundaries; degenerate input (long
// runs of UTF-8 continuation bytes, possible in files that are not valid
// UTF-8) falls back to the raw byte window so a match stays visible instead
// of panicking.
func clipAroundMatch(re *regexp.Regexp, line string, max int) string {
	if len(line) <= max {
		return line
	}
	if max < 1 {
		max = 1
	}
	start := 0
	if loc := re.FindStringIndex(line); loc != nil {
		start = loc[0] - max/3
		if start < 0 {
			start = 0
		}
	}
	end := start + max
	if end > len(line) {
		end = len(line)
		start = end - max
	}
	rawStart, rawEnd := start, end
	// Advance start to a rune boundary, without passing end.
	for start > 0 && start < end && !utf8.RuneStart(line[start]) {
		start++
	}
	// Retreat end to a rune boundary, without passing start.
	for end < len(line) && end > start && !utf8.RuneStart(line[end]) {
		end--
	}
	if start >= end {
		// Every byte in the window is a continuation byte: keep the raw
		// window so the match stays visible rather than returning "".
		start, end = rawStart, rawEnd
	}
	out := line[start:end]
	if start > 0 {
		out = "…" + out
	}
	if end < len(line) {
		out += "…"
	}
	return out
}

// searchLines matches re against each logical line, preserving the
// strings.Split semantics for empty files and trailing newlines. When skip is
// non-nil, that many leading matches are counted and discarded without
// copying or clipping their text.
func searchLines(re *regexp.Regexp, relpath string, data []byte, budget int, skip *int) []Match {
	if budget <= 0 {
		return nil
	}
	var kept []Match
	lineNum := 0
	rest := data
	for len(kept) < budget {
		lineNum++
		idx := bytes.IndexByte(rest, '\n')
		var line []byte
		if idx < 0 {
			line = rest
			rest = nil
		} else {
			line = rest[:idx]
			rest = rest[idx+1:]
		}
		if re.Match(line) {
			if skip != nil && *skip > 0 {
				*skip--
			} else {
				text := string(bytes.TrimRight(line, "\r"))
				kept = append(kept, Match{Path: relpath, Line: lineNum, Text: clipAroundMatch(re, text, MaxMatchTextBytes)})
			}
		}
		if idx < 0 {
			break
		}
	}
	return kept
}

// prepareSearch compiles the pattern and glob shared by SearchText and
// SearchReplace, including their error messages and glob default.
const (
	maxSearchPatternLen = 1024
	maxSearchGlobLen    = 512
	maxSearchLimit      = 1000
	maxSearchOffset     = 10000
)

func prepareSearch(pattern, glob string) (*regexp.Regexp, *regexp.Regexp, bool, error) {
	if len(pattern) > maxSearchPatternLen {
		return nil, nil, false, fmt.Errorf("invalid pattern: exceeds %d bytes", maxSearchPatternLen)
	}
	if len(glob) > maxSearchGlobLen {
		return nil, nil, false, fmt.Errorf("invalid glob: exceeds %d bytes", maxSearchGlobLen)
	}
	re, err := regexp.Compile(pattern)
	if err != nil {
		return nil, nil, false, fmt.Errorf("invalid pattern: %w", err)
	}
	if glob == "" {
		glob = "*"
	}
	// A glob without a slash matches basenames (like ripgrep); a glob with a
	// slash is matched against the full relative path.
	matchFullPath := strings.Contains(glob, "/")
	globRe, err := globToRegexp(glob)
	if err != nil {
		return nil, nil, false, fmt.Errorf("invalid glob: %w", err)
	}
	return re, globRe, matchFullPath, nil
}

// globFilter builds the walkFiltered predicate used by both search paths.
func globFilter(matchFullPath bool, globRe *regexp.Regexp) func(string) bool {
	return func(relp string) bool {
		target := relp
		if !matchFullPath {
			target = path.Base(relp)
		}
		return globRe.MatchString(target)
	}
}

// fileMatchResult is the parallel-map result for one file in SearchText.
type fileMatchResult struct {
	matches []Match
}

// searchIndex collects matches from the cached index; the caller has already
// checked that the search covers the whole workspace.
func searchIndex(idx *indexSnapshot, re, globRe *regexp.Regexp, matchFullPath, allowPrefilter bool, max int, skip *int) []Match {
	var matches []Match
	for _, cf := range idx.files {
		if len(matches) >= max {
			break
		}
		target := cf.rel
		if !matchFullPath {
			target = path.Base(cf.rel)
		}
		if !globRe.MatchString(target) {
			continue
		}
		if allowPrefilter && !re.Match(cf.data) {
			continue
		}
		matches = append(matches, searchLines(re, cf.rel, cf.data, max-len(matches), skip)...)
	}
	return matches
}

// collectMatches flattens per-file results, stopping at the overall cap.
func collectMatches(results []fileMatchResult, max int) []Match {
	var matches []Match
	for _, r := range results {
		for _, m := range r.matches {
			matches = append(matches, m)
			if len(matches) >= max {
				return matches
			}
		}
	}
	return matches
}

// SearchText searches for pattern (a Go regular expression) inside rel,
// optionally filtering paths with a glob.
func (w *Workspace) SearchText(rel, pattern, glob string, maxResults int) ([]Match, error) {
	return w.searchText(rel, pattern, glob, maxResults, 0)
}

func (w *Workspace) scanFileMatches(re *regexp.Regexp, p string, allowPrefilter bool, budget int, skip *int) []Match {
	data, _, put, ok := w.readForBulkPooled(p)
	if !ok {
		return nil
	}
	if put != nil {
		defer put()
	}
	if allowPrefilter && !re.Match(data) {
		return nil
	}
	return searchLines(re, w.relPath(p), data, budget, skip)
}

func (w *Workspace) searchText(rel, pattern, glob string, maxResults, offset int) ([]Match, error) {
	re, globRe, matchFullPath, err := prepareSearch(pattern, glob)
	if err != nil {
		return nil, err
	}
	full, err := w.resolve(rel)
	if err != nil {
		return nil, err
	}
	if maxResults <= 0 {
		maxResults = 100
	}
	// re.Match(data) is only a valid shortcut when ^/$ cannot be line anchors.
	allowPrefilter := !strings.ContainsAny(pattern, "^$") &&
		!strings.Contains(pattern, `\A`) && !strings.Contains(pattern, `\z`)
	skip := offset
	if rel == "" || rel == "." {
		if idx, idxErr := w.getIndex(); idxErr == nil {
			res := searchIndex(idx, re, globRe, matchFullPath, allowPrefilter, maxResults, &skip)
			if len(idx.overflow) == 0 || len(res) >= maxResults {
				return res, nil
			}
			overflowFiles := make([]string, 0, len(idx.overflow))
			for _, p := range idx.overflow {
				relP := filepath.ToSlash(p)
				if r, rerr := filepath.Rel(w.Root(), p); rerr == nil {
					relP = filepath.ToSlash(r)
				}
				if globFilter(matchFullPath, globRe)(relP) {
					overflowFiles = append(overflowFiles, p)
				}
			}
			if len(overflowFiles) == 0 {
				return res, nil
			}
			rem := maxResults - len(res)
			if skip > 0 {
				for _, p := range overflowFiles {
					if rem <= 0 {
						break
					}
					kept := w.scanFileMatches(re, p, allowPrefilter, rem, &skip)
					res = append(res, kept...)
					rem -= len(kept)
				}
				return res, nil
			}
			mapped := mapFilesUntil(overflowFiles, rem, func(p string, budget int) (fileMatchResult, int) {
				kept := w.scanFileMatches(re, p, allowPrefilter, budget, nil)
				return fileMatchResult{matches: kept}, len(kept)
			})
			return append(res, collectMatches(mapped, rem)...), nil
		}
	}
	files, err := w.walkFiltered(full, globFilter(matchFullPath, globRe))
	if err != nil {
		return nil, err
	}
	if skip > 0 {
		res := make([]Match, 0, maxResults)
		for _, p := range files {
			if len(res) >= maxResults {
				break
			}
			kept := w.scanFileMatches(re, p, allowPrefilter, maxResults-len(res), &skip)
			res = append(res, kept...)
		}
		return res, nil
	}
	results := mapFilesUntil(files, maxResults, func(p string, budget int) (fileMatchResult, int) {
		kept := w.scanFileMatches(re, p, allowPrefilter, budget, nil)
		return fileMatchResult{matches: kept}, len(kept)
	})
	return collectMatches(results, maxResults), nil
}

// SearchTextWithOptions runs SearchText with offset pagination and optional
// before/after context lines.
func (w *Workspace) SearchTextWithOptions(rel, pattern, glob string, opts SearchOptions) (SearchResult, error) {
	limit := opts.MaxResults
	if limit <= 0 {
		limit = 30
	} else if limit > maxSearchLimit {
		limit = maxSearchLimit
	}
	offset := opts.Offset
	if offset < 0 {
		offset = 0
	} else if offset > maxSearchOffset {
		offset = maxSearchOffset
	}
	keptMatches, err := w.searchText(rel, pattern, glob, limit+1, offset)
	if err != nil {
		return SearchResult{}, err
	}
	truncated := len(keptMatches) > limit
	if truncated {
		keptMatches = keptMatches[:limit]
	}
	nextOffset := 0
	if truncated {
		nextOffset = offset + limit
	}
	kept := append([]Match(nil), keptMatches...)
	if opts.Context > 0 {
		w.attachContextLines(kept, opts.Context)
	}
	return SearchResult{
		Matches:    kept,
		NextOffset: nextOffset,
		Truncated:  truncated,
	}, nil
}

func (w *Workspace) attachContextLines(matches []Match, ctxLines int) {
	if ctxLines > 10 {
		ctxLines = 10
	}
	cache := make(map[string][]string)
	for i := range matches {
		m := &matches[i]
		lines, ok := cache[m.Path]
		if !ok {
			full, err := w.resolve(m.Path)
			if err != nil || w.blocked(full) {
				cache[m.Path] = nil
				continue
			}
			data, cached := w.cachedFileData(full)
			var put func()
			if !cached {
				var ok bool
				data, _, put, ok = w.readForBulkPooled(full)
				if !ok {
					cache[m.Path] = nil
					continue
				}
			}
			if looksBinary(data) {
				if put != nil {
					put()
				}
				cache[m.Path] = nil
				continue
			}
			lines = strings.Split(strings.TrimSuffix(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n"), "\n")
			if put != nil {
				put()
			}
			cache[m.Path] = lines
		}
		if len(lines) == 0 || m.Line <= 0 || m.Line > len(lines) {
			continue
		}
		start := m.Line - 1 - ctxLines
		if start < 0 {
			start = 0
		}
		if start < m.Line-1 {
			m.Before = append([]string(nil), lines[start:m.Line-1]...)
		}
		end := m.Line + ctxLines
		if end > len(lines) {
			end = len(lines)
		}
		if m.Line < end {
			m.After = append([]string(nil), lines[m.Line:end]...)
		}
	}
}

// SearchReplaceFileResult holds the result for one file in a SearchReplace operation.
type SearchReplaceFileResult struct {
	Path         string `json:"path"`
	Replacements int    `json:"replacements"`
	Changed      bool   `json:"changed"` // false when dryRun=true
}

// SearchReplaceResult holds the aggregate result of a SearchReplace operation.
type SearchReplaceResult struct {
	Pattern           string                    `json:"pattern"`
	Replacement       string                    `json:"replacement"`
	DryRun            bool                      `json:"dryRun"`
	FilesChanged      int                       `json:"filesChanged"`
	TotalReplacements int                       `json:"totalReplacements"`
	Files             []SearchReplaceFileResult `json:"files"`
	Truncated         bool                      `json:"truncated"` // true when maxFiles limit was hit
}

// plannedEdit holds one planned rewrite so the apply phase can verify the
// file still has the contents it was scanned with before writing.
type plannedEdit struct {
	path     string
	original string
	updated  string
}

// SearchReplace performs a workspace-wide regex find-and-replace.
// rel is the directory to search (empty or "." means root).
// glob filters file paths (same semantics as SearchText).
// If dryRun is true, no files are written; results show what would change.
// maxFiles caps the number of files modified/previewed (default 50).
func (w *Workspace) SearchReplace(rel, pattern, replacement, glob string, dryRun bool, maxFiles int) (SearchReplaceResult, error) {
	if pattern == "" {
		return SearchReplaceResult{}, errors.New("pattern must not be empty")
	}
	re, globRe, matchFullPath, err := prepareSearch(pattern, glob)
	if err != nil {
		return SearchReplaceResult{}, err
	}
	full, err := w.resolve(rel)
	if err != nil {
		return SearchReplaceResult{}, err
	}
	if maxFiles <= 0 {
		maxFiles = 50
	}

	result := SearchReplaceResult{
		Pattern:     pattern,
		Replacement: replacement,
		DryRun:      dryRun,
	}
	files, err := w.walkFiltered(full, globFilter(matchFullPath, globRe))
	if err != nil {
		return SearchReplaceResult{}, err
	}
	type fileResult struct {
		matched  bool
		relpath  string
		count    int
		original string
		updated  string
	}
	// Scan outside writeMu so a long search does not block edits; the apply
	// phase re-reads and verifies every file under the lock.
	results, truncated := mapFilesUntilEx(files, maxFiles, func(p string, budget int) (fileResult, int) {
		if w.scriptWriteBlocked(p) {
			return fileResult{}, 0
		}
		data, _, put, ok := w.readForBulkPooled(p)
		if !ok {
			return fileResult{}, 0
		}
		if put != nil {
			defer put()
		}
		matches := re.FindAllIndex(data, -1)
		count := len(matches)
		if count == 0 {
			return fileResult{}, 0
		}
		fr := fileResult{matched: true, relpath: w.relPath(p), count: count}
		if !dryRun {
			content := string(data)
			fr.original = content
			fr.updated = re.ReplaceAllString(content, replacement)
		}
		return fr, 1
	})
	result.Truncated = truncated
	var planned []plannedEdit
	for _, fr := range results {
		if !fr.matched {
			continue
		}
		if result.FilesChanged >= maxFiles {
			result.Truncated = true
			break
		}
		result.Files = append(result.Files, SearchReplaceFileResult{
			Path:         fr.relpath,
			Replacements: fr.count,
			Changed:      !dryRun,
		})
		result.FilesChanged++
		result.TotalReplacements += fr.count
		if !dryRun {
			planned = append(planned, plannedEdit{
				path:     fr.relpath,
				original: fr.original,
				updated:  fr.updated,
			})
		}
	}

	if len(planned) == 0 {
		return result, nil
	}
	w.writeMu.Lock()
	defer w.writeMu.Unlock()
	if err := w.applyPlannedEdits(planned); err != nil {
		return SearchReplaceResult{}, err
	}
	return result, nil
}

// applyPlannedEdits writes a batch of replacements atomically from the caller's
// point of view: a file changed since the scan aborts everything, and a failed
// write restores the files already written, newest first. The caller holds
// writeMu, so no other mutation can interleave with the apply phase.
func (w *Workspace) applyPlannedEdits(planned []plannedEdit) error {
	var stale []string
	for _, pe := range planned {
		_, cur, err := w.readAll(pe.path)
		if err != nil || cur != pe.original {
			stale = append(stale, pe.path)
		}
	}
	if len(stale) > 0 {
		return fmt.Errorf("search_and_replace: %d file(s) changed while the workspace was scanned, nothing was written: %s", len(stale), strings.Join(stale, ", "))
	}
	for i, pe := range planned {
		if _, _, err := w.writeFileLocked(pe.path, pe.updated); err != nil {
			// A batch must not leave half the files replaced. Per-file writes
			// are atomic, so a restore either works or leaves that file as
			// it was before the batch.
			var failed []string
			for j := i - 1; j >= 0; j-- {
				if _, _, rbErr := w.writeFileLocked(planned[j].path, planned[j].original); rbErr != nil {
					failed = append(failed, fmt.Sprintf("%q: %v", planned[j].path, rbErr))
				}
			}
			if len(failed) > 0 {
				return fmt.Errorf("search_and_replace: failed on %q and could not restore %d file(s) [%s]: %w", pe.path, len(failed), strings.Join(failed, "; "), err)
			}
			return fmt.Errorf("search_and_replace: restored %d file(s) after failing on %q: %w", i, pe.path, err)
		}
	}
	return nil
}
