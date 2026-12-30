package handoff

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"ngodingmcp/internal/changehistory"
	"ngodingmcp/internal/gitread"
	"ngodingmcp/internal/procman"
	"ngodingmcp/internal/workspace"
)

func runGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(),
		"GIT_AUTHOR_NAME=Test",
		"GIT_AUTHOR_EMAIL=test@example.com",
		"GIT_COMMITTER_NAME=Test",
		"GIT_COMMITTER_EMAIL=test@example.com",
	)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
	}
	return strings.TrimSpace(string(out))
}

func TestGatherFactsNonGitAndHistoryNewer(t *testing.T) {
	root := t.TempDir()
	ws, err := workspace.New(root, 1<<20)
	if err != nil {
		t.Fatalf("workspace.New: %v", err)
	}
	baseTime := time.Now().UTC().Add(-time.Hour)
	note := &HandoffNote{
		Slot:       "default",
		Status:     StatusInProgress,
		Summary:    "working",
		FromClient: "cli",
		UpdatedAt:  baseTime,
	}

	facts := GatherFacts(context.Background(), FactsRequest{
		CanonicalRoot: root,
		Git:           gitread.New(ws),
		ListHistory: func(limit int) ([]changehistory.Change, error) {
			return []changehistory.Change{
				{Op: "edit_file", Path: "main.go", Time: baseTime.Add(10 * time.Minute)},
			}, nil
		},
	})
	if facts.IsRepo {
		t.Fatal("expected IsRepo=false for non-git dir")
	}
	if len(facts.Unavailable) != 0 {
		t.Fatalf("non-git should not mark unavailable, got %v", facts.Unavailable)
	}
	stale, reasons := DetectStale(note, facts, time.Now().UTC())
	if !stale || len(reasons) != 1 || reasons[0] != "history_newer" {
		t.Fatalf("expected [history_newer], got stale=%v reasons=%v", stale, reasons)
	}
}

func TestGatherFactsUnbornBranchAndCommitTransitions(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	root := t.TempDir()
	runGit(t, root, "init", "-b", "main")
	ws, err := workspace.New(root, 1<<20)
	if err != nil {
		t.Fatalf("workspace.New: %v", err)
	}
	g := gitread.New(ws)

	// Unborn branch: head is "", LogEntries must not error.
	branch, head, fp, ok := GitBaseline(context.Background(), root, g)
	if !ok {
		t.Fatal("expected GitBaseline ok=true on unborn repo")
	}
	if head != "" {
		t.Fatalf("expected empty head on unborn repo, got %q", head)
	}
	note := &HandoffNote{
		Slot:        "s1",
		Status:      StatusInProgress,
		BaseBranch:  branch,
		BaseCommit:  head,
		Fingerprint: fp,
		Summary:     "unborn start",
		FromClient:  "cli",
		UpdatedAt:   time.Now().UTC(),
	}

	factsUnborn := GatherFacts(context.Background(), FactsRequest{CanonicalRoot: root, Git: g})
	if stale, reasons := DetectStale(note, factsUnborn, time.Now().UTC()); stale {
		t.Fatalf("unborn -> unborn should not be stale, got %v", reasons)
	}

	// Write a file and commit -> head_changed ("" -> <hash>).
	if err := os.WriteFile(filepath.Join(root, "a.txt"), []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(t, root, "add", "a.txt")
	runGit(t, root, "commit", "-m", "initial")

	factsAfterCommit := GatherFacts(context.Background(), FactsRequest{CanonicalRoot: root, Git: g})
	if !factsAfterCommit.IsRepo || factsAfterCommit.Head == "" || len(factsAfterCommit.RecentLog) != 1 {
		t.Fatalf("unexpected facts after commit: %+v", factsAfterCommit)
	}
	stale, reasons := DetectStale(note, factsAfterCommit, time.Now().UTC())
	if !stale || !containsString(reasons, "head_changed") {
		t.Fatalf("expected head_changed, got stale=%v reasons=%v", stale, reasons)
	}

	// Re-baseline, dirty file, then modify it externally -> files_changed.
	if err := os.WriteFile(filepath.Join(root, "a.txt"), []byte("v1"), 0o644); err != nil {
		t.Fatal(err)
	}
	b2, h2, fp2, ok := GitBaseline(context.Background(), root, g)
	if !ok {
		t.Fatal("expected GitBaseline ok=true")
	}
	note2 := &HandoffNote{
		Slot:        "s1",
		Status:      StatusInProgress,
		BaseBranch:  b2,
		BaseCommit:  h2,
		Fingerprint: fp2,
		Summary:     "dirty baseline",
		FromClient:  "cli",
		UpdatedAt:   time.Now().UTC(),
	}
	if err := os.WriteFile(filepath.Join(root, "a.txt"), []byte("v2-longer"), 0o644); err != nil {
		t.Fatal(err)
	}
	factsDirty := GatherFacts(context.Background(), FactsRequest{CanonicalRoot: root, Git: g})
	stale, reasons = DetectStale(note2, factsDirty, time.Now().UTC())
	if !stale || !containsString(reasons, "files_changed") {
		t.Fatalf("expected files_changed, got stale=%v reasons=%v", stale, reasons)
	}

	// Switch branch -> branch_changed.
	runGit(t, root, "checkout", "-b", "feat/x")
	factsBranch := GatherFacts(context.Background(), FactsRequest{CanonicalRoot: root, Git: g})
	stale, reasons = DetectStale(note2, factsBranch, time.Now().UTC())
	if !stale || !containsString(reasons, "branch_changed") {
		t.Fatalf("expected branch_changed, got stale=%v reasons=%v", stale, reasons)
	}
}

func TestFilterProcessesAndElsewhere(t *testing.T) {
	root := t.TempDir()
	otherRoot := t.TempDir()
	store := NewStore(t.TempDir())

	now := time.Now().UTC()
	wsA := t.TempDir()
	wsB := t.TempDir()
	wsC := t.TempDir()
	wsDone := t.TempDir()

	save := func(r, status, summary string, ts time.Time) {
		if _, err := store.Save(r, HandoffNote{
			Slot:       "task",
			Status:     status,
			Summary:    summary,
			FromClient: "cli",
			UpdatedAt:  ts,
		}, nil, nil); err != nil {
			t.Fatalf("Save: %v", err)
		}
	}
	save(wsA, StatusInProgress, "secret-a", now.Add(3*time.Minute))
	save(wsB, StatusBlocked, "secret-b", now.Add(2*time.Minute))
	save(wsC, StatusInProgress, "secret-c", now.Add(1*time.Minute))
	save(wsDone, StatusDone, "secret-done", now.Add(5*time.Minute))

	procs := []procman.Info{
		{Name: "web", Dir: root, Running: true},
		{Name: "outside", Dir: otherRoot, Running: true},
		{Name: "job1", Dir: root, Running: false, ExitCode: 0, EndedAt: now.Add(-1 * time.Minute)},
		{Name: "job2", Dir: root, Running: false, ExitCode: 1, EndedAt: now.Add(-2 * time.Minute)},
		{Name: "job3", Dir: root, Running: false, ExitCode: 0, EndedAt: now.Add(-3 * time.Minute)},
		{Name: "job4", Dir: root, Running: false, ExitCode: 0, EndedAt: now.Add(-4 * time.Minute)},
		{Name: "job5", Dir: root, Running: false, ExitCode: 0, EndedAt: now.Add(-5 * time.Minute)},
		{Name: "job6", Dir: root, Running: false, ExitCode: 0, EndedAt: now.Add(-6 * time.Minute)},
	}

	facts := GatherFacts(context.Background(), FactsRequest{
		CanonicalRoot: root,
		Store:         store,
		Processes:     procs,
		OtherWorkspaces: []NamedWorkspace{
			{Name: "alpha", CanonicalRoot: wsA},
			{Name: "beta", CanonicalRoot: wsB},
			{Name: "gamma", CanonicalRoot: wsC},
			{Name: "donews", CanonicalRoot: wsDone},
		},
		ActiveNoteTime: now,
	})

	// 1 running + 5 exited (outside excluded, job6 dropped).
	if len(facts.Processes) != 6 {
		t.Fatalf("expected 6 processes, got %d: %v", len(facts.Processes), facts.Processes)
	}
	for _, p := range facts.Processes {
		if strings.Contains(p, "outside") || strings.Contains(p, "job6") {
			t.Fatalf("unexpected process in result: %v", facts.Processes)
		}
	}

	// Elsewhere: alpha, beta, gamma (done excluded, no summary text leaked).
	if len(facts.Elsewhere) != 3 {
		t.Fatalf("expected 3 elsewhere items, got %d: %v", len(facts.Elsewhere), facts.Elsewhere)
	}
	if !strings.HasPrefix(facts.Elsewhere[0], "alpha [in_progress]") {
		t.Fatalf("expected alpha first, got %v", facts.Elsewhere)
	}
	joined := strings.Join(facts.Elsewhere, " ")
	if strings.Contains(joined, "secret-") || strings.Contains(joined, "donews") {
		t.Fatalf("elsewhere leaked note body or done ws: %v", facts.Elsewhere)
	}
}

func TestGatherFactsTimeoutMarksUnavailable(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	root := t.TempDir()
	runGit(t, root, "init")
	ws, err := workspace.New(root, 1<<20)
	if err != nil {
		t.Fatalf("workspace.New: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	facts := GatherFacts(ctx, FactsRequest{
		CanonicalRoot: root,
		Git:           gitread.New(ws),
		Timeout:       10 * time.Millisecond,
	})
	if !facts.GitUnverified || !containsString(facts.Unavailable, "git") {
		t.Fatalf("expected unverified + unavailable=[git], got %+v", facts)
	}
}

func containsString(items []string, target string) bool {
	for _, it := range items {
		if it == target {
			return true
		}
	}
	return false
}

func TestCaptureGitBaselineUnverifiedAndDetectStale(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	root := t.TempDir()
	runGit(t, root, "init", "-b", "main")
	if err := os.WriteFile(filepath.Join(root, "a.txt"), []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(t, root, "add", "a.txt")
	runGit(t, root, "commit", "-m", "initial")

	ws, err := workspace.New(root, 1<<20)
	if err != nil {
		t.Fatalf("workspace.New: %v", err)
	}
	g := gitread.New(ws)

	// Canceled context in a real repo must mark BaselineResult as unverified.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	base := CaptureGitBaseline(ctx, root, g)
	if !base.IsRepo || !base.Unverified {
		t.Fatalf("expected IsRepo=true Unverified=true on canceled git baseline, got %+v", base)
	}

	// Non-git dir stays verified=false, IsRepo=false.
	nonGit := CaptureGitBaseline(context.Background(), t.TempDir(), nil)
	if nonGit.IsRepo || nonGit.Unverified {
		t.Fatalf("expected IsRepo=false Unverified=false for nil git, got %+v", nonGit)
	}

	// DetectStale reports unverified (not false head_changed) when baseline failed with empty BaseCommit.
	note := &HandoffNote{
		Slot:               "s1",
		Status:             StatusInProgress,
		Summary:            "saved while git timed out",
		FromClient:         "cli",
		UpdatedAt:          time.Now().UTC(),
		BaseCommit:         base.Head,
		Fingerprint:        base.Fingerprint,
		BaselineUnverified: base.Unverified,
	}
	facts := GatherFacts(context.Background(), FactsRequest{CanonicalRoot: root, Git: g})
	stale, reasons := DetectStale(note, facts, time.Now().UTC())
	if !stale || !containsString(reasons, "unverified") {
		t.Fatalf("expected stale with unverified, got stale=%v reasons=%v", stale, reasons)
	}
	if containsString(reasons, "head_changed") {
		t.Fatalf("did not expect false head_changed when BaselineUnverified with empty BaseCommit, got %v", reasons)
	}
}

func TestDetectStaleActivityNewerInGitRepo(t *testing.T) {
	baseTime := time.Date(2026, 12, 30, 11, 29, 42, 0, time.UTC)
	note := &HandoffNote{
		Slot:       "s1",
		Status:     StatusInProgress,
		Summary:    "working on gitignored file",
		FromClient: "cli",
		UpdatedAt:  baseTime,
		BaseCommit: "abc123",
	}
	facts := FactsResult{
		IsRepo:           true,
		Head:             "abc123",
		LastActivityTime: baseTime.Add(75 * time.Second),
	}
	stale, reasons := DetectStale(note, facts, baseTime.Add(2*time.Minute))
	if !stale || !containsString(reasons, "activity_newer") {
		t.Fatalf("expected stale with activity_newer, got stale=%v reasons=%v", stale, reasons)
	}
}
