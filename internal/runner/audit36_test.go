package runner

import (
	"testing"
	"time"
)

func newAudit36Runner(t *testing.T) *Runner {
	t.Helper()
	r, err := New(Options{Root: t.TempDir(), Allowlist: []string{"git"}})
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestAudit36_R11_GitGlobalFlagsDoNotBypassGuard(t *testing.T) {
	r := newAudit36Runner(t)
	blocked := [][]string{
		{"git", "--no-pager", "clone", "-u", "evil", "https://example.com/a.git"},
		{"git", "-C", ".", "clone", "-u=evil", "https://example.com/a.git"},
		{"git", "--config-env", "foo=BAR", "status"},
		{"git", "--config-env=foo=BAR", "status"},
		{"git", "--exec-path=/tmp", "status"},
	}
	for _, argv := range blocked {
		if err := r.Check(argv); err == nil {
			t.Errorf("R-11: expected %v to be blocked", argv)
		}
	}
}

func TestAudit36_R12_YoloBlocksWrappedFatalCommands(t *testing.T) {
	r := newAudit36Runner(t)
	if err := r.EnableYolo(5 * time.Minute); err != nil {
		t.Fatalf("EnableYolo: %v", err)
	}
	blocked := [][]string{
		{"env", "rm", "-rf", "/"},
		{"env", "FOO=1", "rm", "-rf", "/"},
		{"sh", "-c", "rm -rf /"},
		{"bash", "-lc", "echo ok; rm -rf /"},
		{"busybox", "rm", "-rf", "/"},
		{"env", "sudo", "id"},
		{"sh", "-c", "mkfs.ext4 /dev/sda1"},
	}
	for _, argv := range blocked {
		if err := r.Check(argv); err == nil {
			t.Errorf("R-12: expected wrapped fatal command %v to be blocked in YOLO mode", argv)
		}
	}

	allowed := [][]string{
		{"env", "FOO=1", "echo", "hello"},
		{"sh", "-c", "echo hello"},
	}
	for _, argv := range allowed {
		if err := r.Check(argv); err != nil {
			t.Errorf("R-12: expected benign wrapped command %v to be allowed in YOLO mode, got %v", argv, err)
		}
	}
}
