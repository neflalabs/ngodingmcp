//go:build unix

package runner

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestRunnerHardensGitReadCommands(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	root := t.TempDir()
	runGit := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = root
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}

	runGit("init", "-b", "main")
	runGit("config", "user.name", "Test")
	runGit("config", "user.email", "test@example.com")

	if err := os.WriteFile(filepath.Join(root, ".gitattributes"), []byte("*.txt diff=evil\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "a.txt"), []byte("one\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit("add", ".")
	runGit("commit", "-m", "init")

	markerTextconv := filepath.Join(t.TempDir(), "textconv-ran")
	markerFsmon := filepath.Join(t.TempDir(), "fsmon-ran")
	runGit("config", "diff.evil.textconv", "touch "+markerTextconv)
	runGit("config", "core.fsmonitor", "touch "+markerFsmon)

	if err := os.WriteFile(filepath.Join(root, "a.txt"), []byte("two\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	r, err := New(Options{Root: root, Tier: TierRead})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()

	res, err := r.Run(ctx, []string{"git", "diff"})
	if err != nil {
		t.Fatalf("git diff via runner: %v", err)
	}
	if res.ExitCode != 0 {
		t.Fatalf("git diff exit=%d out=%s", res.ExitCode, res.Output)
	}
	if _, err := os.Stat(markerTextconv); !os.IsNotExist(err) {
		t.Fatalf("textconv driver executed during run_command git diff")
	}

	res, err = r.Run(ctx, []string{"git", "status"})
	if err != nil {
		t.Fatalf("git status via runner: %v", err)
	}
	if res.ExitCode != 0 {
		t.Fatalf("git status exit=%d out=%s", res.ExitCode, res.Output)
	}
	if _, err := os.Stat(markerFsmon); !os.IsNotExist(err) {
		t.Fatalf("fsmonitor executed during run_command git status")
	}
}

func TestMakeTaskdevValidateRequiresBuildTier(t *testing.T) {
	root := t.TempDir()
	rRead, err := New(Options{Root: root, Tier: TierRead})
	if err != nil {
		t.Fatal(err)
	}
	if err := rRead.Check([]string{"make", "taskdev-validate"}); err == nil {
		t.Fatal("expected make taskdev-validate to be rejected in TierRead")
	}
	rBuild, err := New(Options{Root: root, Tier: TierBuild})
	if err != nil {
		t.Fatal(err)
	}
	if err := rBuild.Check([]string{"make", "taskdev-validate"}); err != nil {
		t.Fatalf("expected make taskdev-validate to be allowed in TierBuild, got: %v", err)
	}
}
