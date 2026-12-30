package handoff

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"ngodingmcp/internal/changehistory"
	"ngodingmcp/internal/gitread"
	"ngodingmcp/internal/procman"
)

const (
	MaxDirtyFiles      = 15
	MaxRecentLog       = 5
	MaxLogSubjectRunes = 120
	MaxHistory         = 8
	MaxProcesses       = 10
	MaxExitedProcesses = 5
	MaxElsewhere       = 3
	FactsTimeout       = 2500 * time.Millisecond
)

// NamedWorkspace identifies another saved or discovered workspace for elsewhere checks.
type NamedWorkspace struct {
	Name          string
	CanonicalRoot string
}

// FactsRequest supplies read-only sources for a single pickup snapshot.
type FactsRequest struct {
	CanonicalRoot   string
	Store           *Store
	Git             *gitread.Git
	ListHistory     func(limit int) ([]changehistory.Change, error)
	Processes       []procman.Info
	OtherWorkspaces []NamedWorkspace
	ActiveNoteTime  time.Time
	Timeout         time.Duration
}

// FactsResult holds gathered live facts and staleness inputs.
type FactsResult struct {
	IsRepo            bool
	Branch            string
	Head              string
	Fingerprint       string
	GitUnverified     bool
	DirtyFiles        []string
	DirtyTruncated    bool
	RecentLog         []string
	History           []string
	LatestHistoryTime time.Time
	LastActivityTime  time.Time
	Processes         []string
	Elsewhere         []string
	Unavailable       []string
}

// BaselineResult holds git baseline state captured when saving a handoff note.
// Unverified distinguishes failed/truncated git reads in a real repo from
// non-git workspaces (IsRepo=false, Unverified=false) and unborn branches
// (IsRepo=true, Head="", Unverified=false).
type BaselineResult struct {
	Branch      string
	Head        string
	Fingerprint string
	IsRepo      bool
	Unverified  bool
}

// CaptureGitBaseline gathers git baseline state with explicit unverified signaling.
func CaptureGitBaseline(ctx context.Context, root string, g *gitread.Git) BaselineResult {
	if g == nil {
		return BaselineResult{}
	}
	if ctx == nil {
		ctx = context.Background()
	}
	ctx, cancel := context.WithTimeout(ctx, FactsTimeout)
	defer cancel()

	sum, err := g.StatusSummary(ctx)
	if err != nil {
		if isNonGitError(err) {
			return BaselineResult{}
		}
		return BaselineResult{IsRepo: true, Unverified: true}
	}
	if !sum.IsRepo {
		return BaselineResult{}
	}

	res := BaselineResult{
		IsRepo: true,
		Branch: sum.Branch,
	}
	if sum.Truncated {
		res.Unverified = true
	} else {
		res.Fingerprint = ComputeFingerprint(root, sum)
	}
	entries, _, logErr := g.LogEntries(ctx, gitread.LogOptions{Limit: 1})
	if logErr != nil {
		if !isNonGitError(logErr) {
			res.Unverified = true
		}
	} else if len(entries) > 0 {
		res.Head = entries[0].Hash
	}
	return res
}

// GitBaseline returns the current branch, HEAD commit hash, and dirty-file
// fingerprint for a repository. On non-git workspaces or failed/truncated git
// reads ok is false. On unborn branches head is "" while branch and fingerprint
// are populated.
func GitBaseline(ctx context.Context, root string, g *gitread.Git) (branch, head, fingerprint string, ok bool) {
	res := CaptureGitBaseline(ctx, root, g)
	if !res.IsRepo || res.Unverified {
		return "", "", "", false
	}
	return res.Branch, res.Head, res.Fingerprint, true
}

// ComputeFingerprint returns the SHA-256 hex digest over sorted dirty entries
// across staged (S) and working (W) buckets using size and mtime_ns. Deleted
// files use sentinel size=-1, mtime=0.
func ComputeFingerprint(root string, sum gitread.StatusSummary) string {
	type item struct {
		bucket  string
		flag    string
		path    string
		oldPath string
	}
	items := make([]item, 0, len(sum.Staged)+len(sum.Working))
	for _, e := range sum.Staged {
		items = append(items, item{bucket: "S", flag: e.Flag, path: e.Path, oldPath: e.OldPath})
	}
	for _, e := range sum.Working {
		items = append(items, item{bucket: "W", flag: e.Flag, path: e.Path, oldPath: e.OldPath})
	}
	sort.Slice(items, func(i, j int) bool {
		if items[i].bucket != items[j].bucket {
			return items[i].bucket < items[j].bucket
		}
		if items[i].flag != items[j].flag {
			return items[i].flag < items[j].flag
		}
		if items[i].path != items[j].path {
			return items[i].path < items[j].path
		}
		return items[i].oldPath < items[j].oldPath
	})

	h := sha256.New()
	for _, it := range items {
		size := int64(-1)
		mtime := int64(0)
		if it.flag != "D" && root != "" {
			full := filepath.Join(root, filepath.FromSlash(it.path))
			if st, err := os.Lstat(full); err == nil {
				size = st.Size()
				mtime = st.ModTime().UnixNano()
			}
		}
		fmt.Fprintf(h, "%s\x00%s\x00%s\x00%s\x00%d\x00%d\n", it.bucket, it.flag, it.path, it.oldPath, size, mtime)
	}
	return hex.EncodeToString(h.Sum(nil))
}

// GatherFacts collects git, changehistory, process, and elsewhere hints in
// parallel under a single shared deadline. Failures degrade per component.
func GatherFacts(ctx context.Context, req FactsRequest) FactsResult {
	timeout := req.Timeout
	if timeout <= 0 {
		timeout = FactsTimeout
	}
	if ctx == nil {
		ctx = context.Background()
	}
	gCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	var (
		mu          sync.Mutex
		out         FactsResult
		wg          sync.WaitGroup
		unavailable []string
	)
	addUnavailable := func(name string) {
		mu.Lock()
		unavailable = append(unavailable, name)
		mu.Unlock()
	}

	if req.Git != nil {
		wg.Add(1)
		go func() {
			defer wg.Done()
			sum, err := req.Git.StatusSummary(gCtx)
			if err != nil {
				if isNonGitError(err) {
					return
				}
				mu.Lock()
				out.GitUnverified = true
				mu.Unlock()
				addUnavailable("git")
				return
			}
			if !sum.IsRepo {
				return
			}

			dirty, truncated := formatDirtyFiles(sum, MaxDirtyFiles)
			fp := ""
			unverified := sum.Truncated
			if !unverified {
				fp = ComputeFingerprint(req.CanonicalRoot, sum)
			}

			var head string
			var recentLog []string
			entries, _, logErr := req.Git.LogEntries(gCtx, gitread.LogOptions{Limit: MaxRecentLog})
			if logErr != nil {
				if !isNonGitError(logErr) {
					unverified = true
					addUnavailable("git_log")
				}
			} else if len(entries) > 0 {
				head = entries[0].Hash
				recentLog = make([]string, 0, len(entries))
				for _, e := range entries {
					subj := TruncateRunes(strings.TrimSpace(e.Subject), MaxLogSubjectRunes)
					recentLog = append(recentLog, fmt.Sprintf("%s %s", e.ShortHash, subj))
				}
			}

			mu.Lock()
			out.IsRepo = true
			out.Branch = sum.Branch
			out.Head = head
			out.Fingerprint = fp
			out.GitUnverified = unverified
			out.DirtyFiles = dirty
			out.DirtyTruncated = truncated
			out.RecentLog = recentLog
			mu.Unlock()
		}()
	}

	if req.ListHistory != nil {
		wg.Add(1)
		go func() {
			defer wg.Done()
			changes, err := req.ListHistory(MaxHistory)
			if err != nil {
				addUnavailable("history")
				return
			}
			if len(changes) == 0 {
				return
			}
			var latest time.Time
			lines := make([]string, 0, min(len(changes), MaxHistory))
			for _, c := range changes {
				if c.Time.After(latest) {
					latest = c.Time
				}
				if len(lines) < MaxHistory {
					ts := c.Time.UTC().Format("15:04:05Z")
					lines = append(lines, fmt.Sprintf("%s %s %s", ts, c.Op, c.Path))
				}
			}
			mu.Lock()
			out.History = lines
			out.LatestHistoryTime = latest
			mu.Unlock()
		}()
	}

	if len(req.Processes) > 0 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			procs := filterProcesses(req.Processes, req.CanonicalRoot)
			if len(procs) > 0 {
				mu.Lock()
				out.Processes = procs
				mu.Unlock()
			}
		}()
	}

	if req.Store != nil && len(req.OtherWorkspaces) > 0 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			elsewhere := findElsewhere(req.Store, req.CanonicalRoot, req.OtherWorkspaces, req.ActiveNoteTime)
			if len(elsewhere) > 0 {
				mu.Lock()
				out.Elsewhere = elsewhere
				mu.Unlock()
			}
		}()
	}

	wg.Wait()
	if len(unavailable) > 0 {
		sort.Strings(unavailable)
		out.Unavailable = unavailable
	}
	return out
}

// DetectStale checks all §4.5 staleness conditions against gathered facts.
func DetectStale(note *HandoffNote, facts FactsResult, now time.Time) (bool, []string) {
	if note == nil {
		return false, nil
	}
	var reasons []string
	if facts.IsRepo {
		if note.BaseBranch != "" && facts.Branch != "" && facts.Branch != note.BaseBranch {
			reasons = append(reasons, "branch_changed")
		}
		if !(note.BaselineUnverified && note.BaseCommit == "") && facts.Head != note.BaseCommit {
			reasons = append(reasons, "head_changed")
		}
		if !facts.GitUnverified && note.Fingerprint != "" && facts.Fingerprint != note.Fingerprint {
			reasons = append(reasons, "files_changed")
		}
		if !facts.LastActivityTime.IsZero() && facts.LastActivityTime.After(note.UpdatedAt) {
			reasons = append(reasons, "activity_newer")
		}
	} else if !facts.LatestHistoryTime.IsZero() && facts.LatestHistoryTime.After(note.UpdatedAt) {
		reasons = append(reasons, "history_newer")
	}
	if now.Sub(note.UpdatedAt) > ExpiryAge {
		reasons = append(reasons, "expired")
	}
	if facts.GitUnverified || note.BaselineUnverified {
		reasons = append(reasons, "unverified")
	}
	return len(reasons) > 0, reasons
}

func isNonGitError(err error) bool {
	if errors.Is(err, gitread.ErrNotRepo) || errors.Is(err, gitread.ErrNoGit) {
		return true
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "not a git repository") ||
		strings.Contains(msg, "refusing to run git") ||
		strings.Contains(msg, "unsafe git config") ||
		strings.Contains(msg, "does not have any commits yet")
}

func formatDirtyFiles(sum gitread.StatusSummary, max int) ([]string, bool) {
	total := len(sum.Staged) + len(sum.Working)
	if total == 0 {
		return nil, false
	}
	out := make([]string, 0, min(total, max))
	appendEntry := func(bucket string, e gitread.StatusEntry) {
		if len(out) >= max {
			return
		}
		out = append(out, fmt.Sprintf("%s %s %s", bucket, e.Flag, e.Path))
	}
	for _, e := range sum.Staged {
		appendEntry("S", e)
	}
	for _, e := range sum.Working {
		appendEntry("W", e)
	}
	return out, total > max
}

func filterProcesses(procs []procman.Info, canonicalRoot string) []string {
	var running, exited []procman.Info
	for _, p := range procs {
		if !procInRoot(p.Dir, canonicalRoot) {
			continue
		}
		if p.Running {
			running = append(running, p)
		} else {
			exited = append(exited, p)
		}
	}
	if len(exited) > MaxExitedProcesses {
		sort.Slice(exited, func(i, j int) bool {
			return exited[i].EndedAt.After(exited[j].EndedAt)
		})
		exited = exited[:MaxExitedProcesses]
	}

	out := make([]string, 0, min(len(running)+len(exited), MaxProcesses))
	for _, p := range running {
		if len(out) >= MaxProcesses {
			break
		}
		out = append(out, fmt.Sprintf("%s (running)", p.Name))
	}
	for _, p := range exited {
		if len(out) >= MaxProcesses {
			break
		}
		out = append(out, fmt.Sprintf("%s (exit %d)", p.Name, p.ExitCode))
	}
	return out
}

func procInRoot(dir, canonicalRoot string) bool {
	if dir == "" || canonicalRoot == "" {
		return true
	}
	cleanDir := filepath.Clean(dir)
	if resolved, err := filepath.EvalSymlinks(cleanDir); err == nil {
		cleanDir = resolved
	}
	cleanRoot := filepath.Clean(canonicalRoot)
	return cleanDir == cleanRoot || strings.HasPrefix(cleanDir, cleanRoot+string(filepath.Separator))
}

func findElsewhere(store *Store, currentRoot string, others []NamedWorkspace, activeNoteTime time.Time) []string {
	type hit struct {
		name      string
		status    string
		updatedAt time.Time
	}
	var hits []hit
	seen := map[string]bool{currentRoot: true}
	for _, ws := range others {
		if ws.CanonicalRoot == "" || seen[ws.CanonicalRoot] {
			continue
		}
		seen[ws.CanonicalRoot] = true
		sf, exists, err := store.Load(ws.CanonicalRoot)
		if err != nil || !exists {
			continue
		}
		note, _ := SelectActiveNote(sf.Notes)
		if note == nil || note.Status == StatusDone {
			continue
		}
		if !activeNoteTime.IsZero() && !note.UpdatedAt.After(activeNoteTime) {
			continue
		}
		hits = append(hits, hit{
			name:      ws.Name,
			status:    note.Status,
			updatedAt: note.UpdatedAt.UTC(),
		})
	}
	sort.Slice(hits, func(i, j int) bool {
		return hits[i].updatedAt.After(hits[j].updatedAt)
	})
	if len(hits) > MaxElsewhere {
		hits = hits[:MaxElsewhere]
	}
	out := make([]string, 0, len(hits))
	for _, h := range hits {
		out = append(out, fmt.Sprintf("%s [%s] %s", h.name, h.status, h.updatedAt.Format(time.RFC3339)))
	}
	return out
}
