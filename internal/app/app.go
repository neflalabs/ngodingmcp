// Package app wires the workspace, auth, MCP server and web UI into a single
// runnable HTTP server. It is shared by the CLI and the TUI.
package app

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"ngodingmcp/internal/auth"
	"ngodingmcp/internal/config"
	"ngodingmcp/internal/logbuf"
	"ngodingmcp/internal/mcpserver"
	"ngodingmcp/internal/oauth"
	"ngodingmcp/internal/procman"
	"ngodingmcp/internal/store"
	"ngodingmcp/internal/tunnel"
	"ngodingmcp/internal/updater"
	"ngodingmcp/internal/webui"
	"ngodingmcp/internal/workspace"
)

const sessionCookie = "ngodingmcp_session"

// Config controls a Server instance.
type Config struct {
	Addr              string
	Root              string
	Token             string
	AdminPasswordHash string
	MaxFileBytes      int64
	Version           string
	Logger            *slog.Logger
	// AllowRun enables the opt-in run_command MCP tool. RunAllowlist must list
	// at least one command prefix, e.g. "go test" or "git diff"; RunExactAllowlist
	// lists complete argv values that must match exactly.
	AllowRun          bool
	RunTier           string
	RunTierLocked     bool
	RunCustomAllow    []string
	RunCustomDeny     []string
	RunAllowlist      []string
	RunExactAllowlist []string
	RunTimeout        time.Duration
	// AllowSensitive turns off the guard that hides and blocks sensitive files
	// (.env, private keys, .git internals). Off (guarded) by default.
	AllowSensitive bool
	// LockScripts blocks mutations to build manifests, Makefiles, and git hook
	// directories (package.json, Makefile, *.mk, .husky, .githooks). Off by default.
	LockScripts bool
	// AllowDownload enables the opt-in download_file MCP tool. With an empty
	// DownloadAllowHosts any public https host is allowed; private and
	// loopback addresses are always refused. DownloadMaxBytes defaults to
	// fetch.DefaultMaxBytes.
	AllowDownload      bool
	DownloadAllowHosts []string
	DownloadMaxBytes   int64
	// UploadMaxBytes caps each file uploaded through the web UI (default
	// webui.DefaultUploadMaxBytes).
	UploadMaxBytes int64
	// PublicURL is the external base URL of this server, used as the OAuth
	// issuer/resource identifier (e.g. "https://mcp.example.com"). Empty
	// derives it per request from the Host header.
	PublicURL string
	// TrustedProxies names the peers whose X-Forwarded-Proto header is
	// honored when deriving the OAuth issuer. Empty means "loopback".
	TrustedProxies []string
	// OAuthDisabled turns off the embedded OAuth authorization server. The
	// static token still works; MCP clients must then authenticate with it.
	OAuthDisabled bool
	// AuthMode selects accepted auth methods: "mixed" (default), "token",
	// "apikey", or "oauth".
	AuthMode string
	// KeysFile overrides the path to keys.json (defaults to ~/.config/ngodingmcp/keys.json).
	KeysFile string
	// UIReadOnly restricts Web UI sessions to workspace:read.
	UIReadOnly bool
	// AuditFile overrides the path to audit.jsonl (defaults to ~/.config/ngodingmcp/audit.jsonl).
	// Set to "off" to disable audit logging.
	AuditFile string
	// DBFile overrides the path to ngodingmcp.db (defaults to NGODINGMCP_DB_PATH
	// or ~/.config/ngodingmcp/ngodingmcp.db). Set to "off" to disable SQLite persistence.
	DBFile string
	// DisableTools names core tool modules left out of tools/list (see
	// mcpserver.ModuleNames). An unknown name fails New.
	DisableTools []string
	// LogWriter, when set, receives structured logs instead of stderr. Useful
	// for embedding the server in a TUI.
	LogWriter io.Writer
}

// Server is a configured but not necessarily started HTTP server.
type Server struct {
	ws           *workspace.Workspace
	token        string
	generated    bool
	version      string
	cfg          Config
	procs        *procman.Manager
	pool         *workspacePool
	sessions     *sessionRegistry
	sweepCancel  context.CancelFunc
	tunnelMgr    *tunnel.Manager
	tunnelCtx    context.Context
	tunnelCancel context.CancelFunc
	ui           *webui.UI
	oauth        *oauth.Server
	updater      *updater.Manager
	download     bool
	tools        int
	http         *http.Server
	listener     net.Listener
	logger       *slog.Logger
	logBuf       *logbuf.Buffer
	store        *store.Store
	serveErr     chan error
}

// New prepares a Server. The workspace root is created if missing, and a random
// token is generated when cfg.Token is empty.
func New(cfg Config) (_ *Server, retErr error) {
	cfg = cfg.withDefaults()
	core, err := NewCore(cfg)
	if err != nil {
		return nil, err
	}
	defer func() {
		if retErr != nil && core.Store != nil {
			if core.LogBuffer != nil {
				core.LogBuffer.Close()
			}
			config.SetBackend(nil)
			_ = core.Store.Close()
		}
	}()
	logger, ws := core.Logger, core.Workspace

	token := strings.TrimSpace(cfg.Token)
	adminHash := strings.TrimSpace(cfg.AdminPasswordHash)
	if adminHash == "" && core.Store != nil {
		if roCfg, err := config.LoadReadOnly(); err == nil {
			adminHash = strings.TrimSpace(roCfg.AdminPasswordHash)
		}
	}
	generated := false
	if token == "" && adminHash == "" {
		token, err = randomToken()
		if err != nil {
			return nil, fmt.Errorf("generate token: %w", err)
		}
		generated = true
	} else if token != "" && len(token) < 32 {
		logger.Warn("custom auth token is shorter than 32 characters; consider using a longer secret", "length", len(token))
	}

	authn := auth.New(token, sessionCookie)
	if adminHash != "" {
		authn.SetAdminPasswordHash(adminHash)
	}
	authn.SetAuthMode(cfg.AuthMode)
	authn.SetUIReadOnly(cfg.UIReadOnly)
	var (
		trustedMu   sync.RWMutex
		trustedNets []*net.IPNet
	)
	setTrustedNets := func(nets []*net.IPNet) {
		trustedMu.Lock()
		trustedNets = nets
		trustedMu.Unlock()
	}
	isTrustedProxy := func(ip net.IP) bool {
		if ip == nil {
			return false
		}
		trustedMu.RLock()
		nets := trustedNets
		trustedMu.RUnlock()
		for _, n := range nets {
			if n.Contains(ip) {
				return true
			}
		}
		return false
	}
	trustedInput := cfg.TrustedProxies
	if len(trustedInput) == 0 {
		trustedInput = []string{"loopback"}
	}
	if nets, terr := oauth.ParseTrustedProxies(trustedInput); terr == nil {
		authn.SetTrustedProxies(nets)
		setTrustedNets(nets)
	} else {
		logger.Warn("trusted proxies ignored for auth throttling", "err", terr)
	}
	keysPath := cfg.KeysFile
	if keysPath == "" {
		if p, kerr := auth.DefaultKeysPath(); kerr == nil {
			keysPath = p
		}
	}
	if core.Store != nil {
		if keysPath != "" {
			importLegacyAPIKeys(core.Store, keysPath, logger)
		}
		authn.SetKeyStore(auth.NewKeyStoreWithSink(newStoreKeySink(core.Store)))
	}
	if cfgDir, err := os.UserConfigDir(); err == nil && core.Store != nil {
		sessPath := filepath.Join(cfgDir, "ngodingmcp", "ui-sessions.json")
		importLegacyUISessions(core.Store, sessPath, logger)
		authn.Sessions().EnableSink(newStoreSessionSink(core.Store))
	}
	syncClientTokens := newClientTokenSyncer(authn, adminHash, config.LoadReadOnly)
	syncClientTokens()
	ui := webui.New(ws, authn, cfg.Version)
	ui.SetUploads(cfg.UploadMaxBytes, logger)

	ui.SetProcesses(core.Processes)
	ui.SetRunner(core.Runner)
	ui.SetAudit(core.Audit)
	ui.SetHandoff(core.Handoff)
	ui.SetProcessesResolver(core.Workspaces.ActiveProcesses)
	ui.SetLogBuffer(core.LogBuffer)
	ui.SetStore(core.Store)
	ui.SetRestarter(core.Restarter.Schedule)
	ui.SetUpdater(core.Updater)
	if cfgPath, cerr := config.Path(); cerr == nil {
		ui.SetEnvFile(filepath.Join(filepath.Dir(cfgPath), "env"))
	}
	runOverridden := len(cfg.RunAllowlist) > 0 || len(cfg.RunExactAllowlist) > 0
	runTierLocked := cfg.RunTierLocked || strings.TrimSpace(os.Getenv("NGODINGMCP_RUN_TIER")) != ""
	ui.SetRunLockStatus(runTierLocked, runOverridden)
	wsManager := core.Workspaces
	// Resolve token labels lazily so labels edited in Settings apply without
	// restart (syncClientTokens updates authn on each /mcp request).
	wsManager.labelForSession = authn.ClientLabelForSession
	// The start root is usually the workspace last opened in the Web UI
	// (config.Config.Root); bring back its per-workspace settings too.
	if name, changed := wsManager.restoreSaved(wsManager.store.Load().Workspaces); changed {
		logger.Info("restored saved workspace settings", "name", name)
	}
	ui.SetWorkspaces(wsManager)
	ui.SetWorkspaceResolver(wsManager)
	if err := ui.SetTrustedProxies(trustedInput); err != nil {
		logger.Warn("trusted proxies ignored in web ui", "err", err)
	}
	if wsManager.pool != nil {
		ui.SetOnAllowSensitive(wsManager.pool.setAllowSensitive)
		ui.SetOnLockScripts(wsManager.pool.setLockScripts)
	}

	mcpHandler := mcp.NewStreamableHTTPHandler(
		func(*http.Request) *mcp.Server { return core.MCPServer },
		// Stateless transport: no server-side MCP session is kept here.
		// Per-client identity (client token tok-<hex> or OAuth sid) is resolved
		// from the request and mapped to the client's workspace via WithSessionID.
		&mcp.StreamableHTTPOptions{Logger: logger, Stateless: true, DisableLocalhostProtection: true},
	)

	var oauthServer *oauth.Server
	var mcpAuth func(http.Handler) http.Handler
	if !cfg.OAuthDisabled {
		var tokenSink oauth.TokenSink
		if core.Store != nil {
			if op, oerr := oauth.DefaultStatePath(); oerr == nil {
				importLegacyOAuthTokens(core.Store, op, logger)
			}
			tokenSink = newStoreOAuthTokenSink(core.Store)
		}
		oauthServer, err = oauth.New(oauth.Config{
			PublicURL:      cfg.PublicURL,
			TrustedProxies: cfg.TrustedProxies,
			Auth:           authn,
			Logger:         logger,
			TokenSink:      tokenSink,
		})
		if err != nil {
			return nil, fmt.Errorf("init OAuth: %w", err)
		}
		mcpAuth = oauthServer.MCP
		logOAuthIssuer(logger, cfg)
	} else {
		logger.Warn("OAuth disabled; /mcp accepts only the static token")
		mcpAuth = authn.Machine
	}

	// Trusted proxy changes from Settings apply to auth throttling and OAuth
	// issuer derivation immediately; other settings still apply at restart.
	ui.SetOnTrustedProxies(func(list []string) {
		input := list
		if len(input) == 0 {
			input = []string{"loopback"}
		}
		if nets, terr := oauth.ParseTrustedProxies(input); terr == nil {
			authn.SetTrustedProxies(nets)
			setTrustedNets(nets)
		} else if logger != nil {
			logger.Warn("trusted proxies ignored for auth throttling", "err", terr)
		}
		if oauthServer != nil {
			if oerr := oauthServer.SetTrustedProxies(list); oerr != nil && logger != nil {
				logger.Warn("trusted proxies ignored for OAuth", "err", oerr)
			}
		}
	})
	ui.SetOnPublicURL(func(raw string) {
		if oauthServer == nil {
			return
		}
		if oerr := oauthServer.SetPublicURL(raw); oerr != nil && logger != nil {
			logger.Warn("publicUrl update ignored for OAuth", "err", oerr)
		}
	})
	ui.SetOnClientTokens(syncClientTokens)
	mux := http.NewServeMux()
	ui.RegisterOnboardingRoutes(mux)
	if ui.NeedsOnboarding() && !isLoopbackAddr(cfg.Addr) {
		if _, berr := ui.EnsureBootstrapToken(); berr != nil {
			logger.Warn("could not generate onboarding bootstrap token", "err", berr)
		} else {
			logger.Info("first-run onboarding requires bootstrap token for non-loopback access", "ttl", "30m")
		}
	}
	syncBeforeLogin := func(next http.HandlerFunc) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			syncClientTokens()
			next.ServeHTTP(w, r)
		})
	}
	mux.Handle("GET /login", syncBeforeLogin(ui.LoginPage))
	mux.Handle("POST /login", syncBeforeLogin(ui.LoginSubmit))
	mux.Handle("POST /logout", http.HandlerFunc(ui.Logout))
	mux.Handle("GET /static/", ui.Static())
	ui.RegisterPWARoutes(mux)
	if oauthServer != nil {
		oauthServer.RegisterRoutes(mux)
	}
	mcpClientScope := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()
		callerID := ""
		// Per-client tokens ("tok-*") and OAuth tokens derived from them get
		// a stable isolated workspace session. API keys ("key:*") and the main
		// token intentionally share the request's Mcp-Session-Id identity.
		if p, hasP := auth.PrincipalFrom(ctx); hasP && strings.HasPrefix(p.ID, "tok-") {
			callerID = p.ID
			ctx = mcpserver.WithSessionID(ctx, p.ID)
			if label := authn.ClientLabelForSession(p.ID); label != "" && logger != nil {
				logger.Debug("mcp client token scoped", "client", label, "session", mcpserver.ShortSessionID(p.ID))
			}
		} else if clientID, label, ok := authn.MatchClientHeader(r); ok && clientID != "" {
			callerID = clientID
			ctx = mcpserver.WithSessionID(ctx, clientID)
			if label != "" && logger != nil {
				logger.Debug("mcp client token scoped", "client", label, "session", mcpserver.ShortSessionID(clientID))
			}
		} else if sid := oauth.SessionIDFromContext(ctx); sid != "" {
			// OAuth access tokens approved with a per-client token carry
			// that client's stable workspace session in their claims.
			callerID = sid
			ctx = mcpserver.WithSessionID(ctx, sid)
		}
		if r.Method == http.MethodDelete && wsManager.sessions != nil {
			if sid := strings.TrimSpace(r.Header.Get("Mcp-Session-Id")); sid != "" {
				// Only the owner of the session may remove it; a shared/main
				// token has no stable session identity and cannot delete.
				if callerID == "" || sid != callerID {
					http.Error(w, "forbidden: session does not belong to caller", http.StatusForbidden)
					return
				}
				wsManager.sessions.delete(sid)
			}
		}
		mcpHandler.ServeHTTP(w, r.WithContext(ctx))
	})
	mux.Handle("/mcp", mcpAuth(mcpClientScope))
	// Read client tokens from config on auth-sensitive requests so tokens
	// added or revoked from the Web UI take effect without a restart,
	// including whether OAuth consent must require an explicit token.
	syncAuthTokens := func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/mcp", "/oauth/authorize", "/oauth/token":
				syncClientTokens()
			}
			next.ServeHTTP(w, r)
		})
	}
	mux.Handle("/api/", authn.API(http.StripPrefix("/api", ui.API())))
	mux.Handle("GET /{$}", authn.Page(http.HandlerFunc(ui.Index)))

	tunnelCtx, tunnelCancel := context.WithCancel(context.Background())
	tunnelMgr := tunnel.New(tunnel.WithOnStateChange(func(st tunnel.Status) {
		if oauthServer == nil {
			return
		}
		if st.State == tunnel.StateRunning && st.URL != "" {
			if u, perr := url.Parse(st.URL); perr == nil && u.Host != "" {
				oauthServer.SetEphemeralIssuer(u.Host, st.URL)
				return
			}
		}
		oauthServer.SetEphemeralIssuer("", "")
	}))
	if core.Restarter != nil {
		core.Restarter.SetTunnelActive(func() bool {
			st := tunnelMgr.Status()
			return st.State == tunnel.StateStarting || st.State == tunnel.StateRunning
		})
	}

	srv := &Server{
		ws:           ws,
		token:        token,
		generated:    generated,
		version:      cfg.Version,
		cfg:          cfg,
		procs:        core.Processes,
		pool:         wsManager.pool,
		sessions:     wsManager.sessions,
		tunnelMgr:    tunnelMgr,
		tunnelCtx:    tunnelCtx,
		tunnelCancel: tunnelCancel,
		ui:           ui,
		oauth:        oauthServer,
		updater:      core.Updater,
		download:     core.Downloader != nil,
		tools:        core.ToolCount,
		logger:       logger,
		logBuf:       core.LogBuffer,
		store:        core.Store,
		serveErr:     make(chan error, 1),
		http: &http.Server{
			Addr: cfg.Addr,
			// CrossOriginProtection rejects state-changing cross-origin browser
			// requests (Go 1.26, no trusted origins); curl and MCP clients
			// without Origin/Sec-Fetch-Site headers are unaffected.
			Handler:           http.NewCrossOriginProtection().Handler(securityHeaders(oauth.GuardHost(logRequests(logger, isTrustedProxy, syncAuthTokens(mux))))),
			ReadHeaderTimeout: 10 * time.Second,
			ReadTimeout:       30 * time.Second,
			// WriteTimeout is intentionally unset so long-lived SSE and
			// Streamable HTTP MCP streams are not cut off mid-session.
			IdleTimeout: 120 * time.Second,
		},
	}
	ui.SetTunnel(serverTunnelAdapter{srv: srv})
	return srv, nil
}

// ToolCount reports how many MCP tools the server exposes (0 if unknown).
func (s *Server) ToolCount() int { return s.tools }

// StartUpdateChecker launches periodic read-only checks against GitHub Releases.
// It never downloads or replaces binaries automatically.
func (s *Server) StartUpdateChecker(ctx context.Context) {
	if s.updater != nil {
		s.updater.Start(ctx)
	}
}

// RunEnabled reports whether run_command and the process tools are on.
func (s *Server) RunEnabled() bool { return s.procs != nil }

// DownloadEnabled reports whether the download_file tool is on.
func (s *Server) DownloadEnabled() bool { return s.download }

// SensitiveGuard reports whether the sensitive-file guard is active.
func (s *Server) SensitiveGuard() bool { return !s.ws.AllowSensitive() }

// Start binds the listen address and serves in the background. A serve
// error (other than the listener being closed during shutdown) is sent to
// Err() so the process can shut down and release its port instead of running
// on without an HTTP listener.
func (s *Server) Start() error {
	ln, err := net.Listen("tcp", s.cfg.Addr)
	if err != nil {
		return err
	}
	s.listener = ln
	if s.sessions != nil || s.pool != nil || s.store != nil {
		sweepCtx, cancel := context.WithCancel(context.Background())
		s.sweepCancel = cancel
		go s.runSweeper(sweepCtx)
	}
	go func() {
		// http.ErrServerClosed means Shutdown() was called: clean stop.
		// Any other error (including the listener being closed from
		// outside) is fatal for serving and goes to Err().
		if err := s.http.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			s.logger.Error("HTTP listener failed", "addr", s.cfg.Addr, "err", err)
			select {
			case s.serveErr <- err:
			default:
			}
		}
	}()
	return nil
}

// Err reports the fatal HTTP listener error, if any. It is a buffered,
// non-blocking channel: callers select on it alongside their own shutdown
// signal and treat a value as a reason to exit with status 1.
func (s *Server) Err() <-chan error { return s.serveErr }

const (
	defaultRetentionEvery      = 6 * time.Hour
	defaultSystemLogsMaxAge    = 14 * 24 * time.Hour
	defaultAuditEventsMaxAge   = 180 * 24 * time.Hour
	defaultChangeHistoryMaxAge = 180 * 24 * time.Hour
)

// runSweeper periodically removes idle MCP sessions, unused workspace pool
// entries, and expired SQLite rows. It exits cleanly when ctx is canceled
// during Shutdown.
func (s *Server) runSweeper(ctx context.Context) {
	ticker := time.NewTicker(defaultSweepEvery)
	defer ticker.Stop()

	var retTicker *time.Ticker
	var retCh <-chan time.Time
	if s.store != nil {
		retTicker = time.NewTicker(defaultRetentionEvery)
		defer retTicker.Stop()
		retCh = retTicker.C
	}

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if s.sessions != nil {
				if n := s.sessions.sweepIdle(defaultSessionTTL); n > 0 {
					s.logger.Info("swept idle MCP sessions", "count", n)
				}
			}
			if s.pool != nil {
				var hasSession func(string) bool
				if s.sessions != nil {
					hasSession = s.sessions.hasRoot
				}
				if n := s.pool.sweepIdle(defaultPoolTTL, hasSession, s.ws.Root()); n > 0 {
					s.logger.Info("evicted idle workspace pool entries", "count", n)
				}
			}
		case <-retCh:
			s.runRetentionPass(ctx)
		}
	}
}

func (s *Server) runRetentionPass(parent context.Context) {
	if s.store == nil {
		return
	}
	retCtx, cancel := context.WithTimeout(parent, 30*time.Second)
	defer cancel()
	rep, err := s.store.RunRetention(retCtx, store.RetentionOptions{
		SystemLogsMaxAge:    defaultSystemLogsMaxAge,
		AuditEventsMaxAge:   defaultAuditEventsMaxAge,
		ChangeHistoryMaxAge: defaultChangeHistoryMaxAge,
	})
	if err != nil {
		if s.logger != nil {
			s.logger.Warn("SQLite retention pass failed", "err", err)
		}
		return
	}
	if s.logger != nil && (rep.SystemLogsDeleted > 0 || rep.AuditEventsDeleted > 0 || rep.ChangeHistoryDeleted > 0) {
		s.logger.Info("SQLite retention pass completed",
			"system_logs_deleted", rep.SystemLogsDeleted,
			"audit_events_deleted", rep.AuditEventsDeleted,
			"change_history_deleted", rep.ChangeHistoryDeleted,
		)
	}
	if n, serr := s.store.DeleteExpiredUISessions(retCtx, time.Now()); serr != nil {
		if s.logger != nil {
			s.logger.Warn("expired ui_sessions cleanup failed", "err", serr)
		}
	} else if n > 0 && s.logger != nil {
		s.logger.Info("cleaned expired ui_sessions", "count", n)
	}
	if n, oerr := s.store.DeleteExpiredOAuthTokens(retCtx, time.Now()); oerr != nil {
		if s.logger != nil {
			s.logger.Warn("expired oauth tokens cleanup failed", "err", oerr)
		}
	} else if n > 0 && s.logger != nil {
		s.logger.Info("cleaned expired oauth tokens", "count", n)
	}
	if n, merr := s.store.DeleteExpiredMCPSessions(retCtx, time.Now().Add(-defaultSessionTTL)); merr != nil {
		if s.logger != nil {
			s.logger.Warn("expired mcp_sessions cleanup failed", "err", merr)
		}
	} else if n > 0 && s.logger != nil {
		s.logger.Info("cleaned expired mcp_sessions", "count", n)
	}
}

// Tunnel returns the optional Quick Tunnel manager.
func (s *Server) Tunnel() *tunnel.Manager { return s.tunnelMgr }

// StartQuickTunnel starts an ephemeral Cloudflare Quick Tunnel targeting this
// server's loopback listen port. It fails closed while first-run onboarding is
// incomplete (B4) so pairing PINs cannot be exposed to the public internet.
func (s *Server) StartQuickTunnel() (tunnel.Status, error) {
	if s.tunnelMgr == nil {
		return tunnel.Status{State: tunnel.StateStopped}, errors.New("tunnel manager unavailable")
	}
	if s.ui != nil && s.ui.NeedsOnboarding() {
		return s.tunnelMgr.Status(), errors.New("quick tunnel disabled until first-run onboarding is completed")
	}
	addr := s.cfg.Addr
	if s.listener != nil && s.listener.Addr() != nil {
		addr = s.listener.Addr().String()
	}
	return s.tunnelMgr.Start(s.tunnelCtx, addr)
}

// StopQuickTunnel stops the active Quick Tunnel if running.
func (s *Server) StopQuickTunnel() error {
	if s.tunnelMgr == nil {
		return nil
	}
	return s.tunnelMgr.Stop()
}

type serverTunnelAdapter struct {
	srv *Server
}

func (a serverTunnelAdapter) Status() tunnel.Status {
	if a.srv == nil || a.srv.tunnelMgr == nil {
		return tunnel.Status{Available: false, State: tunnel.StateStopped}
	}
	return a.srv.tunnelMgr.Status()
}

func (a serverTunnelAdapter) Start() (tunnel.Status, error) {
	return a.srv.StartQuickTunnel()
}

func (a serverTunnelAdapter) Stop() error {
	return a.srv.StopQuickTunnel()
}

func (a serverTunnelAdapter) DownloadBinary(ctx context.Context) (tunnel.Status, error) {
	if a.srv == nil || a.srv.tunnelMgr == nil {
		return tunnel.Status{Available: false, State: tunnel.StateStopped}, errors.New("tunnel manager unavailable")
	}
	return a.srv.tunnelMgr.DownloadBinary(ctx)
}

func (a serverTunnelAdapter) DeleteBinary() (tunnel.Status, error) {
	if a.srv == nil || a.srv.tunnelMgr == nil {
		return tunnel.Status{Available: false, State: tunnel.StateStopped}, errors.New("tunnel manager unavailable")
	}
	return a.srv.tunnelMgr.DeleteBinary()
}

func (a serverTunnelAdapter) CheckLatest(ctx context.Context) (tunnel.Status, error) {
	if a.srv == nil || a.srv.tunnelMgr == nil {
		return tunnel.Status{Available: false, State: tunnel.StateStopped}, errors.New("tunnel manager unavailable")
	}
	return a.srv.tunnelMgr.CheckLatestRelease(ctx)
}

func (a serverTunnelAdapter) Warnings() []string {
	var warnings []string
	if a.srv == nil {
		return warnings
	}
	if a.srv.ws != nil && a.srv.ws.AllowSensitive() {
		warnings = append(warnings, "AllowSensitive is enabled: sensitive files may be accessible over the public tunnel.")
	}
	if tp := a.srv.cfg.TrustedProxies; len(tp) == 1 && strings.EqualFold(strings.TrimSpace(tp[0]), "none") {
		warnings = append(warnings, `TrustedProxies is set to "none": forwarded headers from cloudflared will not be trusted.`)
	}
	return warnings
}

// Shutdown gracefully stops the server and every background process it owns.
func (s *Server) Shutdown(ctx context.Context) error {
	if s.tunnelMgr != nil {
		_ = s.tunnelMgr.Stop()
	}
	if s.tunnelCancel != nil {
		s.tunnelCancel()
	}
	if s.sweepCancel != nil {
		s.sweepCancel()
	}
	if s.pool != nil {
		s.pool.shutdown(ctx)
	} else if s.procs != nil {
		_ = s.procs.Shutdown(ctx)
	}
	err := s.http.Shutdown(ctx)
	if s.logBuf != nil {
		s.logBuf.Close()
	}
	if s.store != nil {
		config.SetBackend(nil)
		if cerr := s.store.Close(); cerr != nil && err == nil {
			err = cerr
		}
	}
	return err
}

// BaseURL is the HTTP origin the server is reachable at.
func (s *Server) BaseURL() string {
	addr := s.cfg.Addr
	if s.listener != nil {
		addr = s.listener.Addr().String()
	}
	return BaseURLFor(addr)
}

// logOAuthIssuer warns when OAuth is enabled but cannot present a stable
// external identity (local-only derivation from the Host header).
func logOAuthIssuer(logger *slog.Logger, cfg Config) {
	if cfg.PublicURL != "" {
		logger.Info("OAuth enabled", "issuer", cfg.PublicURL)
		return
	}
	logger.Info("OAuth enabled; issuer is derived per request (Host header; X-Forwarded-Proto honored only from trusted proxies)")
	if !isLoopbackAddr(cfg.Addr) {
		logger.Warn("OAuth without -public-url on a non-loopback address; MCP clients need a stable https origin")
	}
}

func isLoopbackAddr(addr string) bool {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		host = addr
	}
	host = strings.ToLower(strings.Trim(host, "[]"))
	// An empty host is a wildcard listen (0.0.0.0 / ::), i.e. reachable
	// from the network, not loopback.
	return host == "localhost" || host == "127.0.0.1" || host == "::1"
}

// BaseURLFor is the HTTP origin for a listen address; a wildcard host
// ("0.0.0.0", "::" or empty) becomes 127.0.0.1.
func BaseURLFor(addr string) string {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return "http://" + addr
	}
	switch host {
	case "", "0.0.0.0", "::", "[::]":
		host = "127.0.0.1"
	}
	return "http://" + net.JoinHostPort(host, port)
}

// IsAddrInUse reports whether err comes from binding a listen address that
// another process (often the background service) already uses.
func IsAddrInUse(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, syscall.EADDRINUSE) {
		return true
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "address already in use") ||
		strings.Contains(msg, "only one usage of each socket address")
}

// MCPURL is the Streamable HTTP endpoint for MCP clients.
func (s *Server) MCPURL() string { return s.BaseURL() + "/mcp" }

// UIURL is the browser editor URL.
func (s *Server) UIURL() string { return s.BaseURL() + "/" }

// Token returns the active auth token.
func (s *Server) Token() string { return s.token }

// TokenGenerated reports whether the token was generated automatically.
func (s *Server) TokenGenerated() bool { return s.generated }

// Root returns the absolute workspace root.
func (s *Server) Root() string { return s.ws.Root() }

// Processes returns a snapshot of background processes, or nil when the run
// feature is disabled.
func (s *Server) Processes() []procman.Info {
	if s.procs == nil {
		return nil
	}
	return s.procs.List()
}

// StopAllProcesses stops every running background process.
func (s *Server) StopAllProcesses(ctx context.Context) []procman.Info {
	if s.procs == nil {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	return s.procs.StopAll(ctx, 5*time.Second)
}

// Addr returns the actual listen address (useful when cfg.Addr used port 0).
func (s *Server) Addr() string {
	if s.listener != nil {
		return s.listener.Addr().String()
	}
	return s.cfg.Addr
}

// statusRecorder captures only the response status code for logging.
type statusRecorder struct {
	http.ResponseWriter
	status int
	size   int
}

func (r *statusRecorder) WriteHeader(code int) {
	r.status = code
	r.ResponseWriter.WriteHeader(code)
}

func (r *statusRecorder) Write(b []byte) (int, error) {
	if r.status == 0 {
		r.status = http.StatusOK
	}
	n, err := r.ResponseWriter.Write(b)
	r.size += n
	return n, err
}

func (r *statusRecorder) Flush() {
	// The streaming endpoint (SSE) needs Flush to pass through, otherwise the
	// client never receives events.
	if f, ok := r.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

// securityHeaders sets browser hardening headers on every response, including
// /login, the OAuth consent page, and /mcp. The CSP allows only same-origin
// scripts and styles; like all pages here, login and consent load no inline
// scripts or styles.
func securityHeaders(next http.Handler) http.Handler {
	const csp = "default-src 'self'; script-src 'self'; style-src 'self'; img-src 'self' data: https://img.shields.io; connect-src 'self'; frame-ancestors 'none'; base-uri 'self'; form-action 'self'"
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Frame-Options", "DENY")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Content-Security-Policy", csp)
		h.Set("Cross-Origin-Opener-Policy", "same-origin")
		next.ServeHTTP(w, r)
	})
}

func clientIPFromRequest(r *http.Request, isTrusted func(net.IP) bool) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	if ip := net.ParseIP(strings.TrimSpace(host)); ip != nil && isTrusted != nil && isTrusted(ip) {
		if cf := strings.TrimSpace(r.Header.Get("CF-Connecting-IP")); cf != "" {
			return cf
		}
		if xff := strings.TrimSpace(r.Header.Get("X-Forwarded-For")); xff != "" {
			if first, _, ok := strings.Cut(xff, ","); ok {
				return strings.TrimSpace(first)
			}
			return xff
		}
	}
	return host
}

func logRequests(logger *slog.Logger, isTrusted func(net.IP) bool, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		sr := &statusRecorder{ResponseWriter: w, status: http.StatusOK}
		ip := clientIPFromRequest(r, isTrusted)
		ua := r.UserAgent()
		next.ServeHTTP(sr, r)
		if skipRequestLog(r.URL.Path, sr.status) {
			return
		}
		logger.Info("http",
			"method", r.Method,
			"path", r.URL.Path,
			"ip", ip,
			"remote", r.RemoteAddr,
			"ua", ua,
			"status", sr.status,
			"bytes", sr.size,
			"duration", time.Since(start).Round(time.Millisecond),
		)
	})
}

func skipRequestLog(path string, status int) bool {
	if status >= http.StatusBadRequest {
		return false
	}
	return strings.HasPrefix(path, "/static/") ||
		path == "/manifest.webmanifest" ||
		path == "/sw.js" ||
		path == "/icon-192.png" ||
		path == "/icon-512.png" ||
		path == "/apple-touch-icon.png" ||
		path == "/api/logs" ||
		path == "/api/logs/stream"
}

// newClientTokenSyncer creates a closure that reloads persisted client tokens
// and adminPasswordHash into authn.
func newClientTokenSyncer(authn *auth.Authenticator, adminHash string, load func() (config.Config, error)) func() {
	var lastSyncMu sync.Mutex
	var lastSyncedTokens []config.ClientToken
	var lastSyncedAdminHash string
	var lastSyncedValid bool
	return func() {
		// Hold lastSyncMu across load, diff, cache update, and apply so
		// concurrent syncs cannot apply stale reads out of order.
		lastSyncMu.Lock()
		defer lastSyncMu.Unlock()

		persisted, err := load()
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				// Only clear per-client machine tokens when config.json is absent;
				// keep adminPasswordHash fail-closed so a temporarily missing config
				// never downgrades Web UI login to no-password mode.
				unchanged := lastSyncedValid && len(lastSyncedTokens) == 0
				if !unchanged {
					lastSyncedTokens = nil
					lastSyncedValid = true
					authn.SetClientTokens(nil)
				}
			}
			return
		}
		newHash := strings.TrimSpace(persisted.AdminPasswordHash)
		tokensSame := lastSyncedValid && len(lastSyncedTokens) == len(persisted.ClientTokens)
		if tokensSame {
			for i, ct := range persisted.ClientTokens {
				if ct != lastSyncedTokens[i] {
					tokensSame = false
					break
				}
			}
		}
		hashSame := lastSyncedValid && newHash == lastSyncedAdminHash
		if tokensSame && hashSame {
			return
		}
		lastSyncedTokens = append([]config.ClientToken(nil), persisted.ClientTokens...)
		lastSyncedAdminHash = newHash
		lastSyncedValid = true
		if !tokensSame {
			tokens := make([]auth.ClientToken, 0, len(persisted.ClientTokens))
			for _, ct := range persisted.ClientTokens {
				tokens = append(tokens, auth.ClientToken{Label: ct.Label, Token: ct.Token})
			}
			authn.SetClientTokens(tokens)
		}
		if !hashSame && (newHash != "" || adminHash == "") {
			authn.SetAdminPasswordHash(newHash)
		}
	}
}

// NewToken returns a fresh random auth token, the same kind New generates
// when Config.Token is empty.
func NewToken() (string, error) { return randomToken() }

func randomToken() (string, error) {
	buf := make([]byte, 24)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return hex.EncodeToString(buf), nil
}
