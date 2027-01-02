package oauth

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

func TestIssueCSRFTokenCap4096(t *testing.T) {
	s := newTestServer(t)
	exp := time.Now().Add(10 * time.Minute)
	s.mu.Lock()
	for i := 0; i < 4096; i++ {
		s.csrfTokens[fmt.Sprintf("tok-%d", i)] = csrfEntry{session: "s", exp: exp}
	}
	s.mu.Unlock()

	if got := s.issueCSRFToken("s"); got != "" {
		t.Fatalf("issueCSRFToken beyond 4096 cap returned %q, want empty", got)
	}
	s.mu.Lock()
	n := len(s.csrfTokens)
	s.mu.Unlock()
	if n != 4096 {
		t.Fatalf("csrfTokens len = %d, want 4096", n)
	}
}

func TestRegisterEvictionRollbackOnPersistFailure(t *testing.T) {
	s := newTestServer(t)
	ids := make([]string, 0, maxRegisteredClients)
	for i := 0; i < maxRegisteredClients; i++ {
		ids = append(ids, registerClientRaw(t, s, fmt.Sprintf("client-%03d", i)))
	}
	s.mu.Lock()
	for i, id := range ids {
		c := s.clients[id]
		c.CreatedAt = int64(1700000000 + i)
		s.clients[id] = c
	}
	// Point statePath at a directory so saveState fails deterministically.
	s.statePath = t.TempDir()
	s.regWindow = nil
	s.mu.Unlock()

	victimID := ids[0]
	body := `{"client_name":"should-rollback","redirect_uris":["https://app.example/callback"]}`
	req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:8080/oauth/register", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	s.handleRegister(rec, req)

	if rec.Result().StatusCode != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500 when persistLocked fails", rec.Result().StatusCode)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.clients[victimID]; !ok {
		t.Fatalf("evicted client %s was not restored after persist failure", victimID)
	}
	if len(s.clients) != maxRegisteredClients {
		t.Fatalf("clients len = %d, want %d after rollback", len(s.clients), maxRegisteredClients)
	}
	for id, c := range s.clients {
		if c.ClientName == "should-rollback" {
			t.Fatalf("failed registration client %s remained in memory", id)
		}
	}
}

func TestRefreshTokenGrantPreservesTokenOnRNGFailure(t *testing.T) {
	s := newTestServer(t)
	clientID := registerClientRaw(t, s, "rng-rollback")
	raw := "refresh-raw-keep-me"
	key := hashSecret(raw)
	s.mu.Lock()
	s.storeRefreshTokenLocked(clientID, "mcp", "grant-1", "", raw, "", time.Now())
	s.testRandomSecret = func() (string, error) {
		return "", errors.New("rng failure")
	}
	s.mu.Unlock()

	form := url.Values{
		"grant_type":    {"refresh_token"},
		"client_id":     {clientID},
		"refresh_token": {raw},
	}
	req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:8080/oauth/token", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec := httptest.NewRecorder()
	s.handleToken(rec, req)

	if rec.Result().StatusCode != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500 on RNG failure", rec.Result().StatusCode)
	}
	s.mu.Lock()
	_, stillActive := s.refresh[string(key)]
	_, consumed := s.consumed[string(key)]
	s.mu.Unlock()
	if !stillActive {
		t.Fatal("current refresh token was deleted despite RNG failure")
	}
	if consumed {
		t.Fatal("current refresh token was marked consumed despite RNG failure")
	}
}
