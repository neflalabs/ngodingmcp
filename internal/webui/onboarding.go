package webui

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"ngodingmcp/internal/auth"
	"ngodingmcp/internal/config"
	"ngodingmcp/internal/workspace"
)

const (
	onboardingBootstrapTTL    = 30 * time.Minute
	onboardingBootstrapCookie = "ngodingmcp_bootstrap"
	onboardingMinCustomToken  = 12
	onboardingPairMaxFailures = 5
	onboardingPairLockout     = 5 * time.Minute
)

// SetEnvFile configures the systemd env file path so onboarding keeps
// NGODINGMCP_TOKEN in sync when the user chooses a custom token.
func (u *UI) SetEnvFile(path string) {
	u.envFile = strings.TrimSpace(path)
}

// NeedsOnboarding reports whether the first-run Web UI onboarding wizard
// should be shown for the current persisted configuration.
func (u *UI) NeedsOnboarding() bool {
	return config.LoadForRead().NeedsOnboarding()
}

// EnsureBootstrapToken returns an active one-time bootstrap token for
// non-loopback onboarding access, generating one when absent or expired.
func (u *UI) EnsureBootstrapToken() (string, error) {
	u.bootstrapMu.Lock()
	defer u.bootstrapMu.Unlock()
	if u.bootstrapToken != "" && time.Now().Before(u.bootstrapExpiry) {
		return u.bootstrapToken, nil
	}
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	u.bootstrapToken = hex.EncodeToString(b)
	u.bootstrapExpiry = time.Now().Add(onboardingBootstrapTTL)
	return u.bootstrapToken, nil
}

func (u *UI) pairingPINDir() string {
	if u.envFile != "" {
		return filepath.Dir(u.envFile)
	}
	if p, err := config.Path(); err == nil {
		return filepath.Dir(p)
	}
	return ""
}

func (u *UI) hasPairingPIN() bool {
	return config.HasValidOnboardingPIN(u.pairingPINDir())
}

func (u *UI) clearBootstrapToken() {
	u.bootstrapMu.Lock()
	u.bootstrapToken = ""
	u.bootstrapExpiry = time.Time{}
	u.pairFailures = 0
	u.pairLockUntil = time.Time{}
	u.pairPIN = ""
	u.pairPINExpiry = time.Time{}
	u.bootstrapMu.Unlock()
	config.ClearOnboardingPIN(u.pairingPINDir())
}

func (u *UI) matchBootstrapToken(got string) bool {
	got = strings.TrimSpace(got)
	if got == "" {
		return false
	}
	u.bootstrapMu.Lock()
	tok := u.bootstrapToken
	exp := u.bootstrapExpiry
	u.bootstrapMu.Unlock()
	if tok == "" || time.Now().After(exp) {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(got), []byte(tok)) == 1
}

func isLoopbackRemoteAddr(r *http.Request) bool {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	ip := net.ParseIP(strings.Trim(host, "[]"))
	return ip != nil && ip.IsLoopback()
}

// isDirectLoopback returns true only when the socket peer is loopback and no
// reverse proxy forwarding header is present, preventing proxied internet
// requests from bypassing the bootstrap token check.
func isDirectLoopback(r *http.Request) bool {
	if !isLoopbackRemoteAddr(r) {
		return false
	}
	for _, h := range []string{
		"X-Forwarded-For",
		"X-Forwarded-Host",
		"X-Forwarded-Proto",
		"Forwarded",
		"X-Real-IP",
		"CF-Connecting-IP",
		"True-Client-IP",
		"X-Client-IP",
		"Fastly-Client-IP",
		"Via",
	} {
		if strings.TrimSpace(r.Header.Get(h)) != "" {
			return false
		}
	}
	return true
}

func (u *UI) onboardingAuthorized(r *http.Request) bool {
	if isDirectLoopback(r) {
		return true
	}
	if u.matchBootstrapToken(r.Header.Get("X-Bootstrap-Token")) {
		return true
	}
	if u.matchBootstrapToken(r.URL.Query().Get("bootstrap")) {
		return true
	}
	if c, err := r.Cookie(onboardingBootstrapCookie); err == nil {
		if u.matchBootstrapToken(c.Value) {
			return true
		}
	}
	return false
}

func sameOrigin(r *http.Request) bool {
	origin := strings.TrimSpace(r.Header.Get("Origin"))
	if origin == "" {
		return true
	}
	ou, err := url.Parse(origin)
	if err != nil || ou.Host == "" {
		return false
	}
	return strings.EqualFold(ou.Host, r.Host)
}

// RegisterOnboardingRoutes mounts the public first-run onboarding endpoints.
func (u *UI) RegisterOnboardingRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /onboarding", u.OnboardingPage)
	mux.HandleFunc("GET /api/onboarding/status", u.handleOnboardingStatus)
	mux.HandleFunc("POST /api/onboarding/pair", u.handleOnboardingPair)
	mux.HandleFunc("POST /api/onboarding/complete", u.handleOnboardingComplete)
}

// OnboardingPage serves the standalone first-run onboarding wizard.
func (u *UI) OnboardingPage(w http.ResponseWriter, r *http.Request) {
	if !u.NeedsOnboarding() {
		if u.auth.Check(r) {
			http.Redirect(w, r, "/", http.StatusSeeOther)
			return
		}
		http.Redirect(w, r, "/login", http.StatusSeeOther)
		return
	}
	if q := strings.TrimSpace(r.URL.Query().Get("bootstrap")); q != "" && u.matchBootstrapToken(q) {
		secure := r.TLS != nil || (strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https") && u.peerTrusted(r))
		http.SetCookie(w, &http.Cookie{
			Name:     onboardingBootstrapCookie,
			Value:    q,
			Path:     "/",
			HttpOnly: true,
			SameSite: http.SameSiteLaxMode,
			Secure:   secure,
			MaxAge:   int(onboardingBootstrapTTL.Seconds()),
		})
	}
	if !u.onboardingAuthorized(r) && !u.hasPairingPIN() {
		http.Error(w, "onboarding is only accessible from localhost or with a valid bootstrap token", http.StatusForbidden)
		return
	}
	u.serveFile(w, "onboarding.html")
}

type onboardingStatusResponse struct {
	NeedsOnboarding bool     `json:"needsOnboarding"`
	Onboarded       bool     `json:"onboarded"`
	Version         string   `json:"version"`
	GeneratedToken  string   `json:"generatedToken,omitempty"`
	DefaultRoot     string   `json:"defaultRoot,omitempty"`
	WorkspaceRoots  []string `json:"workspaceRoots,omitempty"`
	PublicURL       string   `json:"publicUrl,omitempty"`
	OAuth           bool     `json:"oauth"`
	AllowSensitive  bool     `json:"allowSensitive"`
	LockScripts     bool     `json:"lockScripts"`
	HasRestarter    bool     `json:"hasRestarter"`
	Authorized      bool     `json:"authorized"`
	PairingRequired bool     `json:"pairingRequired,omitempty"`
}

func (u *UI) handleOnboardingStatus(w http.ResponseWriter, r *http.Request) {
	cfg := config.LoadForRead()
	needs := cfg.NeedsOnboarding()
	resp := onboardingStatusResponse{
		NeedsOnboarding: needs,
		Onboarded:       !needs,
		Version:         u.version,
	}
	if needs {
		authOK := u.onboardingAuthorized(r)
		resp.Authorized = authOK
		if !authOK {
			resp.PairingRequired = u.hasPairingPIN()
		}
		if authOK {
			resp.GeneratedToken = strings.TrimSpace(cfg.Token)
			resp.DefaultRoot = strings.TrimSpace(cfg.Root)
			if resp.DefaultRoot == "" && u.ws != nil {
				resp.DefaultRoot = u.ws.Root()
			}
			resp.WorkspaceRoots = cfg.WorkspaceRoots
			resp.PublicURL = cfg.PublicURL
			resp.OAuth = cfg.OAuth == nil || *cfg.OAuth
			resp.AllowSensitive = cfg.AllowSensitive
			resp.LockScripts = cfg.LockScripts
			resp.HasRestarter = u.restarter != nil
		}
	}
	writeJSON(w, http.StatusOK, resp)
}

type onboardingPairRequest struct {
	PIN string `json:"pin"`
}

func (u *UI) handleOnboardingPair(w http.ResponseWriter, r *http.Request) {
	if !u.NeedsOnboarding() {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "onboarding already completed"})
		return
	}
	if !sameOrigin(r) {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "cross-origin pairing request blocked"})
		return
	}
	if !jsonContentType(r) {
		writeJSON(w, http.StatusUnsupportedMediaType, map[string]string{"error": errWrongContentType.Error()})
		return
	}

	expected, exp, ok := config.LoadOnboardingPIN(u.pairingPINDir())
	if !ok {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "no active pairing PIN; re-run `ngodingmcp -d --lan` to generate one"})
		return
	}

	u.bootstrapMu.Lock()
	if expected != u.pairPIN || !exp.Equal(u.pairPINExpiry) {
		u.pairPIN = expected
		u.pairPINExpiry = exp
		u.pairFailures = 0
		u.pairLockUntil = time.Time{}
	}
	lockedUntil := u.pairLockUntil
	u.bootstrapMu.Unlock()
	if !lockedUntil.IsZero() && time.Now().Before(lockedUntil) {
		writeJSON(w, http.StatusTooManyRequests, map[string]string{"error": "too many invalid PIN attempts; wait a few minutes or re-run with --lan"})
		return
	}

	var req onboardingPairRequest
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4*1024))
	if err := dec.Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid request body"})
		return
	}
	pin := strings.TrimSpace(req.PIN)
	if !config.IsValidOnboardingPIN(pin) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "enter the 6-digit numeric pairing PIN"})
		return
	}
	if subtle.ConstantTimeCompare([]byte(pin), []byte(expected)) != 1 {
		u.bootstrapMu.Lock()
		u.pairFailures++
		remaining := onboardingPairMaxFailures - u.pairFailures
		locked := false
		if u.pairFailures >= onboardingPairMaxFailures {
			u.pairLockUntil = time.Now().Add(onboardingPairLockout)
			u.pairFailures = 0
			locked = true
		}
		u.bootstrapMu.Unlock()
		if locked {
			writeJSON(w, http.StatusTooManyRequests, map[string]string{"error": "too many invalid PIN attempts; wait a few minutes or re-run with --lan"})
			return
		}
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": fmt.Sprintf("invalid pairing PIN (%d attempts left)", remaining)})
		return
	}

	bt, err := u.EnsureBootstrapToken()
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to start setup session"})
		return
	}
	u.bootstrapMu.Lock()
	u.pairFailures = 0
	u.pairLockUntil = time.Time{}
	u.pairPIN = ""
	u.pairPINExpiry = time.Time{}
	u.bootstrapMu.Unlock()

	secure := r.TLS != nil || (strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https") && u.peerTrusted(r))
	http.SetCookie(w, &http.Cookie{
		Name:     onboardingBootstrapCookie,
		Value:    bt,
		Path:     "/",
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   secure,
		MaxAge:   int(onboardingBootstrapTTL.Seconds()),
	})
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

type onboardingCompleteRequest struct {
	TokenMode           string   `json:"tokenMode"` // "keep" | "custom"
	CustomToken         string   `json:"customToken"`
	AdminPassword       string   `json:"adminPassword"`
	Root                string   `json:"root"`
	CreateRootIfMissing bool     `json:"createRootIfMissing"`
	WorkspaceRoots      []string `json:"workspaceRoots"`
	PublicURL           string   `json:"publicUrl"`
	OAuth               bool     `json:"oauth"`
	AllowSensitive      bool     `json:"allowSensitive"`
	LockScripts         bool     `json:"lockScripts"`
}

type onboardingCompleteResponse struct {
	OK              bool   `json:"ok"`
	RestartRequired bool   `json:"restartRequired"`
	Restarted       bool   `json:"restarted"`
	Warning         string `json:"warning,omitempty"`
}

func (u *UI) handleOnboardingComplete(w http.ResponseWriter, r *http.Request) {
	if !u.NeedsOnboarding() {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "onboarding already completed"})
		return
	}
	if !u.onboardingAuthorized(r) {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "onboarding requires localhost or a valid bootstrap token"})
		return
	}
	if !sameOrigin(r) {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "cross-origin onboarding request blocked"})
		return
	}
	if !jsonContentType(r) {
		writeJSON(w, http.StatusUnsupportedMediaType, map[string]string{"error": errWrongContentType.Error()})
		return
	}

	var req onboardingCompleteRequest
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 32*1024))
	if err := dec.Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid request body"})
		return
	}

	prev := config.LoadForRead()

	var finalToken string
	var adminPasswordHash string
	isCustomHumanPassword := false
	if req.AdminPassword != "" {
		if err := auth.ValidatePassword(req.AdminPassword); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		h, err := auth.HashPassword(req.AdminPassword)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to hash admin password"})
			return
		}
		adminPasswordHash = h
		isCustomHumanPassword = true
		finalToken = strings.TrimSpace(prev.Token)
	} else {
		switch strings.ToLower(strings.TrimSpace(req.TokenMode)) {
		case "", "keep", "generated":
			finalToken = strings.TrimSpace(prev.Token)
			if finalToken == "" {
				tok, err := generateOnboardingToken(24)
				if err != nil {
					writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to generate token"})
					return
				}
				finalToken = tok
			}
		case "custom":
			// Treat custom onboarding secrets as human passphrases: hash into
			// adminPasswordHash and NEVER write plaintext into the systemd env file.
			if err := auth.ValidatePassword(req.CustomToken); err != nil {
				writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
				return
			}
			h, err := auth.HashPassword(req.CustomToken)
			if err != nil {
				writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to hash admin password"})
				return
			}
			adminPasswordHash = h
			isCustomHumanPassword = true
			finalToken = strings.TrimSpace(prev.Token)
		default:
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid tokenMode"})
			return
		}
	}

	absRoot, err := resolveOnboardingDir(req.Root, req.CreateRootIfMissing)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "workspace root: " + err.Error()})
		return
	}

	pubURL := strings.TrimSpace(req.PublicURL)
	if pubURL != "" {
		pu, err := url.Parse(pubURL)
		if err != nil || pu.Host == "" || (pu.Scheme != "http" && pu.Scheme != "https") {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "public URL must start with http:// or https://"})
			return
		}
		pubURL = strings.TrimRight(pu.String(), "/")
	}

	seen := make(map[string]struct{}, len(req.WorkspaceRoots))
	wsRoots := make([]string, 0, len(req.WorkspaceRoots))
	for _, raw := range req.WorkspaceRoots {
		p := strings.TrimSpace(raw)
		if p == "" {
			continue
		}
		resolved, err := resolveOnboardingDir(p, req.CreateRootIfMissing)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": fmt.Sprintf("workspace discovery root %q: %s", p, err.Error())})
			return
		}
		if _, dup := seen[resolved]; dup {
			continue
		}
		seen[resolved] = struct{}{}
		wsRoots = append(wsRoots, resolved)
	}

	tokenChanged := !isCustomHumanPassword && finalToken != strings.TrimSpace(prev.Token)
	var prevEnvBytes []byte
	envUpdated := false
	if tokenChanged && u.envFile != "" {
		old, updated, err := updateEnvFileToken(u.envFile, finalToken)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to sync token to env file"})
			return
		}
		prevEnvBytes = old
		envUpdated = updated
	}

	onboarded := true
	oauthEnabled := req.OAuth
	if err := config.Update(func(c *config.Config) {
		c.Onboarded = &onboarded
		if adminPasswordHash != "" {
			c.AdminPasswordHash = adminPasswordHash
		}
		if !isCustomHumanPassword {
			c.Token = finalToken
		}
		c.Root = absRoot
		c.WorkspaceRoots = wsRoots
		c.PublicURL = pubURL
		c.OAuth = &oauthEnabled
		c.AllowSensitive = req.AllowSensitive
		c.LockScripts = req.LockScripts
	}); err != nil {
		if envUpdated {
			_ = writeFileAtomic(u.envFile, prevEnvBytes, 0o600)
		}
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to save configuration"})
		return
	}

	// Update live in-memory state immediately.
	if adminPasswordHash != "" {
		u.auth.SetAdminPasswordHash(adminPasswordHash)
	}
	if !isCustomHumanPassword {
		u.auth.SetToken(finalToken)
	}
	if u.onAllowSensitive != nil {
		u.onAllowSensitive(req.AllowSensitive)
	}
	if u.onLockScripts != nil {
		u.onLockScripts(req.LockScripts)
	}
	u.clearBootstrapToken()

	secure := r.TLS != nil || (strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https") && u.peerTrusted(r))
	if sessionID, err := u.auth.StartSessionWithRemember(true); err == nil {
		http.SetCookie(w, &http.Cookie{
			Name:     u.auth.CookieName(),
			Value:    sessionID,
			Path:     "/",
			HttpOnly: true,
			SameSite: http.SameSiteLaxMode,
			Secure:   secure,
			MaxAge:   cookieMaxAge,
		})
	}
	// Expire the temporary bootstrap cookie if one was used.
	http.SetCookie(w, &http.Cookie{
		Name:     onboardingBootstrapCookie,
		Value:    "",
		Path:     "/",
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   secure,
		MaxAge:   -1,
	})

	prevOAuth := prev.OAuth == nil || *prev.OAuth
	prevRoot := strings.TrimSpace(prev.Root)
	if prevRoot == "" && u.ws != nil {
		prevRoot = u.ws.Root()
	}
	if prevRoot != "" {
		if resolved, err := workspace.ResolveRoot(prevRoot); err == nil {
			prevRoot = resolved
		}
	}
	restartRequired := absRoot != prevRoot ||
		oauthEnabled != prevOAuth ||
		pubURL != strings.TrimSpace(prev.PublicURL)
	cleanupUnusedDefaultRoot(prev.Root, prevRoot, absRoot)

	resp := onboardingCompleteResponse{
		OK:              true,
		RestartRequired: restartRequired,
	}
	if restartRequired {
		if u.restarter != nil {
			if _, err := u.restarter(); err != nil {
				resp.Warning = "settings saved, but automatic restart failed: " + err.Error()
			} else {
				resp.Restarted = true
			}
		} else {
			resp.Warning = "restart the process manually so workspace root, OAuth, or public URL changes take effect"
		}
	}
	writeJSON(w, http.StatusOK, resp)
}

// cleanupUnusedDefaultRoot removes the auto-created ~/ngodingmcp-workspace
// directory after onboarding only when no root was previously persisted, the
// active workspace is that exact default directory, the user picked a different
// root, and the directory is completely empty. Uses os.Remove so non-empty
// directories can never be deleted.
func cleanupUnusedDefaultRoot(savedPrevRoot, activePrevRoot, chosenRoot string) {
	if strings.TrimSpace(savedPrevRoot) != "" || activePrevRoot == "" || chosenRoot == activePrevRoot {
		return
	}
	defaultRoot := config.DefaultRoot()
	if resolved, err := workspace.ResolveRoot(defaultRoot); err == nil {
		defaultRoot = resolved
	}
	if activePrevRoot != defaultRoot {
		return
	}
	entries, err := os.ReadDir(activePrevRoot)
	if err != nil || len(entries) != 0 {
		return
	}
	_ = os.Remove(activePrevRoot)
}

// resolveOnboardingDir expands "~" / "~/", enforces absolute non-root paths,
// optionally creates missing directories, and finalizes via workspace.ResolveRoot.
func resolveOnboardingDir(raw string, createIfMissing bool) (string, error) {
	p := strings.TrimSpace(raw)
	if p == "" {
		return "", errors.New("path is required")
	}
	if p == "~" || strings.HasPrefix(p, "~/") {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", fmt.Errorf("cannot resolve ~: %w", err)
		}
		p = filepath.Join(home, strings.TrimPrefix(p, "~"))
	} else if strings.HasPrefix(p, "~") {
		return "", errors.New("only ~/ is supported for home expansion")
	}
	if !filepath.IsAbs(p) {
		return "", errors.New("path must be absolute (start with / or ~/)")
	}
	clean := filepath.Clean(p)
	if filepath.Dir(clean) == clean {
		return "", errors.New("the filesystem root cannot be a workspace")
	}
	if createIfMissing {
		if _, err := os.Stat(clean); errors.Is(err, os.ErrNotExist) {
			if mkErr := os.MkdirAll(clean, 0o755); mkErr != nil {
				return "", fmt.Errorf("could not create directory: %w", mkErr)
			}
		}
	}
	return workspace.ResolveRoot(clean)
}

func generateOnboardingToken(n int) (string, error) {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

// updateEnvFileToken atomically replaces or appends NGODINGMCP_TOKEN in path
// if the file exists. Returns the previous contents for best-effort rollback.
func updateEnvFileToken(path, token string) (prev []byte, updated bool, err error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, false, nil
		}
		return nil, false, err
	}
	lines := strings.Split(string(data), "\n")
	replaced := false
	for i, line := range lines {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "NGODINGMCP_TOKEN=") {
			lines[i] = "NGODINGMCP_TOKEN=" + token
			replaced = true
		}
	}
	if !replaced {
		if len(lines) > 0 && lines[len(lines)-1] == "" {
			lines[len(lines)-1] = "NGODINGMCP_TOKEN=" + token
			lines = append(lines, "")
		} else {
			lines = append(lines, "NGODINGMCP_TOKEN="+token)
		}
	}
	next := []byte(strings.Join(lines, "\n"))
	if err := writeFileAtomic(path, next, 0o600); err != nil {
		return nil, false, err
	}
	return data, true, nil
}

func writeFileAtomic(path string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, ".ngodingmcp-env-*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	cleanup := func() {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
	}
	if err := tmp.Chmod(perm); err != nil {
		cleanup()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		cleanup()
		return err
	}
	if err := tmp.Sync(); err != nil {
		cleanup()
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	return os.Rename(tmpName, path)
}
