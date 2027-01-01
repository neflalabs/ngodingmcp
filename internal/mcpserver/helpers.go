package mcpserver

// Small helpers shared by the tool files: text results, the annotation
// presets every tool picks from, and description/duration utilities.

import (
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"ngodingmcp/internal/runner"
)

// textResult wraps text as the human-readable part of a tool result. The
// structured part comes from the handler's typed output.
func textResult(text string) *mcp.CallToolResult {
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: text}}}
}

// boolPtr returns a pointer to b, for the optional *bool annotation hints.
func boolPtr(b bool) *bool { return &b }

// readOnly marks a tool that never changes the workspace or any process.
// Set all hint fields explicitly so clients do not fall back to MCP defaults
// (destructiveHint=true, openWorldHint=true).
func readOnly() *mcp.ToolAnnotations {
	return &mcp.ToolAnnotations{
		ReadOnlyHint:    true,
		DestructiveHint: boolPtr(false),
		IdempotentHint:  true,
		OpenWorldHint:   boolPtr(false),
	}
}

// destructive marks a tool that may overwrite or remove existing data.
func destructive() *mcp.ToolAnnotations {
	return &mcp.ToolAnnotations{DestructiveHint: boolPtr(true)}
}

// additive marks a tool that changes the workspace but only adds to it.
func additive() *mcp.ToolAnnotations {
	return &mcp.ToolAnnotations{DestructiveHint: boolPtr(false)}
}

// clampInt returns def when v <= 0, max when max > 0 && v > max, else v.
func clampInt(v, def, max int) int {
	if v <= 0 {
		return def
	}
	if max > 0 && v > max {
		return max
	}
	return v
}

// seconds converts a whole-second tool argument to a duration. Zero or a
// negative value is passed through so the callee applies its own default.
func seconds(n int) time.Duration {
	return time.Duration(n) * time.Second
}

// allowlistDescription lists the allowed commands for run_command and
// start_process descriptions. It returns "" when both lists are empty.
func allowlistDescription(prefix, exact []string) string {
	var desc string
	if len(prefix) > 0 {
		desc += "Allowed prefixes: " + strings.Join(prefix, ", ") + ". "
	}
	if len(exact) > 0 {
		desc += "Exact commands (no extra args): " + strings.Join(exact, ", ") + ". "
	}
	for _, e := range exact {
		if e == runner.RestartCommand {
			desc += "`" + runner.RestartCommand + "` (run_command only) restarts this server about a second after replying, " +
				"e.g. after `go build -o ngodingmcp .`; calls fail for a few seconds. "
			break
		}
	}
	return desc
}

// withoutRestart drops the restart command from an exact allowlist, for
// tools that refuse it (start_process).
func withoutRestart(exact []string) []string {
	out := make([]string, 0, len(exact))
	for _, e := range exact {
		if e != runner.RestartCommand {
			out = append(out, e)
		}
	}
	return out
}
