//go:build !unix

package gitutil

import (
	"os/exec"
	"time"
)

// Detach ensures a cancelled git command is terminated promptly on non-unix
// platforms where setsid process-group signalling is unavailable.
func Detach(cmd *exec.Cmd) {
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return nil
		}
		return cmd.Process.Kill()
	}
	cmd.WaitDelay = 5 * time.Second
}
