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

type processKillPIDOut struct {
	PID    int    `json:"pid"`
	Signal string `json:"signal"`
	Alive  bool   `json:"alive"`
}

func runProcessKillPID(ctx context.Context, mgr *procman.Manager, pid int, force bool, timeoutSeconds int) (*mcp.CallToolResult, any, error) {
	if pid <= 1 {
		return nil, nil, fmt.Errorf("invalid pid %d", pid)
	}
	if pid == os.Getpid() {
		return nil, nil, fmt.Errorf("refusing to kill the MCP server itself (pid %d)", pid)
	}

	wsRoot := resolveProcesses(ctx, mgr).Root()
	resolvedRoot := wsRoot
	if r, err := filepath.EvalSymlinks(wsRoot); err == nil {
		resolvedRoot = r
	}
	cwd, err := os.Readlink(fmt.Sprintf("/proc/%d/cwd", pid))
	if err != nil {
		return nil, nil, fmt.Errorf("cannot inspect cwd for pid %d: %w", pid, err)
	}
	cleanRoot := filepath.Clean(resolvedRoot)
	cleanCwd := filepath.Clean(cwd)
	inWS := cleanRoot != "" && (cleanCwd == cleanRoot || strings.HasPrefix(cleanCwd, cleanRoot+string(filepath.Separator)))
	if !inWS {
		return nil, nil, fmt.Errorf("refusing to kill pid %d: process cwd is outside active workspace", pid)
	}

	proc, err := os.FindProcess(pid)
	if err != nil {
		return nil, nil, fmt.Errorf("find pid %d: %w", pid, err)
	}

	sigName := "SIGTERM"
	if force {
		sigName = "SIGKILL"
		if err := proc.Signal(syscall.SIGKILL); err != nil {
			return nil, nil, fmt.Errorf("kill pid %d: %w", pid, err)
		}
		return textResult(fmt.Sprintf("sent SIGKILL to pid %d", pid)), processKillPIDOut{PID: pid, Signal: sigName, Alive: pidAlive(pid)}, nil
	}

	if err := proc.Signal(syscall.SIGTERM); err != nil {
		return nil, nil, fmt.Errorf("term pid %d: %w", pid, err)
	}

	waitSec := timeoutSeconds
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
		if !pidAlive(pid) {
			return textResult(fmt.Sprintf("stopped pid %d with SIGTERM", pid)), processKillPIDOut{PID: pid, Signal: sigName, Alive: false}, nil
		}
		timer.Reset(100 * time.Millisecond)
		select {
		case <-ctx.Done():
			return nil, nil, ctx.Err()
		case <-timer.C:
		}
	}

	_ = proc.Signal(syscall.SIGKILL)
	sigName = "SIGKILL"
	time.Sleep(100 * time.Millisecond)
	alive := pidAlive(pid)
	msg := fmt.Sprintf("escalated pid %d to SIGKILL after %s", pid, wait)
	if !alive {
		msg = fmt.Sprintf("stopped pid %d (escalated to SIGKILL after %s)", pid, wait)
	}
	return textResult(msg), processKillPIDOut{PID: pid, Signal: sigName, Alive: alive}, nil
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
