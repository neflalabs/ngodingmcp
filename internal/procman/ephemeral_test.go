package procman

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"ngodingmcp/internal/runner"
)

func TestAutoProcessNameMatchesRegex(t *testing.T) {
	cases := [][]string{
		{"pnpm", "test"},
		{"/usr/local/bin/very-long-command-name-that-exceeds-limit", "arg"},
		{"___"},
		{},
	}
	for _, argv := range cases {
		name := autoProcessName(argv)
		if !nameRE.MatchString(name) {
			t.Errorf("autoProcessName(%v) = %q, does not match nameRE", argv, name)
		}
		if !strings.HasPrefix(name, "auto-") {
			t.Errorf("autoProcessName(%v) = %q, want auto- prefix", argv, name)
		}
	}
}

func TestRunOrPromoteFastAndSlow(t *testing.T) {
	if mode := os.Getenv("PROCMAN_EPHEMERAL_HELPER"); mode != "" {
		switch mode {
		case "fast":
			fmt.Print("hello fast\n")
		case "slow":
			fmt.Println("started slow")
			time.Sleep(400 * time.Millisecond)
			fmt.Println("finished slow")
		}
		return
	}

	root := t.TempDir()
	statePath := filepath.Join(root, "processes.json")
	run, err := runner.New(runner.Options{
		Root:      root,
		Allowlist: []string{os.Args[0]},
		Timeout:   10 * time.Second,
	})
	if err != nil {
		t.Fatalf("runner.New: %v", err)
	}
	mgr, err := New(Options{
		Root:      root,
		Runner:    run,
		StatePath: statePath,
	})
	if err != nil {
		t.Fatalf("procman.New: %v", err)
	}
	defer mgr.StopAll(context.Background(), 2*time.Second)

	// Fast command exits before soft timeout: not left in List(), output returned.
	t.Setenv("PROCMAN_EPHEMERAL_HELPER", "fast")
	fastRes, err := mgr.RunOrPromote(context.Background(), StartOptions{
		Argv: []string{os.Args[0], "-test.run=TestRunOrPromoteFastAndSlow"},
	}, 2*time.Second)
	if err != nil {
		t.Fatalf("fast RunOrPromote: %v", err)
	}
	if fastRes.Promoted {
		t.Fatalf("fast command unexpectedly promoted")
	}
	if fastRes.Info.ExitCode != 0 {
		t.Fatalf("fast exit code = %d, want 0", fastRes.Info.ExitCode)
	}
	if !strings.Contains(fastRes.Output, "hello fast") {
		t.Fatalf("fast output = %q, want hello fast", fastRes.Output)
	}
	if got := mgr.List(); len(got) != 0 {
		t.Fatalf("List() after fast run = %d, want 0", len(got))
	}

	// Slow command exceeds soft timeout: promoted, stays in List(), Wait returns on exit.
	t.Setenv("PROCMAN_EPHEMERAL_HELPER", "slow")
	slowRes, err := mgr.RunOrPromote(context.Background(), StartOptions{
		Argv: []string{os.Args[0], "-test.run=TestRunOrPromoteFastAndSlow"},
	}, 100*time.Millisecond)
	if err != nil {
		t.Fatalf("slow RunOrPromote: %v", err)
	}
	if !slowRes.Promoted {
		t.Fatalf("slow command was not promoted")
	}
	if !nameRE.MatchString(slowRes.Info.Name) {
		t.Fatalf("promoted name %q invalid", slowRes.Info.Name)
	}

	// Short Wait timeout returns done=false while still running.
	if _, done, err := mgr.Wait(context.Background(), slowRes.Info.Name, 50*time.Millisecond); err != nil {
		t.Fatalf("Wait short: %v", err)
	} else if done {
		t.Fatalf("Wait short returned done=true too early")
	}

	// Subsequent Wait blocks until exit and reports done=true.
	info, done, err := mgr.Wait(context.Background(), slowRes.Info.Name, 3*time.Second)
	if err != nil {
		t.Fatalf("Wait finish: %v", err)
	}
	if !done || info.Running || info.ExitCode != 0 {
		t.Fatalf("Wait finish = (done=%v, running=%v, exit=%d), want (true, false, 0)", done, info.Running, info.ExitCode)
	}
	_, logs, err := mgr.Logs(slowRes.Info.Name, 50, 0)
	if err != nil {
		t.Fatalf("Logs after Wait: %v", err)
	}
	var joined strings.Builder
	for _, l := range logs.Lines {
		joined.WriteString(l.Text + "\n")
	}
	if !strings.Contains(joined.String(), "finished slow") {
		t.Fatalf("logs = %q, want finished slow", joined.String())
	}
}
