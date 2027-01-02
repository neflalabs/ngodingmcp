package gitread

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"ngodingmcp/internal/workspace"
)

func TestAudit36_R07_RejectsGitdirRedirection(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	victim := t.TempDir()
	run := func(dir string, args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=Test", "GIT_AUTHOR_EMAIL=t@example.com",
			"GIT_COMMITTER_NAME=Test", "GIT_COMMITTER_EMAIL=t@example.com",
		)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	run(victim, "init", "-b", "main")
	if err := os.WriteFile(filepath.Join(victim, "secret.txt"), []byte("VICTIM-SECRET"), 0o600); err != nil {
		t.Fatal(err)
	}
	run(victim, "add", "secret.txt")
	run(victim, "commit", "-m", "victim-secret-commit")

	wsDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(wsDir, ".git"), []byte("gitdir: "+filepath.Join(victim, ".git")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	ws, err := workspace.New(wsDir, 0)
	if err != nil {
		t.Fatal(err)
	}
	ws.SetAllowSensitive(true)
	g := New(ws)
	if _, err := g.Log(context.Background(), LogOptions{Limit: 5}); !errors.Is(err, ErrNotRepo) {
		t.Fatalf("R-07: expected ErrNotRepo for redirected .git file, got %v", err)
	}
}
