package updater

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

const (
	// DefaultTimeout bounds metadata checks.
	DefaultCheckTimeout = 15 * time.Second
	// DefaultDownloadTimeout bounds a binary download.
	DefaultDownloadTimeout = 3 * time.Minute
	// DefaultMaxRedirects caps GitHub release redirect hops.
	DefaultMaxRedirects = 5
)

var (
	ErrNotHTTPS       = errors.New("only https:// URLs are allowed")
	ErrHostNotAllowed = errors.New("host is not in the release allowlist")
	ErrBlockedAddress = errors.New("release address is not public")
)

var defaultAllowedHosts = []string{
	"api.github.com",
	"github.com",
	"objects.githubusercontent.com",
	"release-assets.githubusercontent.com",
}

// TestingOptions loosens transport guards strictly for unit tests using httptest.NewTLSServer.
type TestingOptions struct {
	AllowLoopback bool
	RootCAs       *x509.CertPool
	AllowedHosts  []string
	APIBaseURL    string
}

type githubRelease struct {
	TagName     string        `json:"tag_name"`
	Name        string        `json:"name"`
	Body        string        `json:"body"`
	HTMLURL     string        `json:"html_url"`
	PublishedAt string        `json:"published_at"`
	Draft       bool          `json:"draft"`
	Prerelease  bool          `json:"prerelease"`
	Assets      []githubAsset `json:"assets"`
}

type githubAsset struct {
	Name               string `json:"name"`
	Size               int64  `json:"size"`
	BrowserDownloadURL string `json:"browser_download_url"`
}

type httpClient struct {
	client       *http.Client
	allowedHosts []string
	apiBaseURL   string
}

func newHTTPClient(timeout time.Duration, testing TestingOptions) *httpClient {
	hosts := defaultAllowedHosts
	if len(testing.AllowedHosts) > 0 {
		hosts = testing.AllowedHosts
	}
	baseURL := "https://api.github.com"
	if strings.TrimSpace(testing.APIBaseURL) != "" {
		baseURL = strings.TrimRight(strings.TrimSpace(testing.APIBaseURL), "/")
	}

	dialer := &net.Dialer{Timeout: 15 * time.Second, KeepAlive: 30 * time.Second}
	tr := &http.Transport{
		Proxy: nil, // ignore env proxies so dial check sees the real destination
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			host, port, err := net.SplitHostPort(addr)
			if err != nil {
				return nil, err
			}
			ips, err := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
			if err != nil {
				return nil, err
			}
			var lastErr error
			for _, ip := range ips {
				ip = ip.Unmap()
				if !isAllowedIP(ip, testing.AllowLoopback) {
					lastErr = ErrBlockedAddress
					continue
				}
				conn, derr := dialer.DialContext(ctx, network, net.JoinHostPort(ip.String(), port))
				if derr == nil {
					return conn, nil
				}
				lastErr = derr
			}
			if lastErr == nil {
				lastErr = ErrBlockedAddress
			}
			return nil, lastErr
		},
		TLSClientConfig: &tls.Config{
			MinVersion: tls.VersionTLS12,
			RootCAs:    testing.RootCAs,
		},
		ForceAttemptHTTP2: true,
	}

	hc := &httpClient{
		allowedHosts: hosts,
		apiBaseURL:   baseURL,
	}
	hc.client = &http.Client{
		Transport: tr,
		Timeout:   timeout,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= DefaultMaxRedirects {
				return errors.New("too many redirects")
			}
			return hc.validateURL(req.URL)
		},
	}
	return hc
}

func (c *httpClient) validateURL(u *url.URL) error {
	if u == nil || !strings.EqualFold(u.Scheme, "https") {
		return ErrNotHTTPS
	}
	if u.User != nil {
		return errors.New("URL credentials are not allowed")
	}
	host := strings.ToLower(u.Hostname())
	for _, allowed := range c.allowedHosts {
		if strings.EqualFold(host, allowed) {
			return nil
		}
	}
	return fmt.Errorf("%w: %s", ErrHostNotAllowed, host)
}

func isAllowedIP(ip netip.Addr, allowLoopback bool) bool {
	if allowLoopback && ip.IsLoopback() {
		return true
	}
	if ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsMulticast() || ip.IsUnspecified() {
		return false
	}
	// Block CGNAT (100.64.0.0/10)
	if ip.Is4() && netip.MustParsePrefix("100.64.0.0/10").Contains(ip) {
		return false
	}
	return true
}

func (c *httpClient) fetchLatest(ctx context.Context, repo, etag string) (*githubRelease, string, bool, error) {
	rawURL := c.apiBaseURL + "/repos/" + repo + "/releases/latest"
	u, err := url.Parse(rawURL)
	if err != nil {
		return nil, "", false, err
	}
	if err := c.validateURL(u); err != nil {
		return nil, "", false, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, "", false, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "ngodingmcp-updater")
	if etag != "" {
		req.Header.Set("If-None-Match", etag)
	}
	resp, err := c.client.Do(req)
	if err != nil {
		return nil, "", false, err
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusNotModified {
		return nil, etag, true, nil
	}
	if resp.StatusCode != http.StatusOK {
		if resp.StatusCode == http.StatusForbidden || resp.StatusCode == http.StatusTooManyRequests {
			if resp.Header.Get("X-RateLimit-Remaining") == "0" || resp.StatusCode == http.StatusTooManyRequests {
				if rawReset := strings.TrimSpace(resp.Header.Get("X-RateLimit-Reset")); rawReset != "" {
					if unix, err := strconv.ParseInt(rawReset, 10, 64); err == nil && unix > 0 {
						resetAt := time.Unix(unix, 0).Local()
						return nil, "", false, fmt.Errorf("GitHub API rate limit reached; try again at %s", resetAt.Format("15:04"))
					}
				}
				return nil, "", false, errors.New("GitHub API rate limit reached; please try again later")
			}
		}
		return nil, "", false, fmt.Errorf("github releases API returned HTTP %d", resp.StatusCode)
	}
	body, err := readLimited(resp.Body, MaxChecksumsBytes)
	if err != nil {
		return nil, "", false, err
	}
	var rel githubRelease
	if err := json.Unmarshal(body, &rel); err != nil {
		return nil, "", false, fmt.Errorf("parse release metadata: %w", err)
	}
	return &rel, resp.Header.Get("ETag"), false, nil
}

func (c *httpClient) fetchBytes(ctx context.Context, rawURL string, maxBytes int64) ([]byte, error) {
	u, err := url.Parse(rawURL)
	if err != nil {
		return nil, err
	}
	if err := c.validateURL(u); err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "ngodingmcp-updater")
	resp, err := c.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("download %s returned HTTP %d", u.Hostname(), resp.StatusCode)
	}
	return readLimited(resp.Body, maxBytes)
}

type progressReader struct {
	r       io.Reader
	total   int64
	written int64
	onProg  func(written, total int64)
}

func (p *progressReader) Read(buf []byte) (int, error) {
	n, err := p.r.Read(buf)
	if n > 0 {
		p.written += int64(n)
		if p.onProg != nil {
			p.onProg(p.written, p.total)
		}
	}
	return n, err
}

func (c *httpClient) downloadToTemp(ctx context.Context, rawURL, targetDir string, maxBytes int64, onProgress func(written, total int64)) (string, int64, error) {
	u, err := url.Parse(rawURL)
	if err != nil {
		return "", 0, err
	}
	if err := c.validateURL(u); err != nil {
		return "", 0, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return "", 0, err
	}
	req.Header.Set("User-Agent", "ngodingmcp-updater")
	resp, err := c.client.Do(req)
	if err != nil {
		return "", 0, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", 0, fmt.Errorf("download %s returned HTTP %d", u.Hostname(), resp.StatusCode)
	}

	tmp, err := os.CreateTemp(targetDir, ".ngodingmcp-update-*.tmp")
	if err != nil {
		return "", 0, fmt.Errorf("create staging file in %s: %w", filepath.Base(targetDir), err)
	}
	tmpPath := tmp.Name()
	cleanup := func() {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
	}

	var reader io.Reader = io.LimitReader(resp.Body, maxBytes+1)
	if onProgress != nil {
		onProgress(0, resp.ContentLength)
		reader = &progressReader{r: reader, total: resp.ContentLength, onProg: onProgress}
	}
	n, err := io.Copy(tmp, reader)
	if err != nil {
		cleanup()
		return "", 0, fmt.Errorf("download binary: %w", err)
	}
	if n > maxBytes {
		cleanup()
		return "", 0, ErrTooLarge
	}
	if err := tmp.Chmod(0o755); err != nil {
		cleanup()
		return "", 0, err
	}
	if err := tmp.Sync(); err != nil {
		cleanup()
		return "", 0, err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return "", 0, err
	}
	return tmpPath, n, nil
}

func readLimited(r io.Reader, maxBytes int64) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(r, maxBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > maxBytes {
		return nil, ErrTooLarge
	}
	return data, nil
}
