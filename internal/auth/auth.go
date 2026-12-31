// Package auth implements token authentication for both API/MCP clients
// (Authorization: Bearer or X-API-Key) and the browser UI (signed-in cookie).
package auth

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"
)

// ClientToken represents an extra per-client token accepted on machine
// endpoints (/mcp) only, never for Web UI login.
type ClientToken struct {
	Label string
	Token string
}

// Authenticator validates a shared secret for both UI and machine endpoints,
// plus optional per-client machine tokens and API keys for /mcp.
type Authenticator struct {
	token             string
	adminPasswordHash string
	cookieName        string
	sessions          *SessionStore
	mu                sync.RWMutex
	clients           []clientTokenEntry
	keys              *KeyStore
	uiReadOnly        bool
	authMode          string // "mixed" (default), "token", "apikey", "oauth"
	trustedProxies    []*net.IPNet

	failMu    sync.Mutex
	failures  map[string]*authAttempts
	lastPrune time.Time
}

type authAttempts struct {
	count  int
	window time.Time
}

const (
	authMaxFailures = 5
	authWindow      = time.Minute
)

type clientTokenEntry struct {
	label  string
	token  string
	id     string
	digest [32]byte
}

// New returns an Authenticator for token. cookieName is used by the web UI.
func New(token, cookieName string) *Authenticator {
	return &Authenticator{
		token:      token,
		cookieName: cookieName,
		sessions:   NewSessionStore(),
		failures:   map[string]*authAttempts{},
	}
}

// CookieName returns the name of the UI session cookie.
func (a *Authenticator) CookieName() string { return a.cookieName }

// Sessions returns the session store backing the UI cookie.
func (a *Authenticator) Sessions() *SessionStore { return a.sessions }

// SetKeyStore attaches an API KeyStore to the Authenticator.
func (a *Authenticator) SetKeyStore(ks *KeyStore) {
	a.mu.Lock()
	a.keys = ks
	a.mu.Unlock()
}

// KeyStore returns the attached API KeyStore, or nil.
func (a *Authenticator) KeyStore() *KeyStore {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.keys
}

// SetUIReadOnly restricts UI session cookie principals to workspace:read.
func (a *Authenticator) SetUIReadOnly(readOnly bool) {
	a.mu.Lock()
	a.uiReadOnly = readOnly
	a.mu.Unlock()
}

// SetAuthMode configures the accepted auth methods ("mixed", "token", "apikey", "oauth").
func (a *Authenticator) SetAuthMode(mode string) {
	a.mu.Lock()
	a.authMode = strings.ToLower(strings.TrimSpace(mode))
	a.mu.Unlock()
}

// SetTrustedProxies configures proxy IP ranges allowed to supply
// CF-Connecting-IP or X-Forwarded-For for auth throttling keys.
func (a *Authenticator) SetTrustedProxies(nets []*net.IPNet) {
	a.mu.Lock()
	a.trustedProxies = append([]*net.IPNet(nil), nets...)
	a.mu.Unlock()
}

func (a *Authenticator) allowsToken() bool {
	a.mu.RLock()
	m := a.authMode
	a.mu.RUnlock()
	return m == "" || m == "mixed" || m == "token"
}

func (a *Authenticator) allowsAPIKey() bool {
	a.mu.RLock()
	m := a.authMode
	a.mu.RUnlock()
	return m == "" || m == "mixed" || m == "apikey"
}

// SetAdminPasswordHash replaces the PBKDF2 hash used for Web UI login.
// Passing an empty string clears the admin password hash and restores legacy
// token fallback for Web UI login only when Token is non-empty.
func (a *Authenticator) SetAdminPasswordHash(hash string) {
	a.mu.Lock()
	a.adminPasswordHash = strings.TrimSpace(hash)
	a.mu.Unlock()
}

// HasAdminPassword reports whether a dedicated admin password hash is active.
func (a *Authenticator) HasAdminPassword() bool {
	if a == nil {
		return false
	}
	a.mu.RLock()
	has := a.adminPasswordHash != ""
	a.mu.RUnlock()
	return has
}

// ValidateWebLogin verifies a human credential for Web UI login, OAuth consent,
// and YOLO re-authentication. Once adminPasswordHash is set, only that hash is
// accepted (legacy token, client tokens, and API keys are rejected).
func (a *Authenticator) ValidateWebLogin(secret string) bool {
	if a == nil || secret == "" {
		return false
	}
	a.mu.RLock()
	hash := a.adminPasswordHash
	a.mu.RUnlock()
	if hash != "" {
		return VerifyPassword(hash, secret)
	}
	return a.equal(secret)
}

// Validate reports whether the given token is correct.
func (a *Authenticator) Validate(token string) bool { return a.equal(token) }

// StartSession mints a new opaque UI session ID.
func (a *Authenticator) StartSession() (string, error) { return a.sessions.Create() }

// StartSessionWithRemember mints a new opaque UI session ID, persisted across
// restarts when remember is true (capped at 7 days).
func (a *Authenticator) StartSessionWithRemember(remember bool) (string, error) {
	return a.sessions.CreateWithRemember(remember)
}

// EndSession revokes the UI session carried by r's cookie, if any.
func (a *Authenticator) EndSession(r *http.Request) {
	if c, err := r.Cookie(a.cookieName); err == nil {
		a.sessions.Revoke(c.Value)
	}
}

// SetClientTokens replaces the list of extra per-client tokens accepted on
// machine endpoints (/mcp). These tokens are never accepted for Web UI login.
func (a *Authenticator) SetClientTokens(tokens []ClientToken) {
	entries := make([]clientTokenEntry, 0, len(tokens))
	for _, ct := range tokens {
		tok := strings.TrimSpace(ct.Token)
		if tok == "" {
			continue
		}
		sum := sha256.Sum256([]byte(tok))
		entries = append(entries, clientTokenEntry{
			label:  strings.TrimSpace(ct.Label),
			token:  tok,
			id:     "tok-" + hex.EncodeToString(sum[:8]),
			digest: sum,
		})
	}
	a.mu.Lock()
	a.clients = entries
	a.mu.Unlock()
}

// MatchToken checks a static credential against the main token and configured
// per-client tokens. It returns:
//   - clientID: "tok-<hex>" for a configured client token, or "" for the main token
//   - label: the configured client label when matched
//   - ok: true when the credential is valid
func (a *Authenticator) MatchToken(token string) (clientID, label string, ok bool) {
	if token == "" {
		return "", "", false
	}
	if a.equal(token) {
		return "", "", true
	}
	th := sha256.Sum256([]byte(token))
	a.mu.RLock()
	defer a.mu.RUnlock()
	for _, ct := range a.clients {
		if subtle.ConstantTimeCompare(th[:], ct.digest[:]) == 1 {
			return ct.id, ct.label, true
		}
	}
	return "", "", false
}

// HasClientTokens reports whether any per-client tokens are configured.
// When true, OAuth consent approval requires an explicit token entry so the
// administrator picks which client/session is being granted instead of
// silently falling back to the shared Web UI session.
func (a *Authenticator) HasClientTokens() bool {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return len(a.clients) > 0
}

// HasClientSession reports whether sessionID ("tok-<hex>") still belongs to a
// configured per-client token. OAuth access tokens bound to a revoked client
// token are rejected once the token disappears from config.
func (a *Authenticator) HasClientSession(sessionID string) bool {
	if sessionID == "" {
		return true
	}
	a.mu.RLock()
	defer a.mu.RUnlock()
	for _, ct := range a.clients {
		if ct.id == sessionID {
			return true
		}
	}
	return false
}

// ClientLabelForSession returns the configured label for a per-client token
// session ID ("tok-<hex>"), or "" when the session is not a configured client
// token. It lets the UI and MCP tools display a human-readable token identity
// next to the opaque short session ID.
func (a *Authenticator) ClientLabelForSession(sessionID string) string {
	if sessionID == "" {
		return ""
	}
	a.mu.RLock()
	defer a.mu.RUnlock()
	for _, ct := range a.clients {
		if ct.id == sessionID {
			return ct.label
		}
	}
	return ""
}

// ClientLabelForShortSession returns the configured label for a full or short
// ("tok-<prefix>") client-token session ID. Returns "" when no unique label matches.
func (a *Authenticator) ClientLabelForShortSession(shortID string) string {
	if a == nil {
		return ""
	}
	shortID = strings.TrimSpace(shortID)
	if !strings.HasPrefix(shortID, "tok-") || len(shortID) < 8 {
		return ""
	}
	a.mu.RLock()
	defer a.mu.RUnlock()
	match := ""
	for _, ct := range a.clients {
		if ct.id == shortID {
			return ct.label
		}
		if strings.HasPrefix(ct.id, shortID) {
			if match != "" && match != ct.label {
				return ""
			}
			match = ct.label
		}
	}
	return match
}

// ExtractBearerToken returns the trimmed token from an Authorization: Bearer
// header, or "" if absent or using another scheme.
func ExtractBearerToken(r *http.Request) string {
	h := r.Header.Get("Authorization")
	if len(h) > 7 && strings.EqualFold(h[:7], "bearer ") {
		return strings.TrimSpace(h[7:])
	}
	return ""
}

func extractCredentialHeader(r *http.Request) string {
	if got := ExtractBearerToken(r); got != "" {
		return got
	}
	return r.Header.Get("X-API-Key")
}

// MatchClientHeader checks Authorization: Bearer or X-API-Key against the
// main token and configured client tokens. See MatchToken for the return
// values. The UI session cookie is deliberately NOT accepted here.
func (a *Authenticator) MatchClientHeader(r *http.Request) (clientID, label string, ok bool) {
	return a.MatchToken(extractCredentialHeader(r))
}

// CheckHeader reports whether the request carries a valid machine
// credential (Authorization: Bearer or X-API-Key). The UI session cookie is
// deliberately NOT accepted here, so a leaked cookie cannot be replayed
// against /mcp.
func (a *Authenticator) CheckHeader(r *http.Request) bool {
	_, ok := a.AuthenticateHeader(r)
	return ok
}

// AllowsOAuth reports whether the configured auth mode accepts OAuth access tokens.
func (a *Authenticator) AllowsOAuth() bool {
	if a == nil {
		return true
	}
	a.mu.RLock()
	m := strings.ToLower(strings.TrimSpace(a.authMode))
	a.mu.RUnlock()
	return m == "" || m == "mixed" || m == "oauth"
}

// HeaderThrottled reports whether the request source is currently throttled for failed auth attempts.
func (a *Authenticator) HeaderThrottled(r *http.Request) bool {
	if a == nil {
		return false
	}
	return a.headerThrottled(a.throttleKey(r))
}

// RecordHeaderFailure records a failed credential attempt for the request source.
func (a *Authenticator) RecordHeaderFailure(r *http.Request) bool {
	if a == nil {
		return false
	}
	return a.recordHeaderFailure(a.throttleKey(r))
}

// ClearHeaderFailures clears recorded failures for the request source after a valid credential.
func (a *Authenticator) ClearHeaderFailures(r *http.Request) {
	if a == nil {
		return
	}
	a.clearHeaderFailures(a.throttleKey(r))
}

// AuthenticateHeader validates machine header credentials (Bearer / X-API-Key)
// and returns the resolved Principal.
func (a *Authenticator) AuthenticateHeader(r *http.Request) (Principal, bool) {
	got := extractCredentialHeader(r)
	if got == "" {
		return Principal{}, false
	}
	if strings.HasPrefix(got, APIKeyPrefix) {
		if !a.allowsAPIKey() {
			return Principal{}, false
		}
		if ks := a.KeyStore(); ks != nil {
			if p, ok := ks.Authenticate(got); ok {
				return p, true
			}
		}
		return Principal{}, false
	}
	if !a.allowsToken() {
		return Principal{}, false
	}
	if cid, label, ok := a.MatchToken(got); ok {
		if cid != "" {
			name := label
			if name == "" {
				name = cid
			}
			return AdminPrincipal(cid, name, "client_token"), true
		}
		return AdminPrincipal("shared", "shared", "shared_token"), true
	}
	return Principal{}, false
}

// AuthenticateRequest validates either machine headers or the UI session cookie
// and returns the resolved Principal.
func (a *Authenticator) AuthenticateRequest(r *http.Request) (Principal, bool) {
	if p, ok := a.AuthenticateHeader(r); ok {
		return p, true
	}
	if c, err := r.Cookie(a.cookieName); err == nil && a.sessions.Valid(c.Value) {
		a.mu.RLock()
		ro := a.uiReadOnly
		a.mu.RUnlock()
		if ro {
			return ReadOnlyPrincipal("ui", "ui", "ui_session"), true
		}
		return AdminPrincipal("ui", "ui", "ui_session"), true
	}
	return Principal{}, false
}

// Check reports whether the request carries a valid credential.
func (a *Authenticator) Check(r *http.Request) bool {
	_, ok := a.AuthenticateRequest(r)
	return ok
}

// SetToken replaces the main static token used for Web UI login and /mcp auth.
func (a *Authenticator) SetToken(token string) {
	a.mu.Lock()
	a.token = token
	a.mu.Unlock()
}

func (a *Authenticator) equal(got string) bool {
	a.mu.RLock()
	tok := a.token
	a.mu.RUnlock()
	if got == "" || tok == "" {
		return false
	}
	// Compare digests so the length of the secret is not leaked by the
	// constant-time comparison's early return on length mismatch.
	gh := sha256.Sum256([]byte(got))
	th := sha256.Sum256([]byte(tok))
	return subtle.ConstantTimeCompare(gh[:], th[:]) == 1
}

// API protects browser REST endpoints. Static header credentials and a valid
// UI session cookie are accepted. Unauthorized requests get a JSON 401 with a
// Bearer challenge.
func (a *Authenticator) API(next http.Handler) http.Handler {
	return a.guard(next, a.AuthenticateRequest)
}

// Machine protects machine endpoints such as /mcp. Only static header
// credentials are accepted; the UI session cookie is deliberately rejected,
// so a leaked browser cookie cannot be replayed as an MCP credential.
func (a *Authenticator) Machine(next http.Handler) http.Handler {
	return a.guard(next, a.AuthenticateHeader)
}

func hasCredentialHeader(r *http.Request) bool {
	return extractCredentialHeader(r) != ""
}

func (a *Authenticator) throttleKey(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	peer := net.ParseIP(strings.TrimSpace(host))
	if peer == nil {
		return host
	}
	a.mu.RLock()
	trusted := a.trustedProxies
	a.mu.RUnlock()
	peerTrusted := false
	for _, n := range trusted {
		if n != nil && n.Contains(peer) {
			peerTrusted = true
			break
		}
	}
	if peerTrusted {
		if cf := strings.TrimSpace(r.Header.Get("CF-Connecting-IP")); cf != "" {
			if ip := net.ParseIP(cf); ip != nil {
				return ip.String()
			}
		}
		if xff := r.Header.Get("X-Forwarded-For"); xff != "" {
			first := strings.TrimSpace(strings.Split(xff, ",")[0])
			if ip := net.ParseIP(first); ip != nil {
				return ip.String()
			}
		}
	}
	return peer.String()
}

func (a *Authenticator) headerThrottled(key string) bool {
	a.failMu.Lock()
	defer a.failMu.Unlock()
	now := time.Now()
	a.pruneFailuresLocked(now)
	v, ok := a.failures[key]
	return ok && now.Before(v.window) && v.count >= authMaxFailures
}

func (a *Authenticator) recordHeaderFailure(key string) bool {
	a.failMu.Lock()
	defer a.failMu.Unlock()
	now := time.Now()
	a.pruneFailuresLocked(now)
	v, ok := a.failures[key]
	if ok && now.Before(v.window) && v.count >= authMaxFailures {
		return true
	}
	if !ok || now.After(v.window) {
		v = &authAttempts{window: now.Add(authWindow)}
		if a.failures == nil {
			a.failures = map[string]*authAttempts{}
		}
		a.failures[key] = v
	}
	v.count++
	if len(a.failures) > 4096 {
		// Evict the oldest entry instead of clearing all active throttles.
		var oldestKey string
		var oldestWin time.Time
		for k, entry := range a.failures {
			if k == key {
				continue
			}
			if oldestKey == "" || entry.window.Before(oldestWin) {
				oldestKey = k
				oldestWin = entry.window
			}
		}
		if oldestKey != "" {
			delete(a.failures, oldestKey)
		}
	}
	return false
}

func (a *Authenticator) clearHeaderFailures(key string) {
	a.failMu.Lock()
	defer a.failMu.Unlock()
	delete(a.failures, key)
}

func (a *Authenticator) pruneFailuresLocked(now time.Time) {
	const pruneInterval = 10 * time.Second
	if len(a.failures) < 4096 && !a.lastPrune.IsZero() && now.Sub(a.lastPrune) < pruneInterval {
		return
	}
	a.lastPrune = now
	for k, v := range a.failures {
		if now.After(v.window) {
			delete(a.failures, k)
		}
	}
}

func (a *Authenticator) guard(next http.Handler, authn func(*http.Request) (Principal, bool)) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hasCred := hasCredentialHeader(r)
		key := ""
		if hasCred {
			key = a.throttleKey(r)
			if a.headerThrottled(key) {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusTooManyRequests)
				_ = json.NewEncoder(w).Encode(map[string]string{"error": "too many failed authentication attempts; try again in a minute"})
				return
			}
		}
		if p, ok := authn(r); ok {
			if hasCred {
				a.clearHeaderFailures(key)
			}
			next.ServeHTTP(w, r.WithContext(WithPrincipal(r.Context(), p)))
			return
		}
		if hasCred && a.recordHeaderFailure(key) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusTooManyRequests)
			_ = json.NewEncoder(w).Encode(map[string]string{"error": "too many failed authentication attempts; try again in a minute"})
			return
		}
		w.Header().Set("WWW-Authenticate", `Bearer realm="ngodingmcp"`)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusUnauthorized)
		_ = json.NewEncoder(w).Encode(map[string]string{"error": "unauthorized"})
	})
}

// Page protects HTML pages and redirects unauthenticated browsers to /login.
func (a *Authenticator) Page(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if a.Check(r) {
			next.ServeHTTP(w, r)
			return
		}
		http.Redirect(w, r, "/login", http.StatusSeeOther)
	})
}
