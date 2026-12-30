package gitread

import (
	"context"
	"strconv"
	"strings"
)

// StatusEntry represents one changed file in the working tree or index.
type StatusEntry struct {
	Path    string `json:"path"`
	OldPath string `json:"oldPath,omitempty"`
	Flag    string `json:"flag"` // M, A, D, R, C, U
}

// StatusSummary is the structured result of `git status --porcelain=v1 -b`.
type StatusSummary struct {
	IsRepo       bool          `json:"isRepo"`
	Branch       string        `json:"branch"`
	Upstream     string        `json:"upstream,omitempty"`
	Ahead        int           `json:"ahead,omitempty"`
	Behind       int           `json:"behind,omitempty"`
	UpstreamGone bool          `json:"upstreamGone,omitempty"`
	Detached     bool          `json:"detached,omitempty"`
	Working      []StatusEntry `json:"working"`
	Staged       []StatusEntry `json:"staged"`
	Truncated    bool          `json:"truncated,omitempty"`
}

// CommitEntry represents one commit parsed safely from NUL/US-delimited log output.
type CommitEntry struct {
	Hash      string `json:"hash"`
	ShortHash string `json:"shortHash"`
	Date      string `json:"date"`
	ISO       string `json:"iso"`
	Author    string `json:"author"`
	Subject   string `json:"subject"`
	Body      string `json:"body,omitempty"`
	Unpushed  bool   `json:"unpushed,omitempty"`
}

// CommitFile describes one file modified by a commit.
type CommitFile struct {
	Path    string `json:"path"`
	OldPath string `json:"oldPath,omitempty"`
	Flag    string `json:"flag"` // M, A, D, R, C
	Added   int    `json:"added"`
	Removed int    `json:"removed"`
	Binary  bool   `json:"binary,omitempty"`
}

// CommitShow is the structured result of Show: either commit metadata + changed
// files (when relPath is empty) or the unified diff for a single file.
type CommitShow struct {
	Commit    CommitEntry  `json:"commit,omitempty"`
	Files     []CommitFile `json:"files,omitempty"`
	Diff      string       `json:"diff,omitempty"`
	Truncated bool         `json:"truncated,omitempty"`
}

const structuredLogFormat = "%H%x1f%h%x1f%ad%x1f%aI%x1f%an%x1f%s%x1f%b%x00"

// StatusSummary returns branch state and working/staged file entries while
// keeping sensitive-file exclusions and all gitread runner guards active.
func (g *Git) StatusSummary(ctx context.Context) (StatusSummary, error) {
	paths, err := g.paths("")
	if err != nil {
		return StatusSummary{}, err
	}
	res, err := g.run(ctx, []string{"status", "--porcelain=v1", "-z", "-b", "--untracked-files=normal"}, paths)
	if err != nil {
		return StatusSummary{}, err
	}
	return parseStatusSummary(res.Output, res.Truncated), nil
}

func parseStatusSummary(raw string, truncated bool) StatusSummary {
	out := StatusSummary{
		IsRepo:    true,
		Working:   []StatusEntry{},
		Staged:    []StatusEntry{},
		Truncated: truncated,
	}
	records := strings.Split(raw, "\x00")
	for i := 0; i < len(records); i++ {
		rec := records[i]
		if len(rec) == 0 {
			continue
		}
		if strings.HasPrefix(rec, "## ") {
			branch, upstream, ahead, behind, gone, detached := parseBranchHeader(strings.TrimPrefix(rec, "## "))
			out.Branch = branch
			out.Upstream = upstream
			out.Ahead = ahead
			out.Behind = behind
			out.UpstreamGone = gone
			out.Detached = detached
			continue
		}
		if len(rec) < 4 {
			continue
		}
		x := rec[0]
		y := rec[1]
		path := rec[3:]
		var oldPath string
		if (x == 'R' || x == 'C' || y == 'R' || y == 'C') && i+1 < len(records) {
			i++
			oldPath = records[i]
		}

		if x == '?' && y == '?' {
			out.Working = append(out.Working, StatusEntry{Path: path, Flag: "?"})
			continue
		}
		if x != ' ' && x != '!' {
			out.Staged = append(out.Staged, StatusEntry{
				Path:    path,
				OldPath: oldPath,
				Flag:    normalizeStatusFlag(x),
			})
		}
		if y != ' ' && y != '!' {
			out.Working = append(out.Working, StatusEntry{
				Path:    path,
				OldPath: oldPath,
				Flag:    normalizeStatusFlag(y),
			})
		}
	}
	return out
}

type branchInfo struct {
	branch   string
	upstream string
	ahead    int
	behind   int
	gone     bool
	detached bool
}

func parseBranchHeader(h string) (branch, upstream string, ahead, behind int, gone, detached bool) {
	info := parseBranchInfo(h)
	return info.branch, info.upstream, info.ahead, info.behind, info.gone, info.detached
}

func parseBranchInfo(h string) branchInfo {
	h = strings.TrimSpace(h)
	if strings.HasPrefix(h, "No commits yet on ") {
		return branchInfo{branch: strings.TrimSpace(strings.TrimPrefix(h, "No commits yet on "))}
	}
	if strings.HasPrefix(h, "Initial commit on ") {
		return branchInfo{branch: strings.TrimSpace(strings.TrimPrefix(h, "Initial commit on "))}
	}
	if strings.HasPrefix(h, "HEAD ") {
		return branchInfo{branch: "HEAD", detached: true}
	}

	info := branchInfo{}
	if idx := strings.Index(h, "..."); idx != -1 {
		info.branch = strings.TrimSpace(h[:idx])
		rest := strings.TrimSpace(h[idx+3:])
		if bStart := strings.Index(rest, " ["); bStart != -1 && strings.HasSuffix(rest, "]") {
			info.upstream = strings.TrimSpace(rest[:bStart])
			track := strings.TrimSpace(rest[bStart+2 : len(rest)-1])
			for _, part := range strings.Split(track, ",") {
				part = strings.TrimSpace(part)
				switch {
				case part == "gone":
					info.gone = true
				case strings.HasPrefix(part, "ahead "):
					if n, err := strconv.Atoi(strings.TrimSpace(strings.TrimPrefix(part, "ahead "))); err == nil && n > 0 {
						info.ahead = n
					}
				case strings.HasPrefix(part, "behind "):
					if n, err := strconv.Atoi(strings.TrimSpace(strings.TrimPrefix(part, "behind "))); err == nil && n > 0 {
						info.behind = n
					}
				}
			}
		} else {
			info.upstream = rest
		}
		return info
	}

	info.branch = h
	return info
}

func normalizeStatusFlag(b byte) string {
	switch b {
	case 'A':
		return "A"
	case 'D':
		return "D"
	case 'R':
		return "R"
	case 'C':
		return "C"
	case 'U':
		return "U"
	default:
		return "M"
	}
}

// LogEntries returns structured commit entries using NUL/US delimiters so
// commit subjects containing pipes, quotes, or newlines parse reliably.
func (g *Git) LogEntries(ctx context.Context, o LogOptions) ([]CommitEntry, bool, error) {
	limit := o.Limit
	if limit <= 0 {
		limit = 50
	}
	if limit > 200 {
		limit = 200
	}
	args := []string{
		"log", "--no-color",
		"-n", strconv.Itoa(limit),
		"--date=short",
		"--pretty=format:" + structuredLogFormat,
	}
	paths, err := g.paths(o.Path)
	if err != nil {
		return nil, false, err
	}
	if ctx == nil {
		ctx = context.Background()
	}
	logCtx, cancel := context.WithTimeout(ctx, g.timeout)
	defer cancel()
	bin, err := g.prepareRepo(logCtx)
	if err != nil {
		return nil, false, err
	}
	res, err := g.runPrepared(logCtx, bin, args, paths)
	if err != nil {
		if strings.Contains(err.Error(), "does not have any commits yet") {
			return nil, false, nil
		}
		return nil, false, err
	}
	entries := parseCommitEntries(res.Output, o.Body)
	if len(entries) > 0 {
		// Mark commits ahead of the configured upstream. Ignore errors (no upstream / detached HEAD).
		if revRes, revErr := g.runPrepared(logCtx, bin, []string{"rev-list", "-n", strconv.Itoa(limit), "@{u}..HEAD"}, nil); revErr == nil {
			unpushed := make(map[string]bool)
			for _, line := range strings.Split(revRes.Output, "\n") {
				if h := strings.TrimSpace(line); h != "" {
					unpushed[h] = true
				}
			}
			for i := range entries {
				if unpushed[entries[i].Hash] {
					entries[i].Unpushed = true
				}
			}
		}
	}
	return entries, res.Truncated, nil
}

func parseCommitEntries(raw string, includeBody bool) []CommitEntry {
	records := strings.Split(raw, "\x00")
	entries := make([]CommitEntry, 0, len(records))
	for _, rec := range records {
		rec = strings.TrimLeft(rec, "\r\n")
		if rec == "" {
			continue
		}
		parts := strings.Split(rec, "\x1f")
		if len(parts) < 6 {
			continue
		}
		e := CommitEntry{
			Hash:      strings.TrimSpace(parts[0]),
			ShortHash: strings.TrimSpace(parts[1]),
			Date:      strings.TrimSpace(parts[2]),
			ISO:       strings.TrimSpace(parts[3]),
			Author:    parts[4],
			Subject:   parts[5],
		}
		if includeBody && len(parts) >= 7 {
			e.Body = strings.TrimSpace(parts[6])
		}
		entries = append(entries, e)
	}
	return entries
}

// Show returns commit metadata + changed files when relPath is empty, or the
// unified diff for relPath alone when relPath is set. ref is strictly validated
// via validRef before execution.
func (g *Git) Show(ctx context.Context, ref, relPath string) (CommitShow, error) {
	if err := validRef(ref); err != nil {
		return CommitShow{}, err
	}
	base := []string{"show", "--no-ext-diff", "--no-textconv", "--no-color"}

	if strings.TrimSpace(relPath) != "" {
		paths, err := g.paths(relPath)
		if err != nil {
			return CommitShow{}, err
		}
		args := append(append([]string{}, base...), "--format=", ref)
		res, err := g.run(ctx, args, paths)
		if err != nil {
			return CommitShow{}, err
		}
		return CommitShow{Diff: res.Output, Truncated: res.Truncated}, nil
	}

	paths, err := g.paths("")
	if err != nil {
		return CommitShow{}, err
	}
	if ctx == nil {
		ctx = context.Background()
	}
	showCtx, cancel := context.WithTimeout(ctx, g.timeout)
	defer cancel()
	bin, err := g.prepareRepo(showCtx)
	if err != nil {
		return CommitShow{}, err
	}

	metaArgs := append(append([]string{}, base...), "--no-patch", "--date=short", "--pretty=format:"+structuredLogFormat, ref)
	metaRes, err := g.runPrepared(showCtx, bin, metaArgs, nil)
	if err != nil {
		return CommitShow{}, err
	}
	entries := parseCommitEntries(metaRes.Output, true)
	var commit CommitEntry
	if len(entries) > 0 {
		commit = entries[0]
	}

	nsArgs := append(append([]string{}, base...), "--first-parent", "--name-status", "-z", "--format=", ref)
	nsRes, err := g.runPrepared(showCtx, bin, nsArgs, paths)
	if err != nil {
		return CommitShow{}, err
	}

	numArgs := append(append([]string{}, base...), "--first-parent", "--numstat", "-z", "--format=", ref)
	numRes, err := g.runPrepared(showCtx, bin, numArgs, paths)
	if err != nil {
		return CommitShow{}, err
	}

	files := mergeCommitFiles(nsRes.Output, numRes.Output)
	return CommitShow{
		Commit:    commit,
		Files:     files,
		Truncated: metaRes.Truncated || nsRes.Truncated || numRes.Truncated,
	}, nil
}

func mergeCommitFiles(nameStatus, numstat string) []CommitFile {
	files := make([]CommitFile, 0)
	byPath := make(map[string]int)

	nsTokens := strings.Split(nameStatus, "\x00")
	for i := 0; i < len(nsTokens); {
		status := strings.TrimLeft(nsTokens[i], "\r\n")
		i++
		if status == "" {
			continue
		}
		flag := normalizeStatusFlag(status[0])
		f := CommitFile{Flag: flag}
		if status[0] == 'R' || status[0] == 'C' {
			if i+1 >= len(nsTokens) {
				break
			}
			f.OldPath = nsTokens[i]
			f.Path = nsTokens[i+1]
			i += 2
		} else {
			if i >= len(nsTokens) {
				break
			}
			f.Path = nsTokens[i]
			i++
		}
		if f.Path == "" {
			continue
		}
		byPath[f.Path] = len(files)
		files = append(files, f)
	}

	numTokens := strings.Split(numstat, "\x00")
	for i := 0; i < len(numTokens); {
		rec := strings.TrimLeft(numTokens[i], "\r\n")
		i++
		if rec == "" {
			continue
		}
		parts := strings.SplitN(rec, "\t", 3)
		if len(parts) < 3 {
			continue
		}
		addStr, remStr, p := parts[0], parts[1], parts[2]
		if p == "" {
			if i+1 >= len(numTokens) {
				break
			}
			// Rename/copy entry in -z numstat: "add\trem\t\0old\0new\0".
			p = numTokens[i+1]
			i += 2
		}
		idx, ok := byPath[p]
		if !ok {
			continue
		}
		if addStr == "-" || remStr == "-" {
			files[idx].Binary = true
			continue
		}
		if n, err := strconv.Atoi(addStr); err == nil {
			files[idx].Added = n
		}
		if n, err := strconv.Atoi(remStr); err == nil {
			files[idx].Removed = n
		}
	}

	return files
}
