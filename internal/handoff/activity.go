package handoff

import (
	"context"
	"strings"

	"ngodingmcp/internal/audit"
)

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
// matching canonicalRoot from the SQLite-backed audit Sink. Returns nil when
// no Sink is attached or the context is canceled.
func LastActivityFromLogger(ctx context.Context, logger *audit.Logger, canonicalRoot string) *LastActivity {
	if logger == nil || !logger.HasSink() || canonicalRoot == "" || ctx.Err() != nil {
		return nil
	}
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
