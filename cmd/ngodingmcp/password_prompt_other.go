//go:build !linux && !darwin

package main

import (
	"fmt"
	"io"
	"os"
)

func promptPasswordNoEcho(_ *os.File, _ io.Writer, _ string) (string, error) {
	return "", fmt.Errorf("interactive password prompt is not supported on this OS; use --stdin")
}
