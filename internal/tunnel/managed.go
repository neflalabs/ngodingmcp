package tunnel

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"
)

// PinnedVersion is the fallback cloudflare/cloudflared release bundled as a
// pinned reference when the user has not checked GitHub Releases or the API is
// unavailable/rate-limited.
const PinnedVersion = "2026.12.2"

const (
	defaultDownloadTimeout = 2 * time.Minute
	defaultCheckTimeout    = 15 * time.Second
	defaultCheckCooldown   = 60 * time.Second
	maxDownloadBytes       = 128 << 20 // 128 MiB
	maxAPIResponseBytes    = 1 << 20   // 1 MiB
	maxRedirects           = 5
)

var (
	ErrUnsupportedPlatform = errors.New("tunnel: managed cloudflared download is currently supported on linux/amd64 and linux/arm64 only")
	ErrChecksumMismatch    = errors.New("tunnel: downloaded cloudflared failed SHA256 verification")
	ErrNotManaged          = errors.New("tunnel: no managed cloudflared binary is installed")
	ErrDownloadHostBlocked = errors.New("tunnel: download URL host is not in the allowlist")
	ErrDownloadNotHTTPS    = errors.New("tunnel: download URL must use HTTPS")

	downloadAllowedHosts = map[string]bool{
		"api.github.com":                        true,
		"github.com":                            true,
		"objects.githubusercontent.com":         true,
		"release-assets.githubusercontent.com":  true,
		"github-releases.githubusercontent.com": true,
	}

	hex64RE = regexp.MustCompile(`^[a-fA-F0-9]{64}$`)
)

// ErrCheckRateLimited is returned when the manual GitHub release check is
// invoked again before the local cooldown or GitHub rate-limit window expires.
type ErrCheckRateLimited struct {
	RetryAfter time.Duration
	Reason     string
}

func (e *ErrCheckRateLimited) Error() string {
	sec := int(e.RetryAfter.Round(time.Second) / time.Second)
	if sec < 1 {
		sec = 1
	}
	if e.Reason != "" {
		return fmt.Sprintf("tunnel: %s; retry in %ds", e.Reason, sec)
	}
	return fmt.Sprintf("tunnel: release check rate-limited; retry in %ds", sec)
}

type pinnedAsset struct {
	AssetName string
	SHA256    string
}

var pinnedAssets = map[string]pinnedAsset{
	"linux/amd64": {
		AssetName: "cloudflared-linux-amd64",
		SHA256:    "758796d8fdea3c095a6899865e50a7a80b99d12d63a6e0e881ac14dcb1da51c2",
	},
	"linux/arm64": {
		AssetName: "cloudflared-linux-arm64",
		SHA256:    "4dcab96c353485a9b7f3919c2762f2875560553469460c821a696b6f16e2d947",
	},
}

// ReleaseInfo describes a resolved cloudflared standalone binary release from
// a manual GitHub Releases check (or the pinned fallback).
type ReleaseInfo struct {
	Version   string    `json:"version"`
	AssetName string    `json:"assetName"`
	SHA256    string    `json:"sha256"`
	URL       string    `json:"url"`
	Source    string    `json:"source"` // "github" | "pinned_fallback"
	CheckedAt time.Time `json:"checkedAt"`
	Warning   string    `json:"warning,omitempty"`
}

type managedMeta struct {
	Version   string `json:"version"`
	AssetName string `json:"assetName"`
	SHA256    string `json:"sha256"`
	Source    string `json:"source"`
}

type githubReleaseResp struct {
	TagName string `json:"tag_name"`
	Body    string `json:"body"`
}

// WithManagedDir overrides where the managed cloudflared binary is stored.
func WithManagedDir(dir string) Option {
	return func(m *Manager) { m.managedDir = strings.TrimSpace(dir) }
}

func defaultManagedDir() string {
	if xdg := strings.TrimSpace(os.Getenv("XDG_DATA_HOME")); xdg != "" {
		return filepath.Join(xdg, "ngodingmcp", "bin")
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		return filepath.Join(home, ".local", "share", "ngodingmcp", "bin")
	}
	return ""
}

func (m *Manager) managedBinaryDir() string {
	if m.managedDir != "" {
		return m.managedDir
	}
	return defaultManagedDir()
}

// ManagedPath returns the target path for the managed cloudflared binary.
func (m *Manager) ManagedPath() string {
	dir := m.managedBinaryDir()
	if dir == "" {
		return ""
	}
	return filepath.Join(dir, "cloudflared")
}

func (m *Manager) managedMetaPath() string {
	dir := m.managedBinaryDir()
	if dir == "" {
		return ""
	}
	return filepath.Join(dir, "cloudflared.meta.json")
}

func (m *Manager) readManagedMeta() (managedMeta, bool) {
	p := m.managedMetaPath()
	if p == "" {
		return managedMeta{}, false
	}
	data, err := os.ReadFile(p)
	if err != nil {
		return managedMeta{}, false
	}
	var meta managedMeta
	if err := json.Unmarshal(data, &meta); err != nil {
		return managedMeta{}, false
	}
	if !hex64RE.MatchString(strings.TrimSpace(meta.SHA256)) {
		return managedMeta{}, false
	}
	return meta, true
}

func (m *Manager) writeManagedMeta(meta managedMeta) error {
	p := m.managedMetaPath()
	if p == "" {
		return nil
	}
	data, err := json.MarshalIndent(meta, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(p), "cloudflared-meta-*")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	if err := os.Chmod(tmpPath, 0o600); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	return os.Rename(tmpPath, p)
}

func (m *Manager) currentAsset() (pinnedAsset, bool) {
	if m.downloadAssetOverride != nil {
		return *m.downloadAssetOverride, true
	}
	key := runtime.GOOS + "/" + runtime.GOARCH
	asset, ok := pinnedAssets[key]
	return asset, ok
}

// ManagedSupported reports whether the current OS/arch has a pinned standalone binary.
func (m *Manager) ManagedSupported() bool {
	_, ok := m.currentAsset()
	return ok && m.ManagedPath() != ""
}

func (m *Manager) pinnedReleaseInfo(asset pinnedAsset, warning string) ReleaseInfo {
	return ReleaseInfo{
		Version:   PinnedVersion,
		AssetName: asset.AssetName,
		SHA256:    asset.SHA256,
		URL:       fmt.Sprintf("https://github.com/cloudflare/cloudflared/releases/download/%s/%s", PinnedVersion, asset.AssetName),
		Source:    "pinned_fallback",
		CheckedAt: time.Now().UTC(),
		Warning:   warning,
	}
}

func (m *Manager) downloadURL(rel ReleaseInfo) string {
	if m.downloadURLOverride != "" {
		return m.downloadURLOverride
	}
	return rel.URL
}

func (m *Manager) latestAPIURL() string {
	if m.latestAPIURLOverride != "" {
		return m.latestAPIURLOverride
	}
	return "https://api.github.com/repos/cloudflare/cloudflared/releases/latest"
}

func (m *Manager) validateDownloadURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil {
		return err
	}
	if m.downloadAllowLoopback {
		return nil
	}
	if !strings.EqualFold(u.Scheme, "https") {
		return ErrDownloadNotHTTPS
	}
	host := strings.ToLower(u.Hostname())
	if !downloadAllowedHosts[host] {
		return fmt.Errorf("%w: %s", ErrDownloadHostBlocked, host)
	}
	return nil
}

func (m *Manager) httpClient(timeout time.Duration) *http.Client {
	if m.downloadHTTPClient != nil {
		return m.downloadHTTPClient
	}
	return &http.Client{
		Timeout: timeout,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= maxRedirects {
				return errors.New("tunnel: too many redirects while downloading cloudflared")
			}
			return m.validateDownloadURL(req.URL.String())
		},
	}
}

func verifyFileSHA256(path, wantHex string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return err
	}
	got := hex.EncodeToString(h.Sum(nil))
	if !strings.EqualFold(got, strings.TrimSpace(wantHex)) {
		return fmt.Errorf("%w: got %s, want %s", ErrChecksumMismatch, got, wantHex)
	}
	return nil
}

// ParseChecksumFromReleaseBody extracts the 64-hex SHA256 digest for assetName
// from a cloudflared GitHub release body (supports "asset: <hex>" and "<hex>  asset").
func ParseChecksumFromReleaseBody(body, assetName string) (string, bool) {
	target := strings.TrimSpace(assetName)
	if target == "" {
		return "", false
	}
	for _, rawLine := range strings.Split(body, "\n") {
		line := strings.TrimSpace(rawLine)
		line = strings.TrimPrefix(line, "- ")
		line = strings.TrimPrefix(line, "* ")
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		// Format 1: "cloudflared-linux-amd64: <sha256>"
		if idx := strings.Index(line, ":"); idx > 0 {
			name := strings.TrimSpace(line[:idx])
			rest := strings.TrimSpace(line[idx+1:])
			fields := strings.Fields(rest)
			if name == target && len(fields) > 0 && hex64RE.MatchString(fields[0]) {
				return strings.ToLower(fields[0]), true
			}
		}
		// Format 2: "<sha256>  cloudflared-linux-amd64"
		fields := strings.Fields(line)
		if len(fields) >= 2 && hex64RE.MatchString(fields[0]) && fields[1] == target {
			return strings.ToLower(fields[0]), true
		}
	}
	return "", false
}

func (m *Manager) cooldownDuration() time.Duration {
	if m.checkCooldown > 0 {
		return m.checkCooldown
	}
	return defaultCheckCooldown
}

// CheckLatestRelease performs a manual, rate-limited lookup against the official
// GitHub Releases API for cloudflared. On API error, missing checksum, or rate
// limit it falls back to PinnedVersion with an explicit warning.
func (m *Manager) CheckLatestRelease(ctx context.Context) (Status, error) {
	m.opMu.Lock()
	defer m.opMu.Unlock()

	asset, ok := m.currentAsset()
	if !ok {
		return m.Status(), ErrUnsupportedPlatform
	}

	now := time.Now().UTC()
	m.mu.Lock()
	if now.Before(m.rateLimitUntil) {
		rem := time.Until(m.rateLimitUntil)
		m.mu.Unlock()
		return m.Status(), &ErrCheckRateLimited{RetryAfter: rem, Reason: "GitHub API rate limit active"}
	}
	cooldown := m.cooldownDuration()
	if !m.lastCheckAt.IsZero() && now.Sub(m.lastCheckAt) < cooldown {
		rem := cooldown - now.Sub(m.lastCheckAt)
		m.mu.Unlock()
		return m.Status(), &ErrCheckRateLimited{RetryAfter: rem, Reason: "Please wait before checking again"}
	}
	m.lastCheckAt = now
	m.mu.Unlock()

	apiURL := m.latestAPIURL()
	if err := m.validateDownloadURL(apiURL); err != nil {
		rel := m.pinnedReleaseInfo(asset, "Blocked release API URL; using pinned fallback v"+PinnedVersion+".")
		m.setLastCheck(rel)
		return m.Status(), nil
	}

	reqCtx, cancel := context.WithTimeout(ctx, defaultCheckTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, apiURL, nil)
	if err != nil {
		rel := m.pinnedReleaseInfo(asset, "Failed to build GitHub API request; using pinned fallback v"+PinnedVersion+".")
		m.setLastCheck(rel)
		return m.Status(), nil
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "ngodingmcp-tunnel-installer")

	resp, err := m.httpClient(defaultCheckTimeout).Do(req)
	if err != nil {
		rel := m.pinnedReleaseInfo(asset, "GitHub API unreachable; using pinned fallback v"+PinnedVersion+".")
		m.setLastCheck(rel)
		return m.Status(), nil
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusForbidden || resp.StatusCode == http.StatusTooManyRequests {
		wait := cooldown
		if resetRaw := strings.TrimSpace(resp.Header.Get("X-RateLimit-Reset")); resetRaw != "" {
			if unix, perr := strconv.ParseInt(resetRaw, 10, 64); perr == nil && unix > 0 {
				if d := time.Until(time.Unix(unix, 0)); d > wait {
					wait = d
				}
			}
		}
		m.mu.Lock()
		m.rateLimitUntil = time.Now().UTC().Add(wait)
		m.mu.Unlock()
		rel := m.pinnedReleaseInfo(asset, "GitHub API rate limit reached; using pinned fallback v"+PinnedVersion+".")
		m.setLastCheck(rel)
		return m.Status(), nil
	}
	if resp.StatusCode != http.StatusOK {
		rel := m.pinnedReleaseInfo(asset, fmt.Sprintf("GitHub API returned HTTP %d; using pinned fallback v%s.", resp.StatusCode, PinnedVersion))
		m.setLastCheck(rel)
		return m.Status(), nil
	}

	var gh githubReleaseResp
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxAPIResponseBytes)).Decode(&gh); err != nil {
		rel := m.pinnedReleaseInfo(asset, "Could not parse GitHub release metadata; using pinned fallback v"+PinnedVersion+".")
		m.setLastCheck(rel)
		return m.Status(), nil
	}
	tag := strings.TrimSpace(gh.TagName)
	if tag == "" {
		rel := m.pinnedReleaseInfo(asset, "GitHub release tag was empty; using pinned fallback v"+PinnedVersion+".")
		m.setLastCheck(rel)
		return m.Status(), nil
	}
	sum, found := ParseChecksumFromReleaseBody(gh.Body, asset.AssetName)
	if !found {
		rel := m.pinnedReleaseInfo(asset, fmt.Sprintf("SHA256 for %s not found in %s release notes; using pinned fallback v%s.", asset.AssetName, tag, PinnedVersion))
		m.setLastCheck(rel)
		return m.Status(), nil
	}

	rel := ReleaseInfo{
		Version:   tag,
		AssetName: asset.AssetName,
		SHA256:    sum,
		URL:       fmt.Sprintf("https://github.com/cloudflare/cloudflared/releases/download/%s/%s", tag, asset.AssetName),
		Source:    "github",
		CheckedAt: time.Now().UTC(),
	}
	m.setLastCheck(rel)
	return m.Status(), nil
}

func (m *Manager) setLastCheck(rel ReleaseInfo) {
	m.mu.Lock()
	cp := rel
	m.lastCheck = &cp
	m.mu.Unlock()
}

// DownloadBinary downloads the resolved standalone cloudflared binary (from the
// last manual GitHub check if present, otherwise pinned PinnedVersion), verifies
// its SHA256, sets mode 0700, writes metadata, and atomically installs it.
func (m *Manager) DownloadBinary(ctx context.Context) (Status, error) {
	m.opMu.Lock()
	defer m.opMu.Unlock()

	m.mu.Lock()
	running := m.state == StateStarting || m.state == StateRunning
	var rel *ReleaseInfo
	if m.lastCheck != nil {
		cp := *m.lastCheck
		rel = &cp
	}
	m.mu.Unlock()
	if running {
		return m.Status(), ErrAlreadyRunning
	}

	asset, ok := m.currentAsset()
	if !ok {
		return m.Status(), ErrUnsupportedPlatform
	}
	if rel == nil || rel.AssetName != asset.AssetName || !hex64RE.MatchString(rel.SHA256) {
		fb := m.pinnedReleaseInfo(asset, "")
		rel = &fb
	}

	target := m.ManagedPath()
	if target == "" {
		return m.Status(), ErrUnsupportedPlatform
	}
	dir := filepath.Dir(target)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return m.Status(), fmt.Errorf("tunnel: create managed bin dir: %w", err)
	}

	rawURL := m.downloadURL(*rel)
	if err := m.validateDownloadURL(rawURL); err != nil {
		return m.Status(), err
	}

	reqCtx, cancel := context.WithTimeout(ctx, defaultDownloadTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, rawURL, nil)
	if err != nil {
		return m.Status(), err
	}
	req.Header.Set("User-Agent", "ngodingmcp-tunnel-installer")

	resp, err := m.httpClient(defaultDownloadTimeout).Do(req)
	if err != nil {
		return m.Status(), fmt.Errorf("tunnel: download cloudflared: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return m.Status(), fmt.Errorf("tunnel: download cloudflared returned HTTP %d", resp.StatusCode)
	}

	tmp, err := os.CreateTemp(dir, "cloudflared-tmp-*")
	if err != nil {
		return m.Status(), fmt.Errorf("tunnel: create temp file: %w", err)
	}
	tmpPath := tmp.Name()
	cleanup := func() {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
	}

	h := sha256.New()
	limited := io.LimitReader(resp.Body, maxDownloadBytes+1)
	written, err := io.Copy(io.MultiWriter(tmp, h), limited)
	if err != nil {
		cleanup()
		return m.Status(), fmt.Errorf("tunnel: save cloudflared: %w", err)
	}
	if written > maxDownloadBytes {
		cleanup()
		return m.Status(), errors.New("tunnel: downloaded cloudflared exceeded size limit")
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return m.Status(), fmt.Errorf("tunnel: close temp file: %w", err)
	}

	got := hex.EncodeToString(h.Sum(nil))
	if !strings.EqualFold(got, strings.TrimSpace(rel.SHA256)) {
		_ = os.Remove(tmpPath)
		return m.Status(), fmt.Errorf("%w: got %s, want %s", ErrChecksumMismatch, got, rel.SHA256)
	}
	if err := os.Chmod(tmpPath, 0o700); err != nil {
		_ = os.Remove(tmpPath)
		return m.Status(), fmt.Errorf("tunnel: chmod cloudflared: %w", err)
	}
	if err := os.Rename(tmpPath, target); err != nil {
		_ = os.Remove(tmpPath)
		return m.Status(), fmt.Errorf("tunnel: install cloudflared: %w", err)
	}
	_ = m.writeManagedMeta(managedMeta{
		Version:   rel.Version,
		AssetName: rel.AssetName,
		SHA256:    strings.ToLower(rel.SHA256),
		Source:    rel.Source,
	})
	return m.Status(), nil
}

// DeleteBinary removes only the managed cloudflared binary and its metadata.
// System binaries are never deleted. Refuses while starting or running.
func (m *Manager) DeleteBinary() (Status, error) {
	m.opMu.Lock()
	defer m.opMu.Unlock()

	m.mu.Lock()
	running := m.state == StateStarting || m.state == StateRunning
	m.mu.Unlock()
	if running {
		return m.Status(), ErrAlreadyRunning
	}

	target := m.ManagedPath()
	if target == "" {
		return m.Status(), ErrNotManaged
	}
	if _, err := os.Stat(target); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return m.Status(), ErrNotManaged
		}
		return m.Status(), err
	}
	if err := os.Remove(target); err != nil {
		return m.Status(), fmt.Errorf("tunnel: remove managed cloudflared: %w", err)
	}
	if meta := m.managedMetaPath(); meta != "" {
		_ = os.Remove(meta)
	}
	return m.Status(), nil
}
