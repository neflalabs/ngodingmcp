package runner

import (
	"os"
	"sync/atomic"
	"testing"
	"time"
)

func TestYoloEnableDisableAndDurations(t *testing.T) {
	r, err := New(Options{Root: t.TempDir(), Tier: TierOps})
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	if active, _ := r.YoloStatus(); active {
		t.Fatal("yolo must be inactive by default")
	}

	for _, bad := range []time.Duration{0, -time.Minute, time.Minute, 3 * time.Minute, 30 * time.Minute, time.Hour} {
		if err := r.EnableYolo(bad); err == nil {
			t.Errorf("EnableYolo(%s) expected error, got nil", bad)
		}
	}

	for _, good := range []time.Duration{5 * time.Minute, 10 * time.Minute, 15 * time.Minute, 20 * time.Minute} {
		if err := r.EnableYolo(good); err != nil {
			t.Errorf("EnableYolo(%s) unexpected error: %v", good, err)
		}
		active, exp := r.YoloStatus()
		if !active {
			t.Fatalf("EnableYolo(%s): YoloStatus active = false", good)
		}
		if time.Until(exp) <= 0 || time.Until(exp) > good+time.Second {
			t.Errorf("EnableYolo(%s): unexpected expiry %v", good, exp)
		}
		r.DisableYolo()
		if active, _ := r.YoloStatus(); active {
			t.Fatalf("DisableYolo failed to deactivate")
		}
	}
}

func TestYoloAutoExpiry(t *testing.T) {
	r, err := New(Options{Root: t.TempDir(), Tier: TierOps})
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	// Simulate an already-expired deadline directly in memory.
	r.yoloUntil.Store(time.Now().Add(-time.Second).UnixNano())
	if active, _ := r.YoloStatus(); active {
		t.Fatal("expired yolo must report inactive")
	}
	if r.yoloUntil.Load() != 0 {
		t.Fatal("expired yoloUntil must be cleared to 0")
	}
	if err := r.Check([]string{"systemctl", "--user", "status", "ngodingmcp"}); err == nil {
		t.Fatal("expired yolo must fall back to normal allowlist")
	}
}

func TestYoloCheckBypassesAndDenylist(t *testing.T) {
	r, err := New(Options{
		Root:       t.TempDir(),
		Tier:       TierOps,
		CustomDeny: []string{"docker compose down"},
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	// Outside YOLO, unallowlisted command and outside paths are rejected.
	if err := r.Check([]string{"systemctl", "--user", "status", "ngodingmcp"}); err == nil {
		t.Fatal("expected systemctl to be blocked outside yolo")
	}
	if err := r.Check([]string{"cat", "/tmp/example.log"}); err == nil {
		t.Fatal("expected outside path to be blocked outside yolo")
	}

	if err := r.EnableYolo(5 * time.Minute); err != nil {
		t.Fatalf("EnableYolo: %v", err)
	}

	// Allowed during YOLO (bypass allowlist, outside paths, and blocked flags).
	allowed := [][]string{
		{"systemctl", "--user", "status", "ngodingmcp"},
		{"./ngodingmcp", "restart"},
		{"cat", "/tmp/example.log"},
		{"jq", ".", "/var/log/app.json"},
		{"rm", "-rf", "dist"},
		{"git", "diff", "--no-index", "a", "b"},
	}
	for _, argv := range allowed {
		if err := r.Check(argv); err != nil {
			t.Errorf("yolo should allow %v, got error: %v", argv, err)
		}
	}

	home, _ := os.UserHomeDir()
	// Always blocked during YOLO: customDeny + fatal denylist.
	denied := [][]string{
		{"docker", "compose", "down"},
		{"sudo", "ls"},
		{"/usr/bin/sudo", "id"},
		{"su", "-"},
		{"pkexec", "sh"},
		{"doas", "id"},
		{"mkfs.ext4", "/dev/sda1"},
		{"mkfs", "/dev/sdb"},
		{"dd", "if=/dev/zero", "of=/dev/sda"},
		{"rm", "-rf", "/"},
		{"rm", "-rf", "/*"},
		{"rm", "-Rf", "~"},
		{"rm", "--recursive", "$HOME"},
	}
	if home != "" {
		denied = append(denied, []string{"rm", "-rf", home})
	}
	for _, argv := range denied {
		if err := r.Check(argv); err == nil {
			t.Errorf("yolo must block %v", argv)
		}
	}
}

func TestYoloSharedStateAcrossRunners(t *testing.T) {
	var shared atomic.Int64
	uiRunner, err := New(Options{Root: t.TempDir(), Tier: TierRead, YoloUntil: &shared})
	if err != nil {
		t.Fatal(err)
	}
	pooledRunner, err := New(Options{Root: t.TempDir(), Tier: TierOps, CustomDeny: []string{"docker compose down"}, YoloUntil: &shared})
	if err != nil {
		t.Fatal(err)
	}

	if err := pooledRunner.Check([]string{"go", "get", "modernc.org/sqlite"}); err == nil {
		t.Fatal("expected go get to be blocked before YOLO is enabled")
	}

	if err := uiRunner.EnableYolo(5 * time.Minute); err != nil {
		t.Fatal(err)
	}
	if active, _ := pooledRunner.YoloStatus(); !active {
		t.Fatal("expected pooled runner to observe YOLO enabled on uiRunner")
	}
	if err := pooledRunner.Check([]string{"go", "get", "modernc.org/sqlite"}); err != nil {
		t.Fatalf("expected pooled runner to allow go get during shared YOLO: %v", err)
	}
	if err := pooledRunner.Check([]string{"docker", "compose", "down"}); err == nil {
		t.Fatal("expected customDeny to remain blocked during shared YOLO")
	}
	if err := pooledRunner.Check([]string{"sudo", "ls"}); err == nil {
		t.Fatal("expected fatal denylist to remain blocked during shared YOLO")
	}

	uiRunner.DisableYolo()
	if active, _ := pooledRunner.YoloStatus(); active {
		t.Fatal("expected pooled runner to observe YOLO disabled on uiRunner")
	}
	if err := pooledRunner.Check([]string{"go", "get", "modernc.org/sqlite"}); err == nil {
		t.Fatal("expected go get to be blocked after YOLO is disabled")
	}
}
