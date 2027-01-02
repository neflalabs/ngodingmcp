package webui

import (
	"encoding/binary"
	"fmt"
	"net"
	"net/http"
	"strings"
	"time"
)

const cookieMaxAge = 7 * 24 * 60 * 60 // seconds

// loginAttempts tracks consecutive failed logins from one IP for throttling.
type loginAttempts struct {
	failures int
	window   time.Time // when the current penalty window expires
}

const (
	loginMaxFailures = 5
	loginWindow      = time.Minute
)

// LoginPage serves the login form.
func (u *UI) LoginPage(w http.ResponseWriter, r *http.Request) {
	if u.NeedsOnboarding() {
		http.Redirect(w, r, "/onboarding", http.StatusSeeOther)
		return
	}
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
		var oldestKey string
		var oldestWindow time.Time
		for k, entry := range u.loginFailures {
			if !now.Before(entry.window) {
				delete(u.loginFailures, k)
			} else if k != key && (oldestKey == "" || entry.window.Before(oldestWindow)) {
				oldestKey = k
				oldestWindow = entry.window
			}
		}
		if len(u.loginFailures) > 4096 && oldestKey != "" {
			delete(u.loginFailures, oldestKey)
		}
	}
	return false
}

func (u *UI) clearLoginFailures(key string) {
	u.loginMu.Lock()
	defer u.loginMu.Unlock()
	delete(u.loginFailures, key)
}

// clientIP returns the apparent client IP, honoring CF-Connecting-IP,
// X-Forwarded-For, and X-Real-IP (in that order) only when the direct peer
// is in trustedProxies.
func (u *UI) clientIP(r *http.Request) string {
	if u != nil && u.peerTrusted(r) {
		if cf := strings.TrimSpace(r.Header.Get("CF-Connecting-IP")); cf != "" {
			if ip := net.ParseIP(cf); ip != nil {
				return ip.String()
			}
		}
		if xff := r.Header.Get("X-Forwarded-For"); xff != "" {
			if first, _, _ := strings.Cut(xff, ","); first != "" {
				if ip := net.ParseIP(strings.TrimSpace(first)); ip != nil {
					return ip.String()
				}
			}
		}
		if xri := strings.TrimSpace(r.Header.Get("X-Real-IP")); xri != "" {
			if ip := net.ParseIP(xri); ip != nil {
				return ip.String()
			}
		}
	}
	return clientIP(r)
}

// clientIP returns the direct peer IP without trusting proxy headers.
func clientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

type tokenCheckResult int

const (
	tokenCheckOK tokenCheckResult = iota
	tokenCheckInvalid
	tokenCheckThrottled
)

func (u *UI) verifyTokenWithThrottle(key, secret string) tokenCheckResult {
	if u.loginThrottled(key) {
		return tokenCheckThrottled
	}
	// Do NOT TrimSpace human passphrases when verifying the admin password hash.
	if u.auth.ValidateWebLogin(secret) {
		u.clearLoginFailures(key)
		return tokenCheckOK
	}
	if u.recordFailedLogin(key) {
		return tokenCheckThrottled
	}
	return tokenCheckInvalid
}

// LoginSubmit validates the submitted token and sets the session cookie.
func (u *UI) LoginSubmit(w http.ResponseWriter, r *http.Request) {
	key := throttleKey(u.clientIP(r))
	if u.loginThrottled(key) {
		http.Error(w, "too many failed logins; try again in a minute", http.StatusTooManyRequests)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 4096)
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}
	switch u.verifyTokenWithThrottle(key, r.PostFormValue("token")) {
	case tokenCheckThrottled:
		http.Error(w, "too many failed logins; try again in a minute", http.StatusTooManyRequests)
		return
	case tokenCheckInvalid:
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
	secure := r.TLS != nil || (strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https") && u.peerTrusted(r))
	http.SetCookie(w, &http.Cookie{
		Name:     u.auth.CookieName(),
		Value:    "",
		Path:     "/",
		MaxAge:   -1,
		HttpOnly: true,
		Secure:   secure,
		SameSite: http.SameSiteLaxMode,
	})
	http.Redirect(w, r, "/login", http.StatusSeeOther)
}
