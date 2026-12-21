//go:build !unix

package config

// withFileLock falls back to in-process updateMu serialization on non-Unix platforms.
func withFileLock(_ string, fn func() error) error {
	return fn()
}
