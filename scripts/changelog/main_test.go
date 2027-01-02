package main

import (
	"fmt"
	"strings"
	"testing"
)

func TestClassifyCommitMultiScopeAndBreaking(t *testing.T) {
	cases := []struct {
		name    string
		commit  commit
		wantOK  bool
		wantSec string
		wantScp string
	}{
		{
			name:    "multi-scope security fix",
			commit:  commit{hash: "9d01f6c", subject: "fix(security,store,bundle,webui): close audit findings"},
			wantOK:  true,
			wantSec: "Security",
			wantScp: "security, store, bundle, webui",
		},
		{
			name:    "multi-scope oauth fix",
			commit:  commit{hash: "156c796", subject: "fix(oauth,store): bind refresh tokens"},
			wantOK:  true,
			wantSec: "Security",
			wantScp: "oauth, store",
		},
		{
			name:    "standard feature",
			commit:  commit{hash: "0e1639f", subject: "feat(onboarding): normalize workspaceRoots"},
			wantOK:  true,
			wantSec: "Added",
			wantScp: "onboarding",
		},
		{
			name:    "standard fix",
			commit:  commit{hash: "aa14bd0", subject: "fix(webui,tunnel): fall back inside active dialog"},
			wantOK:  true,
			wantSec: "Fixed",
			wantScp: "webui, tunnel",
		},
		{
			name:    "breaking bang overrides type",
			commit:  commit{hash: "abc1234", subject: "feat(api)!: remove legacy endpoint"},
			wantOK:  true,
			wantSec: "Breaking Changes",
			wantScp: "api",
		},
		{
			name:    "breaking footer overrides type",
			commit:  commit{hash: "def5678", subject: "fix(config): rename flag", body: "BREAKING CHANGE: renamed --old to --new"},
			wantOK:  true,
			wantSec: "Breaking Changes",
			wantScp: "config",
		},
		{
			name:    "unscoped docs",
			commit:  commit{hash: "898c089", subject: "docs: update README"},
			wantOK:  true,
			wantSec: "Documentation",
			wantScp: "",
		},
		{
			name:   "chore skipped",
			commit: commit{hash: "1111111", subject: "chore(ci): bump action"},
			wantOK: false,
		},
		{
			name:   "non-conventional skipped",
			commit: commit{hash: "2222222", subject: "wip stuff"},
			wantOK: false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := classifyCommit(tc.commit)
			if ok != tc.wantOK {
				t.Fatalf("ok = %v, want %v", ok, tc.wantOK)
			}
			if !ok {
				return
			}
			if got.section != tc.wantSec {
				t.Errorf("section = %q, want %q", got.section, tc.wantSec)
			}
			if got.scope != tc.wantScp {
				t.Errorf("scope = %q, want %q", got.scope, tc.wantScp)
			}
		})
	}
}

func TestResolvePrevTagExcludesCurrent(t *testing.T) {
	tags := []calver{
		{raw: "v2027.01.0", year: 2027, month: 1, patch: 0},
		{raw: "v2026.12.50", year: 2026, month: 12, patch: 50},
		{raw: "v2026.12.49", year: 2026, month: 12, patch: 49},
	}
	if got := resolvePrevTag(tags, "v2027.01.0"); got != "v2026.12.50" {
		t.Fatalf("resolvePrevTag(v2027.01.0) = %q, want v2026.12.50", got)
	}
	if got := resolvePrevTag(tags[:1], "v2027.01.0"); got != "" {
		t.Fatalf("resolvePrevTag(single matching tag) = %q, want empty", got)
	}
}

func TestRenderReleaseSectionTruncationPreservesCompareLink(t *testing.T) {
	var commits []commit
	for i := 0; i < 40; i++ {
		commits = append(commits, commit{
			hash:    fmt.Sprintf("%07x", i),
			subject: fmt.Sprintf("feat(core): add numbered capability item %02d with descriptive summary text", i),
		})
	}
	const maxBytes = 700
	out := renderReleaseSection("v2027.01.0", "2027-01-03", "v2026.12.50", "neflalabs/ngodingmcp", commits, maxBytes)
	if len(out) > maxBytes {
		t.Fatalf("len(out) = %d, exceeds maxBytes %d", len(out), maxBytes)
	}
	wantLink := "**Full Changelog**: [v2026.12.50...v2027.01.0](https://github.com/neflalabs/ngodingmcp/compare/v2026.12.50...v2027.01.0)"
	if !strings.Contains(out, wantLink) {
		t.Fatalf("truncated output missing compare link:\n%s", out)
	}
	if !strings.Contains(out, "more changes") {
		t.Fatalf("truncated output missing omission note:\n%s", out)
	}
}

func TestBuildChangelogFilePreservesUnreleasedAndSkipsOldTags(t *testing.T) {
	existing := `# Changelog

## [Unreleased]

- Custom highlight note written manually
- Remember to mention migration tip

## v2026.12.50 — 2026-12-30
- Old entry
`
	tags := []calver{
		{raw: "v2027.01.0", year: 2027, month: 1, patch: 0},
		{raw: "v2026.12.50", year: 2026, month: 12, patch: 50},
	}
	got, err := buildChangelogFile(
		existing,
		"neflalabs/ngodingmcp",
		"v2027.01.0",
		tags,
		func(prev, curr string) ([]commit, error) {
			return []commit{{hash: "aa14bd0", subject: "fix(webui,tunnel): dialog fallback"}}, nil
		},
		func(tag string) string { return "2027-01-03" },
		defaultMaxBytes,
	)
	if err != nil {
		t.Fatalf("buildChangelogFile error: %v", err)
	}
	if !strings.Contains(got, "- Custom highlight note written manually") {
		t.Fatalf("manual Unreleased note lost:\n%s", got)
	}
	if !strings.Contains(got, "## v2027.01.0 — 2027-01-03") {
		t.Fatalf("missing v2027.01.0 section:\n%s", got)
	}
	if strings.Contains(got, "## v2026.12.50 —") {
		t.Fatalf("old v2026.12.50 should not be backfilled:\n%s", got)
	}
	if !strings.Contains(got, "[v2026.12.50...v2027.01.0](https://github.com/neflalabs/ngodingmcp/compare/v2026.12.50...v2027.01.0)") {
		t.Fatalf("compare link against previous tag missing:\n%s", got)
	}

	// Idempotency check
	got2, err := buildChangelogFile(
		got,
		"neflalabs/ngodingmcp",
		"v2027.01.0",
		tags,
		func(prev, curr string) ([]commit, error) {
			return []commit{{hash: "aa14bd0", subject: "fix(webui,tunnel): dialog fallback"}}, nil
		},
		func(tag string) string { return "2027-01-03" },
		defaultMaxBytes,
	)
	if err != nil {
		t.Fatalf("second buildChangelogFile error: %v", err)
	}
	if got2 != got {
		t.Fatalf("buildChangelogFile is not idempotent:\n--- 1 ---\n%s\n--- 2 ---\n%s", got, got2)
	}
}
