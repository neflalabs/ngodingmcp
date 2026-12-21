// Package webui serves the embedded editor UI and its small REST API.
package webui

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"embed"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"ngodingmcp/internal/auth"
	"ngodingmcp/internal/buildinfo"
	"ngodingmcp/internal/logbuf"
	"ngodingmcp/internal/oauth"
	"ngodingmcp/internal/procman"
	"ngodingmcp/internal/workspace"
	"os"
	"path"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

//go:embed web/*
var webFS embed.FS

const cookieMaxAge = 7 * 24 * 60 * 60 // seconds

// UI bundles the handlers for the browser interface.
type UI struct {
	ws            *workspace.Workspace
	auth          *auth.Authenticator
	version       string
	procs         *procman.Manager
	procsResolver func() *procman.Manager
	logBuf        *logbuf.Buffer
	// workspaces drives the workspace selector; nil hides it.
	workspaces Workspaces
	// wsResolver maps per-tab X-Workspace / ?ws= names to pooled workspaces.
	wsResolver WorkspaceResolver
	// restarter schedules a systemd self-restart when set.
	restarter func() (string, error)

	runTierLocked          bool
	runOverriddenAllowlist bool
	trustedProxies         []*net.IPNet
	onAllowSensitive       func(bool)

	// uploadMax caps each uploaded file; logger receives upload activity.
	uploadMax int64
	logger    *slog.Logger

	loginMu       sync.Mutex
	loginFailures map[string]*loginAttempts
}

// loginAttempts tracks consecutive failed logins from one IP for throttling.
type loginAttempts struct {
	failures int
	window   time.Time // when the current penalty window expires
}

const (
	loginMaxFailures = 5
	loginWindow      = time.Minute
)

// New returns a UI backed by ws.
func New(ws *workspace.Workspace, a *auth.Authenticator, version string) *UI {
	return &UI{ws: ws, auth: a, version: version, loginFailures: map[string]*loginAttempts{}}
}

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

// SetRestarter attaches the callback used by POST /api/restart.
func (u *UI) SetRestarter(fn func() (string, error)) { u.restarter = fn }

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
	u.trustedProxies = nets
	return nil
}

// SetOnAllowSensitive registers a callback invoked whenever allowSensitive is
// toggled live in Settings, so pooled workspaces stay in sync.
func (u *UI) SetOnAllowSensitive(fn func(bool)) {
	u.onAllowSensitive = fn
}

func (u *UI) peerTrusted(r *http.Request) bool {
	if len(u.trustedProxies) == 0 {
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
	for _, network := range u.trustedProxies {
		if network.Contains(ip) {
			return true
		}
	}
	return false
}

type cachedAsset struct {
	body        []byte
	gzipBody    []byte
	etag        string
	contentType string
}

type staticAssetMeta struct {
	sub     fs.FS
	version string
	etags   map[string]string
	assets  map[string]cachedAsset
}

var (
	staticMetaOnce sync.Once
	staticMeta     staticAssetMeta
)

func gzipBytes(src []byte) []byte {
	if len(src) < 256 {
		return nil
	}
	var buf bytes.Buffer
	gw, err := gzip.NewWriterLevel(&buf, gzip.DefaultCompression)
	if err != nil {
		return nil
	}
	if _, err := gw.Write(src); err != nil {
		return nil
	}
	if err := gw.Close(); err != nil {
		return nil
	}
	if buf.Len() >= len(src) {
		return nil
	}
	return buf.Bytes()
}

func getStaticMeta() staticAssetMeta {
	staticMetaOnce.Do(func() {
		sub, err := fs.Sub(webFS, "web")
		if err != nil {
			panic(err)
		}
		var names []string
		_ = fs.WalkDir(sub, ".", func(p string, d fs.DirEntry, err error) error {
			if err == nil && !d.IsDir() {
				names = append(names, p)
			}
			return nil
		})
		sort.Strings(names)

		etags := make(map[string]string, len(names))
		rawAssets := make(map[string][]byte)
		var cssBundle bytes.Buffer
		var hljsCore []byte
		var hljsLangs [][]byte
		overall := sha256.New()
		for _, name := range names {
			data, err := fs.ReadFile(sub, name)
			if err != nil {
				continue
			}
			sum := sha256.Sum256(data)
			etags[name] = `"` + hex.EncodeToString(sum[:8]) + `"`
			switch {
			case strings.HasPrefix(name, "css/") && strings.HasSuffix(name, ".css"):
				if cssBundle.Len() > 0 {
					cssBundle.WriteByte('\n')
				}
				cssBundle.Write(data)
			case name == "vendor/hljs/highlight.min.js":
				hljsCore = data
				rawAssets[name] = data
			case strings.HasPrefix(name, "vendor/hljs/languages/") && strings.HasSuffix(name, ".js"):
				hljsLangs = append(hljsLangs, data)
				rawAssets[name] = data
			case strings.HasSuffix(name, ".js") || strings.HasSuffix(name, ".css"):
				rawAssets[name] = data
			}
			_, _ = overall.Write([]byte(name))
			_, _ = overall.Write([]byte{0})
			_, _ = overall.Write(sum[:])
		}
		if cssBundle.Len() > 0 {
			bundled := cssBundle.Bytes()
			sum := sha256.Sum256(bundled)
			etags["style.css"] = `"` + hex.EncodeToString(sum[:8]) + `"`
			rawAssets["style.css"] = bundled
		}
		if len(hljsCore) > 0 {
			var hljsBundle bytes.Buffer
			hljsBundle.Write(hljsCore)
			for _, lang := range hljsLangs {
				hljsBundle.WriteString(";\n")
				hljsBundle.Write(lang)
			}
			bundled := hljsBundle.Bytes()
			sum := sha256.Sum256(bundled)
			etags["hljs.bundle.js"] = `"` + hex.EncodeToString(sum[:8]) + `"`
			rawAssets["hljs.bundle.js"] = bundled
		}
		version := hex.EncodeToString(overall.Sum(nil)[:4])
		assets := make(map[string]cachedAsset, len(rawAssets))
		for name, data := range rawAssets {
			body := data
			ct := "text/css; charset=utf-8"
			if strings.HasSuffix(name, ".js") {
				if name != "hljs.bundle.js" && !strings.HasPrefix(name, "vendor/") {
					body = versionImports(data, version)
				}
				ct = "text/javascript; charset=utf-8"
			}
			sum := sha256.Sum256(body)
			assets[name] = cachedAsset{
				body:        body,
				gzipBody:    gzipBytes(body),
				etag:        `"` + hex.EncodeToString(sum[:8]) + `"`,
				contentType: ct,
			}
		}
		if swRaw, ok := rawAssets["sw.js"]; ok {
			swBody := bytes.Replace(swRaw, []byte("ngodingmcp-static-v1"), []byte("ngodingmcp-static-"+version), 1)
			sum := sha256.Sum256(swBody)
			assets["sw.js"] = cachedAsset{
				body:        swBody,
				etag:        `"` + hex.EncodeToString(sum[:8]) + `"`,
				contentType: "application/javascript; charset=utf-8",
			}
		}
		staticMeta = staticAssetMeta{
			sub:     sub,
			version: version,
			etags:   etags,
			assets:  assets,
		}
	})
	return staticMeta
}

// jsImportRE menangkap specifier relatif pada `from "./x.js"` / `import "./x.js"`.
var jsImportRE = regexp.MustCompile(`((?:from|import)\s+["'])\./([^"']+\.js)(["'])`)

// versionImports menambahkan ?v= ke semua import modul lokal. Tanpa ini browser
// bisa memakai modul lama dari cache meski index.html sudah baru.
func versionImports(src []byte, v string) []byte {
	return jsImportRE.ReplaceAll(src, []byte("${1}./${2}?v="+v+"${3}"))
}

// Static serves embedded CSS/JS under /static/ with content-hash ETags and
// revalidation so rebuilt binaries never mix stale styles with fresh HTML.
func (u *UI) Static() http.Handler {
	meta := getStaticMeta()
	fileServer := http.FileServer(http.FS(meta.sub))
	return http.StripPrefix("/static/", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		name := strings.TrimPrefix(path.Clean("/"+r.URL.Path), "/")
		if asset, ok := meta.assets[name]; ok {
			w.Header().Set("ETag", asset.etag)
			w.Header().Set("Content-Type", asset.contentType)
			w.Header().Set("Cache-Control", "no-cache")
			if len(asset.gzipBody) > 0 {
				w.Header().Add("Vary", "Accept-Encoding")
				if strings.Contains(r.Header.Get("Accept-Encoding"), "gzip") && r.Header.Get("Range") == "" {
					w.Header().Set("Content-Encoding", "gzip")
					http.ServeContent(w, r, name, time.Time{}, bytes.NewReader(asset.gzipBody))
					return
				}
			}
			http.ServeContent(w, r, name, time.Time{}, bytes.NewReader(asset.body))
			return
		}
		if tag, ok := meta.etags[name]; ok {
			w.Header().Set("ETag", tag)
		}
		w.Header().Set("Cache-Control", "no-cache")
		fileServer.ServeHTTP(w, r)
	}))
}

var pwaAssets = map[string]struct {
	file        string
	contentType string
	swAllowed   bool
}{
	"/manifest.webmanifest": {file: "manifest.webmanifest", contentType: "application/manifest+json; charset=utf-8"},
	"/sw.js":                {file: "sw.js", contentType: "text/javascript; charset=utf-8", swAllowed: true},
	"/icon-192.png":         {file: "icon-192.png", contentType: "image/png"},
	"/icon-512.png":         {file: "icon-512.png", contentType: "image/png"},
	"/apple-touch-icon.png": {file: "apple-touch-icon.png", contentType: "image/png"},
}

// PWAAsset serves root-level PWA files (manifest, service worker, and PNG icons)
// directly from the embedded web filesystem without requiring login.
func (u *UI) PWAAsset(w http.ResponseWriter, r *http.Request) {
	spec, ok := pwaAssets[r.URL.Path]
	if !ok {
		http.NotFound(w, r)
		return
	}
	meta := getStaticMeta()
	var data []byte
	var etag string
	if spec.file == "sw.js" {
		if a, ok := meta.assets["sw.js"]; ok {
			data = a.body
			etag = a.etag
		}
	}
	if data == nil {
		var err error
		data, err = fs.ReadFile(meta.sub, spec.file)
		if err != nil {
			http.NotFound(w, r)
			return
		}
		etag = meta.etags[spec.file]
	}
	if etag != "" {
		w.Header().Set("ETag", etag)
	}
	w.Header().Set("Content-Type", spec.contentType)
	w.Header().Set("Cache-Control", "no-cache")
	if spec.swAllowed {
		w.Header().Set("Service-Worker-Allowed", "/")
	}
	http.ServeContent(w, r, spec.file, time.Time{}, bytes.NewReader(data))
}

// RegisterPWARoutes mounts the root-level PWA endpoints on mux.
func (u *UI) RegisterPWARoutes(mux *http.ServeMux) {
	for route := range pwaAssets {
		mux.HandleFunc("GET "+route, u.PWAAsset)
	}
}

// Index serves the main editor page.
func (u *UI) Index(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/" {
		http.NotFound(w, r)
		return
	}
	u.serveFile(w, "index.html")
}

// LoginPage serves the login form.
func (u *UI) LoginPage(w http.ResponseWriter, r *http.Request) {
	if u.auth.Check(r) {
		http.Redirect(w, r, "/", http.StatusSeeOther)
		return
	}
	u.serveFile(w, "login.html")
}

// throttleKey normalizes a client IP into a rate-limit bucket key:
// IPv6 addresses are grouped by /64 prefix to prevent rotation bypass, while
// IPv4 addresses keep their exact address.
func throttleKey(ip string) string {
	parsed := net.ParseIP(strings.TrimSpace(ip))
	if parsed == nil {
		return ip
	}
	if v4 := parsed.To4(); v4 != nil {
		return v4.String()
	}
	v6 := parsed.To16()
	if v6 == nil {
		return ip
	}
	var prefix [8]byte
	copy(prefix[:], v6[:8])
	return "v6/64:" + fmt.Sprintf("%016x", binary.BigEndian.Uint64(prefix[:]))
}

// loginThrottled reports whether key is currently in a penalty window for
// repeated failed logins.
func (u *UI) loginThrottled(key string) bool {
	u.loginMu.Lock()
	defer u.loginMu.Unlock()
	now := time.Now()
	u.pruneLoginFailuresLocked(now)
	v, ok := u.loginFailures[key]
	return ok && now.Before(v.window) && v.failures >= loginMaxFailures
}

func (u *UI) pruneLoginFailuresLocked(now time.Time) {
	for k, v := range u.loginFailures {
		if now.After(v.window) {
			delete(u.loginFailures, k)
		}
	}
}

// recordFailedLogin atomically checks if key is throttled under loginMu and,
// if not, increments its failure counter. Returns true if the request was
// already throttled before recording.
func (u *UI) recordFailedLogin(key string) (throttled bool) {
	u.loginMu.Lock()
	defer u.loginMu.Unlock()
	now := time.Now()
	u.pruneLoginFailuresLocked(now)
	v, ok := u.loginFailures[key]
	if ok && now.Before(v.window) && v.failures >= loginMaxFailures {
		return true
	}
	if !ok || now.After(v.window) {
		v = &loginAttempts{window: now.Add(loginWindow)}
		u.loginFailures[key] = v
	}
	v.failures++
	// Cap the map so it cannot grow without bound under spoofed IPs.
	if len(u.loginFailures) > 4096 {
		u.loginFailures = map[string]*loginAttempts{key: v}
	}
	return false
}

func (u *UI) clearLoginFailures(key string) {
	u.loginMu.Lock()
	defer u.loginMu.Unlock()
	delete(u.loginFailures, key)
}

// clientIP returns the apparent client IP, honoring nothing beyond the
// direct peer (proxy headers are not trusted for throttling).
func clientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

// LoginSubmit validates the submitted token and sets the session cookie.
func (u *UI) LoginSubmit(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}
	key := throttleKey(clientIP(r))
	token := strings.TrimSpace(r.PostFormValue("token"))
	if u.auth.Validate(token) {
		u.clearLoginFailures(key)
	} else {
		if u.loginThrottled(key) {
			http.Error(w, "too many failed logins; try again in a minute", http.StatusTooManyRequests)
			return
		}
		if u.recordFailedLogin(key) {
			http.Error(w, "too many failed logins; try again in a minute", http.StatusTooManyRequests)
			return
		}
		http.Redirect(w, r, "/login?error=1", http.StatusSeeOther)
		return
	}
	secure := r.TLS != nil || (strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https") && u.peerTrusted(r))
	remember := r.PostFormValue("remember") == "1" || strings.EqualFold(r.PostFormValue("remember"), "on")
	sessionID, err := u.auth.StartSessionWithRemember(remember)
	if err != nil {
		http.Error(w, "could not start session", http.StatusInternalServerError)
		return
	}
	maxAge := 0
	if remember {
		maxAge = cookieMaxAge
	}
	http.SetCookie(w, &http.Cookie{
		Name:     u.auth.CookieName(),
		Value:    sessionID,
		Path:     "/",
		MaxAge:   maxAge,
		HttpOnly: true,
		Secure:   secure,
		// Lax, not Strict: the OAuth consent page is reached through a
		// cross-site top-level navigation from the MCP client. Strict
		// withholds the cookie on that GET, so a signed-in user would be
		// shown the token form. Lax still withholds it from cross-site
		// state-changing requests (POST), which the consent handler
		// additionally guards with a CSRF token.
		SameSite: http.SameSiteLaxMode,
	})
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

// Logout revokes the UI session server-side and clears the cookie.
func (u *UI) Logout(w http.ResponseWriter, r *http.Request) {
	u.auth.EndSession(r)
	http.SetCookie(w, &http.Cookie{
		Name:     u.auth.CookieName(),
		Value:    "",
		Path:     "/",
		MaxAge:   -1,
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
	})
	http.Redirect(w, r, "/login", http.StatusSeeOther)
}

func (u *UI) serveFile(w http.ResponseWriter, name string) {
	data, err := webFS.ReadFile("web/" + name)
	if err != nil {
		http.Error(w, "not found", http.StatusNotFound)
		return
	}
	v := getStaticMeta().version
	page := string(data)
	for _, asset := range []string{"/static/style.css", "/static/favicon.svg", "/static/icons.js", "/static/theme.js", "/static/app.js", "/static/login.js"} {
		page = strings.ReplaceAll(page, `"`+asset+`"`, `"`+asset+`?v=`+v+`"`)
	}
	if name == "login.html" {
		info := buildinfo.Get()
		built := ""
		if t := info.BuildTime; !t.IsZero() {
			built = t.Format(time.RFC3339)
		}
		// Halaman login tidak bisa memanggil /api/info (butuh auth), jadi versi
		// disisipkan langsung dari binary yang sama dengan halaman utama.
		page = strings.ReplaceAll(page, "{{VERSION}}", html.EscapeString(info.Version()))
		page = strings.ReplaceAll(page, "{{BUILT}}", html.EscapeString(built))
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = io.WriteString(w, page)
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
	top.Handle("/changes", u.withResolvedWorkspace(changesMux))
	top.Handle("/changes/", u.withResolvedWorkspace(changesMux))
	top.Handle("GET /events", u.withResolvedWorkspace(http.HandlerFunc(u.handleEvents)))
	top.Handle("/", u.withResolvedWorkspace(u.holdWorkspace(u.filesAPI())))
	return top
}

func (u *UI) addSettingsRoutes(mux *http.ServeMux) {
	// Settings only reads/writes config.json (and flips the sensitive
	// guard on the live workspace); it never touches workspace files, so
	// it must NOT be mounted under holdWorkspace — a request that holds
	// the workspace gate and then asks for a write lock deadlocks.
	mux.HandleFunc("GET /settings", u.handleGetSettings)
	mux.HandleFunc("PUT /settings", u.handlePutSettings)
	mux.HandleFunc("POST /restart", u.handleRestart)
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
	mux.HandleFunc("GET /search", u.handleSearch)
	mux.HandleFunc("GET /stats", u.handleStats)
	mux.HandleFunc("GET /validate", u.handleValidate)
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
