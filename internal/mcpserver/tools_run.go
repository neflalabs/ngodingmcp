package mcpserver

// Command tool (opt-in, registered only when Options.Runner is set):
// run_command executes one allowlisted command without a shell. The allowlist,
// timeout and output limits are enforced by internal/runner.

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"ngodingmcp/internal/procman"
	"ngodingmcp/internal/runner"
)

type runCommandArgs struct {
	Command        string   `json:"command" jsonschema:"allowlisted command, e.g. \"go test\""`
	Args           []string `json:"args,omitempty" jsonschema:"additional arguments appended to the command"`
	Cwd            string   `json:"cwd,omitempty" jsonschema:"working directory relative to the workspace root"`
	TimeoutSeconds int      `json:"timeout_seconds,omitempty" jsonschema:"timeout in seconds (capped by the server)"`
	Full           bool     `json:"full,omitempty" jsonschema:"return the complete output instead of the compact default"`
	AutoBackground *bool    `json:"auto_background,omitempty" jsonschema:"promote long-running commands to a background process after the soft timeout (default true when process manager is enabled)"`
}

func addRunCommand(s *mcp.Server, ws Workspace, run *runner.Runner, mgr *procman.Manager, namespace string) {
	desc := "Run an allowlisted command in the workspace root (no shell); output is compacted by default, full=true for everything. "
	if mgr != nil {
		desc += "If a command runs past the soft timeout (20s), it is automatically promoted to a background process instead of being killed; monitor it with process(action=\"wait\"|\"logs\"). "
	}
	if t := run.Tier(); t != "" {
		desc += runner.TierSummary(t)
	} else {
		desc += allowlistDescription(run.Allowlist(), run.ExactAllowlist())
	}
	if run.Check(strings.Fields(runner.RestartCommand)) == nil {
		desc += " To restart this MCP server safely, run `ngodingmcp restart` (detached 1s hook; do not use systemctl)."
	}
	// The transcript in the text content is the whole result; a structured
	// copy would repeat the command output. The exit status also goes into
	// _meta so the activity log can flag a failing command.
	addTextTool(s, &mcp.Tool{
		Name:        "run_command",
		Description: desc,
		Annotations: destructive(),
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in runCommandArgs) (*mcp.CallToolResult, any, error) {
		argv := append(strings.Fields(in.Command), in.Args...)
		if len(argv) == 0 {
			return nil, nil, runner.ErrEmptyCommand
		}

		activeRun := resolveRunner(ctx, run)
		activeMgr := resolveProcesses(ctx, mgr)
		timeout := activeRun.Timeout()
		shortCallerTimeout := false
		if in.TimeoutSeconds > 0 {
			// A shorter caller deadline stays an error (ErrCallerDeadline).
			// At or above the runner timeout, let the runner enforce its own
			// limit so a capped request still reports a timedOut result.
			// Compare in seconds before converting to time.Duration to avoid
			// int64 overflow for huge values.
			if int64(in.TimeoutSeconds) < int64(timeout/time.Second) {
				requested := time.Duration(in.TimeoutSeconds) * time.Second
				if requested > 0 && requested < timeout {
					shortCallerTimeout = true
					var cancel context.CancelFunc
					ctx, cancel = context.WithTimeout(ctx, requested)
					defer cancel()
				}
			}
		}

		autoEnabled := in.AutoBackground == nil || *in.AutoBackground
		canPromote := activeMgr != nil &&
			autoEnabled &&
			!shortCallerTimeout &&
			!runner.IsRestart(argv) &&
			timeout > procman.DefaultAutoPromoteTimeout

		if canPromote {
			epRes, err := activeMgr.RunOrPromote(ctx, procman.StartOptions{
				Argv: argv,
				Dir:  in.Cwd,
			}, procman.DefaultAutoPromoteTimeout)
			if err == nil {
				if epRes.Promoted {
					epRes.Info = publicProcessInfo(ctx, resolveWorkspace(ctx, ws), epRes.Info)
					result := textResult(formatPromotedResult(epRes, procman.DefaultAutoPromoteTimeout, processControlAllowed(activeMgr)))
					result.Meta = promotedMetaWith(namespace, epRes.Info)
					return result, nil, nil
				}
				res := runner.Result{
					Argv:       epRes.Info.Argv,
					ExitCode:   epRes.Info.ExitCode,
					Output:     epRes.Output,
					Truncated:  epRes.Truncated,
					DurationMS: epRes.Info.DurationMS,
				}
				result := textResult(formatRunResult(res, timeout, in.Full))
				result.Meta = runMetaWith(namespace, res)
				return result, nil, nil
			}
			// When procman is full, fall back smoothly to synchronous run_command.
			if !errors.Is(err, procman.ErrTooMany) {
				return nil, nil, err
			}
		}

		res, err := activeRun.RunInDir(ctx, in.Cwd, argv)
		if err != nil {
			return nil, nil, err
		}
		result := textResult(formatRunResult(res, timeout, in.Full))
		result.Meta = runMetaWith(namespace, res)
		return result, nil, nil
	})
}

func promotedMetaWith(namespace string, info procman.Info) mcp.Meta {
	_, timedKey := metaKeys(namespace)
	return mcp.Meta{
		namespace + "/promoted":    true,
		namespace + "/processName": info.Name,
		namespace + "/pid":         info.PID,
		timedKey:                   false,
	}
}

func formatPromotedResult(res procman.EphemeralResult, after time.Duration, allowStop bool) string {
	var b strings.Builder
	fmt.Fprintf(&b, "$ %s\n", runner.FormatArgv(res.Info.Argv))
	fmt.Fprintf(&b, "status: running_in_background (promoted after %s)\n", after)
	fmt.Fprintf(&b, "process: %s (pid: %d)\n", res.Info.Name, res.Info.PID)
	if res.Info.Dir != "" {
		fmt.Fprintf(&b, "cwd: %s\n", res.Info.Dir)
	}
	if strings.TrimSpace(res.Output) != "" {
		b.WriteString("\n[initial output]\n")
		b.WriteString(res.Output)
		if !strings.HasSuffix(res.Output, "\n") {
			b.WriteString("\n")
		}
	}
	if allowStop {
		fmt.Fprintf(&b, "\n[still running; use process(action=\"wait\", name=\"%s\"), process(action=\"logs\", name=\"%s\"), or process(action=\"stop\", name=\"%s\")]\n", res.Info.Name, res.Info.Name, res.Info.Name)
	} else {
		fmt.Fprintf(&b, "\n[still running; use process(action=\"wait\", name=\"%s\") or process(action=\"logs\", name=\"%s\")]\n", res.Info.Name, res.Info.Name)
	}
	return b.String()
}

// _meta keys are namespaced as the MCP spec asks for implementation-specific
// entries; clients do not show _meta to the model. The namespace is an option
// so another server can reuse the same run tool without the ngodingmcp prefix.
func metaKeys(namespace string) (exitCode, timedOut string) {
	return namespace + "/exitCode", namespace + "/timedOut"
}

// runMetaWith reports the exit status of a finished command in _meta.
func runMetaWith(namespace string, res runner.Result) mcp.Meta {
	exitKey, timedKey := metaKeys(namespace)
	return mcp.Meta{
		exitKey:  res.ExitCode,
		timedKey: res.TimedOut,
	}
}

// runMeta keeps the default namespace for tests and callers that do not
// configure Options.MetaNamespace.
func runMeta(res runner.Result) mcp.Meta {
	return runMetaWith(defaultMetaNamespace, res)
}

// formatRunResult renders a finished command as a terminal-style transcript.
// Unless full is set, large output is compacted (see compactRunOutput).
func formatRunResult(res runner.Result, timeout time.Duration, full bool) string {
	var b strings.Builder
	fmt.Fprintf(&b, "$ %s\n", runner.FormatArgv(res.Argv))
	if res.TimedOut {
		fmt.Fprintf(&b, "timed out after %s\n", timeout)
	} else {
		fmt.Fprintf(&b, "exit code: %d\n", res.ExitCode)
	}
	fmt.Fprintf(&b, "duration: %dms\n", res.DurationMS)
	output, compacted := res.Output, false
	if !full {
		output, compacted = applyRTKCompaction(res.Argv, output, false)
	}
	if output != "" {
		b.WriteString("\n")
		b.WriteString(output)
		if !strings.HasSuffix(output, "\n") {
			b.WriteString("\n")
		}
	}
	if compacted {
		b.WriteString("[compact output; set full=true for the complete transcript]\n")
	}
	if res.Truncated {
		b.WriteString("[output truncated]\n")
	}
	return b.String()
}
