//go:build unix

package procman

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"ngodingmcp/internal/runner"
)

func TestProcmanHardensGitCommands(t *testing.T) {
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

	r, err := runner.New(runner.Options{Root: root, Tier: runner.TierRead})
	if err != nil {
		t.Fatal(err)
	}
	m, err := New(Options{Root: root, Runner: r})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = m.Shutdown(ctx)
	})

	if _, err := m.StartWithOptions(StartOptions{Name: "diff", Argv: []string{"git", "diff"}}); err != nil {
		t.Fatalf("StartWithOptions: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	info, done, err := m.Wait(ctx, "diff", 5*time.Second)
	if err != nil || !done || info.ExitCode != 0 {
		t.Fatalf("git diff: info=%+v done=%v err=%v", info, done, err)
	}

	ep, err := m.RunOrPromote(context.Background(), StartOptions{Argv: []string{"git", "status"}}, 2*time.Second)
	if err != nil || ep.Promoted || ep.Info.ExitCode != 0 {
		t.Fatalf("git status: ep=%+v err=%v", ep, err)
	}
	for _, marker := range []string{markerTextconv, markerFsmon} {
		if _, err := os.Stat(marker); !os.IsNotExist(err) {
			t.Fatalf("hostile git config executed: marker %s exists", marker)
		}
	}
}
