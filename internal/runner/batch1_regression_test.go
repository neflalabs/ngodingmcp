package runner

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestBatch1GluedShortFlagSymlinkEscapeBlocked(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(root, "link")); err != nil {
		t.Skipf("symlink unsupported: %v", err)
	}
	prefix, exact := DefaultPolicy()
	r, err := New(Options{Root: root, Allowlist: prefix, ExactAllowlist: exact})
	if err != nil {
		t.Fatal(err)
	}
	if err := r.checkOutsidePaths([]string{"docker", "compose", "config", "-olink/out.yml"}); !errors.Is(err, ErrNotAllowed) {
		t.Fatalf("err = %v, want ErrNotAllowed for glued short flag symlink escape", err)
	}
}
