//go:build unix

package mcpserver

import (
	"context"
	"errors"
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

	// Read startTime before inspecting cwd so a PID recycled between the two
	// checks is caught instead of adopting the new process's startTime.
	startTime, hasStartTime := readProcStartTime(pid)
	if !hasStartTime {
		return nil, nil, fmt.Errorf("cannot verify identity for pid %d; aborting", pid)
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
	if _, ok := isPathWithinWorkspace(resolvedRoot, cwd); !ok {
		return nil, nil, fmt.Errorf("refusing to kill pid %d: process cwd is outside active workspace", pid)
	}

	proc, err := os.FindProcess(pid)
	if err != nil {
		return nil, nil, fmt.Errorf("find pid %d: %w", pid, err)
	}

	verifySameProcess := func() error {
		if !hasStartTime {
			return nil
		}
		cur, ok := readProcStartTime(pid)
		if !ok || cur != startTime {
			return fmt.Errorf("pid %d changed identity before signal; aborting", pid)
		}
		return nil
	}

	sigName := "SIGTERM"
	if force {
		sigName = "SIGKILL"
		if err := verifySameProcess(); err != nil {
			return nil, nil, err
		}
		if err := proc.Signal(syscall.SIGKILL); err != nil {
			return nil, nil, fmt.Errorf("kill pid %d: %w", pid, err)
		}
		return textResult(fmt.Sprintf("sent SIGKILL to pid %d", pid)), processKillPIDOut{PID: pid, Signal: sigName, Alive: pidAlive(pid)}, nil
	}

	if err := verifySameProcess(); err != nil {
		return nil, nil, err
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
		if !pidAlive(pid) || (hasStartTime && func() bool { cur, ok := readProcStartTime(pid); return !ok || cur != startTime }()) {
			return textResult(fmt.Sprintf("stopped pid %d with SIGTERM", pid)), processKillPIDOut{PID: pid, Signal: sigName, Alive: false}, nil
		}
		timer.Reset(100 * time.Millisecond)
		select {
		case <-ctx.Done():
			return nil, nil, fmt.Errorf("SIGTERM already sent to pid %d: %w", pid, ctx.Err())
		case <-timer.C:
		}
	}

	if err := verifySameProcess(); err != nil {
		return textResult(fmt.Sprintf("stopped pid %d with SIGTERM (pid exited or reused)", pid)), processKillPIDOut{PID: pid, Signal: sigName, Alive: false}, nil
	}
	if err := proc.Signal(syscall.SIGKILL); err != nil && !errors.Is(err, syscall.ESRCH) && !errors.Is(err, os.ErrProcessDone) {
		return nil, nil, fmt.Errorf("kill pid %d: %w", pid, err)
	}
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

func readProcStartTime(pid int) (string, bool) {
	data, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		return "", false
	}
	s := string(data)
	i := strings.LastIndexByte(s, ')')
	if i < 0 || i+2 >= len(s) {
		return "", false
	}
	fields := strings.Fields(s[i+2:])
	// After ") ", field index 19 is starttime (22nd column in /proc/<pid>/stat).
	if len(fields) < 20 {
		return "", false
	}
	return fields[19], true
}
