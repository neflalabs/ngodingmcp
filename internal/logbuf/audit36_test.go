package logbuf

import (
	"log/slog"
	"strings"
	"testing"
)

func TestAudit36_R02_RedactsBootstrapAndSetupPath(t *testing.T) {
	buf := New(16)
	logger := slog.New(NewHandler(nil, buf))
	logger.Info("onboarding", "setup_path", "/onboarding?bootstrap=secret-bootstrap-token-123", "url", "https://host/onboarding?bootstrap=secret-bootstrap-token-123")

	entries := buf.Snapshot(1)
	if len(entries) != 1 {
		t.Fatalf("expected 1 log entry, got %d", len(entries))
	}
	if sp, _ := entries[0].Attrs["setup_path"].(string); strings.Contains(sp, "secret-bootstrap-token-123") {
		t.Fatalf("R-02: setup_path leaked bootstrap token: %q", sp)
	}
	if u, _ := entries[0].Attrs["url"].(string); strings.Contains(u, "secret-bootstrap-token-123") {
		t.Fatalf("R-02: url query leaked bootstrap token: %q", u)
	}
}
