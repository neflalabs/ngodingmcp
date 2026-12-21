package mcpserver

import (
	"context"
	"fmt"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"ngodingmcp/internal/auth"
)

// toolScope returns the minimum auth.Scope required to invoke toolName.
func toolScope(toolName string) auth.Scope {
	switch toolName {
	// Write / mutation tools
	case "write_file", "replace_text", "edit_file", "insert_text",
		"delete_lines", "replace_lines", "apply_patch", "mkdir_path",
		"move_path", "delete_path", "undo_file", "search_and_replace",
		"download_file", "switch_workspace", "write_skill", "delete_skill",
		"import_skill", "git_stage", "git_unstage", "git_commit",
		"git_branch", "git_checkout", "git_init", "git_remote_add",
		"git_remote_remove", "git_push", "git_pull", "git_fetch",
		"gh_pr_create", "gh_issue_create":
		return auth.ScopeWrite
	// Process / command execution tools
	case "run_command", "start_process", "stop_process", "restart_process",
		"stop_all_processes", "process_kill_pid":
		return auth.ScopeRun
	// Read-only tools (default)
	default:
		return auth.ScopeRead
	}
}

// ScopeMiddleware enforces per-tool authorization when an auth.Principal is
// attached to the request context. Calls without a Principal in context (e.g.
// in-memory unit tests) are allowed.
func ScopeMiddleware() mcp.Middleware {
	return func(next mcp.MethodHandler) mcp.MethodHandler {
		return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
			if method != "tools/call" {
				return next(ctx, method, req)
			}
			p, ok := auth.PrincipalFrom(ctx)
			if !ok {
				return next(ctx, method, req)
			}
			r, isTool := req.(*mcp.CallToolRequest)
			if !isTool || r.Params == nil {
				return next(ctx, method, req)
			}
			needed := toolScope(r.Params.Name)
			if !p.Has(needed) {
				return nil, fmt.Errorf("%w: tool %q requires %s", auth.ErrInsufficientScope, r.Params.Name, needed)
			}
			return next(ctx, method, req)
		}
	}
}
