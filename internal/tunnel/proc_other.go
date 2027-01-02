//go:build !linux

package tunnel

import "os/exec"

func setProcAttrs(_ *exec.Cmd) {}
