package mcpserver

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"ngodingmcp/internal/handoff"
)

const (
	switchWorkspaceToolName       = "switch_workspace"
	registerWorkspaceToolName     = "register_workspace"
	copyBetweenWorkspacesToolName = "copy_between_workspaces"
	sessionInfoToolName           = "session_info"
)

// WorkspaceSummary describes one saved or discovered workspace without exposing host paths.
type WorkspaceSummary struct {
	Name       string
	Active     bool
	Missing    bool
	Discovered bool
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

// SessionInfoResult is the path-free identity of the calling MCP session.
type SessionInfoResult struct {
	SessionID string
	Label     string
	Workspace string
}

// WorkspaceSwitcher lists and switches saved workspaces. Implementations must
// only accept names already saved in config and must never expose host paths.
type WorkspaceSwitcher interface {
	ListWorkspaces(ctx context.Context) (WorkspaceListResult, error)
	SwitchWorkspace(ctx context.Context, name string, stopProcesses bool) (WorkspaceSwitchResult, error)
	SessionInfo(ctx context.Context) (SessionInfoResult, error)
}

// WorkspaceRegistrar is an optional extension of WorkspaceSwitcher that allows
// registering a subfolder inside one of the configured workspaceRoots.
type WorkspaceRegistrar interface {
	RegisterWorkspace(ctx context.Context, name, relPath string) (WorkspaceSwitchResult, error)
}

// CrossWorkspaceCopyRequest identifies a file copy or move between two named workspaces.
type CrossWorkspaceCopyRequest struct {
	FromWorkspace string
	FromPath      string
	ToWorkspace   string
	ToPath        string
	Overwrite     bool
	Move          bool
}

// CrossWorkspaceCopyResult reports the path-free outcome of a cross-workspace copy or move.
type CrossWorkspaceCopyResult struct {
	FromWorkspace string
	FromPath      string
	ToWorkspace   string
	ToPath        string
	Bytes         int64
	Moved         bool
}

// CrossWorkspaceCopier is an optional extension of WorkspaceSwitcher that copies
// a regular file between two saved or discovered workspaces without exposing host
// paths or allowing '..' traversal in normal file tools.
type CrossWorkspaceCopier interface {
	CopyBetweenWorkspaces(ctx context.Context, req CrossWorkspaceCopyRequest) (CrossWorkspaceCopyResult, error)
}

// HandoffWorkspaceLister is an optional extension of WorkspaceSwitcher that
// returns saved and discovered workspace names with canonical roots for internal
// handoff elsewhere checks. Host paths must never be exposed in tool results.
type HandoffWorkspaceLister interface {
	ListWorkspaceRoots() []handoff.NamedWorkspace
}

// addWorkspaceTools registers list_workspaces, switch_workspace, session_info,
// and optional register_workspace / copy_between_workspaces when supported.
func addWorkspaceTools(s *mcp.Server, switcher WorkspaceSwitcher) {
	addListWorkspaces(s, switcher)
	addSwitchWorkspace(s, switcher)
	addSessionInfo(s, switcher)
	if reg, ok := switcher.(WorkspaceRegistrar); ok {
		addRegisterWorkspace(s, reg)
	}
	if cp, ok := switcher.(CrossWorkspaceCopier); ok {
		addCopyBetweenWorkspaces(s, cp)
	}
}

type listWorkspacesArgs struct{}

func requestContextWithSession(ctx context.Context, req *mcp.CallToolRequest) context.Context {
	if sid := SessionIDFromRequest(req); sid != "" {
		return WithSessionID(ctx, sid)
	}
	return ctx
}

func addListWorkspaces(s *mcp.Server, switcher WorkspaceSwitcher) {
	addTextTool(s, &mcp.Tool{
		Name:        "list_workspaces",
		Description: "List saved workspaces (name, active status for this session, missing status) and any running background processes. Host paths are not exposed.",
		Annotations: readOnly(),
	}, func(ctx context.Context, req *mcp.CallToolRequest, _ listWorkspacesArgs) (*mcp.CallToolResult, any, error) {
		ctx = requestContextWithSession(ctx, req)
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
				if w.Discovered {
					tags = append(tags, "discovered")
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
		Annotations: destructive(),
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

func addSessionInfo(s *mcp.Server, switcher WorkspaceSwitcher) {
	addTextTool(s, &mcp.Tool{
		Name:        sessionInfoToolName,
		Description: "Identify this MCP session: short session ID, token label (if any), and active workspace name. Host paths are not exposed.",
		Annotations: readOnly(),
	}, func(ctx context.Context, req *mcp.CallToolRequest, _ struct{}) (*mcp.CallToolResult, any, error) {
		ctx = requestContextWithSession(ctx, req)
		res, err := switcher.SessionInfo(ctx)
		if err != nil {
			return nil, nil, errors.New("cannot identify current session")
		}
		var b strings.Builder
		if res.SessionID == "" {
			b.WriteString("session: shared/default")
		} else {
			fmt.Fprintf(&b, "session: %s", ShortSessionID(res.SessionID))
			if res.Label != "" {
				fmt.Fprintf(&b, " (%s)", res.Label)
			}
		}
		b.WriteString("\n")
		if res.Workspace == "" {
			b.WriteString("workspace: (unsaved folder)\n")
		} else {
			fmt.Fprintf(&b, "workspace: %s\n", res.Workspace)
		}
		return textResult(b.String()), nil, nil
	})
}

type registerWorkspaceArgs struct {
	Name string `json:"name,omitempty" jsonschema:"optional unique workspace name; defaults to the folder name"`
	Path string `json:"path" jsonschema:"relative subfolder path inside one of the configured workspaceRoots (no absolute paths or ..)"`
}

func addRegisterWorkspace(s *mcp.Server, registrar WorkspaceRegistrar) {
	addTextTool(s, &mcp.Tool{
		Name:        registerWorkspaceToolName,
		Description: "Register a subfolder inside a configured workspaceRoots parent directory as a saved workspace. Rejects absolute paths, .., and symlink escapes. Host paths are not exposed.",
		Annotations: destructive(),
	}, func(ctx context.Context, req *mcp.CallToolRequest, in registerWorkspaceArgs) (*mcp.CallToolResult, any, error) {
		relPath := strings.TrimSpace(in.Path)
		if relPath == "" {
			return nil, nil, errors.New("path must not be empty")
		}
		ctx = requestContextWithSession(ctx, req)
		res, err := registrar.RegisterWorkspace(ctx, strings.TrimSpace(in.Name), relPath)
		if err != nil {
			return nil, nil, err
		}
		return textResult(fmt.Sprintf("registered workspace %q\n", res.Name)), nil, nil
	})
}

type copyBetweenWorkspacesArgs struct {
	FromWorkspace string `json:"from_workspace" jsonschema:"source workspace name from list_workspaces"`
	FromPath      string `json:"from_path" jsonschema:"source file path relative to from_workspace root"`
	ToWorkspace   string `json:"to_workspace" jsonschema:"destination workspace name from list_workspaces"`
	ToPath        string `json:"to_path" jsonschema:"destination file path relative to to_workspace root"`
	Overwrite     bool   `json:"overwrite,omitempty" jsonschema:"overwrite destination if it already exists (default false)"`
	Move          bool   `json:"move,omitempty" jsonschema:"remove source file after successful atomic write to destination (default false)"`
}

func addCopyBetweenWorkspaces(s *mcp.Server, copier CrossWorkspaceCopier) {
	addTextTool(s, &mcp.Tool{
		Name:        copyBetweenWorkspacesToolName,
		Description: "Copy or move a regular file (text or binary) between two named workspaces with sensitive-file guards enforced on both sides and change history recorded on the destination. Never exposes host paths or allows '..' traversal.",
		Annotations: destructive(),
	}, func(ctx context.Context, req *mcp.CallToolRequest, in copyBetweenWorkspacesArgs) (*mcp.CallToolResult, any, error) {
		if strings.TrimSpace(in.FromWorkspace) == "" || strings.TrimSpace(in.ToWorkspace) == "" {
			return nil, nil, errors.New("from_workspace and to_workspace must not be empty")
		}
		if strings.TrimSpace(in.FromPath) == "" || strings.TrimSpace(in.ToPath) == "" {
			return nil, nil, errors.New("from_path and to_path must not be empty")
		}
		ctx = requestContextWithSession(ctx, req)
		res, err := copier.CopyBetweenWorkspaces(ctx, CrossWorkspaceCopyRequest{
			FromWorkspace: strings.TrimSpace(in.FromWorkspace),
			FromPath:      strings.TrimSpace(in.FromPath),
			ToWorkspace:   strings.TrimSpace(in.ToWorkspace),
			ToPath:        strings.TrimSpace(in.ToPath),
			Overwrite:     in.Overwrite,
			Move:          in.Move,
		})
		if err != nil {
			return nil, nil, err
		}
		verb := "copied"
		if res.Moved {
			verb = "moved"
		}
		return textResult(fmt.Sprintf("%s %d bytes from %s:%s to %s:%s\n", verb, res.Bytes, res.FromWorkspace, res.FromPath, res.ToWorkspace, res.ToPath)), nil, nil
	})
}
