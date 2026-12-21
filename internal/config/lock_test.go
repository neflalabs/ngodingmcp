//go:build unix

package config

import (
	"os"
	"path/filepath"
	"sync"
	"testing"
)

func TestWithFileLockCreatesLockAndSerializes(t *testing.T) {
	p := filepath.Join(t.TempDir(), "config.json")
	count := 0
	var wg sync.WaitGroup
	for range 16 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			err := withFileLock(p, func() error {
				count++
				return nil
			})
			if err != nil {
				t.Errorf("withFileLock error: %v", err)
			}
		}()
	}
	wg.Wait()
	if count != 16 {
		t.Fatalf("count = %d, want 16", count)
	}
	if _, err := os.Stat(p + ".lock"); err != nil {
		t.Fatalf("expected lockfile %s.lock to exist: %v", p, err)
	}
}
