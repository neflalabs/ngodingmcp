package oauth

import (
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const (
	maxRegisterBody   = 16 << 10
	regRateLimit      = 20
	regRateWindow     = time.Minute
	maxRegRateEntries = 4096
)

func (s *Server) allowRegisterIP(ip string) bool {
	now := time.Now()
	cutoff := now.Add(-regRateWindow)
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.regWindow == nil {
		s.regWindow = make(map[string][]time.Time)
	}
	if len(s.regWindow) >= maxRegRateEntries {
		for k, times := range s.regWindow {
			var kept []time.Time
			for _, t := range times {
				if t.After(cutoff) {
					kept = append(kept, t)
				}
			}
			if len(kept) == 0 {
				delete(s.regWindow, k)
			} else {
				s.regWindow[k] = kept
			}
		}
		if len(s.regWindow) >= maxRegRateEntries {
			if _, exists := s.regWindow[ip]; !exists {
				return false
			}
		}
	}
	times := s.regWindow[ip]
	var kept []time.Time
	for _, t := range times {
		if t.After(cutoff) {
			kept = append(kept, t)
		}
	}
	if len(kept) >= regRateLimit {
		s.regWindow[ip] = kept
		return false
	}
	s.regWindow[ip] = append(kept, now)
	return true
}

// RegisterRequest is the DCR request payload (RFC 7591 §2). Only the fields we
// care about are decoded; unknown ones are tolerated.
type RegisterRequest struct {
	RedirectURIs            []string `json:"redirect_uris"`
	ClientName              string   `json:"client_name"`
	GrantTypes              []string `json:"grant_types"`
	ResponseTypes           []string `json:"response_types"`
	TokenEndpointAuthMethod string   `json:"token_endpoint_auth_method"`
	ApplicationType         string   `json:"application_type"`
}

func (s *Server) regClientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	peer := net.ParseIP(strings.TrimSpace(host))
	if peer == nil {
		return host
	}
	if s.isTrustedPeer(peer) {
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

// handleRegister implements POST /oauth/register.
func (s *Server) handleRegister(w http.ResponseWriter, r *http.Request) {
	if !s.allowRegisterIP(s.regClientIP(r)) {
		writeRegisterError(w, http.StatusTooManyRequests,
			"invalid_client_metadata", "too many registration requests; try again shortly")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxRegisterBody)
	body, err := io.ReadAll(r.Body)
	if err != nil {
		writeRegisterError(w, http.StatusRequestEntityTooLarge,
			"invalid_client_metadata", "registration request too large")
		return
	}
	var req RegisterRequest
	if err := json.Unmarshal(body, &req); err != nil {
		writeRegisterError(w, http.StatusBadRequest,
			"invalid_client_metadata", "request body must be valid JSON")
		return
	}

	if err := s.validateClientMetadata(req); err != nil {
		writeRegisterError(w, http.StatusBadRequest, "invalid_client_metadata", err.Error())
		return
	}

	clientID, err := randomID(16)
	if err != nil {
		writeRegisterError(w, http.StatusInternalServerError, "invalid_client_metadata", "could not generate client_id")
		return
	}
	name := strings.TrimSpace(req.ClientName)
	if name == "" {
		name = "MCP client"
	}
	client := registeredClient{
		ClientID:                clientID,
		ClientName:              name,
		RedirectURIs:            req.RedirectURIs,
		GrantTypes:              grantTypesOrDefault(req.GrantTypes),
		ResponseTypes:           responseTypesOrDefault(req.ResponseTypes),
		TokenEndpointAuthMethod: "none",
		CreatedAt:               time.Now().Unix(),
	}

	var evictedID string
	var evictedClient registeredClient
	var evictedAuthCodes map[string]*authCode
	var evictedRefresh map[string]*refreshToken
	var hasEvicted bool
	s.mu.Lock()
	if len(s.clients) >= maxRegisteredClients {
		// Evict the oldest client that has never been used for a token
		// exchange; clients that proved active are always kept.
		victim, ok := pickEvictionLocked(s.clients)
		if !ok {
			s.mu.Unlock()
			writeRegisterError(w, http.StatusBadRequest,
				"invalid_client_metadata",
				fmt.Sprintf("too many registered clients (limit %d) and all of them are in use; ask the administrator to clear unused OAuth clients", maxRegisteredClients))
			return
		}
		evictedID = victim
		evictedClient = s.clients[victim]
		hasEvicted = true
		delete(s.clients, victim)
		for k, ac := range s.authCodes {
			if ac.clientID == victim {
				if evictedAuthCodes == nil {
					evictedAuthCodes = make(map[string]*authCode)
				}
				evictedAuthCodes[k] = ac
				delete(s.authCodes, k)
			}
		}
		for k, rt := range s.refresh {
			if rt.clientID == victim {
				if evictedRefresh == nil {
					evictedRefresh = make(map[string]*refreshToken)
				}
				evictedRefresh[k] = rt
				delete(s.refresh, k)
			}
		}
	}
	s.clients[clientID] = client
	st, snapErr := s.snapshotStateLocked()
	s.mu.Unlock()
	if snapErr != nil {
		err = snapErr
	} else {
		err = s.persistSnapshot(st)
	}
	if err != nil {
		s.logger.Error("persist oauth state", "err", err)
		s.mu.Lock()
		delete(s.clients, clientID)
		if hasEvicted && len(s.clients) < maxRegisteredClients {
			if _, exists := s.clients[evictedID]; !exists {
				s.clients[evictedID] = evictedClient
				for k, ac := range evictedAuthCodes {
					if _, exists := s.authCodes[k]; !exists {
						s.authCodes[k] = ac
					}
				}
				for k, rt := range evictedRefresh {
					if _, exists := s.refresh[k]; !exists {
						s.refresh[k] = rt
					}
				}
			}
		}
		rollbackSt, rollbackSnapErr := s.snapshotStateLocked()
		s.mu.Unlock()
		if rollbackSnapErr == nil {
			if rerr := s.persistSnapshot(rollbackSt); rerr != nil {
				s.logger.Warn("persist oauth rollback state failed", "err", rerr)
			}
		}
		writeRegisterError(w, http.StatusInternalServerError,
			"invalid_client_metadata", "could not persist client registration")
		return
	}

	writeJSON(w, http.StatusCreated, map[string]any{
		"client_id":                  client.ClientID,
		"client_name":                client.ClientName,
		"redirect_uris":              client.RedirectURIs,
		"grant_types":                client.GrantTypes,
		"response_types":             client.ResponseTypes,
		"token_endpoint_auth_method": "none",
		"client_id_issued_at":        client.CreatedAt,
	})
}

func writeRegisterError(w http.ResponseWriter, status int, code, desc string) {
	writeJSON(w, status, map[string]any{
		"error":             code,
		"error_description": desc,
	})
}

// validateClientMetadata applies the rules for public (no client secret)
// clients.
func (s *Server) validateClientMetadata(req RegisterRequest) error {
	if len(req.RedirectURIs) == 0 {
		return fmt.Errorf("redirect_uris is required")
	}
	if len(req.RedirectURIs) > maxRedirectURIs {
		return fmt.Errorf("redirect_uris may list at most %d URIs", maxRedirectURIs)
	}
	seenURIs := make(map[string]struct{}, len(req.RedirectURIs))
	for _, raw := range req.RedirectURIs {
		if raw == "" {
			return fmt.Errorf("redirect_uris must not contain empty values")
		}
		if _, dup := seenURIs[raw]; dup {
			return fmt.Errorf("redirect_uris must not contain duplicate URIs")
		}
		seenURIs[raw] = struct{}{}
		if len(raw) > 2048 {
			return fmt.Errorf("redirect uri is too long")
		}
		u, err := url.Parse(raw)
		if err != nil {
			return fmt.Errorf("redirect_uri %q is invalid", raw)
		}
		if u.Fragment != "" {
			return fmt.Errorf("redirect_uri %q must not contain a fragment", raw)
		}
		if !validRedirectHost(u.Host) {
			return fmt.Errorf("redirect_uri %q has an invalid host", raw)
		}
		switch u.Scheme {
		case "https":
			if u.Host == "" {
				return fmt.Errorf("redirect_uri %q must include a host", raw)
			}
		case "http":
			if !isLoopbackHost(u.Host) {
				return fmt.Errorf("redirect_uri %q must use https unless it is loopback", raw)
			}
		default:
			return fmt.Errorf("redirect_uri %q must use https or loopback http", raw)
		}
		if u.User != nil {
			return fmt.Errorf("redirect_uri %q must not contain userinfo", raw)
		}
	}

	name := strings.TrimSpace(req.ClientName)
	if len(name) > maxClientNameLen {
		return fmt.Errorf("client_name must be at most %d characters", maxClientNameLen)
	}

	// Public clients: no secrets allowed. "none" or an absent method is the
	// only accepted shape.
	if m := strings.TrimSpace(req.TokenEndpointAuthMethod); m != "" && m != "none" {
		return fmt.Errorf("token_endpoint_auth_method must be \"none\" for this server")
	}

	if len(req.GrantTypes) > 0 {
		for _, g := range req.GrantTypes {
			switch g {
			case "authorization_code", "refresh_token":
			default:
				return fmt.Errorf("grant_types must not include %q", g)
			}
		}
		if !contains(req.GrantTypes, "authorization_code") {
			return fmt.Errorf("grant_types must include \"authorization_code\"")
		}
	}

	if len(req.ResponseTypes) > 0 {
		for _, rt := range req.ResponseTypes {
			if rt != "code" {
				return fmt.Errorf("response_types must not include %q", rt)
			}
		}
	}

	return nil
}

func contains(list []string, want string) bool {
	for _, v := range list {
		if v == want {
			return true
		}
	}
	return false
}

// validRedirectHost rejects hosts that could break out of a URL or a CSP
// header value (semicolons, whitespace, control characters, quotes).
func validRedirectHost(host string) bool {
	if host == "" {
		return false
	}
	for _, r := range host {
		if r <= 0x20 || r == 0x7f || r == ';' || r == '"' || r == '\'' || r == '\\' || r == ',' {
			return false
		}
	}
	return true
}

// pickEvictionLocked returns the ID of the least valuable client to evict: a
// client that has never been used for a token exchange, oldest registration
// first. Returns false when every registered client has been used at least
// once, in which case eviction would risk dropping an active client and the
// registration is rejected instead.
func pickEvictionLocked(clients map[string]registeredClient) (string, bool) {
	var bestID string
	var bestAt int64 = -1
	for id, c := range clients {
		if c.LastUsedAt != 0 {
			continue
		}
		if bestAt == -1 || c.CreatedAt < bestAt {
			bestAt, bestID = c.CreatedAt, id
		}
	}
	if bestAt == -1 {
		return "", false
	}
	return bestID, true
}

func grantTypesOrDefault(in []string) []string {
	if len(in) == 0 {
		return []string{"authorization_code", "refresh_token"}
	}
	return append([]string{}, in...)
}

func responseTypesOrDefault(in []string) []string {
	if len(in) == 0 {
		return []string{"code"}
	}
	return append([]string{}, in...)
}

// stateSnapshot pairs a copied persistedState with a monotonic sequence number
// so out-of-order writes outside s.mu cannot overwrite a newer state on disk.
type stateSnapshot struct {
	seq      uint64
	at       time.Time
	live     []persistedRefreshToken
	consumed []persistedConsumedToken
	st       *persistedState
}

// persistLocked writes the whole OAuth state (signing key, clients, refresh
// token hashes) to oauth.json (or splits tokens atomically to tokenSink when
// configured). Caller must hold s.mu.
func (s *Server) persistLocked() error {
	snap, err := s.snapshotStateLocked()
	if err != nil {
		return err
	}
	return s.persistSnapshot(snap)
}

// snapshotStateLocked captures the persisted state under s.mu so the caller
// can write it to disk after releasing the lock.
func (s *Server) snapshotStateLocked() (*stateSnapshot, error) {
	clients := make([]registeredClient, 0, len(s.clients))
	for _, c := range s.clients {
		clients = append(clients, c)
	}
	if s.signingKeyPEM == "" {
		pemStr, err := marshalSigningKey(s.key)
		if err != nil {
			return nil, err
		}
		s.signingKeyPEM = pemStr
	}
	pemBytes := s.signingKeyPEM
	now := time.Now()
	live, consumed := s.snapshotRefreshLocked(now)
	st := &persistedState{
		Version:       stateVersion,
		SigningKeyPEM: pemBytes,
		SigningKeyID:  s.kid,
		Clients:       clients,
	}
	if s.tokenSink == nil {
		st.RefreshTokens = live
		st.ConsumedRefreshTokens = consumed
	}
	s.stateSeq++
	return &stateSnapshot{
		seq:      s.stateSeq,
		at:       now,
		live:     live,
		consumed: consumed,
		st:       st,
	}, nil
}

// persistSnapshot writes a snapshot taken under s.mu. Disk I/O runs without
// holding s.mu so a slow fsync does not stall every OAuth request, while
// persistMu and stateSeq prevent older snapshots from overwriting newer ones.
func (s *Server) persistSnapshot(snap *stateSnapshot) error {
	if snap == nil || snap.st == nil {
		return nil
	}
	s.persistMu.Lock()
	defer s.persistMu.Unlock()
	if snap.seq <= s.lastPersistedSeq {
		return nil
	}
	if s.tokenSink != nil {
		if err := s.tokenSink.Save(snap.live, snap.consumed, snap.at); err != nil {
			return err
		}
	}
	if err := saveState(s.statePath, snap.st); err != nil {
		return err
	}
	s.lastPersistedSeq = snap.seq
	return nil
}
