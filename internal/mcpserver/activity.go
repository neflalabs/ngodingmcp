package mcpserver

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	mayamcpapi "github.com/neflalabs/mayamcp/api"

	"ngodingmcp/internal/audit"
	"ngodingmcp/internal/auth"
	"ngodingmcp/internal/handoff"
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
	return auditMiddleware(l, namespace, "")
}

func auditMiddleware(l *audit.Logger, namespace, defaultRoot string) mcp.Middleware {
	return func(next mcp.MethodHandler) mcp.MethodHandler {
		return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
			if l == nil || method != "tools/call" {
				return next(ctx, method, req)
			}
			res, err := next(ctx, method, req)
			name, target := "unknown", ""
			var dryRun bool
			if r, ok := req.(*mcp.CallToolRequest); ok && r.Params != nil {
				name = mayamcpapi.SanitizeTarget(r.Params.Name)
				parsedArgs := parseActivityArgs(r.Params.Arguments)
				target = parsedArgs.target()
				if b, isBool := parsedArgs.DryRun.(bool); isBool && b {
					dryRun = true
				}
			}
			ok, detail := activityOutcomeWith(res, err, namespace)
			result := "ok"
			if !ok {
				result = "error"
			}
			entry := audit.Entry{
				Tool:   name,
				Path:   target,
				DryRun: dryRun,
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
			if sc := SessionContextFromContext(ctx); sc != nil {
				if sc.Name != "" {
					entry.Workspace = sc.Name
				}
				if sc.Workspace != nil {
					if canon := canonicalizeRoot(sc.Workspace.Root()); canon != "" {
						entry.RootKey = handoff.KeyForRoot(canon)
					}
				}
			}
			if entry.RootKey == "" && defaultRoot != "" {
				if canon := canonicalizeRoot(defaultRoot); canon != "" {
					entry.RootKey = handoff.KeyForRoot(canon)
				}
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
			var parsedArgs activityArgs
			if r, ok := req.(*mcp.CallToolRequest); ok && r.Params != nil {
				name = mayamcpapi.SanitizeTarget(r.Params.Name)
				parsedArgs = parseActivityArgs(r.Params.Arguments)
				target = parsedArgs.target()
			}
			ok, detail := activityOutcomeWith(res, err, namespace)
			level := slog.LevelInfo
			if !ok {
				level = slog.LevelWarn
			}
			if !logger.Enabled(ctx, level) {
				return res, err
			}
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
			if summary := parsedArgs.summary(); len(summary) > 0 {
				attrs = append(attrs, "args", summary)
			}
			if size, measured := measureActivity(res); measured {
				line += size.Suffix(true)
				attrs = append(attrs,
					"content_bytes", size.ContentBytes,
					"content_tokens", size.ContentTokens,
					"structured_bytes", size.StructuredBytes,
					"structured_tokens", size.StructuredTokens,
				)
			}
			logger.Log(ctx, level, ActivityPrefix+line, attrs...)
			return res, err
		}
	}
}

// measureActivity computes the same byte/token counts as
// mayamcpapi.MeasureActivity without JSON-encoding the whole result. Text
// content is counted directly; structured content is only encoded when it is
// present (most tools use addTextTool and carry none).
func measureActivity(res mcp.Result) (mayamcpapi.ActivitySize, bool) {
	r, ok := res.(*mcp.CallToolResult)
	if !ok || r == nil {
		return mayamcpapi.ActivitySize{}, false
	}
	var size mayamcpapi.ActivitySize
	if len(r.Content) > 0 {
		size.ContentBytes = contentJSONBytes(r.Content)
		size.ContentTokens = size.ContentBytes / 4
	}
	if r.StructuredContent != nil {
		if n := jsonValueBytes(r.StructuredContent); n > 0 {
			size.StructuredBytes = n
			size.StructuredTokens = n / 4
		}
	}
	return size, true
}

type byteCounter int64

func (c *byteCounter) Write(p []byte) (int, error) {
	*c += byteCounter(len(p))
	return len(p), nil
}

// jsonValueBytes returns the encoded JSON byte length without allocating a full
// buffer for the serialized output.
func jsonValueBytes(v any) int64 {
	switch b := v.(type) {
	case json.RawMessage:
		return int64(len(b))
	case []byte:
		return int64(len(b))
	}
	var n byteCounter
	if err := json.NewEncoder(&n).Encode(v); err != nil {
		return 0
	}
	if n > 0 {
		n-- // trim trailing newline added by Encoder.Encode
	}
	return int64(n)
}

// contentJSONBytes returns len(json.Marshal(content)) without building the
// JSON buffer for the common single-text-content case.
func contentJSONBytes(content []mcp.Content) int64 {
	if len(content) == 1 {
		if tc, ok := content[0].(*mcp.TextContent); ok && tc != nil && tc.Meta == nil && tc.Annotations == nil {
			if n := jsonStringLen(tc.Text); n >= 0 {
				// [{"type":"text","text":<quoted>}]
				return int64(len(`[{"type":"text","text":`)) + int64(n) + 2
			}
		}
	}
	raw, err := json.Marshal(content)
	if err != nil {
		return 0
	}
	return int64(len(raw))
}

// jsonStringLen returns the length of s encoded as a JSON string, including
// the surrounding quotes, matching encoding/json's default HTML escaping.
// It returns -1 when s contains invalid UTF-8 so the caller can fall back to
// json.Marshal.
func jsonStringLen(s string) int {
	n := 2
	for i := 0; i < len(s); {
		c := s[i]
		switch {
		case c == '"' || c == '\\' || c == '\b' || c == '\f' || c == '\n' || c == '\r' || c == '\t':
			n += 2
			i++
		case c < 0x20:
			n += 6
			i++
		case c == '<' || c == '>' || c == '&':
			n += 6
			i++
		case c < 0x80:
			n++
			i++
		default:
			r, size := utf8.DecodeRuneInString(s[i:])
			if r == utf8.RuneError && size == 1 {
				return -1
			}
			if r == '\u2028' || r == '\u2029' {
				n += 6
			} else {
				n += size
			}
			i += size
		}
	}
	return n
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
	a := parseActivityArgs(raw)
	return a.target()
}

type activityString string

func (s *activityString) UnmarshalJSON(b []byte) error {
	if len(b) == 0 || b[0] != '"' {
		return nil
	}
	var v string
	if err := json.Unmarshal(b, &v); err != nil {
		return err
	}
	*s = activityString(v)
	return nil
}

type activityLoose struct {
	str string
	val any
}

func (l *activityLoose) UnmarshalJSON(b []byte) error {
	if len(b) == 0 || string(b) == "null" {
		return nil
	}
	if b[0] == '"' {
		var s string
		if err := json.Unmarshal(b, &s); err != nil {
			return err
		}
		l.str, l.val = s, s
		return nil
	}
	return json.Unmarshal(b, &l.val)
}

type activityArgs struct {
	Command   activityString  `json:"command"`
	Args      json.RawMessage `json:"args"`
	SourceURL activityString  `json:"source_url"`
	Path      activityString  `json:"path"`
	From      activityLoose   `json:"from"`
	To        activityLoose   `json:"to"`
	Name      activityString  `json:"name"`
	Ref       activityString  `json:"ref"`
	Remote    activityLoose   `json:"remote"`
	Pattern   activityString  `json:"pattern"`
	Paths     json.RawMessage `json:"paths"`

	Offset       any `json:"offset"`
	Limit        any `json:"limit"`
	Line         any `json:"line"`
	Depth        any `json:"depth"`
	MaxEntries   any `json:"max_entries"`
	MaxResults   any `json:"max_results"`
	MaxFiles     any `json:"max_files"`
	Glob         any `json:"glob"`
	Branch       any `json:"branch"`
	RemoteBranch any `json:"remote_branch"`
	DryRun       any `json:"dry_run"`
	Recursive    any `json:"recursive"`
	All          any `json:"all"`
	Staged       any `json:"staged"`
	Stat         any `json:"stat"`
	Full         any `json:"full"`
	ReplaceAll   any `json:"replace_all"`
	FFOnly       any `json:"ff_only"`
	Switch       any `json:"switch"`
	Body         any `json:"body"`
	TailLines    any `json:"tail_lines"`
}

func parseActivityArgs(raw json.RawMessage) activityArgs {
	var args activityArgs
	if len(raw) == 0 {
		return args
	}
	if json.Unmarshal(raw, &args) != nil {
		return activityArgs{}
	}
	return args
}

func rawValue(raw json.RawMessage) any {
	if len(raw) == 0 || string(raw) == "null" {
		return nil
	}
	var v any
	if json.Unmarshal(raw, &v) != nil {
		return nil
	}
	return v
}

func (a *activityArgs) hasPaths() bool {
	return len(a.Paths) > 0 && string(a.Paths) != "null"
}

func (a *activityArgs) target() string {
	var target string
	switch {
	case a.Command != "":
		// Command arguments may carry secrets (tokens, passwords) that must
		// never reach the activity log; keep only argv[0] and the count.
		fields := strings.Fields(string(a.Command))
		extraCount := 0
		if len(fields) > 0 {
			target = fields[0]
			extraCount += len(fields) - 1
		}
		if extra, ok := rawValue(a.Args).([]any); ok {
			extraCount += len(extra)
		}
		if extraCount > 0 {
			target += fmt.Sprintf(" (+%d args)", extraCount)
		}
	case a.SourceURL != "":
		target = urlHost(string(a.SourceURL)) + " → " + string(a.Path)
	case a.From.str != "" || a.To.str != "":
		target = a.From.str + " → " + a.To.str
	case a.Path != "":
		target = string(a.Path)
	case a.Name != "":
		target = string(a.Name)
	case a.Ref != "":
		target = string(a.Ref)
	case a.Remote.str != "":
		target = a.Remote.str
	case a.hasPaths():
		if ps, ok := rawValue(a.Paths).([]any); ok && len(ps) > 0 {
			first, _ := ps[0].(string)
			target = first
			if len(ps) > 1 {
				target += fmt.Sprintf(" (+%d)", len(ps)-1)
			}
		}
	case a.Pattern != "":
		target = fmt.Sprintf("pattern(len=%d)", len(string(a.Pattern)))
	}
	return mayamcpapi.SanitizeTarget(target)
}

// summary extracts a small map of strictly non-sensitive arguments so the
// Logs view can show what a tool call was doing (e.g. line range, glob filter,
// branch) without leaking file contents or secrets.
func (a *activityArgs) summary() map[string]any {
	entries := []struct {
		k string
		v any
	}{
		{"offset", a.Offset}, {"limit", a.Limit}, {"from", a.From.val}, {"to", a.To.val},
		{"line", a.Line}, {"depth", a.Depth}, {"max_entries", a.MaxEntries},
		{"max_results", a.MaxResults}, {"max_files", a.MaxFiles}, {"glob", a.Glob},
		{"branch", a.Branch}, {"remote", a.Remote.val}, {"remote_branch", a.RemoteBranch},
		{"dry_run", a.DryRun}, {"recursive", a.Recursive}, {"all", a.All},
		{"staged", a.Staged}, {"stat", a.Stat}, {"full", a.Full},
		{"replace_all", a.ReplaceAll}, {"ff_only", a.FFOnly}, {"switch", a.Switch},
		{"body", a.Body}, {"tail_lines", a.TailLines},
	}
	var out map[string]any
	for _, e := range entries {
		if e.v == nil {
			continue
		}
		if s, isStr := e.v.(string); isStr {
			if s == "" {
				continue
			}
			if out == nil {
				out = make(map[string]any)
			}
			out[e.k] = mayamcpapi.SanitizeTarget(s)
		} else {
			if out == nil {
				out = make(map[string]any)
			}
			out[e.k] = e.v
		}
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
