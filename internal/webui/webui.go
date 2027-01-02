// Package webui serves the embedded editor UI and its small REST API.
package webui

import (
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"ngodingmcp/internal/audit"
	"ngodingmcp/internal/auth"
	"ngodingmcp/internal/handoff"
	"ngodingmcp/internal/logbuf"
	"ngodingmcp/internal/oauth"
	"ngodingmcp/internal/procman"
	"ngodingmcp/internal/runner"
	"ngodingmcp/internal/store"
	"ngodingmcp/internal/updater"
	"ngodingmcp/internal/workspace"
)

// UI bundles the handlers for the browser interface.
type UI struct {
	ws            *workspace.Workspace
	auth          *auth.Authenticator
	version       string
	procs         *procman.Manager
	procsResolver func() *procman.Manager
	runner        *runner.Runner
	audit         *audit.Logger
	handoff       *handoff.Store
	logBuf        *logbuf.Buffer
	store         *store.Store
	// workspaces drives the workspace selector; nil hides it.
	workspaces Workspaces
	// wsResolver maps per-tab X-Workspace / ?ws= names to pooled workspaces.
	wsResolver WorkspaceResolver
	// restarter schedules a systemd self-restart when set.
	restarter func() (string, error)
	// updater checks GitHub Releases and performs atomic binary replacement.
	updater *updater.Manager
	// tunnel manages the optional ephemeral Cloudflare Quick Tunnel.
	tunnel TunnelController

	runTierLocked          bool
	runOverriddenAllowlist bool
	trustedProxies         []*net.IPNet
	trustedMu              sync.RWMutex
	onAllowSensitive       func(bool)
	onLockScripts          func(bool)
	onTrustedProxies       func([]string)
	onPublicURL            func(string)
	onClientTokens         func()
	envFile                string
	bootstrapMu            sync.Mutex
	bootstrapToken         string
	bootstrapExpiry        time.Time
	pairFailures           int
	pairLockUntil          time.Time
	pairPIN                string
	pairPINExpiry          time.Time

	// uploadMax caps each uploaded file; logger receives upload activity.
	uploadMax int64
	logger    *slog.Logger

	loginMu       sync.Mutex
	loginFailures map[string]*loginAttempts

	yoloMu        sync.Mutex
	yoloWasActive bool
	yoloTimer     *time.Timer
}

// New returns a UI backed by ws.
func New(ws *workspace.Workspace, a *auth.Authenticator, version string) *UI {
	return &UI{ws: ws, auth: a, version: version, loginFailures: map[string]*loginAttempts{}}
}

// SetRunner attaches the command runner used by the YOLO mode endpoints.
func (u *UI) SetRunner(r *runner.Runner) { u.runner = r }

// SetAudit attaches the audit logger used for YOLO lifecycle events.
func (u *UI) SetAudit(a *audit.Logger) { u.audit = a }

// SetHandoff attaches the cross-client handoff store used by GET/DELETE /api/handoff.
func (u *UI) SetHandoff(h *handoff.Store) { u.handoff = h }

// SetProcesses attaches the background process manager. When set, the UI gains
// a process panel and its REST endpoints.
func (u *UI) SetProcesses(p *procman.Manager) { u.procs = p }

// SetProcessesResolver sets a callback that dynamically resolves the active
// process manager for the Web UI's current workspace (e.g. from a multi-client
// workspace pool). When it returns nil, the UI falls back to u.procs.
func (u *UI) SetProcessesResolver(fn func() *procman.Manager) { u.procsResolver = fn }

func (u *UI) activeProcs() *procman.Manager {
	if u.procsResolver != nil {
		if p := u.procsResolver(); p != nil {
			return p
		}
	}
	return u.procs
}

// SetLogBuffer attaches the in-memory log buffer used by GET /api/logs and
// GET /api/logs/stream.
func (u *UI) SetLogBuffer(b *logbuf.Buffer) { u.logBuf = b }

// SetStore attaches the SQLite store used by GET /api/db/audit and GET /api/db/backup.
func (u *UI) SetStore(s *store.Store) { u.store = s }

// SetRestarter attaches the callback used by POST /api/restart.
func (u *UI) SetRestarter(fn func() (string, error)) { u.restarter = fn }

// SetTunnel attaches the optional Cloudflare Quick Tunnel controller.
func (u *UI) SetTunnel(t TunnelController) { u.tunnel = t }

// SetRunLockStatus records whether the command tier is locked by flag/env or
// overridden by a legacy --run-allow / --run-allow-exact allowlist.
func (u *UI) SetRunLockStatus(tierLocked, overriddenByAllowlist bool) {
	u.runTierLocked = tierLocked
	u.runOverriddenAllowlist = overriddenByAllowlist
}

// SetTrustedProxies configures the CIDRs/IPs allowed to set X-Forwarded-Proto.
func (u *UI) SetTrustedProxies(list []string) error {
	nets, err := oauth.ParseTrustedProxies(list)
	if err != nil {
		return err
	}
	u.trustedMu.Lock()
	u.trustedProxies = nets
	u.trustedMu.Unlock()
	return nil
}

// SetOnTrustedProxies registers a callback invoked whenever trustedProxies is
// updated in Settings, so auth throttling and OAuth issuer derivation update
// without a restart.
func (u *UI) SetOnTrustedProxies(fn func([]string)) {
	u.onTrustedProxies = fn
}

// SetOnPublicURL registers a callback invoked whenever publicUrl is updated in
// Settings, so OAuth issuer derivation updates live without a restart.
func (u *UI) SetOnPublicURL(fn func(string)) {
	u.onPublicURL = fn
}

// SetOnClientTokens registers a callback invoked whenever clientTokens is
// updated in Settings, so auth state updates immediately rather than lazily
// on the next auth-sensitive request.
func (u *UI) SetOnClientTokens(fn func()) {
	u.onClientTokens = fn
}

// SetOnAllowSensitive registers a callback invoked whenever allowSensitive is
// toggled live in Settings, so pooled workspaces stay in sync.
func (u *UI) SetOnAllowSensitive(fn func(bool)) {
	u.onAllowSensitive = fn
}

// SetOnLockScripts registers a callback invoked whenever lockScripts is
// toggled live in Settings, so pooled workspaces stay in sync.
func (u *UI) SetOnLockScripts(fn func(bool)) {
	u.onLockScripts = fn
}

func (u *UI) peerTrusted(r *http.Request) bool {
	u.trustedMu.RLock()
	trusted := u.trustedProxies
	u.trustedMu.RUnlock()
	if len(trusted) == 0 {
		return false
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	ip := net.ParseIP(strings.Trim(host, "[]"))
	if ip == nil {
		return false
	}
	for _, network := range trusted {
		if network.Contains(ip) {
			return true
		}
	}
	return false
}

// Index serves the main editor page.
func (u *UI) Index(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/" {
		http.NotFound(w, r)
		return
	}
	if u.NeedsOnboarding() {
		http.Redirect(w, r, "/onboarding", http.StatusSeeOther)
		return
	}
	u.serveFile(w, "index.html")
}

// API returns the REST handler mounted at /api/. Every endpoint except the
// workspace selector holds the workspace while it runs, so a switch never
// happens in the middle of a file request.
func (u *UI) API() http.Handler {
	top := http.NewServeMux()
	u.addWorkspaceRoutes(top)
	u.addSettingsRoutes(top)
	u.addLogsRoutes(top)
	changesMux := http.NewServeMux()
	u.addChangesRoutes(changesMux)
	u.addGitRoutes(changesMux)
	u.addHandoffRoutes(changesMux)
	top.Handle("/changes", u.withResolvedWorkspace(changesMux))
	top.Handle("/changes/", u.withResolvedWorkspace(changesMux))
	top.Handle("/git/", u.withResolvedWorkspace(changesMux))
	top.Handle("/handoff", u.withResolvedWorkspace(changesMux))
	top.Handle("GET /events", u.withResolvedWorkspace(http.HandlerFunc(u.handleEvents)))
	top.Handle("/", u.withResolvedWorkspace(u.holdWorkspace(u.filesAPI())))
	return authorizeAPI(top)
}

// apiScope returns the minimum auth.Scope required for a REST API request.
// It is fail-closed: unknown mutating routes require auth.ScopeWrite, and
// administrative routes require auth.ScopeAdmin.
func apiScope(r *http.Request) auth.Scope {
	p := r.URL.Path
	switch {
	case strings.HasPrefix(p, "/settings"), strings.HasPrefix(p, "/config"), strings.HasPrefix(p, "/update"), strings.HasPrefix(p, "/tunnel"), strings.HasPrefix(p, "/db/"), p == "/db", p == "/restart", p == "/workspaces/browse", strings.HasPrefix(p, "/logs"):
		return auth.ScopeAdmin
	case r.Method == http.MethodGet || r.Method == http.MethodHead:
		return auth.ScopeRead
	case strings.HasPrefix(p, "/processes"), strings.HasPrefix(p, "/yolo"), strings.HasPrefix(p, "/workspaces"), r.Method == http.MethodDelete && p == "/changes":
		return auth.ScopeAdmin
	default:
		return auth.ScopeWrite
	}
}

// authorizeAPI enforces Principal method and scope checks on /api/* when a
// Principal has been attached to the request context by auth middleware.
// Client tokens are restricted to machine endpoints (/mcp) and rejected here.
// Production mounts /api/ behind authn.API (fail-closed) in internal/app/app.go;
// direct unit tests may call ui.API() without a Principal.
func authorizeAPI(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p, ok := auth.PrincipalFrom(r.Context())
		if !ok {
			next.ServeHTTP(w, r)
			return
		}
		if p.Method == "client_token" {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "forbidden: client tokens are not allowed on /api"})
			return
		}
		needed := apiScope(r)
		if !p.Has(needed) {
			writeJSON(w, http.StatusForbidden, map[string]string{
				"error":    "insufficient_scope",
				"required": string(needed),
			})
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (u *UI) addSettingsRoutes(mux *http.ServeMux) {
	// Settings only reads/writes config.json (and flips the sensitive
	// guard on the live workspace); it never touches workspace files, so
	// it must NOT be mounted under holdWorkspace — a request that holds
	// the workspace gate and then asks for a write lock deadlocks.
	mux.HandleFunc("GET /settings", u.handleGetSettings)
	mux.HandleFunc("PUT /settings", u.handlePutSettings)
	mux.HandleFunc("POST /settings/password", u.handleChangePassword)
	mux.HandleFunc("POST /settings/reveal-client-token", u.handleRevealClientToken)
	mux.HandleFunc("GET /yolo", u.handleGetYolo)
	mux.HandleFunc("POST /yolo/enable", u.handleEnableYolo)
	mux.HandleFunc("POST /yolo/disable", u.handleDisableYolo)
	mux.HandleFunc("POST /restart", u.handleRestart)
	u.addConfigBundleRoutes(mux)
	u.addUpdateRoutes(mux)
	u.addStoreRoutes(mux)
	u.addTunnelRoutes(mux)
}

func (u *UI) handleRestart(w http.ResponseWriter, r *http.Request) {
	if u.restarter == nil {
		writeJSON(w, http.StatusNotImplemented, map[string]string{"error": "self restart is not configured"})
		return
	}
	msg, err := u.restarter()
	if err != nil {
		writeJSON(w, http.StatusConflict, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]string{"message": msg})
}

func (u *UI) filesAPI() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /info", u.handleInfo)
	mux.HandleFunc("GET /tree", u.handleTree)
	mux.HandleFunc("GET /file", u.handleGetFile)
	mux.HandleFunc("GET /raw", u.handleGetRawFile)
	mux.HandleFunc("PUT /file", u.handlePutFile)
	mux.HandleFunc("DELETE /file", u.handleDelete)
	mux.HandleFunc("POST /mkdir", u.handleMkdir)
	mux.HandleFunc("POST /rename", u.handleRename)
	mux.HandleFunc("POST /copy", u.handleCopy)
	mux.HandleFunc("GET /search", u.handleSearch)
	mux.HandleFunc("GET /stats", u.handleStats)
	mux.HandleFunc("POST /search-replace", u.handleSearchReplace)
	mux.HandleFunc("POST /upload", u.handleUpload)
	if u.procs != nil || u.procsResolver != nil || u.wsResolver != nil {
		mux.HandleFunc("GET /processes", u.handleProcesses)
		mux.HandleFunc("GET /processes/{name}/logs", u.handleProcessLogs)
		mux.HandleFunc("POST /processes/{name}/stop", u.handleStopProcess)
		mux.HandleFunc("POST /processes/{name}/restart", u.handleRestartProcess)
		mux.HandleFunc("DELETE /processes/{name}", u.handleRemoveProcess)
		mux.HandleFunc("POST /processes/clear-exited", u.handleClearExitedProcesses)
		mux.HandleFunc("POST /processes/stop-all", u.handleStopAllProcesses)
	}
	return mux
}

// maxLogTail caps how many lines one logs request returns.
const maxLogTail = 2000

func queryInt(s string, def int) (int, error) {
	if s == "" {
		return def, nil
	}
	return strconv.Atoi(s)
}

var errWrongContentType = errStr("Content-Type must be application/json")

// jsonContentType reports whether the request carries a JSON content type
// (application/json, any parameters).
func jsonContentType(r *http.Request) bool {
	ct := r.Header.Get("Content-Type")
	// strip parameters
	if i := strings.IndexByte(ct, ';'); i != -1 {
		ct = ct[:i]
	}
	return strings.EqualFold(strings.TrimSpace(ct), "application/json")
}

func decodeJSON(r *http.Request, v any) error {
	defer r.Body.Close()
	if !jsonContentType(r) {
		return errWrongContentType
	}
	dec := json.NewDecoder(io.LimitReader(r.Body, 16<<20))
	if err := dec.Decode(v); err != nil {
		return errors.New("invalid JSON body: " + err.Error())
	}
	return nil
}

// decodeOptionalJSON is decodeJSON for endpoints whose body may be omitted.
func decodeOptionalJSON(r *http.Request, v any) error {
	defer r.Body.Close()
	if !jsonContentType(r) && r.ContentLength != 0 {
		var buf [1]byte
		n, err := r.Body.Read(buf[:])
		if n == 0 && (err == nil || errors.Is(err, io.EOF)) {
			return nil
		}
		return errWrongContentType
	}
	dec := json.NewDecoder(io.LimitReader(r.Body, 16<<20))
	if err := dec.Decode(v); err != nil && !errors.Is(err, io.EOF) {
		return errors.New("invalid JSON body: " + err.Error())
	}
	return nil
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, err error) {
	writeJSON(w, errStatus(err), map[string]string{"error": err.Error()})
}

// errStatus maps workspace and process errors to HTTP status codes.
func errStatus(err error) int {
	status := http.StatusBadRequest
	switch {
	case errors.Is(err, errWrongContentType):
		status = http.StatusUnsupportedMediaType
	case errors.Is(err, workspace.ErrOutsideRoot), errors.Is(err, workspace.ErrSensitive):
		status = http.StatusForbidden
	case errors.Is(err, workspace.ErrExists), errors.Is(err, workspace.ErrRenameExists):
		status = http.StatusConflict
	case errors.Is(err, workspace.ErrStreamTooLarge):
		status = http.StatusRequestEntityTooLarge
	case errors.Is(err, os.ErrNotExist):
		status = http.StatusNotFound
	case errors.Is(err, workspace.ErrIsDir), errors.Is(err, workspace.ErrNotDir):
		status = http.StatusBadRequest
	case errors.Is(err, procman.ErrNotFound):
		status = http.StatusNotFound
	case errors.Is(err, procman.ErrExists), errors.Is(err, procman.ErrTooMany), errors.Is(err, procman.ErrClosed), errors.Is(err, procman.ErrProcessRunning):
		status = http.StatusConflict
	}
	return status
}
