package mcpserver

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"ngodingmcp/internal/auth"
)

// toolErrorResult packs an error into a CallToolResult with IsError set so
// MCP clients treat rejected tool calls as recoverable tool errors instead of
// JSON-RPC protocol errors.
func toolErrorResult(err error) *mcp.CallToolResult {
	return &mcp.CallToolResult{
		IsError: true,
		Content: []mcp.Content{&mcp.TextContent{Text: err.Error()}},
	}
}

func parseToolAction(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var payload struct {
		Action string `json:"action"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil {
		return ""
	}
	return strings.ToLower(strings.TrimSpace(payload.Action))
}

// toolScopeForCall returns the minimum auth.Scope required for a tool call,
// inspecting the "action" argument for consolidated multi-action domain tools.
// Unknown tools or actions fail closed to auth.ScopeAdmin.
func toolScopeForCall(toolName string, args json.RawMessage) auth.Scope {
	switch toolName {
	// Read-only tools
	case "read_file", "read_files", "list_files", "file_info", "project_tree",
		"list_history", "outline", "read_symbol", "search_text",
		"list_workspaces", "session_info", "workspace_stats",
		"count_tokens", "git_status", "git_diff", "git_log":
		return auth.ScopeRead
	// Write / mutation tools
	case "write_file", "replace_text", "edit_file", "insert_text",
		"delete_lines", "replace_lines", "apply_patch", "mkdir_path",
		"move_path", "delete_path", "undo_file", "search_and_replace",
		"download_file", "switch_workspace", "copy_between_workspaces":
		return auth.ScopeWrite
	// Admin tools
	case "register_workspace":
		return auth.ScopeAdmin
	// Execution tools
	case "run_command":
		return auth.ScopeRun
	// Consolidated domain tools (action-aware)
	case "git_write":
		switch parseToolAction(args) {
		case "init", "add", "unstage", "commit", "create_branch", "switch_branch":
			return auth.ScopeWrite
		default:
			return auth.ScopeAdmin
		}
	case "git_remote":
		switch parseToolAction(args) {
		case "", "list":
			return auth.ScopeRead
		case "add", "set_url", "set-url", "remove", "rm", "fetch", "pull", "push", "merge":
			return auth.ScopeWrite
		default:
			return auth.ScopeAdmin
		}
	case "github":
		switch parseToolAction(args) {
		case "runs", "run_view", "repo_view":
			return auth.ScopeRead
		case "create_repo", "run_rerun", "repo_edit":
			return auth.ScopeWrite
		default:
			return auth.ScopeAdmin
		}
	case "skill":
		switch parseToolAction(args) {
		case "list", "read":
			return auth.ScopeRead
		case "write", "delete", "import":
			// Skills can contain scripts auto-allowed by the runner, so
			// mutating them requires the admin scope.
			return auth.ScopeAdmin
		default:
			return auth.ScopeAdmin
		}
	case "process":
		switch parseToolAction(args) {
		case "list", "logs":
			return auth.ScopeRead
		case "start", "stop", "restart", "stop_all", "wait":
			return auth.ScopeRun
		default:
			return auth.ScopeAdmin
		}
	case "sysproc":
		switch parseToolAction(args) {
		case "port_check", "find":
			return auth.ScopeRead
		case "kill_pid":
			return auth.ScopeRun
		default:
			return auth.ScopeAdmin
		}
	case "handoff":
		switch parseToolAction(args) {
		case "get":
			return auth.ScopeRead
		case "save", "clear":
			return auth.ScopeWrite
		default:
			return auth.ScopeAdmin
		}
	// Unknown tools fail closed to admin scope
	default:
		return auth.ScopeAdmin
	}
}

// ScopeMiddleware enforces per-tool authorization on tools/call and fails
// closed when no auth.Principal is attached to the request context.
func ScopeMiddleware() mcp.Middleware {
	return scopeMiddleware(true)
}

// scopeMiddleware enforces per-tool authorization. When requirePrincipal is
// false, calls without a Principal (in-memory unit tests only) are allowed.
func scopeMiddleware(requirePrincipal bool) mcp.Middleware {
	return func(next mcp.MethodHandler) mcp.MethodHandler {
		return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
			if strings.HasPrefix(method, "resources/") {
				p, ok := auth.PrincipalFrom(ctx)
				if !ok {
					if requirePrincipal {
						return nil, fmt.Errorf("%w: missing principal", auth.ErrInsufficientScope)
					}
					return next(ctx, method, req)
				}
				if !p.Has(auth.ScopeRead) {
					return nil, fmt.Errorf("%w: %s requires %s", auth.ErrInsufficientScope, method, auth.ScopeRead)
				}
				return next(ctx, method, req)
			}
			if method != "tools/call" {
				return next(ctx, method, req)
			}
			p, ok := auth.PrincipalFrom(ctx)
			if !ok {
				if requirePrincipal {
					return nil, fmt.Errorf("%w: missing principal", auth.ErrInsufficientScope)
				}
				return next(ctx, method, req)
			}
			r, isTool := req.(*mcp.CallToolRequest)
			if !isTool || r.Params == nil {
				return next(ctx, method, req)
			}
			needed := toolScopeForCall(r.Params.Name, r.Params.Arguments)
			if !p.Has(needed) {
				return toolErrorResult(fmt.Errorf("%w: tool %q requires %s", auth.ErrInsufficientScope, r.Params.Name, needed)), nil
			}
			return next(ctx, method, req)
		}
	}
}
