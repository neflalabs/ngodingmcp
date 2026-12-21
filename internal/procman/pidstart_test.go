//go:build linux

package procman

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"ngodingmcp/internal/runner"
)

func TestPIDStartTicksAndMismatchRejectsAdoption(t *testing.T) {
	pid := os.Getpid()
	ticks, ok := pidStartTicks(pid)
	if !ok || ticks == 0 {
		t.Fatalf("pidStartTicks(%d) = (%d, %v), want (>0, true)", pid, ticks, ok)
	}

	root := t.TempDir()
	r, err := runner.New(runner.Options{Root: root, Tier: runner.TierOps})
	if err != nil {
		t.Fatal(err)
	}
	statePath := filepath.Join(t.TempDir(), "processes.json")
	items := []persistedProcess{
		{
			Name:       "recycled",
			Argv:       []string{"sleep", "60"},
			PID:        pid,
			StartTicks: ticks + 999, // simulate OS PID reuse
			StartedAt:  time.Now().Add(-time.Minute),
			Running:    true,
			Ready:      true,
		},
	}
	data, err := json.Marshal(items)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(statePath, data, 0o600); err != nil {
		t.Fatal(err)
	}

	m, err := New(Options{Runner: r, StatePath: statePath})
	if err != nil {
		t.Fatal(err)
	}

	p := m.procs["recycled"]
	if p == nil {
		t.Fatal("expected persisted process entry to be loaded")
	}
	if p.info().Running {
		t.Fatal("loadState must NOT adopt alive PID when StartTicks mismatches")
	}
}
