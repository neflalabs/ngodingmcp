package oauth

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"ngodingmcp/internal/auth"
)

func newAuditTestServer(t *testing.T) *Server {
	t.Helper()
	a := auth.New("test-secret", "ngm_sess")
	s, err := New(Config{
		Auth:      a,
		StatePath: filepath.Join(t.TempDir(), "oauth.json"),
	})
	if err != nil {
		t.Fatalf("oauth.New: %v", err)
	}
	return s
}

func TestAllowRegisterIPDoesNotEvictWhenFull(t *testing.T) {
	s := newAuditTestServer(t)
	now := time.Now()
	s.mu.Lock()
	if s.regWindow == nil {
		s.regWindow = make(map[string][]time.Time)
	}
	for i := 0; i < maxRegRateEntries; i++ {
		s.regWindow[fmt.Sprintf("10.0.%d.%d", i/256, i%256)] = []time.Time{now}
	}
	s.mu.Unlock()

	if s.allowRegisterIP("192.0.2.99") {
		t.Fatal("expected new IP to be rejected when regWindow is full of active entries")
	}
	s.mu.Lock()
	gotLen := len(s.regWindow)
	s.mu.Unlock()
	if gotLen != maxRegRateEntries {
		t.Fatalf("regWindow size = %d, want %d (must not evict active entries)", gotLen, maxRegRateEntries)
	}
}

func TestEvictedOrUnknownClientRejectedOnTokenGrants(t *testing.T) {
	s := newAuditTestServer(t)

	// Seed authCode and refreshToken for a client that is NOT in s.clients.
	rawCode := "evicted-auth-code"
	rawRefresh := "evicted-refresh-token"
	s.mu.Lock()
	s.authCodes[string(hashSecret(rawCode))] = &authCode{
		clientID:      "evicted-client",
		redirectURI:   "http://127.0.0.1/cb",
		codeChallenge: strings.Repeat("a", 43),
		scope:         "mcp",
		expiresAt:     time.Now().Add(time.Minute),
	}
	s.refresh[string(hashSecret(rawRefresh))] = &refreshToken{
		clientID:  "evicted-client",
		scope:     "mcp",
		grant:     "g1",
		expiresAt: time.Now().Add(time.Hour),
	}
	s.mu.Unlock()

	// authorization_code grant must reject unknown/evicted client.
	form1 := url.Values{
		"grant_type":    {"authorization_code"},
		"client_id":     {"evicted-client"},
		"code":          {rawCode},
		"redirect_uri":  {"http://127.0.0.1/cb"},
		"code_verifier": {strings.Repeat("v", 43)},
	}
	req1 := httptest.NewRequest(http.MethodPost, "/oauth/token", strings.NewReader(form1.Encode()))
	req1.Host = "127.0.0.1"
	rec1 := httptest.NewRecorder()
	s.handleAuthorizationCodeGrant(rec1, req1, form1)
	if rec1.Code != http.StatusBadRequest || !strings.Contains(rec1.Body.String(), "invalid_grant") {
		t.Fatalf("auth_code for evicted client: status=%d body=%s", rec1.Code, rec1.Body.String())
	}

	// refresh_token grant must reject unknown/evicted client.
	form2 := url.Values{
		"grant_type":    {"refresh_token"},
		"client_id":     {"evicted-client"},
		"refresh_token": {rawRefresh},
	}
	req2 := httptest.NewRequest(http.MethodPost, "/oauth/token", strings.NewReader(form2.Encode()))
	req2.Host = "127.0.0.1"
	rec2 := httptest.NewRecorder()
	s.handleRefreshTokenGrant(rec2, req2, form2)
	if rec2.Code != http.StatusBadRequest || !strings.Contains(rec2.Body.String(), "invalid_grant") {
		t.Fatalf("refresh for evicted client: status=%d body=%s", rec2.Code, rec2.Body.String())
	}
}

func TestRefreshRotationRejectsWhenConsumedFullWithoutEvictingUnexpired(t *testing.T) {
	s := newAuditTestServer(t)
	now := time.Now()
	clientID := "active-client"
	rawRefresh := "live-refresh-token"
	refreshKey := string(hashSecret(rawRefresh))

	s.mu.Lock()
	s.clients[clientID] = registeredClient{ClientID: clientID, CreatedAt: now.Unix(), LastUsedAt: now.Unix()}
	s.refresh[refreshKey] = &refreshToken{
		clientID:  clientID,
		scope:     "mcp",
		grant:     "g-live",
		expiresAt: now.Add(time.Hour),
	}
	for i := 0; i < 8192; i++ {
		s.consumed[fmt.Sprintf("k-%d", i)] = consumedGrant{grant: fmt.Sprintf("g-%d", i), exp: now.Add(time.Hour)}
	}
	s.mu.Unlock()

	form := url.Values{
		"grant_type":    {"refresh_token"},
		"client_id":     {clientID},
		"refresh_token": {rawRefresh},
	}
	req := httptest.NewRequest(http.MethodPost, "/oauth/token", strings.NewReader(form.Encode()))
	req.Host = "127.0.0.1"
	rec := httptest.NewRecorder()
	s.handleRefreshTokenGrant(rec, req, form)

	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("expected 503 when consumed cache is full of unexpired entries, got %d: %s", rec.Code, rec.Body.String())
	}
	s.mu.Lock()
	_, stillLive := s.refresh[refreshKey]
	consumedLen := len(s.consumed)
	s.mu.Unlock()
	if !stillLive {
		t.Fatal("caller's refresh token must remain live when rotation is rejected with 503")
	}
	if consumedLen != 8192 {
		t.Fatalf("consumed map size = %d, want 8192 (must not evict unexpired markers)", consumedLen)
	}
}

func TestSnapshotStateCachesSigningKeyPEM(t *testing.T) {
	s := newAuditTestServer(t)
	s.mu.Lock()
	snap1, err1 := s.snapshotStateLocked()
	snap2, err2 := s.snapshotStateLocked()
	s.mu.Unlock()
	if err1 != nil || err2 != nil {
		t.Fatalf("snapshot errors: %v, %v", err1, err2)
	}
	if snap1.st.SigningKeyPEM == "" {
		t.Fatal("expected non-empty SigningKeyPEM")
	}
	if snap1.st.SigningKeyPEM != snap2.st.SigningKeyPEM {
		t.Fatal("expected snapshotStateLocked to return identical cached SigningKeyPEM")
	}
	s.mu.Lock()
	cached := s.signingKeyPEM
	s.mu.Unlock()
	if cached != snap1.st.SigningKeyPEM {
		t.Fatal("expected Server.signingKeyPEM to be populated after snapshot")
	}
}

func TestRefreshRotationAllowedWhenSingleFamilyFillsConsumedCache(t *testing.T) {
	s := newAuditTestServer(t)
	now := time.Now()
	clientID := "other-client"
	rawRefresh := "other-live-refresh"
	refreshKey := string(hashSecret(rawRefresh))

	s.mu.Lock()
	s.clients[clientID] = registeredClient{ClientID: clientID, RedirectURIs: []string{"http://127.0.0.1/cb"}}
	s.refresh[refreshKey] = &refreshToken{
		clientID:  clientID,
		scope:     "workspace:read",
		grant:     "g-other",
		expiresAt: now.Add(time.Hour),
	}
	// One noisy family fills all 8192 global slots.
	for i := 0; i < 8192; i++ {
		s.consumed[fmt.Sprintf("noisy-%d", i)] = consumedGrant{grant: "g-noisy", exp: now.Add(time.Hour)}
	}
	s.mu.Unlock()

	form := url.Values{
		"grant_type":    {"refresh_token"},
		"client_id":     {clientID},
		"refresh_token": {rawRefresh},
	}
	req := httptest.NewRequest(http.MethodPost, "/oauth/token", strings.NewReader(form.Encode()))
	req.Host = "127.0.0.1"
	rec := httptest.NewRecorder()
	s.handleRefreshTokenGrant(rec, req, form)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 for unrelated client when single family fills cache, got %d: %s", rec.Code, rec.Body.String())
	}
	s.mu.Lock()
	consumedLen := len(s.consumed)
	s.mu.Unlock()
	if consumedLen != 8193 {
		t.Fatalf("consumed map size = %d, want 8193 (must not evict unexpired markers)", consumedLen)
	}
}
