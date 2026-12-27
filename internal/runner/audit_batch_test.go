package runner

import (
	"errors"
	"testing"
)

func TestCheckGitBlockedGluedFlags(t *testing.T) {
	r, err := New(Options{Root: t.TempDir(), Tier: TierBuild})
	if err != nil {
		t.Fatal(err)
	}
	cases := [][]string{
		{"git", "clone", "-ccore.sshCommand=id", "https://example.com/repo.git"},
		{"git", "clone", "-ush", "https://example.com/repo.git"},
		{"git", "fetch", "-uexec", "origin"},
	}
	for _, argv := range cases {
		err := r.Check(argv)
		if !errors.Is(err, ErrNotAllowed) {
			t.Errorf("Check(%v) = %v, want ErrNotAllowed", argv, err)
		}
	}
}

func TestTierReadBlocksPnpmAuditFix(t *testing.T) {
	r, err := New(Options{Root: t.TempDir(), Tier: TierRead})
	if err != nil {
		t.Fatal(err)
	}
	argv := []string{"pnpm", "audit", "--fix"}
	if err := r.Check(argv); !errors.Is(err, ErrNotAllowed) {
		t.Fatalf("Check(%v) = %v, want ErrNotAllowed", argv, err)
	}
}
