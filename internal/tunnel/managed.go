package tunnel

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

// PinnedVersion is the exact cloudflare/cloudflared release downloaded for
// managed installs. Update together with pinnedAssets from official GitHub
// Release SHA256 Checksums.
const PinnedVersion = "2026.12.2"

const (
	defaultDownloadTimeout = 2 * time.Minute
	maxDownloadBytes       = 128 << 20 // 128 MiB
	maxRedirects           = 5
)

var (
	ErrUnsupportedPlatform = errors.New("tunnel: managed cloudflared download is currently supported on linux/amd64 and linux/arm64 only")
	ErrChecksumMismatch    = errors.New("tunnel: downloaded cloudflared failed SHA256 verification")
	ErrNotManaged          = errors.New("tunnel: no managed cloudflared binary is installed")
	ErrDownloadHostBlocked = errors.New("tunnel: download URL host is not in the allowlist")
	ErrDownloadNotHTTPS    = errors.New("tunnel: download URL must use HTTPS")

	downloadAllowedHosts = map[string]bool{
		"github.com":                            true,
		"objects.githubusercontent.com":         true,
		"release-assets.githubusercontent.com":  true,
		"github-releases.githubusercontent.com": true,
	}
)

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

func (m *Manager) downloadURL(asset pinnedAsset) string {
	if m.downloadURLOverride != "" {
		return m.downloadURLOverride
	}
	return fmt.Sprintf("https://github.com/cloudflare/cloudflared/releases/download/%s/%s", PinnedVersion, asset.AssetName)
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

func (m *Manager) httpClient() *http.Client {
	if m.downloadHTTPClient != nil {
		return m.downloadHTTPClient
	}
	return &http.Client{
		Timeout: defaultDownloadTimeout,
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

// DownloadBinary downloads the pinned standalone cloudflared binary for the
// current OS/arch, verifies its SHA256, sets mode 0700, and atomically installs
// it into the managed bin directory.
func (m *Manager) DownloadBinary(ctx context.Context) (Status, error) {
	m.opMu.Lock()
	defer m.opMu.Unlock()

	m.mu.Lock()
	running := m.state == StateStarting || m.state == StateRunning
	m.mu.Unlock()
	if running {
		return m.Status(), ErrAlreadyRunning
	}

	asset, ok := m.currentAsset()
	if !ok {
		return m.Status(), ErrUnsupportedPlatform
	}
	target := m.ManagedPath()
	if target == "" {
		return m.Status(), ErrUnsupportedPlatform
	}
	dir := filepath.Dir(target)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return m.Status(), fmt.Errorf("tunnel: create managed bin dir: %w", err)
	}

	rawURL := m.downloadURL(asset)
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

	resp, err := m.httpClient().Do(req)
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
	if !strings.EqualFold(got, strings.TrimSpace(asset.SHA256)) {
		_ = os.Remove(tmpPath)
		return m.Status(), fmt.Errorf("%w: got %s, want %s", ErrChecksumMismatch, got, asset.SHA256)
	}
	if err := os.Chmod(tmpPath, 0o700); err != nil {
		_ = os.Remove(tmpPath)
		return m.Status(), fmt.Errorf("tunnel: chmod cloudflared: %w", err)
	}
	if err := os.Rename(tmpPath, target); err != nil {
		_ = os.Remove(tmpPath)
		return m.Status(), fmt.Errorf("tunnel: install cloudflared: %w", err)
	}
	return m.Status(), nil
}

// DeleteBinary removes only the managed cloudflared binary. System binaries are
// never deleted. Refuses to delete while the tunnel is starting or running.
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
	return m.Status(), nil
}
