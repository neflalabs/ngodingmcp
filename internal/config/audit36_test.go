package config

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

type failingConfigBackend struct{}

func (failingConfigBackend) Load() (Config, error)      { return Config{}, errors.New("sqlite unavailable") }
func (failingConfigBackend) Save(Config) error          { return errors.New("sqlite unavailable") }
func (failingConfigBackend) Update(func(*Config)) error { return errors.New("sqlite unavailable") }

func TestAudit36_R15_LoadForReadFailsClosedOnBackendError(t *testing.T) {
	cfgDir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", cfgDir)
	p, err := Path()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(`{"token":"stale-legacy-token"}`), 0o600); err != nil {
		t.Fatal(err)
	}

	SetBackend(failingConfigBackend{})
	defer SetBackend(nil)

	got := LoadForRead()
	if got.Token != "" {
		t.Fatalf("R-15: LoadForRead fell back to stale legacy config.json token %q", got.Token)
	}
}
