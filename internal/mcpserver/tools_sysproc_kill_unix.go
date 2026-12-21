//go:build unix

package mcpserver

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"ngodingmcp/internal/procman"
)

type processKillPIDArgs struct {
	PID            int  `json:"pid" jsonschema:"PID to terminate (must have cwd inside active workspace)"`
	Force          bool `json:"force,omitempty" jsonschema:"send SIGKILL immediately instead of SIGTERM"`
	TimeoutSeconds int  `json:"timeout_seconds,omitempty" jsonschema:"grace period before SIGKILL when force=false (default 5)"`
}

type processKillPIDOut struct {
	PID    int    `json:"pid"`
	Signal string `json:"signal"`
	Alive  bool   `json:"alive"`
}

func addProcessKillPID(s *mcp.Server, mgr *procman.Manager) {
	addUntypedTool(s, &mcp.Tool{
		Name:        "process_kill_pid",
		Description: "Stop an OS process by PID if its cwd is inside the active workspace (tier: ops).",
		Annotations: destructive(),
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in processKillPIDArgs) (*mcp.CallToolResult, processKillPIDOut, error) {
		if in.PID <= 1 {
			return nil, processKillPIDOut{}, fmt.Errorf("invalid pid %d", in.PID)
		}
		if in.PID == os.Getpid() {
			return nil, processKillPIDOut{}, fmt.Errorf("refusing to kill the MCP server itself (pid %d)", in.PID)
		}

		wsRoot := resolveProcesses(ctx, mgr).Root()
		resolvedRoot := wsRoot
		if r, err := filepath.EvalSymlinks(wsRoot); err == nil {
			resolvedRoot = r
		}
		cwd, err := os.Readlink(fmt.Sprintf("/proc/%d/cwd", in.PID))
		if err != nil {
			return nil, processKillPIDOut{}, fmt.Errorf("cannot inspect cwd for pid %d: %w", in.PID, err)
		}
		cleanRoot := filepath.Clean(resolvedRoot)
		cleanCwd := filepath.Clean(cwd)
		inWS := cleanRoot != "" && (cleanCwd == cleanRoot || strings.HasPrefix(cleanCwd, cleanRoot+string(filepath.Separator)))
		if !inWS {
			return nil, processKillPIDOut{}, fmt.Errorf("refusing to kill pid %d: process cwd is outside active workspace", in.PID)
		}

		proc, err := os.FindProcess(in.PID)
		if err != nil {
			return nil, processKillPIDOut{}, fmt.Errorf("find pid %d: %w", in.PID, err)
		}

		sigName := "SIGTERM"
		if in.Force {
			sigName = "SIGKILL"
			if err := proc.Signal(syscall.SIGKILL); err != nil {
				return nil, processKillPIDOut{}, fmt.Errorf("kill pid %d: %w", in.PID, err)
			}
			return textResult(fmt.Sprintf("sent SIGKILL to pid %d", in.PID)), processKillPIDOut{PID: in.PID, Signal: sigName, Alive: pidAlive(in.PID)}, nil
		}

		if err := proc.Signal(syscall.SIGTERM); err != nil {
			return nil, processKillPIDOut{}, fmt.Errorf("term pid %d: %w", in.PID, err)
		}

		waitSec := in.TimeoutSeconds
		if waitSec <= 0 {
			waitSec = 5
		} else if waitSec > 60 {
			waitSec = 60
		}
		wait := seconds(waitSec)
		deadline := time.Now().Add(wait)
		timer := time.NewTimer(100 * time.Millisecond)
		defer timer.Stop()
		for time.Now().Before(deadline) {
			if !pidAlive(in.PID) {
				return textResult(fmt.Sprintf("stopped pid %d with SIGTERM", in.PID)), processKillPIDOut{PID: in.PID, Signal: sigName, Alive: false}, nil
			}
			timer.Reset(100 * time.Millisecond)
			select {
			case <-ctx.Done():
				return nil, processKillPIDOut{}, ctx.Err()
			case <-timer.C:
			}
		}

		_ = proc.Signal(syscall.SIGKILL)
		sigName = "SIGKILL"
		time.Sleep(100 * time.Millisecond)
		alive := pidAlive(in.PID)
		msg := fmt.Sprintf("escalated pid %d to SIGKILL after %s", in.PID, wait)
		if !alive {
			msg = fmt.Sprintf("stopped pid %d (escalated to SIGKILL after %s)", in.PID, wait)
		}
		return textResult(msg), processKillPIDOut{PID: in.PID, Signal: sigName, Alive: alive}, nil
	})
}

func pidAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	err := syscall.Kill(pid, 0)
	if err != nil {
		return false
	}
	data, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		return true
	}
	// Zombie processes still respond to kill(0) with nil; treat 'Z' as exited.
	if i := strings.LastIndexByte(string(data), ')'); i >= 0 && i+2 < len(data) && data[i+2] == 'Z' {
		return false
	}
	return true
}
