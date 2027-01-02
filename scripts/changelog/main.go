package main

import (
	"bytes"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	defaultRepo     = "neflalabs/ngodingmcp"
	defaultMaxBytes = 30000
	defaultSince    = "v2027.01.0"
)

var (
	calverRe     = regexp.MustCompile(`^v(20\d{2})\.(\d{2})\.(\d+)$`)
	convCommitRe = regexp.MustCompile(`^([a-zA-Z]+)(?:\(([^)]+)\))?(!)?:\s*(.+)$`)
)

type calver struct {
	raw   string
	year  int
	month int
	patch int
}

func parseCalVer(tag string) (calver, bool) {
	m := calverRe.FindStringSubmatch(strings.TrimSpace(tag))
	if m == nil {
		return calver{}, false
	}
	y, _ := strconv.Atoi(m[1])
	mo, _ := strconv.Atoi(m[2])
	p, _ := strconv.Atoi(m[3])
	return calver{raw: strings.TrimSpace(tag), year: y, month: mo, patch: p}, true
}

func compareCalVer(a, b calver) int {
	if a.year != b.year {
		if a.year < b.year {
			return -1
		}
		return 1
	}
	if a.month != b.month {
		if a.month < b.month {
			return -1
		}
		return 1
	}
	if a.patch != b.patch {
		if a.patch < b.patch {
			return -1
		}
		return 1
	}
	return 0
}

type commit struct {
	hash    string
	subject string
	body    string
}

type parsedCommit struct {
	hash     string
	section  string
	scope    string
	subject  string
	breaking bool
}

type lineItem struct {
	text     string
	isBullet bool
}

var sectionOrder = []string{
	"Breaking Changes",
	"Security",
	"Added",
	"Fixed",
	"Performance",
	"Changed",
	"Documentation",
}

func classifyCommit(c commit) (parsedCommit, bool) {
	subject := strings.TrimSpace(c.subject)
	if subject == "" {
		return parsedCommit{}, false
	}
	m := convCommitRe.FindStringSubmatch(subject)
	if m == nil {
		return parsedCommit{}, false
	}
	typ := strings.ToLower(m[1])
	rawScope := strings.TrimSpace(m[2])
	bang := m[3] == "!"
	desc := strings.TrimSpace(m[4])
	breaking := bang || strings.Contains(c.body, "BREAKING CHANGE:") || strings.Contains(c.body, "BREAKING-CHANGE:")

	scopes := splitScopes(rawScope)
	scopeLabel := strings.Join(scopes, ", ")

	var sec string
	switch {
	case breaking:
		sec = "Breaking Changes"
	case typ == "fix" && hasAnyScope(scopes, "security", "oauth"):
		sec = "Security"
	case typ == "feat":
		sec = "Added"
	case typ == "fix":
		sec = "Fixed"
	case typ == "perf":
		sec = "Performance"
	case typ == "refactor":
		sec = "Changed"
	case typ == "docs":
		sec = "Documentation"
	default:
		return parsedCommit{}, false
	}

	return parsedCommit{
		hash:     c.hash,
		section:  sec,
		scope:    scopeLabel,
		subject:  desc,
		breaking: breaking,
	}, true
}

func splitScopes(raw string) []string {
	if raw == "" {
		return nil
	}
	parts := strings.Split(raw, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		s := strings.TrimSpace(p)
		if s != "" {
			out = append(out, s)
		}
	}
	return out
}

func hasAnyScope(scopes []string, targets ...string) bool {
	for _, s := range scopes {
		ls := strings.ToLower(s)
		for _, t := range targets {
			if ls == t {
				return true
			}
		}
	}
	return false
}

func formatBullet(pc parsedCommit) string {
	if pc.scope != "" {
		return fmt.Sprintf("- **%s**: %s (`%s`)", pc.scope, pc.subject, pc.hash)
	}
	return fmt.Sprintf("- %s (`%s`)", pc.subject, pc.hash)
}

func renderReleaseSection(version, dateStr, prevTag, repo string, commits []commit, maxBytes int) string {
	grouped := make(map[string][]string)
	for _, c := range commits {
		pc, ok := classifyCommit(c)
		if !ok {
			continue
		}
		grouped[pc.section] = append(grouped[pc.section], formatBullet(pc))
	}

	header := fmt.Sprintf("## %s — %s\n", version, dateStr)
	var footer string
	if prevTag != "" && repo != "" {
		footer = fmt.Sprintf("\n**Full Changelog**: [%s...%s](https://github.com/%s/compare/%s...%s)\n", prevTag, version, repo, prevTag, version)
	} else if repo != "" {
		footer = fmt.Sprintf("\n**Release**: [%s](https://github.com/%s/releases/tag/%s)\n", version, repo, version)
	}

	var bodyLines []lineItem
	totalBullets := 0
	for _, sec := range sectionOrder {
		items := grouped[sec]
		if len(items) == 0 {
			continue
		}
		bodyLines = append(bodyLines, lineItem{text: fmt.Sprintf("\n### %s\n", sec)})
		for _, b := range items {
			bodyLines = append(bodyLines, lineItem{text: b + "\n", isBullet: true})
			totalBullets++
		}
	}

	if totalBullets == 0 {
		return header + "\n- Maintenance release (see compare link below).\n" + footer
	}

	full := buildSection(header, bodyLines, footer, 0)
	if maxBytes <= 0 || len(full) <= maxBytes {
		return full
	}

	// Reserve space for footer and a truncation notice line.
	noteReserve := 90
	budget := maxBytes - len(header) - len(footer) - noteReserve
	if budget < 0 {
		budget = 0
	}

	var kept []lineItem
	used := 0
	keptBullets := 0
	for i := 0; i < len(bodyLines); i++ {
		item := bodyLines[i]
		// Avoid leaving an orphan section heading if its first bullet won't fit.
		if !item.isBullet {
			if i+1 >= len(bodyLines) || !bodyLines[i+1].isBullet {
				continue
			}
			if used+len(item.text)+len(bodyLines[i+1].text) > budget {
				break
			}
			kept = append(kept, item)
			used += len(item.text)
			continue
		}
		if used+len(item.text) > budget {
			break
		}
		kept = append(kept, item)
		used += len(item.text)
		keptBullets++
	}

	omitted := totalBullets - keptBullets
	out := buildSection(header, kept, footer, omitted)
	if len(out) > maxBytes {
		// Defensive UTF-8 safe fallback if maxBytes is extraordinarily tiny.
		cut := maxBytes - len(footer)
		if cut < 0 {
			cut = 0
		}
		base := header
		if cut < len(base) {
			for cut > 0 && !utf8.RuneStart(base[cut]) {
				cut--
			}
			return base[:cut]
		}
		return base + footer
	}
	return out
}

func buildSection(header string, lines []lineItem, footer string, omitted int) string {
	var b strings.Builder
	b.WriteString(header)
	for _, l := range lines {
		b.WriteString(l.text)
	}
	if omitted > 0 {
		fmt.Fprintf(&b, "\n- _…and %d more changes (see full compare link below)._\n", omitted)
	}
	b.WriteString(footer)
	return b.String()
}

func extractUnreleasedBody(existing string) string {
	lines := strings.Split(existing, "\n")
	start := -1
	for i, l := range lines {
		if strings.TrimSpace(l) == "## [Unreleased]" {
			start = i + 1
			break
		}
	}
	if start == -1 {
		return ""
	}
	end := len(lines)
	for i := start; i < len(lines); i++ {
		if strings.HasPrefix(lines[i], "## ") {
			end = i
			break
		}
	}
	return strings.TrimSpace(strings.Join(lines[start:end], "\n"))
}

func buildChangelogFile(existing, repo, sinceTag string, tags []calver, getCommits func(prev, curr string) ([]commit, error), getTagDate func(tag string) string, maxBytes int) (string, error) {
	unreleased := extractUnreleasedBody(existing)

	var since calver
	hasSince := false
	if sinceTag != "" {
		if cv, ok := parseCalVer(sinceTag); ok {
			since = cv
			hasSince = true
		}
	}

	var b strings.Builder
	b.WriteString("# Changelog\n\n")
	b.WriteString("All notable changes to NgodingMCP are documented in this file.\n")
	b.WriteString("Format follows [Keep a Changelog](https://keepachangelog.com/en/1.1.0/) with [CalVer](https://calver.org/) (`vYYYY.MM.N`).\n\n")
	b.WriteString("## [Unreleased]\n")
	if unreleased != "" {
		b.WriteString("\n")
		b.WriteString(unreleased)
		b.WriteString("\n")
	}

	// tags are expected sorted descending (newest first).
	for i, t := range tags {
		if hasSince && compareCalVer(t, since) < 0 {
			continue
		}
		prev := ""
		if i+1 < len(tags) {
			prev = tags[i+1].raw
		}
		commits, err := getCommits(prev, t.raw)
		if err != nil {
			return "", fmt.Errorf("read commits for %s: %w", t.raw, err)
		}
		dateStr := getTagDate(t.raw)
		b.WriteString("\n")
		b.WriteString(renderReleaseSection(t.raw, dateStr, prev, repo, commits, maxBytes))
	}

	return strings.TrimRight(b.String(), "\n") + "\n", nil
}

func listCalVerTags() ([]calver, error) {
	out, err := gitOutput("tag", "-l", "v20*")
	if err != nil {
		return nil, err
	}
	var tags []calver
	for _, line := range strings.Split(out, "\n") {
		if cv, ok := parseCalVer(line); ok {
			tags = append(tags, cv)
		}
	}
	sort.Slice(tags, func(i, j int) bool {
		return compareCalVer(tags[i], tags[j]) > 0
	})
	return tags, nil
}

func resolvePrevTag(tags []calver, currentVersion string) string {
	for _, t := range tags {
		if t.raw == currentVersion {
			continue
		}
		return t.raw
	}
	return ""
}

func gitCommitsRange(prevRef, currRef string) ([]commit, error) {
	const (
		recSep   = "\x1e"
		fieldSep = "\x1f"
	)
	rng := currRef
	if prevRef != "" {
		rng = prevRef + ".." + currRef
	} else {
		root, err := gitOutput("rev-list", "--max-parents=0", currRef)
		if err != nil {
			return nil, err
		}
		root = strings.TrimSpace(strings.Split(root, "\n")[0])
		if root != "" {
			rng = currRef
		}
	}

	out, err := gitOutput("log", "--no-merges", "--format="+recSep+"%h"+fieldSep+"%s"+fieldSep+"%b", rng)
	if err != nil {
		return nil, err
	}
	var commits []commit
	for _, rec := range strings.Split(out, recSep) {
		rec = strings.TrimSpace(rec)
		if rec == "" {
			continue
		}
		parts := strings.SplitN(rec, fieldSep, 3)
		if len(parts) < 2 {
			continue
		}
		body := ""
		if len(parts) == 3 {
			body = parts[2]
		}
		commits = append(commits, commit{
			hash:    strings.TrimSpace(parts[0]),
			subject: strings.TrimSpace(parts[1]),
			body:    body,
		})
	}
	return commits, nil
}

func gitTagDate(ref string) string {
	out, err := gitOutput("log", "-1", "--format=%cs", ref)
	if err != nil || strings.TrimSpace(out) == "" {
		return time.Now().UTC().Format("2006-01-02")
	}
	return strings.TrimSpace(out)
}

func gitOutput(args ...string) (string, error) {
	cmd := exec.Command("git", args...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("git %s: %w: %s", strings.Join(args, " "), err, strings.TrimSpace(stderr.String()))
	}
	return stdout.String(), nil
}

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintf(os.Stderr, "changelog: %v\n", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	fs := flag.NewFlagSet("changelog", flag.ContinueOnError)
	releaseMode := fs.Bool("release", false, "generate release notes for a single version")
	version := fs.String("version", "", "release version tag (e.g. v2027.01.0)")
	prevFlag := fs.String("prev", "", "override previous tag for --release mode")
	dateFlag := fs.String("date", "", "override release date (YYYY-MM-DD)")
	outPath := fs.String("out", "", "write output to file path (outside dist/ in CI)")
	updateFile := fs.String("update-file", "", "update CHANGELOG.md idempotently preserving ## [Unreleased]")
	sinceFlag := fs.String("since", defaultSince, "earliest CalVer tag included in --update-file mode")
	repo := fs.String("repo", "", "GitHub repository owner/name (defaults to GITHUB_REPOSITORY or neflalabs/ngodingmcp)")
	maxBytes := fs.Int("max-bytes", defaultMaxBytes, "maximum UTF-8 byte length per release section")

	if err := fs.Parse(args); err != nil {
		return err
	}

	repoName := strings.TrimSpace(*repo)
	if repoName == "" {
		repoName = strings.TrimSpace(os.Getenv("GITHUB_REPOSITORY"))
	}
	if repoName == "" {
		repoName = defaultRepo
	}

	if *releaseMode == (*updateFile != "") {
		return errors.New("specify exactly one of --release or --update-file")
	}

	tags, err := listCalVerTags()
	if err != nil {
		return err
	}

	if *releaseMode {
		ver := strings.TrimSpace(*version)
		if ver == "" {
			return errors.New("--version is required with --release")
		}
		prev := strings.TrimSpace(*prevFlag)
		if prev == "" {
			prev = resolvePrevTag(tags, ver)
		}
		commits, err := gitCommitsRange(prev, "HEAD")
		if err != nil {
			return err
		}
		dateStr := strings.TrimSpace(*dateFlag)
		if dateStr == "" {
			dateStr = gitTagDate("HEAD")
		}
		rendered := renderReleaseSection(ver, dateStr, prev, repoName, commits, *maxBytes)
		if *outPath != "" {
			if err := os.MkdirAll(filepath.Dir(*outPath), 0o755); err != nil {
				return err
			}
			return os.WriteFile(*outPath, []byte(rendered), 0o644)
		}
		_, err = os.Stdout.WriteString(rendered)
		return err
	}

	existingBytes, err := os.ReadFile(*updateFile)
	existing := ""
	if err == nil {
		existing = string(existingBytes)
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}

	rendered, err := buildChangelogFile(existing, repoName, strings.TrimSpace(*sinceFlag), tags, gitCommitsRange, gitTagDate, *maxBytes)
	if err != nil {
		return err
	}
	return os.WriteFile(*updateFile, []byte(rendered), 0o644)
}
