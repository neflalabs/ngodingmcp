package handoff

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"
)

func TestStoreConcurrentSavesAndSlotEviction(t *testing.T) {
	dir := t.TempDir()
	s := NewStore(dir)
	root := "/tmp/ws-alpha"

	// Criterion 6: concurrent saves to distinct slots must all survive.
	var wg sync.WaitGroup
	slots := []string{"task/a.md", "task/b.md", "task/c.md", "task/d.md"}
	for _, slot := range slots {
		wg.Add(1)
		go func(sl string) {
			defer wg.Done()
			if _, err := s.Save(root, HandoffNote{
				TaskRef:    sl,
				Summary:    "working on " + sl,
				FromClient: "tok-1",
			}, nil, nil); err != nil {
				t.Errorf("Save(%s): %v", sl, err)
			}
		}(slot)
	}
	wg.Wait()

	sf, exists, err := s.Load(root)
	if err != nil || !exists {
		t.Fatalf("Load: exists=%v err=%v", exists, err)
	}
	if len(sf.Notes) != len(slots) {
		t.Fatalf("got %d notes, want %d", len(sf.Notes), len(slots))
	}

	// File mode must be 0600.
	info, err := os.Stat(s.PathForKey(KeyForRoot(root)))
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("mode = %o, want 0600", info.Mode().Perm())
	}

	// Criterion 7: repeated saves to one slot do not evict other slots.
	for i := 0; i < 6; i++ {
		if _, err := s.Save(root, HandoffNote{
			TaskRef:    "task/a.md",
			Summary:    "checkpoint",
			FromClient: "tok-1",
		}, nil, nil); err != nil {
			t.Fatal(err)
		}
	}
	sf, _, err = s.Load(root)
	if err != nil || len(sf.Notes) != 4 {
		t.Fatalf("after same-slot checkpoints: len=%d err=%v, want 4", len(sf.Notes), err)
	}

	// Mark task/b.md done, fill 5th slot, then add 6th -> done slot evicted first.
	if _, err := s.Save(root, HandoffNote{
		TaskRef:    "task/b.md",
		Status:     StatusDone,
		Summary:    "finished b",
		FromClient: "tok-1",
	}, nil, nil); err != nil {
		t.Fatal(err)
	}
	for _, sl := range []string{"task/e.md", "task/f.md"} {
		if _, err := s.Save(root, HandoffNote{
			TaskRef:    sl,
			Status:     StatusInProgress,
			Summary:    "active " + sl,
			FromClient: "tok-1",
		}, nil, nil); err != nil {
			t.Fatal(err)
		}
	}
	sf, _, err = s.Load(root)
	if err != nil || len(sf.Notes) != MaxSlots {
		t.Fatalf("after overflow: len=%d err=%v, want %d", len(sf.Notes), err, MaxSlots)
	}
	for _, n := range sf.Notes {
		if n.Slot == "task/b.md" {
			t.Fatalf("expected done slot task/b.md to be evicted first")
		}
	}
}

func TestStoreCorruptRecoveryAndCollision(t *testing.T) {
	dir := t.TempDir()
	s := NewStore(dir)
	root := "/tmp/ws-beta"
	target := s.PathForKey(KeyForRoot(root))

	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(target, []byte("{corrupt json"), 0o600); err != nil {
		t.Fatal(err)
	}

	// Criterion 11: Load returns ErrCorruptStore cleanly.
	if _, _, err := s.Load(root); !errors.Is(err, ErrCorruptStore) {
		t.Fatalf("Load corrupt = %v, want ErrCorruptStore", err)
	}

	// Save backs up corrupt file to .bak and writes valid store.
	if _, err := s.Save(root, HandoffNote{Summary: "recovered", FromClient: "tok-2"}, nil, nil); err != nil {
		t.Fatalf("Save after corrupt: %v", err)
	}
	if _, err := os.Stat(target + ".bak"); err != nil {
		t.Fatalf("expected .bak backup: %v", err)
	}

	// Workspace mismatch returns ErrWorkspaceCollision and refuses overwrite/clear.
	if err := os.WriteFile(target, []byte(`{"version":1,"workspace":"/tmp/other","notes":[]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.Load(root); !errors.Is(err, ErrWorkspaceCollision) {
		t.Fatalf("Load mismatch = %v, want ErrWorkspaceCollision", err)
	}
	if _, err := s.Save(root, HandoffNote{Summary: "x", FromClient: "tok-2"}, nil, nil); !errors.Is(err, ErrWorkspaceCollision) {
		t.Fatalf("Save mismatch = %v, want ErrWorkspaceCollision", err)
	}
	if err := s.Clear(root); !errors.Is(err, ErrWorkspaceCollision) {
		t.Fatalf("Clear mismatch = %v, want ErrWorkspaceCollision", err)
	}
}

func TestNormalizeTaskRefRedactionAndSelectActive(t *testing.T) {
	isSens := func(p string) bool { return strings.HasPrefix(p, ".env") }

	got, err := NormalizeTaskRef(`.\docs\task.md`, isSens)
	if err != nil || got != "docs/task.md" {
		t.Fatalf("NormalizeTaskRef = (%q, %v), want (docs/task.md, nil)", got, err)
	}
	for _, bad := range []string{"/abs/path.md", "../escape.md", `..\escape.md`, ".", "..", ".env"} {
		if _, err := NormalizeTaskRef(bad, isSens); !errors.Is(err, ErrInvalidTaskRef) {
			t.Errorf("NormalizeTaskRef(%q) = %v, want ErrInvalidTaskRef", bad, err)
		}
	}

	// Criterion 13: secrets redacted and long summary truncated cleanly.
	raw := "Bearer eyJhbGciOiJIUzI1NiJ9 ngm_1234567890 sk-abcdefghijkl API_KEY=supersecret https://user:pass@github.com/a/b.git"
	red := RedactSecrets(raw)
	for _, secret := range []string{"eyJhbGciOiJIUzI1NiJ9", "ngm_1234567890", "sk-abcdefghijkl", "supersecret", "user:pass"} {
		if strings.Contains(red, secret) {
			t.Errorf("secret %q leaked in %q", secret, red)
		}
	}

	// SelectActiveNote prefers newest non-done note and truncates older summary.
	longSummary := strings.Repeat("a", 150)
	now := time.Now().UTC()
	notes := []HandoffNote{
		{Slot: "done-slot", Status: StatusDone, Summary: longSummary, FromClient: "c1", UpdatedAt: now},
		{Slot: "active-slot", Status: StatusInProgress, Summary: "still working", FromClient: "c2", UpdatedAt: now.Add(-time.Minute)},
	}
	active, older := SelectActiveNote(notes)
	if active == nil || active.Slot != "active-slot" {
		t.Fatalf("active = %+v, want active-slot", active)
	}
	if len(older) != 1 || utf8.RuneCountInString(older[0]) > 200 || !strings.Contains(older[0], "…") {
		t.Fatalf("unexpected older note: %q", older)
	}

	// Clear removes a matching store file.
	dir := t.TempDir()
	s := NewStore(dir)
	root := filepath.Join(dir, "ws")
	if _, err := s.Save(root, HandoffNote{Summary: "ok", FromClient: "c1"}, nil, nil); err != nil {
		t.Fatal(err)
	}
	if err := s.Clear(root); err != nil {
		t.Fatalf("Clear: %v", err)
	}
	if _, exists, err := s.Load(root); err != nil || exists {
		t.Fatalf("after Clear: exists=%v err=%v", exists, err)
	}
}
