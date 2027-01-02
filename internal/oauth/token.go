package oauth

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const maxTokenBody = 16 << 10

type tokenResponse struct {
	AccessToken  string `json:"access_token"`
	TokenType    string `json:"token_type"`
	ExpiresIn    int64  `json:"expires_in"`
	Scope        string `json:"scope"`
	RefreshToken string `json:"refresh_token,omitempty"`
}

func writeTokenError(w http.ResponseWriter, status int, code, desc string) {
	writeJSON(w, status, map[string]any{
		"error":             code,
		"error_description": desc,
	})
}

// validCodeVerifier enforces RFC 7636 §4.1: 43–128 characters from the
// unreserved set.
func validCodeVerifier(v string) error {
	if len(v) < 43 || len(v) > 128 {
		return fmt.Errorf("code_verifier must be 43-128 characters")
	}
	for _, c := range v {
		ok := c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' ||
			c == '-' || c == '.' || c == '_' || c == '~'
		if !ok {
			return fmt.Errorf("code_verifier contains invalid characters")
		}
	}
	return nil
}

// handleToken implements POST /oauth/token for the authorization_code and
// refresh_token grants. PKCE (S256) is mandatory for the code exchange.
func (s *Server) handleToken(w http.ResponseWriter, r *http.Request) {
	if ct := r.Header.Get("Content-Type"); ct != "" {
		mt, _, err := mime.ParseMediaType(ct)
		if err != nil || mt != "application/x-www-form-urlencoded" {
			writeTokenError(w, http.StatusUnsupportedMediaType, "invalid_request", "Content-Type must be application/x-www-form-urlencoded")
			return
		}
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxTokenBody)
	body, err := io.ReadAll(r.Body)
	if err != nil {
		writeTokenError(w, http.StatusRequestEntityTooLarge, "invalid_request", "request too large")
		return
	}
	form, err := url.ParseQuery(string(body))
	if err != nil {
		writeTokenError(w, http.StatusBadRequest, "invalid_request", "request body must be application/x-www-form-urlencoded")
		return
	}

	grantType := form.Get("grant_type")
	s.logger.Info("oauth token request", "grant_type", grantType, "clientID", strings.TrimSpace(form.Get("client_id")))
	switch grantType {
	case "authorization_code":
		s.handleAuthorizationCodeGrant(w, r, form)
	case "refresh_token":
		s.handleRefreshTokenGrant(w, r, form)
	default:
		writeTokenError(w, http.StatusBadRequest, "unsupported_grant_type",
			"grant_type must be authorization_code or refresh_token")
	}
}

// issueTokenPairFor issues an access token and refresh token for issuer.
// grant identifies the grant family the refresh token belongs to; the empty
// string starts a new family (authorization_code grant). resource is bound
// as the access token audience (RFC 8707).
func (s *Server) issueTokenPairFor(issuer, clientID, scope, grant, resource, sessionID string) (*tokenResponse, error) {
	if grant == "" {
		var err error
		grant, err = randomID(16)
		if err != nil {
			return nil, err
		}
	}
	access, err := issueAccessToken(s.key, issuer, scope, resource, sessionID)
	if err != nil {
		return nil, err
	}
	rawRefresh, err := randomSecret()
	if err != nil {
		return nil, err
	}
	now := time.Now()
	s.mu.Lock()
	var prevLastUsed int64
	if c, ok := s.clients[clientID]; ok {
		prevLastUsed = c.LastUsedAt
	}
	s.storeRefreshTokenLocked(clientID, scope, grant, resource, rawRefresh, sessionID, now)
	st, snapErr := s.snapshotStateLocked()
	s.mu.Unlock()
	if snapErr != nil {
		s.logger.Warn("persist oauth state", "event", "issue", "err", snapErr)
		s.mu.Lock()
		delete(s.refresh, string(hashSecret(rawRefresh)))
		if c, ok := s.clients[clientID]; ok {
			c.LastUsedAt = prevLastUsed
			s.clients[clientID] = c
		}
		s.mu.Unlock()
		return nil, fmt.Errorf("persist oauth state: %w", snapErr)
	}
	if err := s.persistSnapshot(st); err != nil {
		s.logger.Warn("persist oauth state", "event", "issue", "err", err)
		s.mu.Lock()
		delete(s.refresh, string(hashSecret(rawRefresh)))
		if c, ok := s.clients[clientID]; ok {
			c.LastUsedAt = prevLastUsed
			s.clients[clientID] = c
		}
		s.mu.Unlock()
		return nil, fmt.Errorf("persist oauth state: %w", err)
	}

	return &tokenResponse{
		AccessToken:  access,
		TokenType:    "Bearer",
		ExpiresIn:    int64(accessTokenTTL / time.Second),
		Scope:        scope,
		RefreshToken: rawRefresh,
	}, nil
}

// storeRefreshTokenLocked records a newly issued refresh token and marks the
// client used. Caller must hold s.mu. Keeping the whole rotate under one lock
// stops a replay from being detected before its successor is stored.
func (s *Server) storeRefreshTokenLocked(clientID, scope, grant, resource, rawRefresh, sessionID string, now time.Time) {
	s.sweepExpiredLocked(now)
	s.refresh[string(hashSecret(rawRefresh))] = &refreshToken{
		clientID:  clientID,
		scope:     scope,
		grant:     grant,
		resource:  resource,
		sessionID: sessionID,
		expiresAt: now.Add(refreshTokenTTL),
	}
	if c, ok := s.clients[clientID]; ok {
		c.LastUsedAt = now.Unix()
		s.clients[clientID] = c
	}
}

func (s *Server) handleAuthorizationCodeGrant(w http.ResponseWriter, r *http.Request, form url.Values) {
	issuer := s.Issuer(r)

	clientID := strings.TrimSpace(form.Get("client_id"))
	code := strings.TrimSpace(form.Get("code"))
	redirectURI := strings.TrimSpace(form.Get("redirect_uri"))
	codeVerifier := strings.TrimSpace(form.Get("code_verifier"))
	resource := strings.TrimSpace(form.Get("resource"))

	if clientID == "" || code == "" || redirectURI == "" || codeVerifier == "" {
		writeTokenError(w, http.StatusBadRequest, "invalid_request",
			"client_id, code, redirect_uri and code_verifier are required")
		return
	}
	if err := validCodeVerifier(codeVerifier); err != nil {
		writeTokenError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}

	s.mu.Lock()
	_, clientKnown := s.clients[clientID]
	ac, ok := s.authCodes[string(hashSecret(code))]
	if ok {
		// Single-use: consume whether valid or not.
		delete(s.authCodes, string(hashSecret(code)))
	}
	s.mu.Unlock()

	if !clientKnown {
		writeTokenError(w, http.StatusBadRequest, "invalid_grant", "unknown or evicted client")
		return
	}
	if !ok {
		writeTokenError(w, http.StatusBadRequest, "invalid_grant",
			"authorization code is invalid or was already used")
		return
	}
	if time.Now().After(ac.expiresAt) {
		writeTokenError(w, http.StatusBadRequest, "invalid_grant", "authorization code expired")
		return
	}
	if ac.clientID != clientID || ac.redirectURI != redirectURI {
		writeTokenError(w, http.StatusBadRequest, "invalid_grant",
			"authorization code was not issued to this client or redirect_uri")
		return
	}

	// PKCE check: BASE64URL(SHA256(verifier)) == stored challenge.
	sum := sha256.Sum256([]byte(codeVerifier))
	derived := base64.RawURLEncoding.EncodeToString(sum[:])
	if subtle.ConstantTimeCompare([]byte(derived), []byte(ac.codeChallenge)) != 1 {
		writeTokenError(w, http.StatusBadRequest, "invalid_grant", "PKCE verification failed")
		return
	}

	// Resource validation (RFC 8707): accept the bare issuer origin or the
	// full /mcp endpoint; anything else is invalid_target. Empty defaults to
	// the origin. The token request must match the resource that was
	// authorized at consent.
	resource = canonicalResource(issuer, resource)
	if resource == "" {
		writeTokenError(w, http.StatusBadRequest, "invalid_target",
			"resource does not identify this server")
		return
	}
	if ac.resource != "" && resource != ac.resource {
		writeTokenError(w, http.StatusBadRequest, "invalid_target",
			"resource does not match the authorized resource")
		return
	}

	resp, err := s.issueTokenPairFor(issuer, clientID, ac.scope, "", resource, ac.sessionID)
	if err != nil {
		writeTokenError(w, http.StatusInternalServerError, "server_error", "could not issue token")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"access_token":  resp.AccessToken,
		"token_type":    resp.TokenType,
		"expires_in":    resp.ExpiresIn,
		"scope":         resp.Scope,
		"refresh_token": resp.RefreshToken,
	})
}

func (s *Server) handleRefreshTokenGrant(w http.ResponseWriter, r *http.Request, form url.Values) {
	issuer := s.Issuer(r)

	clientID := strings.TrimSpace(form.Get("client_id"))
	rawRefresh := strings.TrimSpace(form.Get("refresh_token"))
	resource := strings.TrimSpace(form.Get("resource"))

	if clientID == "" || rawRefresh == "" {
		writeTokenError(w, http.StatusBadRequest, "invalid_request",
			"client_id and refresh_token are required")
		return
	}
	resource = canonicalResource(issuer, resource)
	if resource == "" {
		writeTokenError(w, http.StatusBadRequest, "invalid_target",
			"resource does not identify this server")
		return
	}

	key := string(hashSecret(rawRefresh))
	now := time.Now()

	// One critical section for the whole rotation: consume, detect replay,
	// and store the successor. Otherwise a replay arriving in the gap can
	// revoke the family before the successor exists and miss it.
	s.mu.Lock()
	if _, clientKnown := s.clients[clientID]; !clientKnown {
		s.mu.Unlock()
		writeTokenError(w, http.StatusBadRequest, "invalid_grant", "unknown or evicted client")
		return
	}
	rt, ok := s.refresh[key]
	if !ok {
		// Allow idempotent retries from the same client/resource within the
		// short in-memory grace window while the successor token is still live.
		if ge, inGrace := s.refreshGrace[key]; inGrace && now.Before(ge.exp) {
			if ge.clientID == clientID && ge.resource == resource {
				if _, successorLive := s.refresh[ge.nextKey]; successorLive {
					s.mu.Unlock()
					s.logger.Info("refresh token reused within grace window; returned successor", "clientID", clientID)
					writeJSON(w, http.StatusOK, map[string]any{
						"access_token":  ge.accessToken,
						"token_type":    "Bearer",
						"expires_in":    ge.expiresIn,
						"scope":         ge.scope,
						"refresh_token": ge.refresh,
					})
					return
				}
			}
			delete(s.refreshGrace, key)
		}
		// A refresh token that was already used is evidence of theft
		// (RFC 6819 §5.2.2.3): revoke its whole family, so the attacker's
		// successor tokens die too.
		var snap *stateSnapshot
		var snapErr error
		var revokedEntries map[string]*refreshToken
		if cg, seen := s.consumed[key]; seen {
			revokedEntries = make(map[string]*refreshToken)
			for k, t := range s.refresh {
				if t.grant == cg.grant {
					revokedEntries[k] = t
					delete(s.refresh, k)
				}
			}
			for k, ge := range s.refreshGrace {
				if ge.grant == cg.grant {
					delete(s.refreshGrace, k)
				}
			}
			if len(revokedEntries) > 0 {
				snap, snapErr = s.snapshotStateLocked()
			}
			s.logger.Warn("refresh token reuse detected; revoked token family", "clientID", clientID, "revoked", len(revokedEntries))
		}
		s.mu.Unlock()
		if snapErr != nil {
			s.logger.Warn("persist oauth state", "event", "revoke", "err", snapErr)
			writeTokenError(w, http.StatusInternalServerError, "server_error", "could not persist token revocation")
			return
		} else if snap != nil {
			if err := s.persistSnapshot(snap); err != nil {
				s.logger.Warn("persist oauth state", "event", "revoke", "err", err)
				writeTokenError(w, http.StatusInternalServerError, "server_error", "could not persist token revocation")
				return
			}
		}
		writeTokenError(w, http.StatusBadRequest, "invalid_grant",
			"refresh token is invalid or was already used")
		return
	}

	if now.After(rt.expiresAt) {
		delete(s.refresh, key)
		snap, snapErr := s.snapshotStateLocked()
		s.mu.Unlock()
		if snapErr != nil {
			s.logger.Warn("persist oauth state", "event", "expire", "err", snapErr)
			writeTokenError(w, http.StatusInternalServerError, "server_error", "could not persist token expiry")
			return
		} else if err := s.persistSnapshot(snap); err != nil {
			s.logger.Warn("persist oauth state", "event", "expire", "err", err)
			writeTokenError(w, http.StatusInternalServerError, "server_error", "could not persist token expiry")
			return
		}
		writeTokenError(w, http.StatusBadRequest, "invalid_grant", "refresh token expired")
		return
	}
	if rt.clientID != clientID {
		s.mu.Unlock()
		writeTokenError(w, http.StatusBadRequest, "invalid_grant",
			"refresh token was not issued to this client")
		return
	}
	if rt.resource != "" && resource != rt.resource {
		s.mu.Unlock()
		writeTokenError(w, http.StatusBadRequest, "invalid_target",
			"refresh token does not match the authorized resource")
		return
	}
	if rt.sessionID != "" && (s.auth == nil || !s.auth.HasClientSession(rt.sessionID)) {
		delete(s.refresh, key)
		snap, snapErr := s.snapshotStateLocked()
		s.mu.Unlock()
		if snapErr != nil {
			s.logger.Warn("persist oauth state", "event", "revoke", "err", snapErr)
			writeTokenError(w, http.StatusInternalServerError, "server_error", "could not persist token revocation")
			return
		} else if err := s.persistSnapshot(snap); err != nil {
			s.logger.Warn("persist oauth state", "event", "revoke", "err", err)
			writeTokenError(w, http.StatusInternalServerError, "server_error", "could not persist token revocation")
			return
		}
		writeTokenError(w, http.StatusBadRequest, "invalid_grant",
			"refresh token session is no longer valid")
		return
	}

	// Generate replacement tokens before mutating s.refresh/s.consumed so a
	// signing or RNG failure never invalidates the caller's current token.
	access, err := issueAccessToken(s.key, issuer, rt.scope, resource, rt.sessionID)
	if err != nil {
		s.mu.Unlock()
		writeTokenError(w, http.StatusInternalServerError, "server_error", "could not issue token")
		return
	}
	genRefresh := randomSecret
	if s.testRandomSecret != nil {
		genRefresh = s.testRandomSecret
	}
	nextRefresh, err := genRefresh()
	if err != nil {
		s.mu.Unlock()
		writeTokenError(w, http.StatusInternalServerError, "server_error", "could not issue token")
		return
	}

	const (
		maxConsumedGlobal    = 8192
		maxConsumedPerFamily = 1024
	)

	// Check replay-marker capacity before consuming the caller's refresh token
	// so unexpired RFC 6819 replay markers are never evicted. Enforce a
	// per-family quota and a distinct-family cap so one noisy client cannot
	// exhaust the cache and block unrelated clients.
	if len(s.consumed) >= maxConsumedGlobal {
		for k, v := range s.consumed {
			if !now.Before(v.exp) {
				delete(s.consumed, k)
			}
		}
		if len(s.consumed) >= maxConsumedGlobal {
			families := make(map[string]struct{}, maxConsumedGlobal)
			thisFamilyCount := 0
			for _, v := range s.consumed {
				families[v.grant] = struct{}{}
				if v.grant == rt.grant {
					thisFamilyCount++
				}
			}
			if thisFamilyCount >= maxConsumedPerFamily || len(families) >= maxConsumedGlobal {
				s.mu.Unlock()
				writeTokenError(w, http.StatusServiceUnavailable, "temporarily_unavailable",
					"refresh replay cache is full; try again shortly")
				return
			}
		}
	}

	// Consume on rotation; a reused token is evidence of theft.
	prevConsumed, hadConsumed := s.consumed[key]
	var prevLastUsed int64
	if c, ok := s.clients[clientID]; ok {
		prevLastUsed = c.LastUsedAt
	}
	nextKey := string(hashSecret(nextRefresh))
	delete(s.refresh, key)
	// Keep the marker for as long as the successor can be used. The
	// presented token may expire much earlier than the token about to be
	// issued, and a sweep must not forget the replay before then.
	s.consumed[key] = consumedGrant{grant: rt.grant, exp: now.Add(refreshTokenTTL)}

	scope := rt.scope
	expiresIn := int64(accessTokenTTL / time.Second)
	s.storeRefreshTokenLocked(clientID, scope, rt.grant, resource, nextRefresh, rt.sessionID, now)
	if s.refreshGraceTTL > 0 {
		if s.refreshGrace == nil {
			s.refreshGrace = make(map[string]refreshGraceEntry)
		}
		s.refreshGrace[key] = refreshGraceEntry{
			clientID:    clientID,
			resource:    resource,
			grant:       rt.grant,
			nextKey:     nextKey,
			accessToken: access,
			refresh:     nextRefresh,
			scope:       scope,
			expiresIn:   expiresIn,
			exp:         now.Add(s.refreshGraceTTL),
		}
	}
	snap, snapErr := s.snapshotStateLocked()
	s.mu.Unlock()
	if snapErr != nil {
		s.logger.Warn("persist oauth state", "event", "issue", "err", snapErr)
		s.rollbackRefreshRotation(key, nextKey, clientID, rt, prevConsumed, hadConsumed, prevLastUsed)
		writeTokenError(w, http.StatusInternalServerError, "server_error", "could not persist rotated token")
		return
	}
	if err := s.persistSnapshot(snap); err != nil {
		s.logger.Warn("persist oauth state", "event", "issue", "err", err)
		s.rollbackRefreshRotation(key, nextKey, clientID, rt, prevConsumed, hadConsumed, prevLastUsed)
		writeTokenError(w, http.StatusInternalServerError, "server_error", "could not persist rotated token")
		return
	}

	if s.testRotateGap != nil {
		s.testRotateGap()
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"access_token":  access,
		"token_type":    "Bearer",
		"expires_in":    int64(accessTokenTTL / time.Second),
		"scope":         scope,
		"refresh_token": nextRefresh,
	})
}

func (s *Server) rollbackRefreshRotation(oldKey, nextKey, clientID string, rt *refreshToken, prevConsumed consumedGrant, hadConsumed bool, prevLastUsed int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.refresh, nextKey)
	s.refresh[oldKey] = rt
	if hadConsumed {
		s.consumed[oldKey] = prevConsumed
	} else {
		delete(s.consumed, oldKey)
	}
	delete(s.refreshGrace, oldKey)
	if c, ok := s.clients[clientID]; ok {
		c.LastUsedAt = prevLastUsed
		s.clients[clientID] = c
	}
}
