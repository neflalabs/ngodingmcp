//go:build unix

package gitutil

import (
	"os/exec"
	"syscall"
	"time"
)

// Detach starts cmd in its own session with no controlling terminal so neither
// git nor child helpers (ssh, credential helpers, pagers) can hang on /dev/tty.
// On context cancellation the whole process group is killed.
func Detach(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return nil
		}
		return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	}
	cmd.WaitDelay = 5 * time.Second
}
