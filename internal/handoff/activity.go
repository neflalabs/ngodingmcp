package handoff

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"strings"

	"ngodingmcp/internal/audit"
)

// maxAuditTailBytes caps how much of each audit log file is scanned backward.
const maxAuditTailBytes int64 = 512 << 10

var mutatingAuditTools = map[string]bool{
	"write_file":              true,
	"edit_file":               true,
	"apply_patch":             true,
	"replace_text":            true,
	"insert_text":             true,
	"delete_lines":            true,
	"replace_lines":           true,
	"search_and_replace":      true,
	"mkdir_path":              true,
	"move_path":               true,
	"delete_path":             true,
	"undo_file":               true,
	"download_file":           true,
	"copy_between_workspaces": true,
	"run_command":             true,
	"git_write":               true,
}

// FormatClientLabel formats a uniform client identity across handoff notes and
// last_activity entries. It prefers label (e.g. configured client token label),
// falls back to principal (stripping a leading "oauth:" prefix), and appends
// the short session ID in parentheses when available.
func FormatClientLabel(label, principal, session string) string {
	lbl := strings.TrimSpace(label)
	prin := strings.TrimSpace(principal)
	prin = strings.TrimPrefix(prin, "oauth:")
	sess := strings.TrimSpace(session)

	name := lbl
	if name == "" {
		name = prin
	}
	switch {
	case name != "" && sess != "":
		return name + " (" + sess + ")"
	case name != "":
		return name
	case sess != "":
		return sess
	default:
		return "unknown"
	}
}

// LastActivityFromLogger returns the newest non-dry-run mutating tool call
// matching canonicalRoot. It queries the SQLite-backed Sink synchronously when
// available and falls back to LastActivityFromAudit for JSONL loggers.
func LastActivityFromLogger(ctx context.Context, logger *audit.Logger, canonicalRoot string) *LastActivity {
	if logger == nil || canonicalRoot == "" || ctx.Err() != nil {
		return nil
	}
	if logger.HasSink() {
		tools := make([]string, 0, len(mutatingAuditTools))
		for t := range mutatingAuditTools {
			tools = append(tools, t)
		}
		e, err := logger.LatestMutating(ctx, KeyForRoot(canonicalRoot), tools)
		if err != nil || e == nil {
			return nil
		}
		return &LastActivity{
			Tool:       e.Tool,
			Target:     RedactSecrets(e.Path),
			Result:     e.Result,
			FromClient: FormatClientLabel("", e.PrincipalID, e.Session),
			At:         e.TS.UTC(),
		}
	}
	return LastActivityFromAudit(ctx, logger.Path(), canonicalRoot)
}

// LastActivityFromAudit reads up to 512 KiB from the tail of auditPath and
// auditPath+".1" to find the newest non-dry-run mutating tool call matching
// canonicalRoot's RootKey. If the active audit log exceeds maxAuditTailBytes
// without a match in its tail window, it returns nil instead of falling back
// to auditPath+".1" so stale rotated activity is never reported.
func LastActivityFromAudit(ctx context.Context, auditPath, canonicalRoot string) *LastActivity {
	if auditPath == "" || canonicalRoot == "" {
		return nil
	}
	targetKey := KeyForRoot(canonicalRoot)
	for i, path := range []string{auditPath, auditPath + ".1"} {
		if ctx.Err() != nil {
			return nil
		}
		act, truncated := findInAuditTail(ctx, path, targetKey)
		if act != nil {
			return act
		}
		if i == 0 && truncated {
			return nil
		}
	}
	return nil
}

func findInAuditTail(ctx context.Context, path, targetKey string) (*LastActivity, bool) {
	f, err := os.Open(path)
	if err != nil {
		return nil, false
	}
	defer func() { _ = f.Close() }()

	info, err := f.Stat()
	if err != nil || info.Size() == 0 {
		return nil, false
	}
	start := int64(0)
	truncated := false
	if info.Size() > maxAuditTailBytes {
		start = info.Size() - maxAuditTailBytes
		truncated = true
	}
	if _, err := f.Seek(start, io.SeekStart); err != nil {
		return nil, false
	}
	data, err := io.ReadAll(io.LimitReader(f, maxAuditTailBytes))
	if err != nil || len(data) == 0 {
		return nil, truncated
	}
	if start > 0 {
		idx := bytes.IndexByte(data, '\n')
		if idx < 0 {
			return nil, true
		}
		data = data[idx+1:]
	}

	lines := bytes.Split(data, []byte("\n"))
	for i := len(lines) - 1; i >= 0; i-- {
		if ctx.Err() != nil {
			return nil, truncated
		}
		line := bytes.TrimSpace(lines[i])
		if len(line) == 0 {
			continue
		}
		var e audit.Entry
		if err := json.Unmarshal(line, &e); err != nil {
			continue
		}
		if e.DryRun || e.RootKey != targetKey || !mutatingAuditTools[e.Tool] {
			continue
		}
		return &LastActivity{
			Tool:       e.Tool,
			Target:     RedactSecrets(e.Path),
			Result:     e.Result,
			FromClient: FormatClientLabel("", e.PrincipalID, e.Session),
			At:         e.TS.UTC(),
		}, truncated
	}
	return nil, truncated
}
