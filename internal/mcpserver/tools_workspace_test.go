package mcpserver_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"ngodingmcp/internal/mcpserver"
	"ngodingmcp/internal/workspace"
)

type fakeWorkspaceSwitcher struct {
	ws      *workspace.Workspace
	targets map[string]string // name -> root
	active  string
	running []string
	session string
	label   string
}

func (f *fakeWorkspaceSwitcher) ListWorkspaces(context.Context) (mcpserver.WorkspaceListResult, error) {
	items := []mcpserver.WorkspaceSummary{
		{Name: "alpha", Active: f.active == "alpha"},
		{Name: "beta", Active: f.active == "beta"},
		{Name: "gone", Missing: true},
	}
	return mcpserver.WorkspaceListResult{
		ActiveName:       f.active,
		Workspaces:       items,
		RunningProcesses: append([]string(nil), f.running...),
	}, nil
}

func (f *fakeWorkspaceSwitcher) SwitchWorkspace(ctx context.Context, name string, stopProcesses bool) (mcpserver.WorkspaceSwitchResult, error) {
	root, ok := f.targets[name]
	if !ok {
		return mcpserver.WorkspaceSwitchResult{}, errors.New("workspace not found")
	}
	if len(f.running) > 0 && !stopProcesses {
		return mcpserver.WorkspaceSwitchResult{}, errors.New("cannot switch workspace while processes are running (" + strings.Join(f.running, ", ") + "); retry with stop_processes=true")
	}
	switchCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	if err := f.ws.Switch(switchCtx, workspace.Settings{Root: root}, nil); err != nil {
		return mcpserver.WorkspaceSwitchResult{}, err
	}
	stopped := f.running
	f.running = nil
	f.active = name
	return mcpserver.WorkspaceSwitchResult{
		Name:             name,
		StoppedProcesses: stopped,
	}, nil
}

func (f *fakeWorkspaceSwitcher) SessionInfo(context.Context) (mcpserver.SessionInfoResult, error) {
	return mcpserver.SessionInfoResult{
		SessionID: f.session,
		Label:     f.label,
		Workspace: f.active,
	}, nil
}

func TestWorkspaceTools(t *testing.T) {
	alpha := t.TempDir()
	beta := t.TempDir()
	ws, err := workspace.New(alpha, 1<<20)
	if err != nil {
		t.Fatalf("workspace.New: %v", err)
	}
	switcher := &fakeWorkspaceSwitcher{
		ws:      ws,
		targets: map[string]string{"alpha": alpha, "beta": beta},
		active:  "alpha",
		running: []string{"dev"},
		session: "tok-0ead0123456789ab",
		label:   "Gemini allfine",
	}

	srv := mcpserver.NewWithOptions(ws, "test", mcpserver.Options{Workspaces: switcher})
	ctx := context.Background()
	serverT, clientT := mcp.NewInMemoryTransports()
	if _, err := srv.Connect(ctx, serverT, nil); err != nil {
		t.Fatalf("server.Connect: %v", err)
	}
	client := mcp.NewClient(&mcp.Implementation{Name: "test-client", Version: "1.0.0"}, nil)
	session, err := client.Connect(ctx, clientT, nil)
	if err != nil {
		t.Fatalf("client.Connect: %v", err)
	}
	t.Cleanup(func() { _ = session.Close() })

	// 1. list_workspaces shows names/status/processes and hides host paths.
	listRes, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "list_workspaces"})
	if err != nil {
		t.Fatalf("list_workspaces: %v", err)
	}
	listText := resultText(listRes)
	for _, want := range []string{"alpha (active)", "beta", "gone (missing)", "running processes: dev"} {
		if !strings.Contains(listText, want) {
			t.Errorf("list_workspaces missing %q in:\n%s", want, listText)
		}
	}
	for _, secret := range []string{alpha, beta} {
		if strings.Contains(listText, secret) {
			t.Errorf("list_workspaces leaked host path %q in:\n%s", secret, listText)
		}
	}

	// 1b. session_info reports short ID, token label and workspace without paths.
	infoRes, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "session_info"})
	if err != nil {
		t.Fatalf("session_info: %v", err)
	}
	infoText := resultText(infoRes)
	for _, want := range []string{"session: tok-0ead (Gemini allfine)", "workspace: alpha"} {
		if !strings.Contains(infoText, want) {
			t.Errorf("session_info missing %q in:\n%s", want, infoText)
		}
	}
	for _, secret := range []string{alpha, beta} {
		if strings.Contains(infoText, secret) {
			t.Errorf("session_info leaked host path %q in:\n%s", secret, infoText)
		}
	}

	// 2. Empty and unknown names are refused.
	for _, name := range []string{"", "unknown"} {
		res, err := session.CallTool(ctx, &mcp.CallToolParams{
			Name:      "switch_workspace",
			Arguments: map[string]any{"name": name},
		})
		if err == nil && (res == nil || !res.IsError) {
			t.Errorf("switch_workspace(%q) succeeded, want error", name)
		}
	}

	// 3. Running process blocks switch when stop_processes is false.
	blockedRes, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name:      "switch_workspace",
		Arguments: map[string]any{"name": "beta"},
	})
	if err == nil && (blockedRes == nil || !blockedRes.IsError) {
		t.Fatal("switch_workspace with running process succeeded without stop_processes")
	}

	// 4. Switching with stop_processes=true succeeds and does not deadlock.
	switchRes, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name:      "switch_workspace",
		Arguments: map[string]any{"name": "beta", "stop_processes": true},
	})
	if err != nil {
		t.Fatalf("switch_workspace(beta): %v", err)
	}
	if switchRes.IsError {
		t.Fatalf("switch_workspace(beta) returned error: %s", resultText(switchRes))
	}
	switchText := resultText(switchRes)
	if !strings.Contains(switchText, `switched active workspace to "beta"`) || !strings.Contains(switchText, "stopped processes: dev") {
		t.Errorf("unexpected switch_workspace output:\n%s", switchText)
	}
	if strings.Contains(switchText, beta) {
		t.Errorf("switch_workspace leaked host path %q", beta)
	}
	if ws.Root() != beta {
		t.Errorf("ws.Root() = %q, want %q", ws.Root(), beta)
	}
}

func resultText(res *mcp.CallToolResult) string {
	var b strings.Builder
	for _, c := range res.Content {
		if tc, ok := c.(*mcp.TextContent); ok {
			b.WriteString(tc.Text)
		}
	}
	return b.String()
}
