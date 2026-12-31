package oauth

import (
	"bytes"
	"crypto/subtle"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"ngodingmcp/internal/auth"
)

type consentData struct {
	ClientName    string
	ClientID      string
	RedirectURI   string
	State         string
	Scope         string
	Granted       string
	CodeChallenge string
	Resource      string
	NeedsToken    bool
	ErrorMsg      string
	CSRFToken     string
}

// baseConsent fills the consent form fields common to the initial render and
// every re-render after an error.
func baseConsent(in *authorizeInput) consentData {
	return consentData{
		ClientName:    in.client.ClientName,
		ClientID:      in.clientID,
		RedirectURI:   in.redirectURI,
		State:         in.state,
		Scope:         in.scope,
		Granted:       describeOAuthScopes(in.scope),
		CodeChallenge: in.codeChallenge,
		Resource:      in.resource,
	}
}

func describeOAuthScopes(scope string) string {
	m := auth.MapOAuthScope(scope)
	names := []string{}
	for _, pair := range []struct {
		scope auth.Scope
		label string
	}{
		{auth.ScopeRead, "read"},
		{auth.ScopeWrite, "write"},
		{auth.ScopeRun, "run"},
		{auth.ScopeAdmin, "admin"},
	} {
		if m[pair.scope] {
			names = append(names, pair.label)
		}
	}
	if len(names) == 0 {
		return "none"
	}
	return strings.Join(names, ", ")
}

// authorizeInput is the validated subset of the authorization request.
type authorizeInput struct {
	client        registeredClient
	clientID      string
	redirectURI   string
	state         string
	scope         string
	codeChallenge string
	resource      string
}

// parseAuthorize validates an incoming authorization request. The returned
// input is only valid when err is nil.
func (s *Server) parseAuthorize(r *http.Request, q url.Values) (*authorizeInput, error) {
	clientID := strings.TrimSpace(q.Get("client_id"))
	redirectURI := strings.TrimSpace(q.Get("redirect_uri"))
	responseType := strings.TrimSpace(q.Get("response_type"))
	codeChallenge := strings.TrimSpace(q.Get("code_challenge"))
	method := strings.TrimSpace(q.Get("code_challenge_method"))
	state := q.Get("state")
	scope := strings.TrimSpace(q.Get("scope"))
	resource := strings.TrimSpace(q.Get("resource"))

	if responseType != "code" {
		return nil, fmt.Errorf("response_type must be \"code\"")
	}
	if clientID == "" {
		return nil, fmt.Errorf("client_id is required")
	}
	s.mu.Lock()
	client, ok := s.clients[clientID]
	s.mu.Unlock()
	if !ok {
		return nil, fmt.Errorf("unknown client_id")
	}

	// Exact redirect URI match against the registered list.
	if redirectURI == "" {
		return nil, fmt.Errorf("redirect_uri is required")
	}
	matched := false
	for _, uri := range client.RedirectURIs {
		if uri == redirectURI {
			matched = true
			break
		}
	}
	if !matched {
		return nil, fmt.Errorf("redirect_uri does not exactly match a registered URI")
	}

	if codeChallenge == "" {
		return nil, fmt.Errorf("code_challenge is required")
	}
	if method == "" || method == "S256" {
		method = "S256"
	} else {
		return nil, fmt.Errorf("code_challenge_method must be \"S256\"")
	}
	if len(codeChallenge) < 43 || len(codeChallenge) > 128 {
		return nil, fmt.Errorf("code_challenge is malformed")
	}
	for i := 0; i < len(codeChallenge); i++ {
		c := codeChallenge[i]
		ok := c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-' || c == '_'
		if !ok {
			return nil, fmt.Errorf("code_challenge is malformed")
		}
	}

	if scope == "" {
		scope = "mcp"
	}
	for _, sc := range strings.Fields(scope) {
		if !auth.IsOAuthScopeToken(sc) {
			return nil, fmt.Errorf("unsupported scope %q", sc)
		}
	}

	issuer := s.Issuer(r)
	resource = canonicalResource(issuer, resource)
	if resource == "" {
		return nil, fmt.Errorf("resource does not match this server")
	}

	return &authorizeInput{
		client:        client,
		clientID:      clientID,
		redirectURI:   redirectURI,
		state:         state,
		scope:         scope,
		codeChallenge: codeChallenge,
		resource:      resource,
	}, nil
}

// redirectError redirects the agent to the client's redirect_uri with an OAuth
// error, carrying state and iss when available.
func (s *Server) redirectError(w http.ResponseWriter, r *http.Request, redirectURI, state, code, desc string) {
	u, err := url.Parse(redirectURI)
	if err != nil {
		http.Error(w, "invalid redirect_uri", http.StatusBadRequest)
		return
	}
	q := u.Query()
	q.Set("error", code)
	if desc != "" {
		q.Set("error_description", desc)
	}
	if state != "" {
		q.Set("state", state)
	}
	q.Set("iss", s.Issuer(r))
	u.RawQuery = q.Encode()
	message := "Authorization failed."
	if desc != "" {
		message = "Authorization failed: " + desc
	}
	s.renderRedirect(w, u.String(), message)
}

// handleAuthorize renders the consent page.
func (s *Server) handleAuthorize(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	s.sweepExpiredLocked(time.Now())
	s.mu.Unlock()
	q := r.URL.Query()

	in, err := s.parseAuthorize(r, q)
	if err != nil {
		// Invalid requests must not redirect to unvalidated URIs.
		http.Error(w, "authorization request invalid: "+err.Error(), http.StatusBadRequest)
		return
	}

	data := baseConsent(in)
	// Once per-client tokens exist, an explicit token is required even when
	// the browser is signed in to the Web UI: leaving the field blank would
	// silently bind the connector to the shared session instead of the
	// client token the administrator intended to use.
	hasSession := s.hasSession(r)
	data.NeedsToken = !hasSession || (s.auth != nil && s.auth.HasClientTokens())
	if hasSession {
		// Bind a single-use CSRF token to the session for the consent
		// form. Without a session the shared token in the form is the
		// secret instead.
		if csrf := s.issueCSRFToken(s.sessionKey(r)); csrf != "" {
			data.CSRFToken = csrf
		}
	}
	s.renderConsent(w, data, nil)
}

// handleAuthorizeSubmit approves or denies an authorization request. Without
// per-client tokens, approval requires either a valid session cookie plus its
// CSRF token, or the token in the form. Once per-client tokens are configured,
// an explicit token entry is required even for a signed-in session.
func (s *Server) issueCSRFToken(session string) string {
	csrf, err := randomID(16)
	if err != nil {
		return ""
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.csrfTokens) >= 4096 {
		s.sweepExpiredLocked(time.Now())
	}
	if len(s.csrfTokens) >= 4096 {
		return ""
	}
	s.csrfTokens[csrf] = csrfEntry{session: session, exp: time.Now().Add(10 * time.Minute)}
	return csrf
}

func (s *Server) handleAuthorizeSubmit(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	s.sweepExpiredLocked(time.Now())
	s.mu.Unlock()
	r.Body = http.MaxBytesReader(w, r.Body, 16<<10)
	if err := r.ParseForm(); err != nil {
		http.Error(w, "malformed form", http.StatusBadRequest)
		return
	}
	q := url.Values{
		"client_id":             {r.PostForm.Get("client_id")},
		"redirect_uri":          {r.PostForm.Get("redirect_uri")},
		"response_type":         {"code"},
		"code_challenge":        {r.PostForm.Get("code_challenge")},
		"code_challenge_method": {"S256"},
		"state":                 {r.PostForm.Get("state")},
		"scope":                 {r.PostForm.Get("scope")},
		"resource":              {r.PostForm.Get("resource")},
	}
	in, err := s.parseAuthorize(r, q)
	if err != nil {
		http.Error(w, "authorization request invalid: "+err.Error(), http.StatusBadRequest)
		return
	}

	csrfToken := r.PostForm.Get("csrf_token")
	hasSession := s.hasSession(r)
	if csrfToken != "" {
		// The page was rendered for a signed-in session and carries a
		// single-use CSRF token bound to it.
		if !hasSession {
			// The session expired or was revoked between loading the
			// page and submitting it. Fall back to the token form
			// instead of a dead end.
			data := baseConsent(in)
			data.NeedsToken = true
			data.ErrorMsg = "Session expired. Enter the server token to continue."
			s.renderConsent(w, data, nil)
			return
		}
		csrfOK := false
		s.mu.Lock()
		entry, ok := s.csrfTokens[csrfToken]
		if ok {
			delete(s.csrfTokens, csrfToken)
			csrfOK = !time.Now().After(entry.exp) && subtle.ConstantTimeCompare([]byte(entry.session), []byte(s.sessionKey(r))) == 1
		}
		s.mu.Unlock()
		if !csrfOK {
			// Re-render the consent with a fresh CSRF token and an
			// inline error instead of a dead-end plain-text 403; the
			// user can approve in one more click.
			data := baseConsent(in)
			if freshCSRF := s.issueCSRFToken(s.sessionKey(r)); freshCSRF != "" {
				data.CSRFToken = freshCSRF
			}
			data.NeedsToken = s.auth != nil && s.auth.HasClientTokens()
			data.ErrorMsg = "Session expired, please try again."
			s.renderConsent(w, data, nil)
			return
		}
	}

	decision := r.PostForm.Get("decision")
	if decision == "deny" {
		s.redirectError(w, r, in.redirectURI, in.state, "access_denied", "user denied the request")
		return
	}
	if decision != "approve" {
		http.Error(w, "unknown decision", http.StatusBadRequest)
		return
	}

	// Approval requires authentication. A form rendered without a session
	// (the token form) is authenticated by the shared or a client token even
	// when the browser now sends a session cookie: the cross-site GET that
	// rendered it may not have carried the SameSite cookie, so that page had
	// no CSRF token to send back. When per-client tokens exist, the token
	// field is mandatory so approval never silently falls back to the shared
	// Web UI session.
	sessionID := ""
	token := strings.TrimSpace(r.PostForm.Get("token"))
	needsToken := csrfToken == "" || token != "" || (s.auth != nil && s.auth.HasClientTokens())
	if needsToken {
		if s.auth == nil {
			data := baseConsent(in)
			data.NeedsToken = true
			data.ErrorMsg = "Invalid token. Try again."
			s.renderConsent(w, data, nil)
			return
		}
		if s.auth.HeaderThrottled(r) {
			http.Error(w, "too many failed token attempts; try again later", http.StatusTooManyRequests)
			return
		}
		clientSession, _, ok := s.auth.MatchToken(token)
		if !ok && csrfToken == "" {
			// Also accept the dedicated Web UI Admin Password when no session
			// cookie is present on the consent POST.
			ok = s.auth.ValidateWebLogin(r.PostForm.Get("token"))
		}
		if !ok {
			if s.auth.RecordHeaderFailure(r) {
				http.Error(w, "too many failed token attempts; try again later", http.StatusTooManyRequests)
				return
			}
			data := baseConsent(in)
			data.NeedsToken = csrfToken == "" || s.auth.HasClientTokens()
			if csrfToken != "" {
				// The CSRF token was consumed above; issue a fresh one so
				// the user can retry on the re-rendered page.
				if freshCSRF := s.issueCSRFToken(s.sessionKey(r)); freshCSRF != "" {
					data.CSRFToken = freshCSRF
				}
			}
			data.ErrorMsg = "Invalid token. Try again."
			s.renderConsent(w, data, nil)
			return
		}
		s.auth.ClearHeaderFailures(r)
		// A per-client token binds the OAuth grant to that client's
		// workspace session; the main token keeps the shared default.
		sessionID = clientSession
	}

	code, err := randomID(32)
	if err != nil {
		http.Error(w, "could not issue code", http.StatusInternalServerError)
		return
	}
	s.mu.Lock()
	now := time.Now()
	if len(s.authCodes) >= 4096 {
		s.sweepExpiredLocked(now)
	}
	if len(s.authCodes) >= 4096 {
		s.mu.Unlock()
		http.Error(w, "too many pending authorizations", http.StatusServiceUnavailable)
		return
	}
	s.authCodes[string(hashSecret(code))] = &authCode{
		clientID:      in.clientID,
		redirectURI:   in.redirectURI,
		codeChallenge: in.codeChallenge,
		scope:         in.scope,
		resource:      in.resource,
		sessionID:     sessionID,
		issuedAt:      now,
		expiresAt:     now.Add(authCodeTTL),
	}
	s.mu.Unlock()

	u, err := url.Parse(in.redirectURI)
	if err != nil {
		http.Error(w, "invalid redirect_uri", http.StatusBadRequest)
		return
	}
	qq := u.Query()
	qq.Set("code", code)
	if in.state != "" {
		qq.Set("state", in.state)
	}
	qq.Set("iss", s.Issuer(r))
	u.RawQuery = qq.Encode()
	s.renderRedirect(w, u.String(), "Authorization complete. Returning to the application…")
}

// hasSession reports whether the request carries a valid interactive UI admin
// session cookie. Machine credentials and read-only sessions cannot approve
// OAuth consent grants via session bypass.
func (s *Server) hasSession(r *http.Request) bool {
	if s.auth == nil {
		return false
	}
	p, ok := s.auth.AuthenticateRequest(r)
	return ok && p.Method == "ui_session" && p.Has(auth.ScopeAdmin)
}

// consentCSP builds the Content-Security-Policy for the consent page.
//
// Chrome applies form-action to every hop of the navigation started by a form
// submission, not just to the form's action URL. The consent form posts to
// /oauth/authorize ('self'), and that handler then redirects to the client's
// registered redirect_uri. Without whitelisting that origin the browser
// cancels the final redirect and the consent page looks like it did nothing.
// The redirect URI is exact-matched against the registered list before the
// page is rendered, so allowing its origin does not widen the policy beyond
// what the client already registered.
func consentCSP(redirectURI string) string {
	const base = "default-src 'self'; script-src 'self'; style-src 'self'; " +
		"img-src 'self' data:; connect-src 'self'; frame-ancestors 'none'; base-uri 'self'"
	formAction := "'self'"
	if u, err := url.Parse(redirectURI); err == nil && u.Scheme != "" && u.Host != "" {
		formAction += " " + u.Scheme + "://" + u.Host
	}
	return base + "; form-action " + formAction
}

// renderRedirect renders a small interstitial that forwards the browser to
// target with a meta refresh and a visible link.
//
// A 302 would be the natural response, but Chrome applies the consent page's
// form-action CSP to redirects that follow the form submission. If the browser
// or a content blocker cancels that hop, the consent page appears to do
// nothing. A plain 200 document with a meta refresh is not a redirect, so
// form-action does not apply to it, and the link gives the user a fallback
// when even the automatic hop is blocked.
func (s *Server) renderRedirect(w http.ResponseWriter, target, message string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'self'; base-uri 'none'")
	var buf bytes.Buffer
	err := redirectTemplate().Execute(&buf, struct {
		URL     string
		Message string
	}{target, message})
	if err != nil {
		http.Error(w, "could not render redirect page", http.StatusInternalServerError)
		return
	}
	_, _ = buf.WriteTo(w)
}

// renderConsent renders the consent page.
func (s *Server) renderConsent(w http.ResponseWriter, data consentData, err error) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Security-Policy", consentCSP(data.RedirectURI))
	var buf bytes.Buffer
	if err := consentTemplate().Execute(&buf, data); err != nil {
		http.Error(w, "could not render consent page", http.StatusInternalServerError)
		return
	}
	_, _ = buf.WriteTo(w)
}
