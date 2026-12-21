package mcpserver

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"ngodingmcp/internal/workspace"
)

// raceWriteWorkspace simulates a Web UI write landing immediately before the
// conditional mutation runs. The handler must pass expected_hash through the
// same write lock as the mutation so the stale precondition is rejected.
type raceWriteWorkspace struct {
	Workspace
	ws *workspace.Workspace
}

func (h *raceWriteWorkspace) ReplaceTextIfHash(rel, old, new string, all bool, expected string) (string, int, error) {
	if _, _, err := h.ws.WriteFileFrom("webui", rel, "alpha GAMMA\n"); err != nil {
		return "", 0, err
	}
	return h.Workspace.ReplaceTextIfHash(rel, old, new, all, expected)
}

func TestReplaceTextRejectsStaleExpectedHashAfterConcurrentWrite(t *testing.T) {
	ws, err := workspace.New(t.TempDir(), 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := ws.WriteFile("a.txt", "alpha beta\n"); err != nil {
		t.Fatal(err)
	}
	hash, err := ws.FileHash("a.txt")
	if err != nil {
		t.Fatal(err)
	}
	hw := &raceWriteWorkspace{Workspace: ws, ws: ws}
	srv := mcp.NewServer(&mcp.Implementation{Name: "test", Version: "1"}, nil)
	addReplaceText(srv, hw)
	serverT, clientT := mcp.NewInMemoryTransports()
	ctx := context.Background()
	if _, err := srv.Connect(ctx, serverT, nil); err != nil {
		t.Fatal(err)
	}
	client := mcp.NewClient(&mcp.Implementation{Name: "client", Version: "1"}, nil)
	session, err := client.Connect(ctx, clientT, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()

	args, _ := json.Marshal(map[string]any{
		"path":          "a.txt",
		"old":           "alpha",
		"new":           "DELTA",
		"expected_hash": hash,
	})
	res, callErr := session.CallTool(ctx, &mcp.CallToolParams{Name: "replace_text", Arguments: json.RawMessage(args)})
	if callErr != nil {
		t.Fatal(callErr)
	}
	if res == nil || !res.IsError {
		t.Fatalf("replace_text accepted stale expected_hash; result=%+v", res)
	}
	final, err := ws.ReadFile("a.txt", 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	if final.Content != "alpha GAMMA\n" {
		t.Fatalf("final content = %q, want Web UI write preserved", final.Content)
	}
}
