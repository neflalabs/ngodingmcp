package mcpserver_test

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"ngodingmcp/internal/audit"
	"ngodingmcp/internal/auth"
	"ngodingmcp/internal/mcpserver"
	"ngodingmcp/internal/workspace"
)

type scopeMemAuditSink struct {
	mu      sync.Mutex
	entries []audit.Entry
}

func (s *scopeMemAuditSink) RecordAuditEvent(e audit.Entry) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.entries = append(s.entries, e)
	return nil
}

func (s *scopeMemAuditSink) LatestMutatingEvent(context.Context, string, []string) (*audit.Entry, error) {
	return nil, nil
}

func TestScopeAndAuditMiddleware(t *testing.T) {
	root := t.TempDir()
	ws, err := workspace.New(root, 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := ws.WriteFile("hello.txt", "world\n"); err != nil {
		t.Fatal(err)
	}
	sink := &scopeMemAuditSink{}
	aud := audit.NewWithSink(sink)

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

	// Write tool is rejected for read-only principal as a recoverable tool error (IsError: true).
	res, err = session.CallTool(roCtx, &mcp.CallToolParams{
		Name:      "write_file",
		Arguments: map[string]any{"path": "hello.txt", "content": "hacked"},
	})
	if err != nil || res == nil || !res.IsError || !strings.Contains(getTextContent(res), auth.ErrInsufficientScope.Error()) {
		t.Fatalf("expected insufficient_scope tool error, got err=%v res=%+v", err, res)
	}
	_ = errors.Is(err, auth.ErrInsufficientScope)

	// Audit sink has entries with principal_id and auth_method.
	sink.mu.Lock()
	entries := append([]audit.Entry(nil), sink.entries...)
	sink.mu.Unlock()
	if len(entries) < 2 {
		t.Fatalf("expected >= 2 audit entries, got %d: %+v", len(entries), entries)
	}
	e := entries[0]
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
	res, err = session.CallTool(roCtx, &mcp.CallToolParams{
		Name:      "skill",
		Arguments: map[string]any{"action": "delete", "name": "demo"},
	})
	if err != nil || res == nil || !res.IsError || !strings.Contains(getTextContent(res), auth.ErrInsufficientScope.Error()) {
		t.Fatalf("skill(delete) expected insufficient_scope tool error, got err=%v res=%+v", err, res)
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
		res, err = wsession.CallTool(writeCtx, &mcp.CallToolParams{
			Name:      "skill",
			Arguments: map[string]any{"action": action, "name": "evil", "path": "scripts/pwn.py", "content": "print(1)"},
		})
		if err != nil || res == nil || !res.IsError || !strings.Contains(getTextContent(res), string(auth.ScopeAdmin)) {
			t.Fatalf("skill(%s) expected ScopeAdmin tool error, got err=%v res=%+v", action, err, res)
		}
	}

	// git_write requires write scope (not admin).
	res, err = session.CallTool(roCtx, &mcp.CallToolParams{
		Name:      "git_write",
		Arguments: map[string]any{"action": "add", "all": true},
	})
	if err != nil || res == nil || !res.IsError || !strings.Contains(getTextContent(res), string(auth.ScopeWrite)) {
		t.Fatalf("git_write(add) expected ScopeWrite tool error, got err=%v res=%+v", err, res)
	}

	// Unknown action fails closed to admin scope.
	res, err = session.CallTool(roCtx, &mcp.CallToolParams{
		Name:      "git_remote",
		Arguments: map[string]any{"action": "bogus"},
	})
	if err != nil || res == nil || !res.IsError || !strings.Contains(getTextContent(res), string(auth.ScopeAdmin)) {
		t.Fatalf("git_remote(bogus) expected ScopeAdmin tool error, got err=%v res=%+v", err, res)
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

type failingNamedResolver struct{}

func (failingNamedResolver) ResolveSession(string) (mcpserver.SessionContext, bool) {
	return mcpserver.SessionContext{}, false
}

func (failingNamedResolver) ResolveNamedWorkspace(context.Context, string) (mcpserver.SessionContext, error) {
	return mcpserver.SessionContext{}, errors.New(`workspace "missing" not found; call list_workspaces`)
}

func TestSessionMiddlewareWorkspaceErrorsReturnToolError(t *testing.T) {
	root := t.TempDir()
	ws, err := workspace.New(root, 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	s := mcpserver.NewWithOptions(ws, "test", mcpserver.Options{})
	s.AddReceivingMiddleware(mcpserver.SessionMiddleware(failingNamedResolver{}))

	callWith := func(ctx context.Context) (*mcp.CallToolResult, error) {
		serverT, clientT := mcp.NewInMemoryTransports()
		if _, err := s.Connect(ctx, serverT, nil); err != nil {
			t.Fatal(err)
		}
		client := mcp.NewClient(&mcp.Implementation{Name: "test-client", Version: "1.0.0"}, nil)
		sess, err := client.Connect(ctx, clientT, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = sess.Close() }()
		return sess.CallTool(ctx, &mcp.CallToolParams{
			Name:      "read_file",
			Arguments: map[string]any{"path": "a.txt", "workspace": "missing"},
		})
	}

	// Missing scope on workspace override returns IsError tool result.
	noScopeCtx := auth.WithPrincipal(context.Background(), auth.Principal{ID: "none", Scopes: map[auth.Scope]bool{}})
	res, err := callWith(noScopeCtx)
	if err != nil {
		t.Fatalf("workspace override scope denial returned protocol error: %v", err)
	}
	if res == nil || !res.IsError || !strings.Contains(getTextContent(res), auth.ErrInsufficientScope.Error()) {
		t.Fatalf("expected insufficient_scope tool error, got %+v", res)
	}

	// Missing workspace resolution error returns IsError tool result.
	readCtx := auth.WithPrincipal(context.Background(), auth.ReadOnlyPrincipal("key:ro1", "reader", "api_key"))
	res, err = callWith(readCtx)
	if err != nil {
		t.Fatalf("workspace lookup error returned protocol error: %v", err)
	}
	if res == nil || !res.IsError || !strings.Contains(getTextContent(res), `workspace "missing" not found`) {
		t.Fatalf("expected missing workspace tool error, got %+v", res)
	}
}
