//go:build unix

package procman

import (
	"os"
	"os/exec"
	"strconv"
	"strings"
	"syscall"

	"ngodingmcp/internal/runner"
)

// prepareCmd starts the process in its own process group so the whole tree can
// be signalled together.
func prepareCmd(cmd *exec.Cmd) {
	runner.ConfigureProcessGroup(cmd)
}

type processTree struct {
	pid int
}

func attachTree(pid int) (*processTree, error) {
	return &processTree{pid: pid}, nil
}

// Terminate asks the whole process group to stop gracefully.
func (t *processTree) Terminate() error {
	return runner.TerminateProcessGroup(t.pid)
}

// Kill force-kills the whole process group.
func (t *processTree) Kill() error {
	return runner.KillProcessGroup(t.pid)
}

func (t *processTree) Close() {}

func pidAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	if err := syscall.Kill(pid, 0); err != nil {
		return false
	}
	data, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		return true
	}
	// Zombie/dead processes still respond to kill(0) with nil; treat Z/X/x as exited.
	if i := strings.LastIndexByte(string(data), ')'); i >= 0 && i+2 < len(data) {
		switch data[i+2] {
		case 'Z', 'X', 'x':
			return false
		}
	}
	return true
}
