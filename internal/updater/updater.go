package updater

import (
	"context"
	"crypto/ed25519"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"ngodingmcp/internal/buildinfo"
)

// DefaultCheckInterval is how often background checks poll GitHub Releases.
const DefaultCheckInterval = 6 * time.Hour

// Progress reports the active phase and byte transfer of an update operation.
type Progress struct {
	Phase           string `json:"phase,omitempty"`
	DownloadedBytes int64  `json:"downloadedBytes,omitempty"`
	TotalBytes      int64  `json:"totalBytes,omitempty"`
	Message         string `json:"message,omitempty"`
}

// Status describes the current update state exposed to the Web UI.
type Status struct {
	CurrentVersion  string   `json:"currentVersion"`
	LatestVersion   string   `json:"latestVersion,omitempty"`
	UpdateAvailable bool     `json:"updateAvailable"`
	IsDevBuild      bool     `json:"isDevBuild"`
	CanApply        bool     `json:"canApply"`
	CanRestart      bool     `json:"canRestart"`
	Reason          string   `json:"reason,omitempty"`
	CheckedAt       string   `json:"checkedAt,omitempty"`
	RetryAfter      string   `json:"retryAfter,omitempty"`
	PublishedAt     string   `json:"publishedAt,omitempty"`
	ReleaseURL      string   `json:"releaseUrl,omitempty"`
	ReleaseNotes    string   `json:"releaseNotes,omitempty"`
	AssetName       string   `json:"assetName,omitempty"`
	AssetSize       int64    `json:"assetSize,omitempty"`
	ExecutablePath  string   `json:"executablePath,omitempty"`
	AutoCheck       bool     `json:"autoCheck"`
	Updating        bool     `json:"updating"`
	Progress        Progress `json:"progress,omitempty"`
	LastError       string   `json:"lastError,omitempty"`
}

// ApplyResult is returned after a successful binary swap.
type ApplyResult struct {
	Version    string `json:"version"`
	BackupPath string `json:"backupPath,omitempty"`
	Restarted  bool   `json:"restarted"`
	Message    string `json:"message"`
}

// StateStore optionally persists updater metadata outside the local JSON file.
type StateStore interface {
	Load() ([]byte, bool, error)
	Save([]byte) error
}

// Options configures a Manager.
type Options struct {
	Repo          string
	CurrentInfo   func() buildinfo.Info
	GOOS          string
	GOARCH        string
	PublicKey     ed25519.PublicKey
	ResolveExe    func() (string, error)
	Preflight     func(ctx context.Context, binPath, wantTag string) error
	PreflightExec func(ctx context.Context, binPath string) (string, error)
	InUnit        func() bool
	Restart       func() (string, error)
	AutoCheck     func() bool
	CheckInterval time.Duration
	StatePath     string
	StateStore    StateStore
	Logger        *slog.Logger
	Testing       TestingOptions
}

// Manager coordinates release checks, verification, atomic replacement, and restart.
type Manager struct {
	repo          string
	infoFn        func() buildinfo.Info
	goos          string
	goarch        string
	pubKey        ed25519.PublicKey
	resolveExe    func() (string, error)
	preflight     func(ctx context.Context, binPath, wantTag string) error
	preflightExec func(ctx context.Context, binPath string) (string, error)
	inUnit        func() bool
	restart       func() (string, error)
	autoCheck     func() bool
	interval      time.Duration
	logger        *slog.Logger
	statePath     string
	stateStore    StateStore
	metaClient    *httpClient
	dlClient      *httpClient

	checkMu      sync.Mutex
	checking     bool
	mu           sync.RWMutex
	etag         string
	latest       *githubRelease
	checkedAt    time.Time
	lastErr      string
	blockedUntil time.Time
	progress     Progress
	applying     atomic.Bool

	writableMu    sync.Mutex
	writableExe   string
	writableOK    bool
	writableUntil time.Time
	exeCache      string
	exeCacheErr   error
	exeCacheUntil time.Time

	inUnitOnce sync.Once
	inUnitVal  bool
}

// New constructs a Manager with safe production defaults.
func New(opts Options) *Manager {
	repo := strings.TrimSpace(opts.Repo)
	if repo == "" {
		repo = DefaultRepo
	}
	infoFn := opts.CurrentInfo
	if infoFn == nil {
		infoFn = buildinfo.Get
	}
	goos := opts.GOOS
	if goos == "" {
		goos = runtime.GOOS
	}
	goarch := opts.GOARCH
	if goarch == "" {
		goarch = runtime.GOARCH
	}
	pubKey := opts.PublicKey
	if len(pubKey) == 0 && strings.TrimSpace(ReleasePublicKeyBase64) != "" {
		if k, err := DecodePublicKey(ReleasePublicKeyBase64); err == nil {
			pubKey = k
		}
	}
	resolveExe := opts.ResolveExe
	if resolveExe == nil {
		resolveExe = ResolveExecutable
	}
	preflight := opts.Preflight
	if preflight == nil {
		preflight = PreflightVersion
	}
	preflightExec := opts.PreflightExec
	if preflightExec == nil {
		preflightExec = PreflightExecutable
	}
	inUnit := opts.InUnit
	if inUnit == nil {
		inUnit = func() bool { return false }
	}
	interval := opts.CheckInterval
	if interval <= 0 {
		interval = DefaultCheckInterval
	}
	logger := opts.Logger
	if logger == nil {
		logger = slog.Default()
	}
	m := &Manager{
		repo:          repo,
		infoFn:        infoFn,
		goos:          goos,
		goarch:        goarch,
		pubKey:        pubKey,
		resolveExe:    resolveExe,
		preflight:     preflight,
		preflightExec: preflightExec,
		inUnit:        inUnit,
		restart:       opts.Restart,
		autoCheck:     opts.AutoCheck,
		interval:      interval,
		logger:        logger,
		statePath:     strings.TrimSpace(opts.StatePath),
		stateStore:    opts.StateStore,
		metaClient:    newHTTPClient(DefaultCheckTimeout, opts.Testing),
		dlClient:      newHTTPClient(DefaultDownloadTimeout, opts.Testing),
	}
	m.loadState()
	return m
}

func (m *Manager) isAutoCheckEnabled(isDev bool) bool {
	if m.autoCheck != nil {
		return m.autoCheck()
	}
	return !isDev
}

// Start runs periodic background release checks until ctx is cancelled.
// It never downloads or replaces binaries automatically.
func (m *Manager) Start(ctx context.Context) {
	go func() {
		_, isDev := Classify(m.infoFn())
		if m.isAutoCheckEnabled(isDev) {
			initCtx, cancel := context.WithTimeout(ctx, DefaultCheckTimeout)
			_, _ = m.Check(initCtx)
			cancel()
		}
		ticker := time.NewTicker(m.interval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				_, dev := Classify(m.infoFn())
				if !m.isAutoCheckEnabled(dev) {
					continue
				}
				cctx, cancel := context.WithTimeout(ctx, DefaultCheckTimeout)
				_, _ = m.Check(cctx)
				cancel()
			}
		}
	}()
}

func (m *Manager) setProgress(phase string, downloaded, total int64, msg string) {
	m.mu.Lock()
	m.progress = Progress{
		Phase:           phase,
		DownloadedBytes: downloaded,
		TotalBytes:      total,
		Message:         msg,
	}
	m.mu.Unlock()
}

// Status returns the current cached update state without network calls.
func (m *Manager) Status() Status {
	info := m.infoFn()
	curVer, isDev := Classify(info)
	assetName, assetSupported := AssetName(m.goos, m.goarch)
	canRestart := m.cachedInUnit() && m.restart != nil

	var exePath string
	writable := false
	if exe, err := m.cachedResolveExe(); err == nil {
		exePath = exe
		writable = m.exeWritable(exe)
	}

	m.mu.RLock()
	rel := m.latest
	checkedAt := m.checkedAt
	lastErr := m.lastErr
	blockedUntil := m.blockedUntil
	prog := m.progress
	m.mu.RUnlock()

	st := Status{
		CurrentVersion: info.Version(),
		IsDevBuild:     isDev,
		CanRestart:     canRestart,
		AssetName:      assetName,
		ExecutablePath: exePath,
		AutoCheck:      m.isAutoCheckEnabled(isDev),
		Updating:       m.applying.Load(),
		Progress:       prog,
		LastError:      lastErr,
	}
	if !checkedAt.IsZero() {
		st.CheckedAt = checkedAt.UTC().Format(time.RFC3339)
	}
	if !blockedUntil.IsZero() && time.Now().Before(blockedUntil) {
		st.RetryAfter = blockedUntil.UTC().Format(time.RFC3339)
	}
	if rel != nil {
		st.LatestVersion = rel.TagName
		st.PublishedAt = rel.PublishedAt
		st.ReleaseURL = rel.HTMLURL
		st.ReleaseNotes = trimNotes(rel.Body, 32768)
		if a := findAsset(rel, assetName); a != nil {
			st.AssetSize = a.Size
		}
		if latestVer, ok := ParseReleaseTag(rel.TagName); ok && (isDev || Compare(latestVer, curVer) > 0) {
			st.UpdateAvailable = true
		}
	}

	switch {
	case !assetSupported:
		st.CanApply = false
		st.Reason = fmt.Sprintf("No release binary is published for %s/%s.", m.goos, m.goarch)
	case len(m.pubKey) != ed25519.PublicKeySize:
		st.CanApply = false
		st.Reason = ErrNoPublicKey.Error()
	case exePath == "" || !writable:
		st.CanApply = false
		st.Reason = "Binary directory is not writable by the current user."
	case st.UpdateAvailable && findAsset(rel, assetName) == nil:
		st.CanApply = false
		st.Reason = fmt.Sprintf("Release %s does not include asset %s.", rel.TagName, assetName)
	default:
		st.CanApply = st.UpdateAvailable
		if isDev && st.CanApply {
			st.Reason = "Running a local dev/dirty build; applying will replace it with the latest signed release."
		}
	}
	return st
}

func (m *Manager) cachedInUnit() bool {
	m.inUnitOnce.Do(func() {
		m.inUnitVal = m.inUnit()
	})
	return m.inUnitVal
}

func (m *Manager) cachedResolveExe() (string, error) {
	m.writableMu.Lock()
	defer m.writableMu.Unlock()
	now := time.Now()
	if now.Before(m.exeCacheUntil) {
		return m.exeCache, m.exeCacheErr
	}
	exe, err := m.resolveExe()
	m.exeCache = exe
	m.exeCacheErr = err
	m.exeCacheUntil = now.Add(5 * time.Second)
	return exe, err
}

// exeWritable caches CheckWritable per executable path for a short window so
// Status() polling (every 250ms during an update) does not create and remove
// a probe file on every call.
func (m *Manager) exeWritable(exe string) bool {
	m.writableMu.Lock()
	defer m.writableMu.Unlock()
	now := time.Now()
	if m.writableExe == exe && now.Before(m.writableUntil) {
		return m.writableOK
	}
	ok := CheckWritable(exe) == nil
	m.writableExe = exe
	m.writableOK = ok
	m.writableUntil = now.Add(5 * time.Second)
	return ok
}

// Check discovers the latest release via the signed manifest, Atom feed, or
// GitHub REST fallback using ETag caching.
func (m *Manager) Check(ctx context.Context) (Status, error) {
	if m.applying.Load() {
		return m.Status(), errors.New("an update is already being applied")
	}
	m.checkMu.Lock()
	if m.checking {
		m.checkMu.Unlock()
		return m.Status(), errors.New("an update check is already in progress")
	}
	m.checking = true
	m.checkMu.Unlock()
	defer func() {
		m.checkMu.Lock()
		m.checking = false
		m.checkMu.Unlock()
	}()

	m.setProgress("checking", 0, 0, "Checking for updates…")
	m.mu.RLock()
	blockedUntil := m.blockedUntil
	m.mu.RUnlock()
	now := time.Now()
	if !blockedUntil.IsZero() && now.Before(blockedUntil) {
		err := &rateLimitError{Reset: blockedUntil}
		m.recordCheckFailure(err)
		return m.Status(), err
	}

	rel, newETag, err := m.discover(ctx)
	if err != nil {
		m.recordCheckFailure(err)
		return m.Status(), err
	}
	if rel == nil {
		err := errors.New("no release metadata available")
		m.recordCheckFailure(err)
		return m.Status(), err
	}

	m.mu.Lock()
	m.checkedAt = time.Now()
	m.lastErr = ""
	m.blockedUntil = time.Time{}
	if !m.applying.Load() {
		m.progress = Progress{}
	}
	m.latest = rel
	m.etag = newETag
	m.mu.Unlock()
	m.saveState()
	return m.Status(), nil
}

// Apply downloads the latest verified release into the executable's directory,
// verifies its Ed25519 signature, SHA-256 checksum, and `version` output,
// atomically swaps the binary (keeping .prev backup), and schedules restart if
// running inside ngodingmcp.service.
func (m *Manager) Apply(ctx context.Context) (*ApplyResult, error) {
	if !m.applying.CompareAndSwap(false, true) {
		return nil, errors.New("an update is already in progress")
	}
	defer m.applying.Store(false)

	info := m.infoFn()
	curVer, isDev := Classify(info)
	if len(m.pubKey) != ed25519.PublicKeySize {
		return nil, ErrNoPublicKey
	}

	m.mu.RLock()
	rel := m.latest
	m.mu.RUnlock()
	if rel == nil {
		if _, err := m.Check(ctx); err != nil {
			return nil, err
		}
		m.mu.RLock()
		rel = m.latest
		m.mu.RUnlock()
	}
	if rel == nil {
		return nil, errors.New("no release metadata available")
	}
	latestVer, ok := ParseReleaseTag(rel.TagName)
	if !ok {
		return nil, fmt.Errorf("invalid release tag %q", rel.TagName)
	}
	if !isDev && Compare(latestVer, curVer) <= 0 {
		return nil, fmt.Errorf("already running %s (latest is %s)", curVer.String(), latestVer.String())
	}

	assetName, ok := AssetName(m.goos, m.goarch)
	if !ok {
		return nil, fmt.Errorf("unsupported platform %s/%s", m.goos, m.goarch)
	}
	binAsset := findAsset(rel, assetName)
	if binAsset == nil {
		return nil, fmt.Errorf("release %s missing asset %s", rel.TagName, assetName)
	}
	sumAsset := findAsset(rel, ChecksumsAsset)
	if sumAsset == nil {
		return nil, fmt.Errorf("release %s missing %s", rel.TagName, ChecksumsAsset)
	}
	sigAsset := findAsset(rel, SignatureAsset)
	if sigAsset == nil {
		return nil, ErrMissingSignature
	}

	targetExe, err := m.resolveExe()
	if err != nil {
		return nil, err
	}
	if err := CheckWritable(targetExe); err != nil {
		return nil, err
	}

	applyErr := func(err error) (*ApplyResult, error) {
		m.setProgress("error", 0, 0, err.Error())
		return nil, err
	}

	m.setProgress("downloading", 0, binAsset.Size, "Downloading checksums & signature…")
	checksums, err := m.dlClient.fetchBytes(ctx, sumAsset.BrowserDownloadURL, MaxChecksumsBytes)
	if err != nil {
		return applyErr(fmt.Errorf("download checksums: %w", err))
	}
	sigBytes, err := m.dlClient.fetchBytes(ctx, sigAsset.BrowserDownloadURL, MaxChecksumsBytes)
	if err != nil {
		return applyErr(fmt.Errorf("download signature: %w", err))
	}
	m.setProgress("verifying", 0, binAsset.Size, "Verifying Ed25519 signature…")
	if err := VerifySignature(checksums, sigBytes, m.pubKey); err != nil {
		return applyErr(err)
	}
	sums := ParseChecksums(checksums)
	wantHash, ok := sums[assetName]
	if !ok {
		return applyErr(fmt.Errorf("%w: %s", ErrMissingChecksum, assetName))
	}

	totalSize := binAsset.Size
	tmpPath, _, err := m.dlClient.downloadToTemp(ctx, binAsset.BrowserDownloadURL, filepath.Dir(targetExe), MaxDownloadBytes, func(written, total int64) {
		if total <= 0 {
			total = totalSize
		}
		m.setProgress("downloading", written, total, fmt.Sprintf("Downloading %s…", assetName))
	})
	if err != nil {
		return applyErr(err)
	}
	// Clean up staging file if any verification step fails before rename.
	cleanupTmp := true
	defer func() {
		if cleanupTmp {
			_ = os.Remove(tmpPath)
		}
	}()

	m.setProgress("verifying", binAsset.Size, binAsset.Size, "Verifying SHA-256 & version…")
	if err := VerifyFileSHA256(tmpPath, wantHash); err != nil {
		return applyErr(err)
	}
	if err := m.preflight(ctx, tmpPath, rel.TagName); err != nil {
		return applyErr(err)
	}

	m.setProgress("installing", binAsset.Size, binAsset.Size, "Replacing binary atomically…")
	backupPath, err := AtomicReplaceWithVersion(targetExe, tmpPath, info.Version())
	if err != nil {
		return applyErr(err)
	}
	cleanupTmp = false
	if pruned, perr := PruneBackups(targetExe, DefaultBackupKeepLast); perr != nil {
		m.logger.Warn("auto-prune updater backups failed", "err", perr)
	} else if len(pruned.Removed) > 0 {
		m.logger.Info("pruned old updater backups", "removed", len(pruned.Removed), "freedBytes", pruned.FreedBytes)
	}

	m.logger.Info("updated ngodingmcp binary", "from", info.Version(), "to", rel.TagName, "backup", backupPath)

	res := &ApplyResult{
		Version:    rel.TagName,
		BackupPath: backupPath,
	}
	if m.inUnit() && m.restart != nil {
		m.setProgress("restarting", binAsset.Size, binAsset.Size, "Restarting ngodingmcp.service…")
		msg, rerr := m.restart()
		if rerr != nil {
			res.Message = fmt.Sprintf("Updated binary to %s, but restart failed: %v", rel.TagName, rerr)
			m.setProgress("done", binAsset.Size, binAsset.Size, res.Message)
			return res, nil
		}
		res.Restarted = true
		res.Message = msg
		return res, nil
	}
	res.Message = fmt.Sprintf("Binary updated to %s. Restart NgodingMCP manually to run the new version.", rel.TagName)
	m.setProgress("done", binAsset.Size, binAsset.Size, res.Message)
	return res, nil
}

// ListBackups lists retained .nfla.prev snapshots next to the running binary.
func (m *Manager) ListBackups() ([]BackupEntry, error) {
	targetExe, err := m.resolveExe()
	if err != nil {
		return nil, err
	}
	return ListBackups(targetExe)
}

// Rollback restores a validated .nfla.prev snapshot while saving the currently
// active binary as a new snapshot so the user can move backward or forward.
func (m *Manager) Rollback(ctx context.Context, name string) (*RollbackResult, error) {
	if !m.applying.CompareAndSwap(false, true) {
		return nil, errors.New("an update or rollback is already in progress")
	}
	defer m.applying.Store(false)

	targetExe, err := m.resolveExe()
	if err != nil {
		return nil, err
	}
	info := m.infoFn()
	res, err := rollbackExecutable(ctx, targetExe, name, info.Version(), m.preflightExec)
	if err != nil {
		return nil, err
	}
	m.logger.Info("rolled back ngodingmcp binary", "from", info.Version(), "to", res.RestoredVer, "backup", res.RestoredFrom, "savedActive", res.SavedActive)

	if m.inUnit() && m.restart != nil {
		m.setProgress("restarting", 0, 0, "Restarting ngodingmcp.service…")
		msg, rerr := m.restart()
		if rerr != nil {
			res.Message = fmt.Sprintf("Restored %s, but restart failed: %v", res.RestoredVer, rerr)
			return &res, nil
		}
		res.Restarted = true
		res.Message = msg
		return &res, nil
	}
	res.Message = fmt.Sprintf("Restored %s from %s. Restart NgodingMCP manually to run it.", res.RestoredVer, res.RestoredFrom)
	return &res, nil
}

// DeleteBackup removes one validated .nfla.prev snapshot next to the running binary.
func (m *Manager) DeleteBackup(name string) error {
	if !m.applying.CompareAndSwap(false, true) {
		return errors.New("an update or rollback is already in progress")
	}
	defer m.applying.Store(false)

	targetExe, err := m.resolveExe()
	if err != nil {
		return err
	}
	return DeleteBackup(targetExe, name)
}

// PruneBackups deletes the oldest .nfla.prev snapshots beyond keepLast.
func (m *Manager) PruneBackups(keepLast int) (*PruneResult, error) {
	if !m.applying.CompareAndSwap(false, true) {
		return nil, errors.New("an update or rollback is already in progress")
	}
	defer m.applying.Store(false)

	targetExe, err := m.resolveExe()
	if err != nil {
		return nil, err
	}
	res, err := PruneBackups(targetExe, keepLast)
	if err != nil {
		return nil, err
	}
	return &res, nil
}

func findAsset(rel *githubRelease, name string) *githubAsset {
	if rel == nil {
		return nil
	}
	for i := range rel.Assets {
		if rel.Assets[i].Name == name {
			return &rel.Assets[i]
		}
	}
	return nil
}

func trimNotes(s string, maxLen int) string {
	s = strings.TrimSpace(s)
	if len(s) <= maxLen {
		return s
	}
	cut := maxLen
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut] + "\n…"
}
