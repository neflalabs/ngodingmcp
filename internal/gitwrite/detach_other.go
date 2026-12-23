//go:build !unix

package gitwrite

import (
	"os/exec"

	"ngodingmcp/internal/gitutil"
)

// detach ensures a cancelled git command is terminated promptly outside unix.
func detach(cmd *exec.Cmd) {
	gitutil.Detach(cmd)
}
