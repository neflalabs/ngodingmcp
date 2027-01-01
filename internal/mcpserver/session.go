package mcpserver

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"ngodingmcp/internal/auth"
	"ngodingmcp/internal/procman"
	"ngodingmcp/internal/runner"
)

type sessionIDKey struct{}
type sessionCtxKey struct{}

// SessionContext holds the resolved workspace runtime for one MCP session.
type SessionContext struct {
	ID        string
	Name      string
	Label     string
	Workspace Workspace
	Runner    *runner.Runner
	Processes *procman.Manager
	WriteMu   *sync.Mutex
}

// SessionResolver maps an MCP session ID to its active workspace runtime.
type SessionResolver interface {
	ResolveSession(id string) (SessionContext, bool)
}

// NamedWorkspaceResolver is an optional extension of SessionResolver that
// resolves a saved or discovered workspace by name for a single tool call
// without changing the session's active workspace.
type NamedWorkspaceResolver interface {
	ResolveNamedWorkspace(ctx context.Context, name string) (SessionContext, error)
}

// WithSessionID stores the MCP session identifier in ctx.
func WithSessionID(ctx context.Context, id string) context.Context {
	if id == "" {
		return ctx
	}
	return context.WithValue(ctx, sessionIDKey{}, id)
}

// SessionIDFromContext returns the MCP session ID previously attached to ctx,
// or an empty string when absent.
func SessionIDFromContext(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	id, _ := ctx.Value(sessionIDKey{}).(string)
	return id
}

// WithSessionContext stores the resolved session runtime in ctx.
func WithSessionContext(ctx context.Context, sc *SessionContext) context.Context {
	if sc == nil {
		return ctx
	}
	return context.WithValue(ctx, sessionCtxKey{}, sc)
}

// SessionContextFromContext returns the resolved session runtime from ctx, or nil.
func SessionContextFromContext(ctx context.Context) *SessionContext {
	if ctx == nil {
		return nil
	}
	sc, _ := ctx.Value(sessionCtxKey{}).(*SessionContext)
	return sc
}

// resolveWorkspace returns the session's active workspace when present in ctx,
// falling back to the default workspace.
func resolveWorkspace(ctx context.Context, fallback Workspace) Workspace {
	if sc := SessionContextFromContext(ctx); sc != nil && sc.Workspace != nil {
		return sc.Workspace
	}
	return fallback
}

// resolveRunner returns the session's active command runner when present in ctx.
func resolveRunner(ctx context.Context, fallback *runner.Runner) *runner.Runner {
	if sc := SessionContextFromContext(ctx); sc != nil && sc.Runner != nil {
		return sc.Runner
	}
	return fallback
}

// resolveProcesses returns the session's active process manager when present in ctx.
func resolveProcesses(ctx context.Context, fallback *procman.Manager) *procman.Manager {
	if sc := SessionContextFromContext(ctx); sc != nil && sc.Processes != nil {
		return sc.Processes
	}
	return fallback
}

// lockWrite serializes file mutations, download_file, and Git write operations
// for the session's workspace pool entry. It returns a no-op unlock function
// when no WriteMu is attached to ctx.
func lockWrite(ctx context.Context) func() {
	sc := SessionContextFromContext(ctx)
	if sc == nil || sc.WriteMu == nil {
		return func() {}
	}
	sc.WriteMu.Lock()
	return sc.WriteMu.Unlock
}

// SessionIDFromRequest extracts the Mcp-Session-Id from req when available.
func SessionIDFromRequest(req mcp.Request) string {
	if req == nil {
		return ""
	}
	sess := req.GetSession()
	if sess == nil {
		return ""
	}
	return strings.TrimSpace(sess.ID())
}

// ShortSessionID returns a compact identifier suitable for logs and UI badges.
func ShortSessionID(id string) string {
	id = strings.TrimSpace(id)
	if len(id) <= 8 {
		return id
	}
	return id[:8]
}

// SessionMiddleware attaches the Mcp-Session-Id and resolved SessionContext
// to the request context before downstream middleware, resources, and tools run.
func SessionMiddleware(resolver SessionResolver) mcp.Middleware {
	return func(next mcp.MethodHandler) mcp.MethodHandler {
		return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
			sid := SessionIDFromRequest(req)
			if sid == "" {
				sid = SessionIDFromContext(ctx)
			}
			if sid != "" {
				ctx = WithSessionID(ctx, sid)
			}
			if resolver != nil {
				if sc, ok := resolver.ResolveSession(sid); ok {
					sc.ID = sid
					ctx = WithSessionContext(ctx, &sc)
				}
				if method == "tools/call" {
					if ctr, ok := req.(*mcp.CallToolRequest); ok && ctr.Params != nil && len(ctr.Params.Arguments) > 0 {
						if wsName, stripped, found := extractWorkspaceArg(ctr.Params.Arguments); found && wsName != "" {
							// If a principal is attached, require at least workspace:read
							// before honoring a per-call workspace override; ResolveNamedWorkspace
							// also receives ctx for any further ACL checks.
							if p, hasP := auth.PrincipalFrom(ctx); hasP && !p.Has(auth.ScopeRead) && !p.Has(auth.ScopeWrite) && !p.Has(auth.ScopeAdmin) {
								return toolErrorResult(fmt.Errorf("%w: workspace override denied", auth.ErrInsufficientScope)), nil
							}
							if nr, ok := resolver.(NamedWorkspaceResolver); ok {
								target, err := nr.ResolveNamedWorkspace(ctx, wsName)
								if err != nil {
									return toolErrorResult(err), nil
								}
								target.ID = sid
								ctx = WithSessionContext(ctx, &target)
								ctr.Params.Arguments = stripped
							}
						}
					}
				}
			}
			return next(ctx, method, req)
		}
	}
}

func extractWorkspaceArg(raw json.RawMessage) (name string, stripped json.RawMessage, found bool) {
	if !bytes.Contains(raw, []byte(`"workspace"`)) {
		return "", raw, false
	}
	var probe struct {
		Workspace string `json:"workspace"`
	}
	if err := json.Unmarshal(raw, &probe); err != nil {
		return "", raw, false
	}
	name = strings.TrimSpace(probe.Workspace)
	if name == "" {
		return "", raw, false
	}
	var m map[string]json.RawMessage
	if err := json.Unmarshal(raw, &m); err != nil {
		return "", raw, false
	}
	delete(m, "workspace")
	out, err := json.Marshal(m)
	if err != nil {
		return "", raw, false
	}
	return name, out, true
}
