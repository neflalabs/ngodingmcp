package workspace

import (
	"errors"
	"strings"
	"testing"
)

func TestAudit36_R21_SafeErrorRedactsOutsideHostPaths(t *testing.T) {
	root := t.TempDir()
	ws, err := New(root, 0)
	if err != nil {
		t.Fatal(err)
	}
	orig := errors.New("open /tmp/host-secret/loot: permission denied")
	safe := ws.SafeError(orig)
	if strings.Contains(safe.Error(), "/tmp/host-secret/loot") {
		t.Fatalf("R-21: SafeError leaked host path: %q", safe.Error())
	}
	if !errors.Is(safe, orig) {
		t.Fatalf("R-21: SafeError broke errors.Is wrapping")
	}
}
