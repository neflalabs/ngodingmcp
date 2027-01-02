// Package config persists the last-used TUI settings, including the run_command
// policy. The file lives outside the workspace so an agent cannot edit it.
package config

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// Config holds the fields remembered between TUI runs.
type Config struct {
	Root              string        `json:"root"`
	Addr              string        `json:"addr"`
	Token             string        `json:"token"`
	AdminPasswordHash string        `json:"adminPasswordHash,omitempty"`
	ClientTokens      []ClientToken `json:"clientTokens,omitempty"`
	Run               RunConfig     `json:"run,omitempty"`
	// AllowSensitive turns off the sensitive-file guard (.env, private keys,
	// .git internals). False (guarded) when missing from older config files.
	AllowSensitive bool `json:"allowSensitive,omitempty"`
	// LockScripts blocks writes to build manifests, Makefiles, and git hook
	// directories (package.json, Makefile, *.mk, .husky, .githooks). False by default.
	LockScripts bool `json:"lockScripts,omitempty"`
	// AllowDownload enables the opt-in download_file tool. False (off) when
	// missing from older config files.
	AllowDownload bool `json:"allowDownload,omitempty"`
	// Workspaces are the saved workspaces listed in the Web UI selector.
	Workspaces []SavedWorkspace `json:"workspaces,omitempty"`
	// WorkspaceRoots are parent directories whose direct subfolders are
	// auto-discovered as workspaces and eligible for safe register_workspace.
	WorkspaceRoots []string `json:"workspaceRoots,omitempty"`
	// PublicURL is the external base URL of this server (e.g.
	// "https://mcp.example.com"), used as the OAuth issuer/resource
	// identifier. Empty means it is derived per request from the Host header.
	PublicURL string `json:"publicUrl,omitempty"`
	// TrustedProxies lists the peers whose X-Forwarded-Proto header is
	// honored when deriving the OAuth issuer (e.g. "loopback", "private",
	// "none", CIDRs or IPs). Empty means "loopback".
	TrustedProxies []string `json:"trustedProxies,omitempty"`
	// OAuth enables the embedded OAuth authorization server for /mcp.
	// Absent (nil) means enabled.
	OAuth *bool `json:"oauth,omitempty"`
	// DisableTools names core tool modules left out of tools/list (inspect,
	// git_write, git_remote). Empty means every module is on.
	DisableTools []string `json:"disableTools,omitempty"`
	// AutoUpdateCheck enables periodic background checks against GitHub
	// Releases (never auto-applies or restarts). Nil uses the default (true
	// for clean CalVer releases, false for dev/dirty builds).
	AutoUpdateCheck *bool `json:"autoUpdateCheck,omitempty"`
	// RTK configures command-aware output compaction for run_command and
	// optional background process logs.
	RTK RTKConfig `json:"rtk,omitempty"`
	// Onboarded records whether the first-run Web UI onboarding wizard has been
	// completed. Nil with a non-empty Token means a legacy/pre-onboarding install
	// and is treated as already onboarded; false or nil with an empty Token
	// triggers first-run onboarding.
	Onboarded *bool `json:"onboarded,omitempty"`
}

// NeedsOnboarding reports whether the first-run Web UI onboarding wizard
// should be shown for this config.
func (c Config) NeedsOnboarding() bool {
	if c.Onboarded != nil {
		return !*c.Onboarded
	}
	return strings.TrimSpace(c.Token) == "" && strings.TrimSpace(c.AdminPasswordHash) == ""
}

// RTKConfig configures command-aware output compaction (RTK-style).
type RTKConfig struct {
	// Enabled toggles command-aware output compaction. Nil/default follows true.
	Enabled *bool `json:"enabled,omitempty"`
	// Mode selects aggressiveness: "conservative", "balanced", "aggressive".
	Mode string `json:"mode,omitempty"`
	// HeadLines / TailLines override fallback truncation (default 40/40).
	HeadLines int `json:"headLines,omitempty"`
	TailLines int `json:"tailLines,omitempty"`
	// ApplyToProcess enables RTK compaction on process(action="logs"|"wait").
	ApplyToProcess bool `json:"applyToProcess,omitempty"`
}

// ClientToken is an extra per-client token for /mcp access. The main Token
// remains the sole credential for Web UI login.
type ClientToken struct {
	Label string `json:"label"`
	Token string `json:"token"`
}

// RunConfig is the persisted run_command policy. Tier selects the cumulative
// built-in command tier (read, build, ops); empty defaults to ops for backward
// compatibility. CustomAllow and CustomDeny add extra rules without CLI flags.
type RunConfig struct {
	Enabled     bool     `json:"enabled"`
	Tier        string   `json:"tier,omitempty"`
	CustomAllow []string `json:"customAllow,omitempty"`
	CustomDeny  []string `json:"customDeny,omitempty"`
}

// SplitList splits a comma-separated list, trimming blanks.
func SplitList(s string) []string {
	var out []string
	for _, part := range strings.Split(s, ",") {
		if p := strings.TrimSpace(part); p != "" {
			out = append(out, p)
		}
	}
	return out
}

// FirstNonEmpty returns the first non-blank value, or "" if none.
func FirstNonEmpty(values ...string) string {
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}

// Path returns the config file location.
func Path() (string, error) {
	dir, err := os.UserConfigDir()
	if err != nil || dir == "" {
		home, herr := os.UserHomeDir()
		if herr != nil {
			if err != nil {
				return "", err
			}
			return "", herr
		}
		dir = filepath.Join(home, ".config")
	}
	return filepath.Join(dir, "ngodingmcp", "config.json"), nil
}

// Load reads the config, returning an empty Config when the file is missing.
// A file that exists but cannot be parsed is moved aside to
// config.json.corrupt instead of being silently replaced by an empty config,
// so the user can see and recover their real settings. Load never renames a
// file that Save() is mid-way through replacing atomically; that window only
// shows a missing or complete file.
func Load() Config {
	if b := activeBackend(); b != nil {
		if c, err := b.Load(); err == nil {
			return c
		}
		return Config{}
	}
	p, err := Path()
	if err != nil {
		return Config{}
	}
	data, err := os.ReadFile(p)
	if err != nil {
		return Config{}
	}
	var c Config
	if err := json.Unmarshal(data, &c); err != nil {
		// A truncated / empty file is a WC-atomic replace in progress; only
		// quarantine a file whose exact bytes stay unchanged and invalid.
		time.Sleep(20 * time.Millisecond)
		data2, readErr := os.ReadFile(p)
		if readErr != nil || !bytes.Equal(data, data2) {
			return Config{}
		}
		aside := p + ".corrupt"
		_ = os.Rename(p, aside)
		fmt.Fprintf(os.Stderr, "config: %s is not valid JSON; moved it to %s (%v)\n", p, aside, err)
		return Config{}
	}
	return c
}

// LoadForRead is Load for read-only callers (status, settings render, service
// probing). It never quarantines the file, so a transient partial write
// cannot cost the user their config and token; a damaged file returns an
// empty Config until it is fixed or rewritten.
func LoadForRead() Config {
	if c, err := LoadReadOnly(); err == nil {
		return c
	}
	// Never fall back to stale legacy config.json when an active backend failed.
	if activeBackend() != nil {
		return Config{}
	}
	p, err := Path()
	if err != nil {
		return Config{}
	}
	data, err := os.ReadFile(p)
	if err != nil {
		return Config{}
	}
	var c Config
	if err := json.Unmarshal(data, &c); err != nil {
		return Config{}
	}
	return c
}

var readOnlyCache struct {
	mu      sync.Mutex
	path    string
	size    int64
	modTime time.Time
	cfg     Config
	valid   bool
}

// LoadReadOnly reads the config without mutating the file on disk. It returns
// an error when the file cannot be read or parsed (including os.ErrNotExist),
// so callers that refresh state at runtime can keep their last good snapshot
// instead of revoking tokens or moving a partially-written file aside.
// Results are cached by path, size, and mtime to avoid re-reading and
// unmarshaling unchanged config on every request.
func LoadReadOnly() (Config, error) {
	if b := activeBackend(); b != nil {
		c, err := b.Load()
		if err != nil {
			return Config{}, err
		}
		return cloneConfig(c), nil
	}
	p, err := Path()
	if err != nil {
		return Config{}, err
	}
	fi, err := os.Stat(p)
	if err != nil {
		return Config{}, err
	}
	readOnlyCache.mu.Lock()
	if readOnlyCache.valid && readOnlyCache.path == p && readOnlyCache.size == fi.Size() && readOnlyCache.modTime.Equal(fi.ModTime()) {
		c := cloneConfig(readOnlyCache.cfg)
		readOnlyCache.mu.Unlock()
		return c, nil
	}
	readOnlyCache.mu.Unlock()

	data, err := os.ReadFile(p)
	if err != nil {
		return Config{}, err
	}
	var c Config
	if err := json.Unmarshal(data, &c); err != nil {
		return Config{}, err
	}
	readOnlyCache.mu.Lock()
	readOnlyCache.path = p
	readOnlyCache.size = fi.Size()
	readOnlyCache.modTime = fi.ModTime()
	readOnlyCache.cfg = cloneConfig(c)
	readOnlyCache.valid = true
	readOnlyCache.mu.Unlock()
	return c, nil
}

func cloneConfig(c Config) Config {
	c.TrustedProxies = append([]string(nil), c.TrustedProxies...)
	c.ClientTokens = append([]ClientToken(nil), c.ClientTokens...)
	if len(c.Workspaces) > 0 {
		ws := make([]SavedWorkspace, len(c.Workspaces))
		for i, w := range c.Workspaces {
			if w.AllowSensitive != nil {
				v := *w.AllowSensitive
				w.AllowSensitive = &v
			}
			w.CustomAllow = append([]string(nil), w.CustomAllow...)
			w.CustomDeny = append([]string(nil), w.CustomDeny...)
			ws[i] = w
		}
		c.Workspaces = ws
	} else {
		c.Workspaces = nil
	}
	c.WorkspaceRoots = append([]string(nil), c.WorkspaceRoots...)
	c.Run.CustomAllow = append([]string(nil), c.Run.CustomAllow...)
	c.Run.CustomDeny = append([]string(nil), c.Run.CustomDeny...)
	c.DisableTools = append([]string(nil), c.DisableTools...)
	return c
}

// Save writes the config with owner-only permissions because it stores the
// auth token in plaintext: the directory is 0700 and the file 0600. Existing
// files and directories with looser permissions are tightened, and the file is
// replaced atomically so a crash never leaves a half-written token behind.
func Save(c Config) error {
	if b := activeBackend(); b != nil {
		return b.Save(c)
	}
	p, err := Path()
	if err != nil {
		return err
	}
	dir := filepath.Dir(p)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	// MkdirAll keeps the mode of a directory that already exists.
	if err := os.Chmod(dir, 0o700); err != nil {
		return errors.New("secure config dir: " + err.Error())
	}
	data, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return err
	}

	// os.CreateTemp creates the file with mode 0600.
	tmp, err := os.CreateTemp(dir, ".config-*.json")
	if err != nil {
		return errors.New("write config: " + err.Error())
	}
	tmpName := tmp.Name()
	cleanup := func() { _ = os.Remove(tmpName) }
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		cleanup()
		return errors.New("write config: " + err.Error())
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		cleanup()
		return errors.New("write config: " + err.Error())
	}
	if err := tmp.Close(); err != nil {
		cleanup()
		return errors.New("write config: " + err.Error())
	}
	if err := os.Chmod(tmpName, 0o600); err != nil {
		cleanup()
		return errors.New("write config: " + err.Error())
	}
	if err := os.Rename(tmpName, p); err != nil {
		cleanup()
		return errors.New("write config: " + err.Error())
	}
	if d, derr := os.Open(dir); derr == nil {
		_ = d.Sync()
		_ = d.Close()
	}
	readOnlyCache.mu.Lock()
	readOnlyCache.valid = false
	readOnlyCache.mu.Unlock()
	return nil
}
