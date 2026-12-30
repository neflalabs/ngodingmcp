//go:build unix

package config

import (
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"time"
)

const (
	fileLockTimeout = 5 * time.Second
	fileLockRetry   = 10 * time.Millisecond
)

// WithFileLock acquires an exclusive advisory flock on path+".lock" so
// concurrent ngodingmcp processes serialize read-modify-write cycles on path.
func WithFileLock(path string, fn func() error) error {
	return withFileLock(path, fn)
}

// withFileLock acquires an exclusive advisory flock on path+".lock" so
// concurrent ngodingmcp processes (e.g. CLI/TUI and daemon) serialize
// read-modify-write cycles on config.json.
func withFileLock(path string, fn func() error) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	f, err := os.OpenFile(path+".lock", os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	deadline := time.Now().Add(fileLockTimeout)
	for {
		err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			break
		}
		if !errors.Is(err, syscall.EWOULDBLOCK) && !errors.Is(err, syscall.EAGAIN) {
			return err
		}
		if time.Now().After(deadline) {
			return errors.New("timed out waiting for file lock on " + filepath.Base(path))
		}
		time.Sleep(fileLockRetry)
	}
	defer func() { _ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN) }()
	return fn()
}
