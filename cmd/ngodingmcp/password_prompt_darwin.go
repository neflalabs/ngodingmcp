//go:build darwin

package main

import (
	"fmt"
	"io"
	"os"

	"golang.org/x/sys/unix"
)

func promptPasswordNoEcho(in *os.File, promptOut io.Writer, prompt string) (string, error) {
	fd := int(in.Fd())
	termios, err := unix.IoctlGetTermios(fd, unix.TIOCGETA)
	if err != nil {
		return "", fmt.Errorf("input is not a terminal (use --stdin): %w", err)
	}
	oldState := *termios
	termios.Lflag &^= unix.ECHO
	if err := unix.IoctlSetTermios(fd, unix.TIOCSETA, termios); err != nil {
		return "", err
	}
	defer func() {
		_ = unix.IoctlSetTermios(fd, unix.TIOCSETA, &oldState)
		fmt.Fprintln(promptOut)
	}()

	fmt.Fprint(promptOut, prompt)
	return readPasswordLine(in)
}
