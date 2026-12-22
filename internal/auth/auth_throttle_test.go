package auth

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestHeaderAuthThrottleBlocksBruteForce(t *testing.T) {
	a := New("secret-pin-4821", "session")
	h := a.API(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))

	send := func(ip, tok string) int {
		req := httptest.NewRequest(http.MethodGet, "/api/info", nil)
		req.RemoteAddr = ip + ":12345"
		req.Header.Set("Authorization", "Bearer "+tok)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec.Code
	}

	ip := "198.51.100.10"
	for i := 0; i < authMaxFailures; i++ {
		if got := send(ip, "wrong"); got != http.StatusUnauthorized {
			t.Fatalf("attempt %d: status = %d, want 401", i+1, got)
		}
	}
	if got := send(ip, "wrong"); got != http.StatusTooManyRequests {
		t.Fatalf("throttled wrong token: status = %d, want 429", got)
	}
	if got := send(ip, "secret-pin-4821"); got != http.StatusTooManyRequests {
		t.Fatalf("throttled valid token: status = %d, want 429", got)
	}
	if got := send("198.51.100.11", "secret-pin-4821"); got != http.StatusOK {
		t.Fatalf("other IP valid token: status = %d, want 200", got)
	}
}
