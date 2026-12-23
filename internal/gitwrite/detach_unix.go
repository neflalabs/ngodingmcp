//go:build unix

package gitwrite

import (
	"os/exec"

	"ngodingmcp/internal/gitutil"
)

// detach starts a git command in a new session with no controlling terminal so
// neither git nor child helpers can hang on /dev/tty or survive a timeout.
func detach(cmd *exec.Cmd) {
	gitutil.Detach(cmd)
}
