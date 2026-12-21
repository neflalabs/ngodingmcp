package mcpserver

import (
	"context"
	"fmt"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"ngodingmcp/internal/auth"
)

// toolScope returns the minimum auth.Scope required to invoke toolName.
// It is fail-closed: unknown tools require auth.ScopeAdmin.
func toolScope(toolName string) auth.Scope {
	switch toolName {
	// Read-only tools
	case "read_file", "read_files", "list_files", "file_info", "project_tree",
		"list_history", "outline", "read_symbol", "search_text",
		"list_workspaces", "session_info", "workspace_stats", "validate_syntax",
		"count_tokens", "list_processes", "process_logs", "port_check",
		"process_find", "list_skills", "read_skill", "skills_list",
		"skills_read", "git_status", "git_diff", "git_log",
		"git_github_runs", "git_github_run_view":
		return auth.ScopeRead
	// Write / mutation tools
	case "write_file", "replace_text", "edit_file", "insert_text",
		"delete_lines", "replace_lines", "apply_patch", "mkdir_path",
		"move_path", "delete_path", "undo_file", "search_and_replace",
		"download_file", "switch_workspace", "write_skill", "delete_skill",
		"import_skill", "git_add", "git_unstage", "git_commit",
		"git_create_branch", "git_switch_branch", "git_init", "git_merge",
		"git_remote", "git_push", "git_pull", "git_fetch",
		"git_github_create_repo", "git_github_run_rerun":
		return auth.ScopeWrite
	// Process / command execution tools
	case "run_command", "start_process", "stop_process", "restart_process",
		"stop_all_processes", "process_kill_pid":
		return auth.ScopeRun
	// Unknown tools fail closed to admin scope
	default:
		return auth.ScopeAdmin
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
