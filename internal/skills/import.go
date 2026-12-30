package skills

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"time"

	"ngodingmcp/internal/fetch"
)

const (
	maxArchiveBytes  = 32 << 20 // 32 MiB compressed download cap
	maxExtractBytes  = 64 << 20 // 64 MiB uncompressed total cap
	maxExtractFiles  = 500
	maxZipEntries    = 20000 // cap central-directory entries before building map
	importTimeout    = 30 * time.Second
	defaultGitHubRef = "HEAD"
)

var (
	ErrInvalidURL    = errors.New("invalid GitHub URL")
	ErrNoSkillFound  = errors.New("no SKILL.md found in repository")
	ErrArchiveTooBig = errors.New("archive exceeds size limit")
)

// ImportOptions configures importing one or more skills from a public GitHub repo.
type ImportOptions struct {
	URL  string
	Name string // optional override for target skill directory name
	Path string // optional subfolder inside repo containing SKILL.md
	Ref  string // optional branch/tag override (defaults to URL ref or HEAD)
}

// ImportResult summarizes one imported skill directory.
type ImportResult struct {
	Name  string `json:"name"`
	Files int    `json:"files"`
	Bytes int64  `json:"bytes"`
}

type githubTarget struct {
	Owner   string
	Repo    string
	Ref     string
	Subpath string
}

// ParseGitHubURL parses a public GitHub repository, tree, or blob SKILL.md URL.
func ParseGitHubURL(rawURL string) (githubTarget, error) {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return githubTarget{}, ErrInvalidURL
	}
	if !strings.EqualFold(u.Scheme, "https") {
		return githubTarget{}, fmt.Errorf("%w: only https is allowed", ErrInvalidURL)
	}
	if !strings.EqualFold(u.Hostname(), "github.com") || u.Port() != "" || u.User != nil {
		return githubTarget{}, fmt.Errorf("%w: only github.com is allowed", ErrInvalidURL)
	}
	trimmed := strings.Trim(u.Path, "/")
	if trimmed == "" {
		return githubTarget{}, ErrInvalidURL
	}
	parts := strings.Split(trimmed, "/")
	if len(parts) < 2 {
		return githubTarget{}, ErrInvalidURL
	}
	owner := parts[0]
	repo := strings.TrimSuffix(parts[1], ".git")
	if !isSafeSegment(owner) || !isSafeSegment(repo) {
		return githubTarget{}, ErrInvalidURL
	}

	target := githubTarget{
		Owner: owner,
		Repo:  repo,
		Ref:   defaultGitHubRef,
	}
	if len(parts) >= 4 && (parts[2] == "tree" || parts[2] == "blob") {
		ref := parts[3]
		if !isSafeSegment(ref) {
			return githubTarget{}, ErrInvalidURL
		}
		target.Ref = ref
		if len(parts) > 4 {
			sub := path.Clean(strings.Join(parts[4:], "/"))
			if parts[2] == "blob" && strings.EqualFold(path.Base(sub), "SKILL.md") {
				sub = path.Dir(sub)
			}
			if sub == "." {
				sub = ""
			}
			if sub != "" && !isSafeRelPath(sub) {
				return githubTarget{}, ErrInvalidURL
			}
			target.Subpath = sub
		}
	} else if len(parts) > 2 {
		return githubTarget{}, fmt.Errorf("%w: unsupported GitHub path", ErrInvalidURL)
	}
	return target, nil
}

// ImportFromGitHub downloads a public GitHub archive zip and installs discovered skill(s) into root.
func ImportFromGitHub(ctx context.Context, root string, opts ImportOptions) ([]ImportResult, error) {
	target, err := ParseGitHubURL(opts.URL)
	if err != nil {
		return nil, err
	}
	if r := strings.TrimSpace(opts.Ref); r != "" {
		if !isSafeSegment(r) {
			return nil, ErrInvalidSkill
		}
		target.Ref = r
	}
	if p := strings.Trim(strings.TrimSpace(opts.Path), "/"); p != "" {
		cleaned := path.Clean(p)
		if !isSafeRelPath(cleaned) {
			return nil, ErrInvalidSkill
		}
		target.Subpath = cleaned
	}
	if n := strings.TrimSpace(opts.Name); n != "" && !isSafeSegment(n) {
		return nil, ErrInvalidSkill
	}

	archiveURL := fmt.Sprintf("https://github.com/%s/%s/archive/%s.zip",
		url.PathEscape(target.Owner),
		url.PathEscape(target.Repo),
		url.PathEscape(target.Ref),
	)
	dialer := &net.Dialer{
		Timeout: 15 * time.Second,
		Control: func(_, address string, _ syscall.RawConn) error {
			host, _, err := net.SplitHostPort(address)
			if err != nil {
				return fmt.Errorf("disallowed address %q", address)
			}
			addr, err := netip.ParseAddr(host)
			if err != nil {
				return fmt.Errorf("disallowed address %q", host)
			}
			addr = addr.Unmap()
			if !fetch.IsPublicIP(addr) {
				return fmt.Errorf("disallowed non-public IP %s", addr)
			}
			return nil
		},
	}
	transport := &http.Transport{
		Proxy:                 nil,
		DialContext:           dialer.DialContext,
		ForceAttemptHTTP2:     true,
		TLSHandshakeTimeout:   15 * time.Second,
		ResponseHeaderTimeout: 30 * time.Second,
	}
	defer transport.CloseIdleConnections()
	client := &http.Client{
		Timeout:   importTimeout,
		Transport: transport,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 5 {
				return errors.New("too many redirects")
			}
			h := strings.ToLower(req.URL.Hostname())
			if !strings.EqualFold(req.URL.Scheme, "https") || req.URL.Port() != "" || req.URL.User != nil || (h != "github.com" && h != "codeload.github.com") {
				return errors.New("disallowed redirect host")
			}
			return nil
		},
	}
	data, err := downloadArchive(ctx, client, archiveURL)
	if err != nil {
		return nil, err
	}
	return ExtractSkillsFromZip(root, data, target.Repo, target.Subpath, strings.TrimSpace(opts.Name))
}

func downloadArchive(ctx context.Context, client *http.Client, archiveURL string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, archiveURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "ngodingmcp")
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("download failed: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("GitHub returned HTTP %d", resp.StatusCode)
	}
	limited := io.LimitReader(resp.Body, maxArchiveBytes+1)
	data, err := io.ReadAll(limited)
	if err != nil {
		return nil, fmt.Errorf("read archive failed: %w", err)
	}
	if int64(len(data)) > maxArchiveBytes {
		return nil, ErrArchiveTooBig
	}
	return data, nil
}

type zipSkillFile struct {
	relPath string
	file    *zip.File
}

// ExtractSkillsFromZip discovers and installs skill directories from a GitHub zip archive into root.
func ExtractSkillsFromZip(root string, archive []byte, repoName, subpath, nameOverride string) ([]ImportResult, error) {
	if strings.TrimSpace(root) == "" {
		return nil, ErrInvalidSkill
	}
	zr, err := zip.NewReader(bytes.NewReader(archive), int64(len(archive)))
	if err != nil {
		return nil, fmt.Errorf("invalid zip archive: %w", err)
	}
	if len(zr.File) > maxZipEntries {
		return nil, fmt.Errorf("%w: archive contains %d entries (max %d)", ErrArchiveTooBig, len(zr.File), maxZipEntries)
	}

	// Collect regular files stripped of the GitHub top-level wrapper directory.
	files := make(map[string]*zip.File, len(zr.File))
	seenDirs := make(map[string]bool)
	var skillMDDirs []string
	for _, f := range zr.File {
		if f.FileInfo().IsDir() || f.Mode()&os.ModeSymlink != 0 {
			continue
		}
		clean := path.Clean(strings.ReplaceAll(f.Name, "\\", "/"))
		if clean == "." || clean == "" || strings.HasPrefix(clean, "/") || strings.HasPrefix(clean, "..") {
			continue
		}
		_, rest, ok := strings.Cut(clean, "/")
		if !ok || rest == "" || !isSafeRelPath(rest) {
			continue
		}
		files[rest] = f
		if strings.EqualFold(path.Base(rest), "SKILL.md") {
			dir := path.Dir(rest)
			if dir == "." {
				dir = ""
			}
			if !seenDirs[dir] {
				seenDirs[dir] = true
				skillMDDirs = append(skillMDDirs, dir)
			}
		}
	}

	// Determine which skill directories to extract.
	var selected []string
	if subpath != "" {
		subClean := path.Clean(subpath)
		if !isSafeRelPath(subClean) {
			return nil, ErrInvalidSkill
		}
		if !seenDirs[subClean] {
			return nil, fmt.Errorf("%w at %q", ErrNoSkillFound, subClean)
		}
		selected = []string{subClean}
	} else {
		// Filter out hidden directories (e.g. .well-known, .github).
		var candidates []string
		for _, d := range skillMDDirs {
			if d != "" && hasHiddenSegment(d) {
				continue
			}
			candidates = append(candidates, d)
		}
		if len(candidates) == 0 {
			return nil, ErrNoSkillFound
		}
		sort.Slice(candidates, func(i, j int) bool {
			di := depth(candidates[i])
			dj := depth(candidates[j])
			if di != dj {
				return di < dj
			}
			return candidates[i] < candidates[j]
		})
		// If root SKILL.md exists, import the root as a single skill.
		if candidates[0] == "" {
			selected = []string{""}
		} else {
			// Prefer shallowest skill directory level.
			minDepth := depth(candidates[0])
			for _, c := range candidates {
				if depth(c) == minDepth {
					selected = append(selected, c)
				}
			}
		}
	}

	if nameOverride != "" && len(selected) > 1 {
		return nil, fmt.Errorf("multiple skills found (%s); specify path when using name override", strings.Join(selected, ", "))
	}

	// Check for duplicate skill names before extracting anything, and stage
	// directly to disk under root so large archives don't double-buffer in RAM.
	// Index files by every ancestor directory once so matching selected skills
	// is O(files * depth) instead of O(selected * files).
	byDir := make(map[string][]zipSkillFile)
	for rel, zf := range files {
		if !hasHiddenSegment(rel) {
			byDir[""] = append(byDir[""], zipSkillFile{relPath: rel, file: zf})
		}
		dir := path.Dir(rel)
		for dir != "." && dir != "" {
			prefix := dir + "/"
			if strings.HasPrefix(rel, prefix) {
				inner := strings.TrimPrefix(rel, prefix)
				if inner != "" && isSafeRelPath(inner) {
					byDir[dir] = append(byDir[dir], zipSkillFile{relPath: inner, file: zf})
				}
			}
			next := path.Dir(dir)
			if next == dir {
				break
			}
			dir = next
		}
	}

	type plannedSkill struct {
		name  string
		group []zipSkillFile
	}
	seenNames := make(map[string]string, len(selected))
	planned := make([]plannedSkill, 0, len(selected))
	for _, dir := range selected {
		skillName := nameOverride
		if skillName == "" {
			if dir == "" {
				skillName = repoName
			} else {
				skillName = path.Base(dir)
			}
		}
		if !isSafeSegment(skillName) {
			return nil, ErrInvalidSkill
		}
		if prevDir, dup := seenNames[skillName]; dup {
			return nil, fmt.Errorf("%w: duplicate skill name %q from %q and %q; specify path to import one", ErrInvalidSkill, skillName, prevDir, dir)
		}
		seenNames[skillName] = dir

		group := byDir[dir]
		sort.Slice(group, func(i, j int) bool {
			return group[i].relPath < group[j].relPath
		})
		planned = append(planned, plannedSkill{name: skillName, group: group})
	}

	if err := os.MkdirAll(root, 0o755); err != nil {
		return nil, err
	}
	stageDir, err := os.MkdirTemp(root, ".import-stage-*")
	if err != nil {
		return nil, err
	}
	keepStage := false
	defer func() {
		if !keepStage {
			_ = os.RemoveAll(stageDir)
		}
	}()

	var totalBytes int64
	totalFiles := 0
	results := make([]ImportResult, 0, len(planned))
	for i, sk := range planned {
		staged := filepath.Join(stageDir, fmt.Sprintf("skill-%d", i))
		if err := os.Mkdir(staged, 0o755); err != nil {
			return nil, err
		}
		var skillBytes int64
		for _, item := range sk.group {
			totalFiles++
			if totalFiles > maxExtractFiles {
				return nil, fmt.Errorf("%w: too many files", ErrArchiveTooBig)
			}
			remaining := maxExtractBytes - totalBytes
			if remaining < 0 {
				return nil, ErrArchiveTooBig
			}
			dest := filepath.Join(staged, filepath.FromSlash(item.relPath))
			if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
				return nil, err
			}
			rc, err := item.file.Open()
			if err != nil {
				return nil, err
			}
			f, err := os.OpenFile(dest, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o644)
			if err != nil {
				_ = rc.Close()
				return nil, err
			}
			n, copyErr := io.Copy(f, io.LimitReader(rc, remaining+1))
			closeErr := f.Close()
			_ = rc.Close()
			if copyErr != nil {
				return nil, copyErr
			}
			if closeErr != nil {
				return nil, closeErr
			}
			if n > remaining {
				return nil, ErrArchiveTooBig
			}
			skillBytes += n
			totalBytes += n
		}
		results = append(results, ImportResult{
			Name:  sk.name,
			Files: len(sk.group),
			Bytes: skillBytes,
		})
	}

	type swapAction struct {
		target string
		backup string
		hadOld bool
	}
	var actions []swapAction
	rollback := func(baseErr error) error {
		var errs []error
		for i := len(actions) - 1; i >= 0; i-- {
			a := actions[i]
			if err := os.RemoveAll(a.target); err != nil {
				errs = append(errs, fmt.Errorf("remove %s: %w", a.target, err))
				continue
			}
			if a.hadOld {
				if err := os.Rename(a.backup, a.target); err != nil {
					errs = append(errs, fmt.Errorf("restore %s: %w", a.target, err))
				}
			}
		}
		if len(errs) > 0 {
			keepStage = true
			return fmt.Errorf("%w (rollback incomplete; backup kept at %s: %w)", baseErr, stageDir, errors.Join(errs...))
		}
		return baseErr
	}

	for i, sk := range planned {
		staged := filepath.Join(stageDir, fmt.Sprintf("skill-%d", i))
		target := filepath.Join(root, sk.name)
		hadOld := false
		if info, err := os.Lstat(target); err == nil {
			if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
				return nil, rollback(ErrInvalidSkill)
			}
			hadOld = true
		} else if !errors.Is(err, os.ErrNotExist) {
			return nil, rollback(err)
		}
		backup := filepath.Join(stageDir, fmt.Sprintf("backup-%d", i))
		if hadOld {
			if err := os.Rename(target, backup); err != nil {
				return nil, rollback(err)
			}
		}
		if err := os.Rename(staged, target); err != nil {
			if hadOld {
				if rerr := os.Rename(backup, target); rerr != nil {
					keepStage = true
					return nil, rollback(fmt.Errorf("%w (restore %s failed; backup kept at %s: %v)", err, target, stageDir, rerr))
				}
			}
			return nil, rollback(err)
		}
		actions = append(actions, swapAction{target: target, backup: backup, hadOld: hadOld})
	}
	return results, nil
}

func isSafeRelPath(p string) bool {
	if p == "" || p == "." || p == ".." || strings.HasPrefix(p, "/") || strings.Contains(p, "\\") {
		return false
	}
	for _, seg := range strings.Split(p, "/") {
		if !isSafeSegment(seg) {
			return false
		}
	}
	return true
}

func hasHiddenSegment(p string) bool {
	for _, seg := range strings.Split(p, "/") {
		if strings.HasPrefix(seg, ".") {
			return true
		}
	}
	return false
}

func depth(dir string) int {
	if dir == "" {
		return 0
	}
	return strings.Count(dir, "/") + 1
}
