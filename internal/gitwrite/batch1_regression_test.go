//go:build unix

package gitwrite

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestBatch1MultiPushURLSSRFBlocked(t *testing.T) {
	g, dir := newGit(t)
	ctx := context.Background()
	if _, err := g.Init(ctx, "main"); err != nil {
		t.Fatal(err)
	}
	cfgPath := filepath.Join(dir, ".git", "config")
	raw, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	extra := "\n[remote \"origin\"]\n" +
		"\turl = https://github.com/example/repo.git\n" +
		"\tpushurl = https://127.0.0.1:9999/secret\n" +
		"\tpushurl = https://github.com/example/repo.git\n"
	if err := os.WriteFile(cfgPath, append(raw, extra...), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := g.prepareNetwork(ctx, "origin"); err == nil {
		t.Fatal("expected prepareNetwork to reject loopback pushurl among multi-valued pushurls, got nil")
	}
}

func TestBatch1FailedLogsTailPreserved(t *testing.T) {
	g, _ := newGit(t)
	ctx := context.Background()
	if _, err := g.Init(ctx, "main"); err != nil {
		t.Fatal(err)
	}
	fakeGH(t, `
case "$1 $2" in
  "run view")
    if [ "$4" = "--log-failed" ]; then
      python3 -c 'print("A" * (2*1024*1024 + 512*1024))'
      echo "FATAL: REAL_ERROR_AT_BOTTOM_OF_LOG"
    else
      cat <<'JSON'
{"databaseId":123,"number":1,"workflowName":"CI","displayTitle":"t","event":"push","headBranch":"main","headSha":"abcdef1","status":"completed","conclusion":"failure","url":"https://example.invalid/123","createdAt":"2026-11-19T00:00:00Z","updatedAt":"2026-11-19T00:01:00Z","jobs":[]}
JSON
    fi
    ;;
esac
`)
	detail, err := g.ViewGitHubRun(ctx, GitHubRunViewOptions{RunID: 123, FailedLogs: true})
	if err != nil {
		t.Fatal(err)
	}
	if !detail.LogsTruncated {
		t.Fatalf("expected LogsTruncated=true")
	}
	if !strings.Contains(detail.FailedLogs, "REAL_ERROR_AT_BOTTOM_OF_LOG") {
		t.Fatalf("expected bottom error to be preserved in FailedLogs tail; tail=%q", detail.FailedLogs[max(0, len(detail.FailedLogs)-120):])
	}
}
