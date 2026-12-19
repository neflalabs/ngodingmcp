package mcpserver

import (
	"context"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// safeErrorMiddleware rewrites host absolute paths in every failed tool result
// into workspace-relative ones, so no handler can leak the host directory
// layout through an error message.
func safeErrorMiddleware(ws Workspace) mcp.Middleware {
	return func(next mcp.MethodHandler) mcp.MethodHandler {
		return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
			res, err := next(ctx, method, req)
			activeWS := resolveWorkspace(ctx, ws)
			if err != nil {
				// The SDK may surface err's message to the client (as a
				// protocol error or an IsError result); scrub host paths
				// here instead of gambling on which it does.
				err = activeWS.SafeError(err)
			}
			if r, ok := res.(*mcp.CallToolResult); ok && r != nil && r.IsError {
				for _, c := range r.Content {
					if tc, ok := c.(*mcp.TextContent); ok {
						tc.Text = activeWS.ScrubPaths(tc.Text)
					}
				}
			}
			return res, err
		}
	}
}

// holdWorkspaceMiddleware holds the workspace for the whole tool call, path
// scrubbing included, so a workspace switch from the Web UI can never change
// the root in the middle of a call. A switch waits until running calls end.
func holdWorkspaceMiddleware(ws Workspace) mcp.Middleware {
	return func(next mcp.MethodHandler) mcp.MethodHandler {
		return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
			if method != "tools/call" {
				return next(ctx, method, req)
			}
			// switch_workspace, list_workspaces and session_info only touch
			// the session registry and saved config; holding the workspace
			// lock here can deadlock during switches.
			if r, ok := req.(*mcp.CallToolRequest); ok && r.Params != nil &&
				(r.Params.Name == switchWorkspaceToolName || r.Params.Name == "list_workspaces" || r.Params.Name == sessionInfoToolName) {
				return next(ctx, method, req)
			}
			activeWS := resolveWorkspace(ctx, ws)
			release := activeWS.Hold()
			defer release()
			return next(ctx, method, req)
		}
	}
}
