package runner

import (
	"errors"
	"testing"
)

// TestAudit18Regressions ensures the proven runner findings from
// TaskDev/05_Audits_Maintenance_And_Bugfixes/18_Full_Codebase_Audit_Checklist_2026-12-24.md
// remain blocked.
func TestAudit18Regressions(t *testing.T) {
	root := t.TempDir()

	t.Run("RG-SEC-01_GitBlockedFlagsAndTransports", func(t *testing.T) {
		r, err := New(Options{Root: root, Tier: TierBuild})
		if err != nil {
			t.Fatalf("New: %v", err)
		}
		cases := [][]string{
			{"git", "clone", "--upload-pack=/bin/true", "https://example.com/repo.git"},
			{"git", "clone", "--upload-pack=my-pack", "https://example.com/repo.git"},
			{"git", "clone", "--template=/tmp/tmpl", "https://example.com/repo.git"},
			{"git", "clone", "-u", "my-pack", "https://example.com/repo.git"},
			{"git", "clone", "file:///etc/passwd"},
			{"git", "clone", "ext::echo hi"},
			{"git", "diff", "-c", "diff.external=foo"},
			{"git", "diff", "--ext-diff"},
			{"git", "diff", "--textconv"},
			{"git", "status", "--git-dir=other"},
			{"git", "status", "--work-tree=other"},
		}
		for _, argv := range cases {
			if err := r.Check(argv); !errors.Is(err, ErrNotAllowed) {
				t.Errorf("expected ErrNotAllowed for %v, got %v", argv, err)
			}
		}
	})

	t.Run("RG-SEC-04_TierBuildBlocksNodeLoadersAndPackageRunners", func(t *testing.T) {
		r, err := New(Options{Root: root, Tier: TierBuild})
		if err != nil {
			t.Fatalf("New: %v", err)
		}
		cases := [][]string{
			{"node", "--loader=./x.mjs", "app.js"},
			{"node", "--experimental-loader=./x.mjs", "app.js"},
			{"node", "--env-file=.env", "app.js"},
			{"npx", "some-pkg"},
			{"npm", "exec", "some-pkg"},
			{"pnpm", "exec", "some-pkg"},
			{"pnpm", "dlx", "some-pkg"},
			{"bunx", "some-pkg"},
		}
		for _, argv := range cases {
			if err := r.Check(argv); !errors.Is(err, ErrNotAllowed) {
				t.Errorf("expected ErrNotAllowed in TierBuild for %v, got %v", argv, err)
			}
		}
		// Ensure safe node invocation and ops-tier runners still work as designed.
		rOps, err := New(Options{Root: root, Tier: TierOps})
		if err != nil {
			t.Fatalf("New ops: %v", err)
		}
		for _, argv := range [][]string{
			{"npx", "some-pkg"},
			{"bunx", "some-pkg"},
		} {
			if err := rOps.Check(argv); err != nil {
				t.Errorf("expected %v allowed in TierOps, got %v", argv, err)
			}
		}
	})

	t.Run("RG-SEC-09_GitBranchAndNpmAuditFlags", func(t *testing.T) {
		rBuild, err := New(Options{Root: root, Tier: TierBuild})
		if err != nil {
			t.Fatalf("New: %v", err)
		}
		for _, argv := range [][]string{
			{"git", "branch", "-m", "old", "new"},
			{"git", "branch", "--move", "old", "new"},
			{"git", "branch", "-c", "old", "copy"},
			{"git", "branch", "--copy", "old", "copy"},
			{"git", "branch", "-u", "origin/main"},
			{"git", "branch", "--set-upstream-to=origin/main"},
			{"git", "branch", "--unset-upstream"},
		} {
			if err := rBuild.Check(argv); !errors.Is(err, ErrNotAllowed) {
				t.Errorf("expected ErrNotAllowed in TierBuild for %v, got %v", argv, err)
			}
		}

		rRead, err := New(Options{Root: root, Tier: TierRead})
		if err != nil {
			t.Fatalf("New: %v", err)
		}
		if err := rRead.Check([]string{"npm", "audit", "--json", "fix"}); !errors.Is(err, ErrNotAllowed) {
			t.Errorf("expected ErrNotAllowed for npm audit --json fix in TierRead, got %v", err)
		}
	})

	t.Run("RG-SEC-10_CustomAllowRespectsCheckTierFlags", func(t *testing.T) {
		r, err := New(Options{Root: root, Tier: TierRead, CustomAllow: []string{"gofmt *"}})
		if err != nil {
			t.Fatalf("New: %v", err)
		}
		if err := r.Check([]string{"gofmt", "-w", "main.go"}); !errors.Is(err, ErrNotAllowed) {
			t.Errorf("expected ErrNotAllowed for gofmt -w in TierRead even with customAllow, got %v", err)
		}
	})
}
