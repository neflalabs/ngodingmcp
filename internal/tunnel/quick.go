package tunnel

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

type State string

const (
	StateStopped  State = "stopped"
	StateStarting State = "starting"
	StateRunning  State = "running"
	StateError    State = "error"
)

const (
	defaultStartupTimeout = 20 * time.Second
	defaultStopTimeout    = 3 * time.Second
	defaultWaitDelay      = 2500 * time.Millisecond
	defaultStderrLimit    = 64 << 10 // 64 KiB
)

var (
	ErrBinaryNotFound = errors.New("tunnel: cloudflared binary not found in PATH or ~/.local/bin")
	ErrAlreadyRunning = errors.New("tunnel: quick tunnel is already starting or running")
	ErrInvalidTarget  = errors.New("tunnel: invalid loopback target address")

	tryCloudflareRE = regexp.MustCompile(`https://([a-z0-9-]+)\.trycloudflare\.com\b`)
)

// Status is the runtime snapshot of the ephemeral Quick Tunnel.
type Status struct {
	Available        bool         `json:"available"`
	BinaryPath       string       `json:"binaryPath,omitempty"`
	Source           string       `json:"source,omitempty"`
	ManagedSupported bool         `json:"managedSupported"`
	ManagedVersion   string       `json:"managedVersion,omitempty"`
	LatestCheck      *ReleaseInfo `json:"latestCheck,omitempty"`
	State            State        `json:"state"`
	URL              string       `json:"url,omitempty"`
	MCPURL           string       `json:"mcpUrl,omitempty"`
	StartedAt        *time.Time   `json:"startedAt,omitempty"`
	Error            string       `json:"error,omitempty"`
	Warnings         []string     `json:"warnings,omitempty"`
}

// Option customizes a Manager.
type Option func(*Manager)

func WithBinaryPath(path string) Option {
	return func(m *Manager) { m.binaryOverride = strings.TrimSpace(path) }
}

func WithStartupTimeout(d time.Duration) Option {
	return func(m *Manager) {
		if d > 0 {
			m.startupTimeout = d
		}
	}
}

func WithStopTimeout(d time.Duration) Option {
	return func(m *Manager) {
		if d > 0 {
			m.stopTimeout = d
		}
	}
}

func WithWaitDelay(d time.Duration) Option {
	return func(m *Manager) {
		if d > 0 {
			m.waitDelay = d
		}
	}
}

func WithStderrLimit(n int) Option {
	return func(m *Manager) {
		if n > 0 {
			m.stderrLimit = n
		}
	}
}

func WithOnStateChange(fn func(Status)) Option {
	return func(m *Manager) { m.onStateChange = fn }
}

// Manager supervises an optional, ephemeral cloudflared Quick Tunnel child process.
type Manager struct {
	binaryOverride        string
	managedDir            string
	downloadHTTPClient    *http.Client
	downloadURLOverride   string
	latestAPIURLOverride  string
	downloadAssetOverride *pinnedAsset
	downloadAllowLoopback bool
	checkCooldown         time.Duration
	lastCheck             *ReleaseInfo
	lastCheckAt           time.Time
	rateLimitUntil        time.Time
	startupTimeout        time.Duration
	stopTimeout           time.Duration
	waitDelay             time.Duration
	stderrLimit           int
	onStateChange         func(Status)

	opMu      sync.Mutex
	mu        sync.Mutex
	state     State
	url       string
	startedAt *time.Time
	lastErr   string
	warnings  []string
	cancel    context.CancelFunc
	done      chan struct{}
	stopping  bool
	gen       uint64
}

func New(opts ...Option) *Manager {
	m := &Manager{
		startupTimeout: defaultStartupTimeout,
		stopTimeout:    defaultStopTimeout,
		waitDelay:      defaultWaitDelay,
		stderrLimit:    defaultStderrLimit,
		state:          StateStopped,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(m)
		}
	}
	return m
}

// resolveBinary locates cloudflared: test override first, then managed binary,
// then system PATH or ~/.local/bin.
func (m *Manager) resolveBinary() (path, source string, ok bool) {
	if m.binaryOverride != "" {
		if info, err := os.Stat(m.binaryOverride); err == nil && !info.IsDir() {
			return m.binaryOverride, "system", true
		}
		return "", "", false
	}
	if managed := m.ManagedPath(); managed != "" {
		if info, err := os.Stat(managed); err == nil && !info.IsDir() {
			return managed, "managed", true
		}
	}
	if p, err := exec.LookPath("cloudflared"); err == nil && p != "" {
		return p, "system", true
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		candidate := filepath.Join(home, ".local", "bin", "cloudflared")
		if info, err := os.Stat(candidate); err == nil && !info.IsDir() {
			return candidate, "system", true
		}
	}
	return "", "", false
}

// Available locates cloudflared (managed first, then PATH or ~/.local/bin).
func (m *Manager) Available() (string, bool) {
	p, _, ok := m.resolveBinary()
	return p, ok
}

// Status returns a snapshot copy of the current tunnel state.
func (m *Manager) Status() Status {
	binPath, source, ok := m.resolveBinary()
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.snapshotLocked(binPath, source, ok)
}

func (m *Manager) snapshotLocked(binPath, source string, available bool) Status {
	st := Status{
		Available:        available,
		BinaryPath:       binPath,
		Source:           source,
		ManagedSupported: m.ManagedSupported(),
		State:            m.state,
		URL:              m.url,
		Error:            m.lastErr,
	}
	if source == "managed" {
		if meta, ok := m.readManagedMeta(); ok && meta.Version != "" {
			st.ManagedVersion = meta.Version
		} else {
			st.ManagedVersion = PinnedVersion
		}
	}
	if m.lastCheck != nil {
		cp := *m.lastCheck
		st.LatestCheck = &cp
	}
	if m.url != "" {
		st.MCPURL = m.url + "/mcp"
	}
	if m.startedAt != nil {
		t := *m.startedAt
		st.StartedAt = &t
	}
	if len(m.warnings) > 0 {
		st.Warnings = append([]string(nil), m.warnings...)
	}
	return st
}

// NormalizeTargetURL converts a server listen address (e.g. ":8080", "0.0.0.0:8080",
// "[::]:8080", "127.0.0.1:8080") into a strict loopback HTTP origin URL for cloudflared.
func NormalizeTargetURL(addr string) (string, error) {
	s := strings.TrimSpace(addr)
	if s == "" {
		return "", fmt.Errorf("%w: empty address", ErrInvalidTarget)
	}
	if strings.HasPrefix(s, "http://") || strings.HasPrefix(s, "https://") {
		u, err := url.Parse(s)
		if err != nil || u.Port() == "" {
			return "", fmt.Errorf("%w: %q", ErrInvalidTarget, addr)
		}
		if u.Scheme == "https" {
			return "", fmt.Errorf("%w: direct TLS listener is not supported for quick tunnel", ErrInvalidTarget)
		}
		s = net.JoinHostPort(u.Hostname(), u.Port())
	}
	_, portStr, err := net.SplitHostPort(s)
	if err != nil {
		return "", fmt.Errorf("%w: %q", ErrInvalidTarget, addr)
	}
	port, err := strconv.Atoi(portStr)
	if err != nil || port < 1 || port > 65535 {
		return "", fmt.Errorf("%w: invalid port %q", ErrInvalidTarget, portStr)
	}
	return "http://127.0.0.1:" + strconv.Itoa(port), nil
}

// ParseTryCloudflareURL extracts the first valid Quick Tunnel HTTPS origin from text,
// explicitly rejecting api.trycloudflare.com (which appears in registration errors).
func ParseTryCloudflareURL(text string) (string, bool) {
	matches := tryCloudflareRE.FindAllStringSubmatch(text, -1)
	for _, match := range matches {
		if len(match) < 2 {
			continue
		}
		sub := strings.ToLower(match[1])
		if sub == "" || sub == "api" || strings.HasPrefix(sub, "-") || strings.HasSuffix(sub, "-") {
			continue
		}
		return "https://" + sub + ".trycloudflare.com", true
	}
	return "", false
}

func cleanEnv(env []string) []string {
	out := make([]string, 0, len(env))
	for _, kv := range env {
		if strings.HasPrefix(kv, "TUNNEL_") {
			continue
		}
		out = append(out, kv)
	}
	return out
}

func detectCloudflaredConfigWarning() string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return ""
	}
	for _, name := range []string{"config.yml", "config.yaml"} {
		p := filepath.Join(home, ".cloudflared", name)
		if info, err := os.Stat(p); err == nil && !info.IsDir() {
			return "Detected ~/.cloudflared/" + name + "; isolated config is used for Quick Tunnel."
		}
	}
	return ""
}

// Start launches cloudflared as a child process bound to the lifetime of ctx.
// Callers must pass a server-lifetime context, never an HTTP request context.
func (m *Manager) Start(ctx context.Context, targetAddr string) (Status, error) {
	m.opMu.Lock()
	binPath, source, ok := m.resolveBinary()
	if !ok {
		m.opMu.Unlock()
		return m.Status(), ErrBinaryNotFound
	}
	if source == "managed" {
		if meta, ok := m.readManagedMeta(); ok {
			if err := verifyFileSHA256(binPath, meta.SHA256); err != nil {
				m.opMu.Unlock()
				return m.Status(), fmt.Errorf("tunnel: managed binary integrity check failed: %w", err)
			}
		} else if asset, aok := m.currentAsset(); aok {
			if err := verifyFileSHA256(binPath, asset.SHA256); err != nil {
				m.opMu.Unlock()
				return m.Status(), fmt.Errorf("tunnel: managed binary integrity check failed: %w", err)
			}
		}
	}
	targetURL, err := NormalizeTargetURL(targetAddr)
	if err != nil {
		m.opMu.Unlock()
		return m.Status(), err
	}

	m.mu.Lock()
	if m.state == StateStarting || m.state == StateRunning {
		st := m.snapshotLocked(binPath, source, true)
		m.mu.Unlock()
		m.opMu.Unlock()
		return st, ErrAlreadyRunning
	}

	runCtx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	m.gen++
	gen := m.gen
	m.state = StateStarting
	m.url = ""
	m.startedAt = nil
	m.lastErr = ""
	m.warnings = []string{"Public URL is ephemeral and changes on restart."}
	if w := detectCloudflaredConfigWarning(); w != "" {
		m.warnings = append(m.warnings, w)
	}
	m.cancel = cancel
	m.done = done
	m.stopping = false
	cb := m.onStateChange
	startingSnap := m.snapshotLocked(binPath, source, true)
	m.mu.Unlock()
	m.opMu.Unlock()

	if cb != nil {
		cb(startingSnap)
	}

	readyCh := make(chan string, 1)
	startErrCh := make(chan error, 1)

	go m.supervise(runCtx, gen, binPath, targetURL, readyCh, startErrCh, done)

	timer := time.NewTimer(m.startupTimeout)
	defer timer.Stop()

	select {
	case tunnelURL := <-readyCh:
		now := time.Now().UTC()
		m.mu.Lock()
		if m.gen != gen || m.stopping {
			st := m.snapshotLocked(binPath, source, true)
			m.mu.Unlock()
			return st, context.Canceled
		}
		m.state = StateRunning
		m.url = tunnelURL
		m.startedAt = &now
		m.lastErr = ""
		st := m.snapshotLocked(binPath, source, true)
		cb := m.onStateChange
		m.mu.Unlock()
		if cb != nil {
			cb(st)
		}
		return st, nil

	case err := <-startErrCh:
		m.finishStopped(gen, err)
		return m.Status(), err

	case <-timer.C:
		timeoutErr := fmt.Errorf("tunnel: timed out after %s waiting for trycloudflare URL", m.startupTimeout)
		m.stopGen(gen, timeoutErr)
		return m.Status(), timeoutErr

	case <-ctx.Done():
		m.stopGen(gen, nil)
		return m.Status(), ctx.Err()
	}
}

func (m *Manager) supervise(
	runCtx context.Context,
	gen uint64,
	binPath, targetURL string,
	readyCh chan<- string,
	startErrCh chan<- error,
	done chan<- struct{},
) {
	// Keep Pdeathsig pinned to the OS thread that owns this child process.
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	defer close(done)

	configPath := os.DevNull
	args := []string{
		"tunnel",
		"--url", targetURL,
		"--no-autoupdate",
		"--grace-period", "2s",
		"--config", configPath,
	}

	cmd := exec.CommandContext(runCtx, binPath, args...)
	cmd.Env = cleanEnv(os.Environ())
	cmd.WaitDelay = m.waitDelay
	setProcAttrs(cmd)
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return nil
		}
		if err := cmd.Process.Signal(syscall.SIGTERM); err != nil {
			return cmd.Process.Kill()
		}
		return nil
	}

	stderrPipe, err := cmd.StderrPipe()
	if err != nil {
		startErrCh <- fmt.Errorf("tunnel: stderr pipe: %w", err)
		return
	}
	cmd.Stdout = io.Discard

	if err := cmd.Start(); err != nil {
		startErrCh <- fmt.Errorf("tunnel: start cloudflared: %w", err)
		return
	}

	buf := &boundedBuffer{max: m.stderrLimit}
	var scanWG sync.WaitGroup
	scanWG.Add(1)
	foundURL := false
	go func() {
		defer scanWG.Done()
		reader := bufio.NewReaderSize(stderrPipe, 8<<10)
		for {
			line, readErr := reader.ReadString('\n')
			if len(line) > 0 {
				buf.Write(line)
				if !foundURL {
					if u, ok := ParseTryCloudflareURL(line); ok {
						foundURL = true
						select {
						case readyCh <- u:
						default:
						}
					}
				}
			}
			if readErr != nil {
				break
			}
		}
	}()

	waitErr := cmd.Wait()
	scanWG.Wait()

	if !foundURL {
		msg := strings.TrimSpace(buf.String())
		if msg != "" {
			if len(msg) > 400 {
				msg = msg[len(msg)-400:]
			}
			startErrCh <- fmt.Errorf("tunnel: cloudflared exited before ready: %s", msg)
		} else if waitErr != nil {
			startErrCh <- fmt.Errorf("tunnel: cloudflared exited before ready: %w", waitErr)
		} else {
			startErrCh <- errors.New("tunnel: cloudflared exited before producing a URL")
		}
		return
	}

	m.mu.Lock()
	wasStopping := m.gen != gen || m.stopping
	m.mu.Unlock()
	if wasStopping {
		m.finishStopped(gen, nil)
		return
	}
	if waitErr != nil {
		m.finishStopped(gen, fmt.Errorf("tunnel: cloudflared exited: %w", waitErr))
		return
	}
	m.finishStopped(gen, errors.New("tunnel: cloudflared exited unexpectedly"))
}

// Stop terminates the running Quick Tunnel child process idempotently within stopTimeout.
func (m *Manager) Stop() error {
	m.mu.Lock()
	if m.state == StateStopped || m.cancel == nil {
		m.state = StateStopped
		m.url = ""
		m.startedAt = nil
		m.lastErr = ""
		m.mu.Unlock()
		return nil
	}
	gen := m.gen
	cancel := m.cancel
	done := m.done
	m.stopping = true
	m.mu.Unlock()

	cancel()

	var waitErr error
	if done != nil {
		timer := time.NewTimer(m.stopTimeout)
		defer timer.Stop()
		select {
		case <-done:
		case <-timer.C:
			waitErr = fmt.Errorf("tunnel: timed out after %s waiting for cloudflared exit", m.stopTimeout)
		}
	}

	m.finishStopped(gen, nil)
	return waitErr
}

func (m *Manager) stopGen(gen uint64, finalErr error) {
	m.mu.Lock()
	if m.gen != gen {
		m.mu.Unlock()
		return
	}
	cancel := m.cancel
	done := m.done
	m.stopping = true
	m.mu.Unlock()

	if cancel != nil {
		cancel()
	}
	if done != nil {
		timer := time.NewTimer(m.stopTimeout)
		defer timer.Stop()
		select {
		case <-done:
		case <-timer.C:
		}
	}
	m.finishStopped(gen, finalErr)
}

func (m *Manager) finishStopped(gen uint64, finalErr error) {
	binPath, source, ok := m.resolveBinary()
	m.mu.Lock()
	if m.gen != gen {
		m.mu.Unlock()
		return
	}
	wasStopping := m.stopping
	m.cancel = nil
	m.done = nil
	m.stopping = false
	m.url = ""
	m.startedAt = nil
	if finalErr != nil && !wasStopping {
		m.state = StateError
		m.lastErr = finalErr.Error()
	} else {
		m.state = StateStopped
		if finalErr != nil {
			m.state = StateError
			m.lastErr = finalErr.Error()
		} else {
			m.lastErr = ""
		}
	}
	st := m.snapshotLocked(binPath, source, ok)
	cb := m.onStateChange
	m.mu.Unlock()

	if cb != nil {
		cb(st)
	}
}

type boundedBuffer struct {
	mu  sync.Mutex
	max int
	buf []byte
}

func (b *boundedBuffer) Write(s string) {
	if b.max <= 0 || len(s) == 0 {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	b.buf = append(b.buf, s...)
	if len(b.buf) > b.max {
		overflow := len(b.buf) - b.max
		copy(b.buf, b.buf[overflow:])
		b.buf = b.buf[:b.max]
	}
}

func (b *boundedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return string(b.buf)
}
