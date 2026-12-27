package procman

import (
	"path/filepath"
	"testing"
	"time"

	"ngodingmcp/internal/runner"
)

func TestLogBufferReadDoesNotDuplicatePartial(t *testing.T) {
	b := newLogBuffer(4096)
	b.Write([]byte("hello\npart"))
	r1 := b.Read(100, 0)
	if len(r1.Lines) != 2 {
		t.Fatalf("first Read lines = %+v, want 2", r1.Lines)
	}
	r2 := b.Read(100, r1.NextSeq)
	if len(r2.Lines) != 0 {
		t.Fatalf("second Read(%d) duplicated partial line: %+v", r1.NextSeq, r2.Lines)
	}
}

func TestRemoveAndClearExitedPersistState(t *testing.T) {
	root := t.TempDir()
	statePath := filepath.Join(t.TempDir(), "processes.json")
	run, err := runner.New(runner.Options{Root: root, Allowlist: []string{"true"}})
	if err != nil {
		t.Fatal(err)
	}
	m, err := New(Options{
		Root:         root,
		Runner:       run,
		StatePath:    statePath,
		MaxProcesses: 4,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer m.Shutdown(t.Context())

	if _, err := m.Start("p1", []string{"true"}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := m.Wait(t.Context(), "p1", 5*time.Second); err != nil {
		t.Fatal(err)
	}
	if err := m.RemoveExited("p1"); err != nil {
		t.Fatal(err)
	}

	m2, err := New(Options{
		Root:         root,
		Runner:       run,
		StatePath:    statePath,
		MaxProcesses: 4,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer m2.Shutdown(t.Context())
	for _, info := range m2.List() {
		if info.Name == "p1" {
			t.Fatalf("removed process p1 resurrected after reload: %+v", info)
		}
	}
}
