//go:build unix

package config

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
)

func TestWithFileLockCreatesLockAndSerializes(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "config.json")
	counterPath := filepath.Join(dir, "counter.txt")
	if err := os.WriteFile(counterPath, []byte("0"), 0o600); err != nil {
		t.Fatal(err)
	}

	var wg sync.WaitGroup
	for range 16 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			err := withFileLock(p, func() error {
				raw, err := os.ReadFile(counterPath)
				if err != nil {
					return err
				}
				n, err := strconv.Atoi(strings.TrimSpace(string(raw)))
				if err != nil {
					return err
				}
				return os.WriteFile(counterPath, []byte(strconv.Itoa(n+1)), 0o600)
			})
			if err != nil {
				t.Errorf("withFileLock error: %v", err)
			}
		}()
	}
	wg.Wait()

	raw, err := os.ReadFile(counterPath)
	if err != nil {
		t.Fatal(err)
	}
	got, err := strconv.Atoi(strings.TrimSpace(string(raw)))
	if err != nil || got != 16 {
		t.Fatalf("counter = %q (err=%v), want 16", string(raw), err)
	}
	if _, err := os.Stat(p + ".lock"); err != nil {
		t.Fatalf("expected lockfile %s.lock to exist: %v", p, err)
	}
}
