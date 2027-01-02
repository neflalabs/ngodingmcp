package oauth

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

type failingTokenSink struct{}

func (failingTokenSink) Save(live []PersistedRefreshToken, consumed []PersistedConsumedToken, _ time.Time) error {
	return errors.New("disk full")
}
func (failingTokenSink) Load(time.Time) ([]PersistedRefreshToken, []PersistedConsumedToken, error) {
	return nil, nil, nil
}

func TestAudit36_R10_RefreshRotationFailsClosedOnPersistError(t *testing.T) {
	s := newTestServer(t)
	s.clients["cli-1"] = registeredClient{ClientID: "cli-1", RedirectURIs: []string{"http://localhost/cb"}}
	oldRaw := "refresh-token-audit36-r10"
	oldKey := string(hashSecret(oldRaw))
	s.refresh[oldKey] = &refreshToken{
		clientID:  "cli-1",
		scope:     "mcp",
		grant:     "fam-1",
		expiresAt: time.Now().Add(time.Hour),
	}
	s.tokenSink = failingTokenSink{}

	form := url.Values{
		"grant_type":    {"refresh_token"},
		"client_id":     {"cli-1"},
		"refresh_token": {oldRaw},
	}
	req := httptest.NewRequest(http.MethodPost, "http://localhost/oauth/token", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec := httptest.NewRecorder()
	s.handleToken(rec, req)

	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("R-10: expected 500 when token persist fails, got %d: %s", rec.Code, rec.Body.String())
	}
	s.mu.Lock()
	_, oldStillPresent := s.refresh[oldKey]
	_, markedConsumed := s.consumed[oldKey]
	s.mu.Unlock()
	if !oldStillPresent || markedConsumed {
		t.Fatalf("R-10: memory state not rolled back after persist error (present=%v consumed=%v)", oldStillPresent, markedConsumed)
	}
}
