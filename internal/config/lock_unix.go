//go:build unix

package config

import (
	"os"
	"path/filepath"
	"syscall"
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
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
		return err
	}
	defer func() { _ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN) }()
	return fn()
}
