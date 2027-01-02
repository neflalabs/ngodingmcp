// Package oauth implements an embedded OAuth 2.1 authorization server and
// resource-server middleware for ngodingmcp's MCP endpoint. It follows the
// MCP authorization specification:
//   - OAuth 2.0 Protected Resource Metadata (RFC 9728) served at
//     /.well-known/oauth-protected-resource
//   - OAuth 2.0 Authorization Server Metadata (RFC 8414) served at
//     /.well-known/oauth-authorization-server
//   - OAuth 2.1 authorization-code + PKCE (S256) with resource indicators
//     (RFC 8707) and issuer in the authorization response (RFC 9207)
//   - OAuth 2.0 Dynamic Client Registration (RFC 7591)
//   - ES256 access tokens bound to this server via the "aud" claim
//
// The shared static token remains an accepted credential on /mcp; OAuth is an
// additional path for spec-compliant MCP clients.
package oauth

import (
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	applianceoauth "github.com/neflalabs/mayamcp/appliance/oauth"

	"ngodingmcp/internal/auth"
)

// Config controls the OAuth server. The zero value is unusable; use New.
type Config struct {
	// PublicURL, when set, is used as the issuer and resource identifier
	// instead of deriving one from each request. It must be an absolute
	// http(s) URL with no path and no trailing slash, e.g.
	// "https://mcp.example.com".
	PublicURL string
	// Auth validates the shared static token (used to approve consent and to
	// accept static credentials on /mcp). Required: without it the consent
	// page has no way to approve a request.
	Auth *auth.Authenticator
	// TrustedProxies names the peers whose X-Forwarded-Proto header is
	// honored when deriving the issuer from the request (e.g. "loopback",
	// "private", or CIDRs of a TLS-terminating proxy). Empty means
	// "loopback". "none" disables forwarded-header trust entirely. Ignored
	// when PublicURL is set.
	TrustedProxies []string
	// Logger for structured logs. When nil, logs go to stderr-discard.
	Logger *slog.Logger
	// StatePath is the location of oauth.json (signing key, registered
	// clients and refresh token hashes). When empty,
	// ~/.config/ngodingmcp/oauth.json is used. Tests should point it at a
	// temporary directory.
	StatePath string
	// TokenSink optionally persists refresh tokens and replay-consumed hashes
	// atomically in SQLite. When set, oauth.json stores only the signing key
	// and registered clients.
	TokenSink TokenSink
}

// Server is the embedded authorization server and resource-server helper.
type Server struct {
	cfg    Config
	logger *slog.Logger
	auth   *auth.Authenticator

	key           *applianceoauth.SigningKey
	signingKeyPEM string // cached lazily under mu
	kid           string
	clients       map[string]registeredClient
	trusted       []*net.IPNet
	// trustedMu guards trusted so SetTrustedProxies can update it live.
	trustedMu sync.RWMutex

	// ephemeralMu guards the optional active Quick Tunnel issuer override.
	ephemeralMu     sync.RWMutex
	ephemeralHost   string
	ephemeralIssuer string

	mu           sync.Mutex
	authCodes    map[string]*authCode
	refresh      map[string]*refreshToken
	csrfTokens   map[string]csrfEntry
	consumed     map[string]consumedGrant
	refreshGrace map[string]refreshGraceEntry
	regWindow    map[string][]time.Time
	lastSweep    time.Time

	refreshGraceTTL time.Duration

	statePath string
	tokenSink TokenSink

	stateSeq         uint64 // guarded by mu; bumped on each state snapshot
	persistMu        sync.Mutex
	lastPersistedSeq uint64 // guarded by persistMu

	// testRotateGap pauses a rotation after the old token is consumed.
	// Test-only: lets tests force the replay/rotation interleaving.
	testRotateGap func()
	// testRandomSecret overrides refresh token generation in tests to verify
	// RNG failure never invalidates the caller's current refresh token.
	testRandomSecret func() (string, error)
}

// authCode holds the PKCE inputs for a pending authorize request plus the
// workspace session chosen at consent (empty for the shared/main token).
type authCode struct {
	clientID      string
	redirectURI   string
	codeChallenge string
	scope         string
	resource      string
	sessionID     string
	issuedAt      time.Time
	expiresAt     time.Time
}

type refreshToken struct {
	clientID  string
	scope     string
	grant     string // family shared by the original and all rotated tokens
	resource  string // RFC 8707 canonical resource bound at initial grant
	sessionID string // per-client workspace session, empty for the main token
	expiresAt time.Time
}

// csrfEntry is a single-use CSRF token bound to a session cookie.
type csrfEntry struct {
	session string
	exp     time.Time
}

// consumedGrant records a rotated (already-used) refresh token's family so a
// replayed old token can revoke the whole family.
type consumedGrant struct {
	grant string
	exp   time.Time
}

// refreshGraceEntry caches the successor response of a just-rotated refresh
// token in memory only, so concurrent refreshes or transient retries from the
// same client return the same successor instead of revoking the family.
type refreshGraceEntry struct {
	clientID    string
	resource    string
	grant       string
	nextKey     string
	accessToken string
	refresh     string
	scope       string
	expiresIn   int64
	exp         time.Time
}

// New loads or creates the persisted OAuth state. A missing state file is the
// first-run case and is not an error.
func New(cfg Config) (*Server, error) {
	if cfg.Auth == nil {
		return nil, errors.New("oauth: Config.Auth is required (the consent page has no other way to approve requests)")
	}
	if cfg.Logger == nil {
		cfg.Logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	p := cfg.StatePath
	if p == "" {
		var err error
		p, err = defaultStatePath()
		if err != nil {
			return nil, fmt.Errorf("resolve oauth state path: %w", err)
		}
	}
	if cfg.PublicURL != "" {
		if err := ValidatePublicURL(cfg.PublicURL); err != nil {
			return nil, err
		}
		cfg.PublicURL = strings.TrimSuffix(cfg.PublicURL, "/")
	}
	trustedInput := cfg.TrustedProxies
	if len(trustedInput) == 0 {
		// Default: a same-host or intranet reverse proxy keeps working
		// without any configuration; "none" opts out explicitly.
		trustedInput = []string{"loopback"}
	}
	trusted, err := ParseTrustedProxies(trustedInput)
	if err != nil {
		return nil, fmt.Errorf("trusted proxies: %w", err)
	}
	cfg.TrustedProxies = trustedInput

	persisted, err := loadState(p)
	if err != nil {
		return nil, err
	}
	if persisted == nil {
		persisted = &persistedState{Version: stateVersion}
	}

	priv, err := parseSigningKey(persisted.SigningKeyPEM)
	if err != nil {
		return nil, err
	}
	freshKey := persisted.SigningKeyPEM == ""
	kid := persisted.SigningKeyID
	if kid == "" {
		kid = signingKeyID(priv)
	}
	if freshKey {
		pemBytes, err := marshalSigningKey(priv)
		if err != nil {
			return nil, err
		}
		persisted.Version = stateVersion
		persisted.SigningKeyPEM = pemBytes
		persisted.SigningKeyID = kid
		if err := saveState(p, persisted); err != nil {
			return nil, err
		}
	}

	// Refresh tokens survive restarts (hashes only); auth codes and CSRF
	// tokens are short-lived and stay in memory.
	now := time.Now()
	tokenSource := persisted
	if cfg.TokenSink != nil {
		live, consumedList, err := cfg.TokenSink.Load(now)
		if err != nil {
			return nil, fmt.Errorf("load OAuth tokens from store: %w", err)
		}
		tokenSource = &persistedState{
			RefreshTokens:         live,
			ConsumedRefreshTokens: consumedList,
		}
	}
	refresh, consumed, skipped := restoreRefreshTokens(tokenSource, now)
	if skipped > 0 {
		cfg.Logger.Warn("ignored malformed refresh token entries in oauth state", "count", skipped)
	}

	s := &Server{
		cfg:             cfg,
		logger:          cfg.Logger,
		auth:            cfg.Auth,
		key:             priv,
		kid:             kid,
		clients:         map[string]registeredClient{},
		statePath:       p,
		tokenSink:       cfg.TokenSink,
		trusted:         trusted,
		authCodes:       map[string]*authCode{},
		refresh:         refresh,
		csrfTokens:      map[string]csrfEntry{},
		consumed:        consumed,
		refreshGrace:    map[string]refreshGraceEntry{},
		refreshGraceTTL: defaultRefreshGraceTTL,
	}
	for _, c := range persisted.Clients {
		s.clients[c.ClientID] = c
	}
	return s, nil
}

// Issuer returns the authorization-server issuer and resource identifier for
// the request. When Config.PublicURL is set, it always wins. Otherwise the
// issuer is derived from the request's Host header, which must be syntactically
// valid (no userinfo, no control characters, no quotes); an unusable Host
// yields a loopback fallback rather than an attacker-chosen origin. The
// scheme is https only when the connection itself is TLS, or when the peer is
// a trusted proxy that sets a valid X-Forwarded-Proto header
// (Config.TrustedProxies).
// SetEphemeralIssuer registers a runtime-only issuer override for exact host
// matches (for example an active Quick Tunnel). Passing an empty host or
// issuerURL clears the override without modifying Config.PublicURL.
func (s *Server) SetEphemeralIssuer(host, issuerURL string) {
	h := strings.ToLower(strings.TrimSpace(host))
	u := strings.TrimRight(strings.TrimSpace(issuerURL), "/")
	s.ephemeralMu.Lock()
	if h == "" || u == "" {
		s.ephemeralHost = ""
		s.ephemeralIssuer = ""
	} else {
		s.ephemeralHost = h
		s.ephemeralIssuer = u
	}
	s.ephemeralMu.Unlock()
}

// SetPublicURL updates the static OAuth issuer URL at runtime without a server
// restart. An empty string clears it so the issuer is derived from the request
// (or the active ephemeral Quick Tunnel override).
func (s *Server) SetPublicURL(raw string) error {
	v := strings.TrimSpace(raw)
	if v != "" {
		if err := ValidatePublicURL(v); err != nil {
			return err
		}
		v = strings.TrimSuffix(v, "/")
	}
	s.ephemeralMu.Lock()
	s.cfg.PublicURL = v
	s.ephemeralMu.Unlock()
	return nil
}

func (s *Server) Issuer(r *http.Request) string {
	s.ephemeralMu.RLock()
	eh, ei, pub := s.ephemeralHost, s.ephemeralIssuer, s.cfg.PublicURL
	s.ephemeralMu.RUnlock()
	if eh != "" && ei != "" && strings.EqualFold(strings.TrimSpace(r.Host), eh) {
		return ei
	}
	if pub != "" {
		return pub
	}
	scheme := "http"
	if r.TLS != nil {
		scheme = "https"
	} else if p := strings.ToLower(strings.TrimSpace(r.Header.Get("X-Forwarded-Proto"))); (p == "http" || p == "https") && s.peerTrusted(r) {
		scheme = p
	}
	host := r.Host
	if !validRequestHost(host) {
		host = "127.0.0.1"
	}
	return scheme + "://" + host
}

// SetTrustedProxies replaces the trusted proxy list at runtime. Invalid
// entries return an error and leave the previous list unchanged.
func (s *Server) SetTrustedProxies(list []string) error {
	if len(list) == 0 {
		list = []string{"loopback"}
	}
	nets, err := ParseTrustedProxies(list)
	if err != nil {
		return err
	}
	s.trustedMu.Lock()
	s.trusted = nets
	s.trustedMu.Unlock()
	return nil
}

// peerTrusted reports whether the direct peer of the connection is one of the
// configured trusted proxies. Unparsable or missing RemoteAddr is untrusted.
func (s *Server) peerTrusted(r *http.Request) bool {
	ip, ok := peerIP(r.RemoteAddr)
	return ok && s.isTrustedPeer(ip)
}

func (s *Server) isTrustedPeer(ip net.IP) bool {
	if ip == nil {
		return false
	}
	s.trustedMu.RLock()
	trusted := s.trusted
	ok := isTrustedProxy(trusted, ip)
	s.trustedMu.RUnlock()
	return ok
}

// GuardHost rejects requests with a Host header that cannot be embedded
// safely in URLs, headers or JSON. Wrap a mux with it so every handler in
// the process rejects such requests uniformly.
func GuardHost(next http.Handler) http.Handler {
	// Portable host validation lives in the mayamcp appliance module.
	return applianceoauth.GuardHost(next)
}

// validRequestHost reports whether host (with optional port) is a syntactically
// valid Host header: a DNS name, IPv4 literal or bracketed IPv6 literal with
// digits-only port, containing no characters that could break out of a URL,
// header value or JSON string.
func validRequestHost(host string) bool {
	return applianceoauth.ValidRequestHost(host)
}

// resourceMetadataURL is the absolute URL clients use to find this server's
// protected-resource metadata.
func (s *Server) resourceMetadataURL(r *http.Request) string {
	return s.Issuer(r) + "/.well-known/oauth-protected-resource"
}

func (s *Server) RegisterRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /.well-known/oauth-protected-resource", s.handleProtectedResourceMetadata)
	mux.HandleFunc("GET /.well-known/oauth-authorization-server", s.handleAuthorizationServerMetadata)
	mux.HandleFunc("GET /.well-known/openid-configuration", s.handleAuthorizationServerMetadata)
	mux.HandleFunc("GET /oauth/jwks.json", s.handleJWKS)
	mux.HandleFunc("POST /oauth/register", s.handleRegister)
	mux.HandleFunc("GET /oauth/authorize", s.handleAuthorize)
	mux.HandleFunc("POST /oauth/authorize", s.handleAuthorizeSubmit)
	mux.HandleFunc("POST /oauth/token", s.handleToken)
}

// ClientCount reports how many clients have registered. Exposed for tests and
// diagnostics; unused by the HTTP layer.
func (s *Server) ClientCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.clients)
}

// randomID returns a base64url-encoded random identifier of nbytes.
func randomID(nbytes int) (string, error) {
	return applianceoauth.RandomID(nbytes)
}

// randomSecret returns the same, but encoded for opaque-token usage.
func randomSecret() (string, error) { return randomID(32) }

// hashSecret is a stable lookup key for opaque tokens held in memory.
func hashSecret(s string) []byte {
	sum := sha256.Sum256([]byte(s))
	return sum[:]
}

// isLoopbackHost reports whether a redirect host is loopback-only.
func isLoopbackHost(host string) bool {
	h, _, err := net.SplitHostPort(host)
	if err != nil {
		h = host
	}
	h = strings.ToLower(strings.Trim(h, "[]"))
	return h == "localhost" || h == "127.0.0.1" || h == "::1"
}

// sessionKey returns a stable, non-reversible identifier for the caller's
// UI session cookie, used to bind CSRF tokens to a session.
func (s *Server) sessionKey(r *http.Request) string {
	if s.auth == nil {
		return ""
	}
	c, err := r.Cookie(s.auth.CookieName())
	if err != nil {
		return ""
	}
	sum := sha256.Sum256([]byte(c.Value))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

const (
	sweepMinInterval       = 15 * time.Second
	sweepForceMapLimit     = 256
	defaultRefreshGraceTTL = 30 * time.Second
)

// sweepExpiredLocked evicts expired authorization codes, refresh tokens, CSRF
// tokens and consumed-grant records. Caller must hold s.mu. Sweeps are
// throttled to avoid O(n) scans on every request unless any map exceeds
// sweepForceMapLimit.
func (s *Server) sweepExpiredLocked(now time.Time) {
	if !s.lastSweep.IsZero() && now.Sub(s.lastSweep) >= 0 && now.Sub(s.lastSweep) < sweepMinInterval {
		if len(s.authCodes) < sweepForceMapLimit &&
			len(s.refresh) < sweepForceMapLimit &&
			len(s.csrfTokens) < sweepForceMapLimit &&
			len(s.consumed) < sweepForceMapLimit &&
			len(s.refreshGrace) < sweepForceMapLimit {
			return
		}
	}
	s.lastSweep = now
	for k, ac := range s.authCodes {
		if now.After(ac.expiresAt) {
			delete(s.authCodes, k)
		}
	}
	for k, rt := range s.refresh {
		if now.After(rt.expiresAt) {
			delete(s.refresh, k)
		}
	}
	for k, exp := range s.csrfTokens {
		if now.After(exp.exp) {
			delete(s.csrfTokens, k)
		}
	}
	for k, cg := range s.consumed {
		if now.After(cg.exp) {
			delete(s.consumed, k)
		}
	}
	for k, ge := range s.refreshGrace {
		if !now.Before(ge.exp) {
			delete(s.refreshGrace, k)
		}
	}
}
