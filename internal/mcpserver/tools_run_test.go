package mcpserver_test

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"ngodingmcp/internal/mcpserver"
	"ngodingmcp/internal/runner"
	"ngodingmcp/internal/workspace"
)

func TestRunCommandTimeoutSemantics(t *testing.T) {
	if os.Getenv("MCP_RUN_HELPER") == "1" {
		time.Sleep(5 * time.Second)
		return
	}
	t.Setenv("MCP_RUN_HELPER", "1")

	call := func(serverTimeout time.Duration, timeoutSeconds int) *mcp.CallToolResult {
		t.Helper()
		root := t.TempDir()
		ws, err := workspace.New(root, 1<<20)
		if err != nil {
			t.Fatalf("workspace.New: %v", err)
		}
		run, err := runner.New(runner.Options{
			Root:      root,
			Allowlist: []string{os.Args[0]},
			Timeout:   serverTimeout,
		})
		if err != nil {
			t.Fatalf("runner.New: %v", err)
		}
		s := mcpserver.NewWithOptions(ws, "test", mcpserver.Options{Runner: run})
		ctx := context.Background()
		serverT, clientT := mcp.NewInMemoryTransports()
		if _, err := s.Connect(ctx, serverT, nil); err != nil {
			t.Fatalf("server.Connect: %v", err)
		}
		client := mcp.NewClient(&mcp.Implementation{Name: "test-client", Version: "1.0.0"}, nil)
		session, err := client.Connect(ctx, clientT, nil)
		if err != nil {
			t.Fatalf("client.Connect: %v", err)
		}
		defer session.Close()

		res, err := session.CallTool(ctx, &mcp.CallToolParams{
			Name: "run_command",
			Arguments: mustMarshal(t, map[string]any{
				"command":         os.Args[0],
				"args":            []string{"-test.run=TestRunCommandTimeoutSemantics"},
				"timeout_seconds": timeoutSeconds,
			}),
		})
		if err != nil {
			t.Fatalf("run_command CallTool: %v", err)
		}
		return res
	}

	// timeout_seconds above the server limit is capped by the runner, so the
	// result must stay a timedOut transcript showing the server timeout.
	capped := call(300*time.Millisecond, 1)
	if capped.IsError {
		t.Fatalf("capped timeout returned tool error: %s", getTextContent(capped))
	}
	if text := getTextContent(capped); !strings.Contains(text, "timed out after 300ms") {
		t.Errorf("capped timeout text = %q, want server timeout", text)
	}

	// timeout_seconds below the server limit is a caller deadline and remains
	// an error, not a timedOut result.
	shorter := call(5*time.Second, 1)
	if !shorter.IsError {
		t.Fatalf("short timeout should be a tool error: %s", getTextContent(shorter))
	}
	if text := getTextContent(shorter); !strings.Contains(text, "caller deadline exceeded") {
		t.Errorf("short timeout text = %q, want caller deadline exceeded", text)
	}
}
