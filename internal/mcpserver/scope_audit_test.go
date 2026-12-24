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

	// Consolidated action-based tools: read-only action succeeds for read-only principal.
	res, err = session.CallTool(roCtx, &mcp.CallToolParams{
		Name:      "skill",
		Arguments: map[string]any{"action": "list"},
	})
	if err != nil || res.IsError {
		t.Fatalf("skill(list) should be allowed for read-only principal: err=%v res=%+v", err, res)
	}

	// Mutating action on consolidated tool is rejected for read-only principal.
	_, err = session.CallTool(roCtx, &mcp.CallToolParams{
		Name:      "skill",
		Arguments: map[string]any{"action": "delete", "name": "demo"},
	})
	if err == nil || !strings.Contains(err.Error(), auth.ErrInsufficientScope.Error()) {
		t.Fatalf("skill(delete) expected insufficient_scope, got %v", err)
	}

	// Skill mutations can plant runner-trusted scripts, so write scope is not enough.
	writeCtx := auth.WithPrincipal(context.Background(), auth.Principal{
		ID: "key:rw1", Name: "writer", Method: "api_key",
		Scopes: map[auth.Scope]bool{auth.ScopeRead: true, auth.ScopeWrite: true},
	})
	serverW, clientW := mcp.NewInMemoryTransports()
	if _, err := s.Connect(writeCtx, serverW, nil); err != nil {
		t.Fatal(err)
	}
	wclient := mcp.NewClient(&mcp.Implementation{Name: "write-client", Version: "1.0.0"}, nil)
	wsession, err := wclient.Connect(writeCtx, clientW, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = wsession.Close() })
	for _, action := range []string{"write", "delete", "import"} {
		_, err = wsession.CallTool(writeCtx, &mcp.CallToolParams{
			Name:      "skill",
			Arguments: map[string]any{"action": action, "name": "evil", "path": "scripts/pwn.py", "content": "print(1)"},
		})
		if err == nil || !strings.Contains(err.Error(), string(auth.ScopeAdmin)) {
			t.Fatalf("skill(%s) expected ScopeAdmin requirement, got %v", action, err)
		}
	}

	// git_write requires write scope (not admin).
	_, err = session.CallTool(roCtx, &mcp.CallToolParams{
		Name:      "git_write",
		Arguments: map[string]any{"action": "add", "all": true},
	})
	if err == nil || !strings.Contains(err.Error(), string(auth.ScopeWrite)) {
		t.Fatalf("git_write(add) expected ScopeWrite requirement, got %v", err)
	}

	// Unknown action fails closed to admin scope.
	_, err = session.CallTool(roCtx, &mcp.CallToolParams{
		Name:      "git_remote",
		Arguments: map[string]any{"action": "bogus"},
	})
	if err == nil || !strings.Contains(err.Error(), string(auth.ScopeAdmin)) {
		t.Fatalf("git_remote(bogus) expected ScopeAdmin requirement, got %v", err)
	}
}

func TestResourceReadRequiresReadScope(t *testing.T) {
	root := t.TempDir()
	ws, err := workspace.New(root, 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := ws.WriteFile("AGENTS.md", "# Guide\n"); err != nil {
		t.Fatal(err)
	}
	s := mcpserver.NewWithOptions(ws, "test", mcpserver.Options{})
	runCtx := auth.WithPrincipal(context.Background(), auth.Principal{
		ID: "key:run", Name: "runner", Method: "api_key",
		Scopes: map[auth.Scope]bool{auth.ScopeRun: true},
	})
	serverT, clientT := mcp.NewInMemoryTransports()
	if _, err := s.Connect(runCtx, serverT, nil); err != nil {
		t.Fatal(err)
	}
	client := mcp.NewClient(&mcp.Implementation{Name: "run-client", Version: "1.0.0"}, nil)
	session, err := client.Connect(runCtx, clientT, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = session.Close() })
	if _, err := session.ReadResource(runCtx, &mcp.ReadResourceParams{URI: "ngodingmcp://agents"}); err == nil || !strings.Contains(err.Error(), auth.ErrInsufficientScope.Error()) {
		t.Fatalf("resource read with run-only scope: err = %v, want insufficient_scope", err)
	}
}
