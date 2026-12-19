package mcpserver

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const switchWorkspaceToolName = "switch_workspace"

// WorkspaceSummary describes one saved workspace without exposing host paths.
type WorkspaceSummary struct {
	Name    string
	Active  bool
	Missing bool
}

// WorkspaceListResult is the path-free snapshot returned by list_workspaces.
type WorkspaceListResult struct {
	ActiveName       string
	Workspaces       []WorkspaceSummary
	RunningProcesses []string
}

// WorkspaceSwitchResult is the path-free outcome returned by switch_workspace.
type WorkspaceSwitchResult struct {
	Name             string
	StoppedProcesses []string
}

// WorkspaceSwitcher lists and switches saved workspaces. Implementations must
// only accept names already saved in config and must never expose host paths.
type WorkspaceSwitcher interface {
	ListWorkspaces(ctx context.Context) (WorkspaceListResult, error)
	SwitchWorkspace(ctx context.Context, name string, stopProcesses bool) (WorkspaceSwitchResult, error)
}

// addWorkspaceTools registers list_workspaces and switch_workspace.
func addWorkspaceTools(s *mcp.Server, switcher WorkspaceSwitcher) {
	addListWorkspaces(s, switcher)
	addSwitchWorkspace(s, switcher)
}

type listWorkspacesArgs struct{}

func addListWorkspaces(s *mcp.Server, switcher WorkspaceSwitcher) {
	addTextTool(s, &mcp.Tool{
		Name:        "list_workspaces",
		Description: "List saved workspaces (name, active status for this session, missing status) and any running background processes. Host paths are not exposed.",
		Annotations: readOnly(),
	}, func(ctx context.Context, req *mcp.CallToolRequest, _ listWorkspacesArgs) (*mcp.CallToolResult, any, error) {
		if sid := SessionIDFromRequest(req); sid != "" {
			ctx = WithSessionID(ctx, sid)
		}
		res, err := switcher.ListWorkspaces(ctx)
		if err != nil {
			return nil, nil, errors.New("cannot list saved workspaces")
		}
		var b strings.Builder
		if len(res.Workspaces) == 0 {
			b.WriteString("no saved workspaces configured (add workspaces in the Web UI)\n")
		} else {
			for _, w := range res.Workspaces {
				var tags []string
				if w.Active {
					tags = append(tags, "active")
				}
				if w.Missing {
					tags = append(tags, "missing")
				}
				if len(tags) > 0 {
					fmt.Fprintf(&b, "%s (%s)\n", w.Name, strings.Join(tags, ", "))
				} else {
					fmt.Fprintf(&b, "%s\n", w.Name)
				}
			}
		}
		if res.ActiveName == "" && len(res.Workspaces) > 0 {
			b.WriteString("active workspace is not in the saved list\n")
		}
		if len(res.RunningProcesses) > 0 {
			fmt.Fprintf(&b, "running processes: %s\n", strings.Join(res.RunningProcesses, ", "))
		}
		return textResult(b.String()), nil, nil
	})
}

type switchWorkspaceArgs struct {
	Name          string `json:"name" jsonschema:"exact name of a saved workspace from list_workspaces"`
	StopProcesses bool   `json:"stop_processes,omitempty" jsonschema:"kept for compatibility; in multi-client mode processes in the previous workspace stay running"`
}

func addSwitchWorkspace(s *mcp.Server, switcher WorkspaceSwitcher) {
	addTextTool(s, &mcp.Tool{
		Name:        switchWorkspaceToolName,
		Description: "Switch this session's active workspace to another saved workspace by name. Background processes in the previous workspace continue running.",
	}, func(ctx context.Context, req *mcp.CallToolRequest, in switchWorkspaceArgs) (*mcp.CallToolResult, any, error) {
		name := strings.TrimSpace(in.Name)
		if name == "" {
			return nil, nil, errors.New("workspace name must not be empty; call list_workspaces")
		}
		sid := SessionIDFromRequest(req)
		if sid != "" {
			ctx = WithSessionID(ctx, sid)
		}
		res, err := switcher.SwitchWorkspace(ctx, name, in.StopProcesses)
		if err != nil {
			return nil, nil, err
		}
		var b strings.Builder
		fmt.Fprintf(&b, "switched active workspace to %q\n", res.Name)
		if len(res.StoppedProcesses) > 0 {
			fmt.Fprintf(&b, "stopped processes: %s\n", strings.Join(res.StoppedProcesses, ", "))
		}
		return textResult(b.String()), nil, nil
	})
}
