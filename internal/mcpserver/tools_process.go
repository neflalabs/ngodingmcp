package mcpserver

// Consolidated background process tool (opt-in, registered only when
// Options.Processes is set): process (actions: start, list, logs, stop,
// restart, stop_all). Commands go through the same allowlist as run_command;
// the lifecycle itself lives in internal/procman.
// Also registers the consolidated sysproc tool.

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"ngodingmcp/internal/auth"
	"ngodingmcp/internal/procman"
	"ngodingmcp/internal/runner"
)

type processArgs struct {
	Action         string            `json:"action" jsonschema:"start, list, logs, wait, stop, restart or stop_all"`
	Name           string            `json:"name,omitempty" jsonschema:"process name (start/logs/wait/stop/restart)"`
	Command        string            `json:"command,omitempty" jsonschema:"allowlisted command, e.g. \"bun run dev\" (start)"`
	Args           []string          `json:"args,omitempty" jsonschema:"additional command arguments (start)"`
	Cwd            string            `json:"cwd,omitempty" jsonschema:"working directory relative to workspace root (start)"`
	Env            map[string]string `json:"env,omitempty" jsonschema:"env vars: PORT, HOST, HOSTNAME, NODE_ENV, BUN_ENV, CI (start)"`
	WaitForLog     string            `json:"wait_for_log,omitempty" jsonschema:"regex output must match before start returns (start)"`
	WaitForPort    int               `json:"wait_for_port,omitempty" jsonschema:"TCP port that must accept connections (start)"`
	TimeoutSeconds int               `json:"timeout_seconds,omitempty" jsonschema:"timeout in seconds (start/wait/stop/restart/stop_all; wait defaults to 25s, max 45s)"`
	TailLines      int               `json:"tail_lines,omitempty" jsonschema:"trailing lines when after_seq is 0, default 100 (logs)"`
	AfterSeq       int64             `json:"after_seq,omitempty" jsonschema:"nextSeq from previous logs call (logs)"`
	Timestamps     *bool             `json:"timestamps,omitempty" jsonschema:"prefix log lines with time, default true (logs)"`
	Wait           *bool             `json:"wait,omitempty" jsonschema:"wait for exit, default true (stop)"`
	Full           bool              `json:"full,omitempty" jsonschema:"return the complete output instead of the compact default (wait)"`
}

type processInfoOut struct {
	procman.Info
}

type listProcessesOut struct {
	Processes []procman.Info `json:"processes"`
}

// processLogsOut preserves camelCase nextSeq for existing MCP client compatibility.
type processLogsOut struct {
	procman.Info
	Logs      string            `json:"logs"`
	Lines     []procman.LogLine `json:"lines"`
	NextSeq   int64             `json:"nextSeq"`
	Truncated bool              `json:"truncated"`
	Dropped   bool              `json:"dropped"`
}

func processControlAllowed(mgr *procman.Manager) bool {
	return mgr.Tier() == "" || runner.AllowProcessControl(mgr.Tier())
}

func publicProcessInfo(ctx context.Context, ws Workspace, info procman.Info) procman.Info {
	if ws == nil {
		return info
	}
	if p, ok := auth.PrincipalFrom(ctx); ok && p.Has(auth.ScopeAdmin) {
		return info
	}
	root := ws.Root()
	if info.Dir != "" {
		if rel, err := filepath.Rel(root, info.Dir); err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			info.Dir = filepath.ToSlash(rel)
		} else {
			info.Dir = ""
		}
	}
	if len(info.Argv) > 0 {
		argv := append([]string(nil), info.Argv...)
		for i, a := range argv {
			if filepath.IsAbs(a) {
				if rel, err := filepath.Rel(root, a); err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
					argv[i] = filepath.ToSlash(rel)
				} else {
					argv[i] = filepath.Base(a)
				}
			} else {
				argv[i] = ws.ScrubPaths(a)
			}
		}
		info.Argv = argv
	}
	return info
}

// addProcessTools registers the consolidated process and sysproc tools backed by mgr.
func addProcessTools(s *mcp.Server, ws Workspace, mgr *procman.Manager, namespace string) {
	if namespace == "" {
		namespace = defaultMetaNamespace
	}
	allowControl := processControlAllowed(mgr)
	desc := "Manage background processes (no shell). action: start, list, logs, wait"
	if allowControl {
		desc += ", stop, restart or stop_all"
	}
	desc += ". "
	if t := mgr.Tier(); t != "" {
		desc += runner.TierSummary(t)
	} else {
		prefix, exact := mgr.Allowlist()
		desc += allowlistDescription(prefix, withoutRestart(exact))
	}
	var ann *mcp.ToolAnnotations
	if allowControl {
		ann = destructive()
	}

	addUntypedTool(s, &mcp.Tool{
		Name:        "process",
		Description: desc,
		Annotations: ann,
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in processArgs) (*mcp.CallToolResult, any, error) {
		activeMgr := resolveProcesses(ctx, mgr)
		activeWS := resolveWorkspace(ctx, ws)
		switch strings.ToLower(strings.TrimSpace(in.Action)) {
		case "start":
			argv := append(strings.Fields(in.Command), in.Args...)
			if len(argv) == 0 {
				return nil, nil, runner.ErrEmptyCommand
			}
			info, err := activeMgr.StartWithOptions(procman.StartOptions{
				Name:         in.Name,
				Argv:         argv,
				Dir:          in.Cwd,
				Env:          in.Env,
				ReadyLog:     in.WaitForLog,
				ReadyPort:    in.WaitForPort,
				ReadyTimeout: seconds(in.TimeoutSeconds),
			})
			if err != nil {
				if errors.Is(err, procman.ErrNotReady) && info.Name != "" {
					_, logs, _ := activeMgr.Logs(info.Name, 20, 0)
					if tail := formatLogLines(logs, true); tail != "" {
						return nil, nil, fmt.Errorf("%w\nrecent output:\n%s\nprocess %q is still running; use process action=stop to end it", err, tail, info.Name)
					}
					return nil, nil, fmt.Errorf("%w\nprocess %q is still running; use process action=stop to end it", err, info.Name)
				}
				return nil, nil, err
			}
			info = publicProcessInfo(ctx, activeWS, info)
			text := fmt.Sprintf("started %s (pid %d): %s", info.Name, info.PID, info.ArgvString())
			if info.Dir != "" {
				text += "\ncwd: " + info.Dir
			}
			text += fmt.Sprintf("\nready: %t", info.Ready)
			return textResult(text), processInfoOut{Info: info}, nil
		case "list":
			procs := activeMgr.List()
			for i := range procs {
				procs[i] = publicProcessInfo(ctx, activeWS, procs[i])
			}
			var b strings.Builder
			if len(procs) == 0 {
				b.WriteString("no processes\n")
			} else {
				fmt.Fprintf(&b, "%-14s %-8s %-8s %-7s %-6s %8s  %s\n", "name", "status", "ready", "pid", "exit", "runtime", "command")
				for _, p := range procs {
					exit := "-"
					if !p.Running {
						exit = fmt.Sprintf("%d", p.ExitCode)
					}
					fmt.Fprintf(&b, "%-14s %-8s %-8t %-7d %-6s %8s  %s\n",
						p.Name, processStatus(p), p.Ready, p.PID, exit, formatDuration(p.DurationMS), p.ArgvString())
				}
			}
			return textResult(b.String()), listProcessesOut{Processes: procs}, nil
		case "logs":
			info, logs, err := activeMgr.Logs(in.Name, in.TailLines, in.AfterSeq)
			if err != nil {
				return nil, nil, err
			}
			info = publicProcessInfo(ctx, activeWS, info)
			timestamps := in.Timestamps == nil || *in.Timestamps
			var b strings.Builder
			fmt.Fprintf(&b, "%s (%s, pid %d, %s)\n", info.Name, processStatus(info), info.PID, formatDuration(info.DurationMS))
			body := formatLogLines(logs, timestamps)
			if body != "" {
				b.WriteString("\n")
				b.WriteString(body)
				b.WriteString("\n")
			} else if in.AfterSeq > 0 {
				b.WriteString("(no new output)\n")
			} else {
				b.WriteString("(no output yet)\n")
			}
			fmt.Fprintf(&b, "next_seq: %d", logs.NextSeq)
			return textResult(b.String()), processLogsOut{
				Info:      info,
				Logs:      body,
				Lines:     logs.Lines,
				NextSeq:   logs.NextSeq,
				Truncated: logs.Truncated,
				Dropped:   logs.Dropped,
			}, nil
		case "wait":
			info, done, err := activeMgr.Wait(ctx, in.Name, seconds(in.TimeoutSeconds))
			if err != nil {
				return nil, nil, err
			}
			info = publicProcessInfo(ctx, activeWS, info)
			if !done {
				// Token-efficient status line: never re-dump logs while running.
				res := textResult(fmt.Sprintf("still running: %s (pid: %d, elapsed: %s)", info.Name, info.PID, formatDuration(info.DurationMS)))
				res.Meta = mcp.Meta{namespace + "/running": true}
				return res, processInfoOut{Info: info}, nil
			}
			_, logs, err := activeMgr.Logs(in.Name, 200, 0)
			if err != nil {
				return nil, nil, err
			}
			raw := formatLogLines(logs, false)
			output, compacted := raw, false
			if !in.Full {
				output, compacted = applyRTKCompaction(info.Argv, raw, true)
			}
			var b strings.Builder
			fmt.Fprintf(&b, "%s (exited, exit code: %d, duration: %s)\n", info.Name, info.ExitCode, formatDuration(info.DurationMS))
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
			if logs.Dropped {
				b.WriteString("[output truncated]\n")
			}
			res := textResult(b.String())
			res.Meta = mcp.Meta{
				namespace + "/running":  false,
				namespace + "/exitCode": info.ExitCode,
			}
			return res, processInfoOut{Info: info}, nil
		case "stop":
			if !processControlAllowed(activeMgr) {
				return nil, nil, fmt.Errorf("process action=stop requires tier ops")
			}
			wait := in.Wait == nil || *in.Wait
			info, err := activeMgr.Stop(in.Name, seconds(in.TimeoutSeconds), wait)
			if err != nil {
				return nil, nil, err
			}
			info = publicProcessInfo(ctx, activeWS, info)
			return textResult(fmt.Sprintf("%s %s", info.Name, stopState(info, wait))), processInfoOut{Info: info}, nil
		case "restart":
			if !processControlAllowed(activeMgr) {
				return nil, nil, fmt.Errorf("process action=restart requires tier ops")
			}
			info, err := activeMgr.Restart(in.Name, seconds(in.TimeoutSeconds))
			if err != nil {
				return nil, nil, err
			}
			info = publicProcessInfo(ctx, activeWS, info)
			return textResult(fmt.Sprintf("restarted %s (pid %d): %s", info.Name, info.PID, info.ArgvString())), processInfoOut{Info: info}, nil
		case "stop_all":
			if !processControlAllowed(activeMgr) {
				return nil, nil, fmt.Errorf("process action=stop_all requires tier ops")
			}
			procs := activeMgr.StopAll(ctx, seconds(in.TimeoutSeconds))
			for i := range procs {
				procs[i] = publicProcessInfo(ctx, activeWS, procs[i])
			}
			running := 0
			for _, p := range procs {
				if p.Running {
					running++
				}
			}
			return textResult(fmt.Sprintf("stopped processes; %d still running", running)), listProcessesOut{Processes: procs}, nil
		default:
			if processControlAllowed(activeMgr) {
				return nil, nil, fmt.Errorf("unknown action %q; use start, list, logs, wait, stop, restart or stop_all", in.Action)
			}
			return nil, nil, fmt.Errorf("unknown action %q; use start, list, logs or wait", in.Action)
		}
	})

	addSysProcTool(s, mgr, allowControl)
}

// --- formatting helpers ----------------------------------------------------

// processStatus is the one-word lifecycle state shown in listings.
func processStatus(p procman.Info) string {
	switch {
	case p.Running && p.Stopping:
		return "stopping"
	case p.Running && !p.Ready:
		return "starting"
	case p.Running:
		return "running"
	default:
		return "exited"
	}
}

// stopState describes the outcome of a stop request.
func stopState(info procman.Info, wait bool) string {
	switch {
	case info.Running:
		return "stopping"
	case !wait:
		return "stop requested"
	case info.ExitCode != 0:
		return fmt.Sprintf("stopped (exit code %d)", info.ExitCode)
	default:
		return "stopped"
	}
}

// formatLogLines renders captured output, marking gaps in the ring buffer.
func formatLogLines(res procman.LogsResult, timestamps bool) string {
	var b strings.Builder
	if res.Truncated {
		b.WriteString("[... lines dropped since the given cursor ...]\n")
	}
	if res.Dropped {
		b.WriteString("[... older output dropped by ring buffer ...]\n")
	}
	for _, line := range res.Lines {
		if timestamps {
			b.WriteString(line.Time.Format("15:04:05") + "  " + line.Text + "\n")
		} else {
			b.WriteString(line.Text + "\n")
		}
	}
	return strings.TrimRight(b.String(), "\n")
}

// formatDuration renders a runtime in milliseconds compactly (850ms, 4.2s, 3m10s).
func formatDuration(ms int64) string {
	if ms < 1000 {
		return fmt.Sprintf("%dms", ms)
	}
	d := time.Duration(ms) * time.Millisecond
	if d < time.Minute {
		return fmt.Sprintf("%.1fs", d.Seconds())
	}
	return d.Round(time.Second).String()
}
