package config

import (
	"encoding/json"
	"errors"
	"os"
	"sync"
)

// updateMu serializes read-modify-write cycles in this process (TUI toggles,
// Web UI workspace switches, service env bootstrap), so two concurrent
// updates cannot clobber each other's fields.
var updateMu sync.Mutex

// SavedWorkspace is one entry of the Web UI workspace selector. Settings that
// are left empty (nil or zero) inherit the global defaults the server was
// started with.
type SavedWorkspace struct {
	// Name is the unique label shown in the selector.
	Name string `json:"name"`
	// Path is the absolute workspace root.
	Path string `json:"path"`
	// AllowSensitive overrides the sensitive-file guard for this workspace:
	// nil inherits the global setting, true turns the guard off, false on.
	AllowSensitive *bool `json:"allowSensitive,omitempty"`
	// MaxFileBytes overrides the per-file read/write limit; 0 inherits.
	MaxFileBytes int64 `json:"maxFileBytes,omitempty"`
	// RunTier overrides the global run_command tier ("read", "build", or "ops")
	// for this workspace. Empty inherits the global default.
	RunTier string `json:"runTier,omitempty"`
	// CustomAllow appends extra allow rules for this workspace.
	CustomAllow []string `json:"customAllow,omitempty"`
	// CustomDeny appends extra hard-block rules for this workspace.
	CustomDeny []string `json:"customDeny,omitempty"`
}

// Update loads the config, applies fn and saves it, so fields other code
// owns (token, toggles, saved workspaces) are kept. Unlike Load it refuses to
// continue when the file exists but cannot be parsed, so a damaged file is
// never silently replaced by an almost empty one.
// UpdateE is like Update, but aborts without saving when fn returns a non-nil error.
func UpdateE(fn func(*Config) error) error {
	if b := activeBackend(); b != nil {
		if ue, ok := b.(interface {
			UpdateE(func(*Config) error) error
		}); ok {
			return ue.UpdateE(fn)
		}
		var fnErr error
		if err := b.Update(func(c *Config) {
			if e := fn(c); e != nil {
				fnErr = e
			}
		}); err != nil {
			return err
		}
		return fnErr
	}
	updateMu.Lock()
	defer updateMu.Unlock()
	p, err := Path()
	if err != nil {
		return err
	}
	return withFileLock(p, func() error {
		var c Config
		data, err := os.ReadFile(p)
		switch {
		case err == nil:
			if err := json.Unmarshal(data, &c); err != nil {
				return errors.New("config file is not valid JSON; fix or remove it first")
			}
		case errors.Is(err, os.ErrNotExist):
			// Start from an empty config.
		default:
			return errors.New("read config: " + err.Error())
		}
		if err := fn(&c); err != nil {
			return err
		}
		return Save(c)
	})
}

func Update(fn func(*Config)) error {
	return UpdateE(func(c *Config) error {
		fn(c)
		return nil
	})
}
