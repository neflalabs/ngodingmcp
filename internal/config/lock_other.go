//go:build !unix

package config

// WithFileLock falls back to calling fn directly on non-Unix platforms.
func WithFileLock(path string, fn func() error) error {
	return withFileLock(path, fn)
}

// withFileLock falls back to in-process updateMu serialization on non-Unix platforms.
func withFileLock(_ string, fn func() error) error {
	return fn()
}
