package mcpserver

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/url"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	mayamcpapi "github.com/neflalabs/mayamcp/api"

	"ngodingmcp/internal/audit"
	"ngodingmcp/internal/auth"
)

// maxTargetLen is kept for the internal truncation test; the actual bound is
// enforced by mayamcpapi.SanitizeTarget.
const maxTargetLen = 60

// ActivityPrefix is the shared contract prefix; it comes from mayamcp so the
// TUI recognises both template and consumer activity lines.
const ActivityPrefix = mayamcpapi.ActivityPrefix

// ActivityLine delegates to the core formatter. The line format is a contract.
func ActivityLine(tool, target string, ok bool, detail string, d time.Duration) string {
	return mayamcpapi.ActivityLine(tool, target, ok, detail, d)
}

// ActivityMiddleware is the exported form used by the app-level C-lite wrapper.
func ActivityMiddleware(logger *slog.Logger, namespace string) mcp.Middleware {
	return activityMiddleware(logger, namespace)
}

// AuditMiddleware writes one JSONL audit entry per tools/call when l is non-nil.
func AuditMiddleware(l *audit.Logger, namespace string) mcp.Middleware {
	return func(next mcp.MethodHandler) mcp.MethodHandler {
		return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
			if l == nil || method != "tools/call" {
				return next(ctx, method, req)
			}
			res, err := next(ctx, method, req)
			name, target := "unknown", ""
			if r, ok := req.(*mcp.CallToolRequest); ok && r.Params != nil {
				name = mayamcpapi.SanitizeTarget(r.Params.Name)
				target = activityTarget(r.Params.Arguments)
			}
			ok, detail := activityOutcomeWith(res, err, namespace)
			result := "ok"
			if !ok {
				result = "error"
			}
			entry := audit.Entry{
				Tool:   name,
				Path:   target,
				Result: result,
				Error:  detail,
			}
			if p, hasP := auth.PrincipalFrom(ctx); hasP {
				entry.PrincipalID = p.ID
				entry.AuthMethod = p.Method
			}
			sid := SessionIDFromContext(ctx)
			if sid == "" {
				sid = SessionIDFromRequest(req)
			}
			if sid != "" {
				entry.Session = ShortSessionID(sid)
			}
			if sc := SessionContextFromContext(ctx); sc != nil && sc.Name != "" {
				entry.Workspace = sc.Name
			}
			if err := l.Record(entry); err != nil {
				slog.Default().Warn("audit record failed", "tool", entry.Tool, "err", err)
			}
			return res, err
		}
	}
}

// activityMiddleware logs one concise line per tools/call. Byte/token
// accounting and the line format come from mayamcp; only target extraction and
// _meta outcome detection remain domain-specific here.
func activityMiddleware(logger *slog.Logger, namespace string) mcp.Middleware {
	return func(next mcp.MethodHandler) mcp.MethodHandler {
		return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
			if method != "tools/call" {
				return next(ctx, method, req)
			}
			started := time.Now()
			res, err := next(ctx, method, req)

			name, target := "unknown", ""
			var parsedArgs map[string]any
			if r, ok := req.(*mcp.CallToolRequest); ok && r.Params != nil {
				name = mayamcpapi.SanitizeTarget(r.Params.Name)
				parsedArgs = parseActivityArgs(r.Params.Arguments)
				target = activityTargetFromMap(parsedArgs)
			}
			ok, detail := activityOutcomeWith(res, err, namespace)
			line := ActivityLine(name, target, ok, detail, time.Since(started))
			attrs := []any{
				"tool", name,
				"ok", ok,
			}
			if sid := SessionIDFromContext(ctx); sid != "" {
				attrs = append(attrs, "session", ShortSessionID(sid))
			} else if sid := SessionIDFromRequest(req); sid != "" {
				attrs = append(attrs, "session", ShortSessionID(sid))
			}
			if sc := SessionContextFromContext(ctx); sc != nil && sc.Name != "" {
				attrs = append(attrs, "workspace", sc.Name)
			}
			if target != "" {
				attrs = append(attrs, "target", target)
			}
			if detail != "" {
				attrs = append(attrs, "detail", detail)
			}
			if summary := activityArgsSummaryFromMap(parsedArgs); len(summary) > 0 {
				attrs = append(attrs, "args", summary)
			}
			if size, measured := mayamcpapi.MeasureActivity(res); measured {
				line += size.Suffix(true)
				attrs = append(attrs,
					"content_bytes", size.ContentBytes,
					"content_tokens", size.ContentTokens,
					"structured_bytes", size.StructuredBytes,
					"structured_tokens", size.StructuredTokens,
				)
			}
			level := slog.LevelInfo
			if !ok {
				level = slog.LevelWarn
			}
			logger.Log(ctx, level, ActivityPrefix+line, attrs...)
			return res, err
		}
	}
}

// activityOutcome uses the default _meta namespace; tests and callers that
// configure Options.MetaNamespace should use activityOutcomeWith instead.
func activityOutcome(res mcp.Result, err error) (bool, string) {
	return activityOutcomeWith(res, err, defaultMetaNamespace)
}

// activityOutcomeWith decides success and a short, content-free detail.
func activityOutcomeWith(res mcp.Result, err error, namespace string) (bool, string) {
	if err != nil {
		return false, "error"
	}
	r, isTool := res.(*mcp.CallToolResult)
	if !isTool || r == nil {
		return true, ""
	}
	if r.IsError {
		return false, "error"
	}
	// run_command reports a failing command as a normal result with a
	// non-zero exit code in _meta (see runMetaWith); surface that as a failure.
	if len(r.Meta) > 0 {
		exitKey, timedKey := metaKeys(namespace)
		timed, _ := r.Meta[timedKey].(bool)
		code, hasCode := metaNumber(r.Meta[exitKey])
		switch {
		case timed:
			return false, "timed out"
		case hasCode && code != 0:
			return false, fmt.Sprintf("exit %d", code)
		}
	}
	return true, ""
}

// metaNumber accepts the numeric forms _meta can carry: int from a local
// result, float64 after a JSON round trip, or json.Number from a decoder.
func metaNumber(v any) (int, bool) {
	switch n := v.(type) {
	case int:
		return n, true
	case float64:
		return int(n), true
	case json.Number:
		i, err := n.Int64()
		return int(i), err == nil
	}
	return 0, false
}

// activityTarget extracts the main target from the call arguments. Only
// keys that name a target are read; content-bearing keys (content, old, new,
// edits, new_content, replacement, env, token, url) are never touched. For
// source_url only the host is kept: signed URLs carry a token in the query.
// A git remote url is never logged; git_remote shows only the remote name.
func activityTarget(raw json.RawMessage) string {
	return activityTargetFromMap(parseActivityArgs(raw))
}

func parseActivityArgs(raw json.RawMessage) map[string]any {
	if len(raw) == 0 {
		return nil
	}
	var args map[string]any
	if json.Unmarshal(raw, &args) != nil {
		return nil
	}
	return args
}

func activityTargetFromMap(args map[string]any) string {
	if len(args) == 0 {
		return ""
	}
	str := func(k string) string {
		s, _ := args[k].(string)
		return s
	}

	var target string
	switch {
	case str("command") != "":
		// Command arguments may carry secrets (tokens, passwords) that must
		// never reach the activity log; keep only argv[0] and the count.
		fields := strings.Fields(str("command"))
		extraCount := 0
		if len(fields) > 0 {
			target = fields[0]
			extraCount += len(fields) - 1
		}
		if extra, ok := args["args"].([]any); ok {
			extraCount += len(extra)
		}
		if extraCount > 0 {
			target += fmt.Sprintf(" (+%d args)", extraCount)
		}
	case str("source_url") != "":
		target = urlHost(str("source_url")) + " → " + str("path")
	case str("from") != "" || str("to") != "":
		target = str("from") + " → " + str("to")
	case str("path") != "":
		target = str("path")
	case str("name") != "":
		target = str("name")
	case str("ref") != "":
		target = str("ref")
	case str("remote") != "":
		target = str("remote")
	case args["paths"] != nil:
		if ps, ok := args["paths"].([]any); ok && len(ps) > 0 {
			first, _ := ps[0].(string)
			target = first
			if len(ps) > 1 {
				target += fmt.Sprintf(" (+%d)", len(ps)-1)
			}
		}
	case str("pattern") != "":
		target = fmt.Sprintf("pattern(len=%d)", len(str("pattern")))
	}
	return mayamcpapi.SanitizeTarget(target)
}

// activityArgsSummaryFromMap extracts a small map of strictly non-sensitive
// arguments so the Logs view can show what a tool call was doing (e.g. line
// range, glob filter, branch) without leaking file contents or secrets.
func activityArgsSummaryFromMap(args map[string]any) map[string]any {
	if len(args) == 0 {
		return nil
	}
	out := make(map[string]any)
	for _, k := range []string{
		"offset", "limit", "from", "to", "line",
		"depth", "max_entries", "max_results", "max_files",
		"glob", "branch", "remote", "remote_branch",
		"dry_run", "recursive", "all", "staged", "stat", "full",
		"replace_all", "ff_only", "switch", "body", "tail_lines",
	} {
		v, ok := args[k]
		if !ok || v == nil {
			continue
		}
		if s, isStr := v.(string); isStr {
			if s == "" {
				continue
			}
			out[k] = mayamcpapi.SanitizeTarget(s)
		} else {
			out[k] = v
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// urlHost returns only the host of raw, or "?" when it does not parse.
func urlHost(raw string) string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Hostname() == "" {
		return "?"
	}
	return u.Hostname()
}

// CountTools reports how many tools s exposes, by listing them over an
// in-memory session. The TUI shows this number while the server runs.
func CountTools(ctx context.Context, s *mcp.Server) (int, error) {
	serverT, clientT := mcp.NewInMemoryTransports()
	ss, err := s.Connect(ctx, serverT, nil)
	if err != nil {
		return 0, err
	}
	defer ss.Close()
	client := mcp.NewClient(&mcp.Implementation{Name: "ngodingmcp-count", Version: "1"}, nil)
	cs, err := client.Connect(ctx, clientT, nil)
	if err != nil {
		return 0, err
	}
	defer cs.Close()
	n := 0
	params := &mcp.ListToolsParams{}
	for {
		res, err := cs.ListTools(ctx, params)
		if err != nil {
			return 0, err
		}
		n += len(res.Tools)
		if res.NextCursor == "" {
			return n, nil
		}
		params.Cursor = res.NextCursor
	}
}
