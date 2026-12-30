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

// LastActivityFromAudit reads up to 512 KiB from the tail of auditPath and
// auditPath+".1" to find the newest non-dry-run mutating tool call matching
// canonicalRoot's RootKey. Returns nil when unavailable or not found.
func LastActivityFromAudit(ctx context.Context, auditPath, canonicalRoot string) *LastActivity {
	if auditPath == "" || canonicalRoot == "" {
		return nil
	}
	targetKey := KeyForRoot(canonicalRoot)
	for _, path := range []string{auditPath, auditPath + ".1"} {
		if ctx.Err() != nil {
			return nil
		}
		if act := findInAuditTail(ctx, path, targetKey); act != nil {
			return act
		}
	}
	return nil
}

func findInAuditTail(ctx context.Context, path, targetKey string) *LastActivity {
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer func() { _ = f.Close() }()

	info, err := f.Stat()
	if err != nil || info.Size() == 0 {
		return nil
	}
	start := int64(0)
	if info.Size() > maxAuditTailBytes {
		start = info.Size() - maxAuditTailBytes
	}
	if _, err := f.Seek(start, io.SeekStart); err != nil {
		return nil
	}
	data, err := io.ReadAll(io.LimitReader(f, maxAuditTailBytes))
	if err != nil || len(data) == 0 {
		return nil
	}
	if start > 0 {
		idx := bytes.IndexByte(data, '\n')
		if idx < 0 {
			return nil
		}
		data = data[idx+1:]
	}

	lines := bytes.Split(data, []byte("\n"))
	for i := len(lines) - 1; i >= 0; i-- {
		if ctx.Err() != nil {
			return nil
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
		from := strings.TrimSpace(e.PrincipalID)
		sess := strings.TrimSpace(e.Session)
		switch {
		case from != "" && sess != "":
			from = from + " (" + sess + ")"
		case from == "" && sess != "":
			from = sess
		case from == "":
			from = "unknown"
		}
		return &LastActivity{
			Tool:       e.Tool,
			Target:     RedactSecrets(e.Path),
			Result:     e.Result,
			FromClient: from,
			At:         e.TS.UTC(),
		}
	}
	return nil
}
