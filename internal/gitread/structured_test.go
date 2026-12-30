package gitread

import (
	"context"
	"strings"
	"testing"
)

func TestStatusSummaryWorkingAndStaged(t *testing.T) {
	g, root := newGit(t)
	gitOut(t, root, "init", "-q", "-b", "main")
	write(t, root, "a.txt", "one\n")
	write(t, root, "b.txt", "two\n")
	write(t, root, ".env", "SECRET=1\n")
	commitAll(t, root, "init")

	// Stage a change to a.txt, modify b.txt without staging, add untracked c.txt,
	// and modify .env (must stay excluded).
	write(t, root, "a.txt", "one staged\n")
	gitOut(t, root, "add", "a.txt")
	write(t, root, "b.txt", "two working\n")
	write(t, root, "c.txt", "new untracked\n")
	write(t, root, ".env", "SECRET=changed\n")

	sum, err := g.StatusSummary(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !sum.IsRepo || sum.Branch != "main" {
		t.Fatalf("unexpected header: %+v", sum)
	}
	if len(sum.Staged) != 1 || sum.Staged[0].Path != "a.txt" || sum.Staged[0].Flag != "M" {
		t.Fatalf("unexpected staged: %+v", sum.Staged)
	}
	if len(sum.Working) != 2 {
		t.Fatalf("unexpected working: %+v", sum.Working)
	}
	var sawUntracked bool
	for _, e := range sum.Working {
		if e.Path == "c.txt" && e.Flag == "?" {
			sawUntracked = true
		}
	}
	if !sawUntracked {
		t.Fatalf("expected untracked c.txt with flag '?', got: %+v", sum.Working)
	}
	for _, e := range append(sum.Working, sum.Staged...) {
		if strings.Contains(e.Path, ".env") {
			t.Fatalf("sensitive file leaked in StatusSummary: %+v", e)
		}
	}
}

func TestLogEntriesSpecialCharactersAndPathFilter(t *testing.T) {
	g, root := newGit(t)
	gitOut(t, root, "init", "-q")
	write(t, root, "a.txt", "1\n")
	commitAll(t, root, `feat: pipe | quote "x" & colon: ok`)
	write(t, root, "b.txt", "2\n")
	commitAll(t, root, "chore: touch b")

	entries, truncated, err := g.LogEntries(context.Background(), LogOptions{Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	if truncated {
		t.Fatal("unexpected truncation")
	}
	if len(entries) != 2 {
		t.Fatalf("got %d entries, want 2", len(entries))
	}
	if entries[1].Subject != `feat: pipe | quote "x" & colon: ok` {
		t.Fatalf("subject corrupted: %q", entries[1].Subject)
	}
	if entries[0].Hash == "" || entries[0].ShortHash == "" || entries[0].ISO == "" {
		t.Fatalf("missing commit metadata: %+v", entries[0])
	}

	onlyA, _, err := g.LogEntries(context.Background(), LogOptions{Path: "a.txt"})
	if err != nil {
		t.Fatal(err)
	}
	if len(onlyA) != 1 || onlyA[0].Subject != `feat: pipe | quote "x" & colon: ok` {
		t.Fatalf("unexpected path-filtered log: %+v", onlyA)
	}
}

func TestShowSummaryAndPerFileDiff(t *testing.T) {
	g, root := newGit(t)
	gitOut(t, root, "init", "-q")
	write(t, root, "a.txt", "hello\n")
	write(t, root, ".env", "TOKEN=secret\n")
	commitAll(t, root, "init")

	write(t, root, "a.txt", "hello\nworld\n")
	write(t, root, ".env", "TOKEN=changed\n")
	commitAll(t, root, "update files")

	summary, err := g.Show(context.Background(), "HEAD", "")
	if err != nil {
		t.Fatal(err)
	}
	if summary.Commit.Subject != "update files" {
		t.Fatalf("unexpected commit: %+v", summary.Commit)
	}
	if len(summary.Files) != 1 || summary.Files[0].Path != "a.txt" {
		t.Fatalf("expected only a.txt (excluding .env), got: %+v", summary.Files)
	}
	if summary.Files[0].Added != 1 || summary.Files[0].Removed != 0 {
		t.Fatalf("unexpected numstat: %+v", summary.Files[0])
	}

	fileShow, err := g.Show(context.Background(), "HEAD", "a.txt")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(fileShow.Diff, "+world") {
		t.Fatalf("expected +world in diff:\n%s", fileShow.Diff)
	}

	for _, badRef := range []string{"--all", "HEAD..HEAD~1", "-x"} {
		if _, err := g.Show(context.Background(), badRef, ""); err == nil {
			t.Fatalf("Show accepted invalid ref %q", badRef)
		}
	}
}

func TestParseBranchInfo(t *testing.T) {
	cases := []struct {
		in       string
		branch   string
		upstream string
		ahead    int
		behind   int
		gone     bool
		detached bool
	}{
		{"main", "main", "", 0, 0, false, false},
		{"main...origin/main", "main", "origin/main", 0, 0, false, false},
		{"main...origin/main [ahead 3]", "main", "origin/main", 3, 0, false, false},
		{"main...origin/main [behind 2]", "main", "origin/main", 0, 2, false, false},
		{"feat/x...origin/feat/x [ahead 2, behind 5]", "feat/x", "origin/feat/x", 2, 5, false, false},
		{"old...origin/old [gone]", "old", "origin/old", 0, 0, true, false},
		{"HEAD (no branch)", "HEAD", "", 0, 0, false, true},
		{"No commits yet on main", "main", "", 0, 0, false, false},
	}
	for _, tc := range cases {
		got := parseBranchInfo(tc.in)
		if got.branch != tc.branch || got.upstream != tc.upstream || got.ahead != tc.ahead || got.behind != tc.behind || got.gone != tc.gone || got.detached != tc.detached {
			t.Errorf("parseBranchInfo(%q) = %+v, want %+v", tc.in, got, tc)
		}
	}
}

func TestStatusAndLogUnpushedAheadOfUpstream(t *testing.T) {
	g, root := newGit(t)
	remote := t.TempDir()
	gitOut(t, remote, "init", "--bare", "-q", "-b", "main")

	gitOut(t, root, "init", "-q", "-b", "main")
	gitOut(t, root, "remote", "add", "origin", remote)
	write(t, root, "a.txt", "v1\n")
	commitAll(t, root, "pushed commit")
	pushedHash := strings.TrimSpace(gitOut(t, root, "rev-parse", "HEAD"))
	gitOut(t, root, "update-ref", "refs/remotes/origin/main", pushedHash)
	gitOut(t, root, "config", "branch.main.remote", "origin")
	gitOut(t, root, "config", "branch.main.merge", "refs/heads/main")

	// Create a local commit without pushing.
	write(t, root, "b.txt", "v2\n")
	commitAll(t, root, "unpushed commit")

	sum, err := g.StatusSummary(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if sum.Upstream != "origin/main" || sum.Ahead != 1 || sum.Behind != 0 || sum.UpstreamGone || sum.Detached {
		t.Fatalf("unexpected tracking summary: %+v", sum)
	}

	entries, _, err := g.LogEntries(context.Background(), LogOptions{Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 2 {
		t.Fatalf("got %d entries, want 2", len(entries))
	}
	if !entries[0].Unpushed || entries[0].Subject != "unpushed commit" {
		t.Fatalf("expected newest commit to be unpushed: %+v", entries[0])
	}
	if entries[1].Unpushed || entries[1].Subject != "pushed commit" {
		t.Fatalf("expected older commit to be pushed: %+v", entries[1])
	}
}

func TestShowMergeCommitAndSensitiveOnlyMetadata(t *testing.T) {
	g, root := newGit(t)
	gitOut(t, root, "init", "-q", "-b", "main")
	write(t, root, "base.txt", "base\n")
	commitAll(t, root, "base")

	// Branch and add a feature file, then merge with --no-ff.
	gitOut(t, root, "checkout", "-q", "-b", "feat")
	write(t, root, "feat.txt", "line1\nline2\n")
	commitAll(t, root, "add feat")

	gitOut(t, root, "checkout", "-q", "main")
	write(t, root, "main.txt", "main\n")
	commitAll(t, root, "main change")
	gitOut(t, root, "merge", "--no-ff", "-q", "-m", "merge feat", "feat")

	mergeShow, err := g.Show(context.Background(), "HEAD", "")
	if err != nil {
		t.Fatalf("Show merge commit: %v", err)
	}
	if mergeShow.Commit.Subject != "merge feat" {
		t.Fatalf("unexpected merge commit metadata: %+v", mergeShow.Commit)
	}
	if len(mergeShow.Files) != 1 || mergeShow.Files[0].Path != "feat.txt" || mergeShow.Files[0].Added != 2 {
		t.Fatalf("expected feat.txt (+2) on merge commit via --first-parent, got: %+v", mergeShow.Files)
	}

	// Commit touching only a sensitive file must still expose commit metadata.
	write(t, root, ".env", "SECRET=only-sensitive\n")
	commitAll(t, root, "sensitive only")

	sensShow, err := g.Show(context.Background(), "HEAD", "")
	if err != nil {
		t.Fatalf("Show sensitive-only commit: %v", err)
	}
	if sensShow.Commit.Subject != "sensitive only" || sensShow.Commit.Hash == "" {
		t.Fatalf("expected metadata for sensitive-only commit, got: %+v", sensShow.Commit)
	}
	if len(sensShow.Files) != 0 {
		t.Fatalf("expected sensitive file excluded from Files, got: %+v", sensShow.Files)
	}
}
