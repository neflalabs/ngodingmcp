package mcpserver_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"ngodingmcp/internal/audit"
	"ngodingmcp/internal/auth"
	"ngodingmcp/internal/mcpserver"
	"ngodingmcp/internal/workspace"
)

func TestScopeAndAuditMiddleware(t *testing.T) {
	root := t.TempDir()
	ws, err := workspace.New(root, 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := ws.WriteFile("hello.txt", "world\n"); err != nil {
		t.Fatal(err)
	}
	auditPath := filepath.Join(t.TempDir(), "audit.jsonl")
	aud := audit.New(auditPath)

	s := mcpserver.NewWithOptions(ws, "test", mcpserver.Options{Audit: aud})
	serverT, clientT := mcp.NewInMemoryTransports()

	roCtx := auth.WithPrincipal(context.Background(), auth.ReadOnlyPrincipal("key:ro1", "reader", "api_key"))
	if _, err := s.Connect(roCtx, serverT, nil); err != nil {
		t.Fatal(err)
	}
	client := mcp.NewClient(&mcp.Implementation{Name: "test-client", Version: "1.0.0"}, nil)
	session, err := client.Connect(roCtx, clientT, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = session.Close() })

	// Read-only tool succeeds.
	res, err := session.CallTool(roCtx, &mcp.CallToolParams{
		Name:      "read_file",
		Arguments: map[string]any{"path": "hello.txt"},
	})
	if err != nil || res.IsError {
		t.Fatalf("read_file failed: err=%v res=%+v", err, res)
	}

	// Write tool is rejected for read-only principal.
	_, err = session.CallTool(roCtx, &mcp.CallToolParams{
		Name:      "write_file",
		Arguments: map[string]any{"path": "hello.txt", "content": "hacked"},
	})
	if err == nil || !strings.Contains(err.Error(), auth.ErrInsufficientScope.Error()) {
		t.Fatalf("expected insufficient_scope error, got %v", err)
	}
	_ = errors.Is(err, auth.ErrInsufficientScope)

	// Audit file has entries with principal_id and auth_method.
	raw, err := os.ReadFile(auditPath)
	if err != nil {
		t.Fatalf("ReadFile audit: %v", err)
	}
	lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
	if len(lines) < 2 {
		t.Fatalf("expected >= 2 audit lines, got %d:\n%s", len(lines), string(raw))
	}
	var e audit.Entry
	if err := json.Unmarshal([]byte(lines[0]), &e); err != nil {
		t.Fatal(err)
	}
	if e.PrincipalID != "key:ro1" || e.AuthMethod != "api_key" || e.Tool != "read_file" || e.Result != "ok" {
		t.Fatalf("unexpected audit entry: %+v", e)
	}
}
