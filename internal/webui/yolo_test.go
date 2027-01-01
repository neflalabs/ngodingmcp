package webui

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"ngodingmcp/internal/audit"
	"ngodingmcp/internal/auth"
	"ngodingmcp/internal/runner"
	"ngodingmcp/internal/workspace"
)

type yoloMemAuditSink struct {
	mu      sync.Mutex
	entries []audit.Entry
}

func (s *yoloMemAuditSink) RecordAuditEvent(e audit.Entry) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.entries = append(s.entries, e)
	return nil
}

func (s *yoloMemAuditSink) LatestMutatingEvent(context.Context, string, []string) (*audit.Entry, error) {
	return nil, nil
}

func (s *yoloMemAuditSink) hasTool(name string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, e := range s.entries {
		if e.Tool == name {
			return true
		}
	}
	return false
}

func TestYoloEndpointsAuthThrottleAndAudit(t *testing.T) {
	root := t.TempDir()
	ws, err := workspace.New(root, 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	r, err := runner.New(runner.Options{Root: root, Tier: runner.TierOps})
	if err != nil {
		t.Fatal(err)
	}
	sink := &yoloMemAuditSink{}
	aud := audit.NewWithSink(sink)
	a := auth.New("secret-token", "session")
	pwHash := mustHashPasswordForTest(t, "secret-token")
	a.SetAdminPasswordHash(pwHash)
	ui := New(ws, a, "test")
	ui.SetRunner(r)
	ui.SetAudit(aud)

	doReq := func(handler func(http.ResponseWriter, *http.Request), method, path, body string) *httptest.ResponseRecorder {
		buf := bytes.NewBufferString(body)
		req := httptest.NewRequest(method, path, buf)
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		req.RemoteAddr = "127.0.0.1:12345"
		rec := httptest.NewRecorder()
		handler(rec, req)
		return rec
	}

	// Default status is inactive and available.
	rec := doReq(ui.handleGetYolo, http.MethodGet, "/api/yolo", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/yolo = %d: %s", rec.Code, rec.Body.String())
	}
	var st yoloStatusResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &st); err != nil {
		t.Fatal(err)
	}
	if st.Active || !st.Available || st.PrevTier != "ops" {
		t.Fatalf("unexpected default status: %+v", st)
	}

	// Invalid duration rejected with 400.
	if rec := doReq(ui.handleEnableYolo, http.MethodPost, "/api/yolo/enable", `{"durationMinutes":30,"token":"secret-token"}`); rec.Code != http.StatusBadRequest {
		t.Fatalf("invalid duration status = %d, want 400", rec.Code)
	}

	// Bad token rejected with 401.
	if rec := doReq(ui.handleEnableYolo, http.MethodPost, "/api/yolo/enable", `{"durationMinutes":5,"token":"wrong"}`); rec.Code != http.StatusUnauthorized {
		t.Fatalf("bad token status = %d, want 401", rec.Code)
	}

	// Valid enable succeeds with 200 and activates runner.
	rec = doReq(ui.handleEnableYolo, http.MethodPost, "/api/yolo/enable", `{"durationMinutes":20,"token":"secret-token"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("enable status = %d: %s", rec.Code, rec.Body.String())
	}
	if active, _ := r.YoloStatus(); !active {
		t.Fatal("runner yolo should be active after enable")
	}

	// Disable succeeds and turns runner off.
	rec = doReq(ui.handleDisableYolo, http.MethodPost, "/api/yolo/disable", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("disable status = %d: %s", rec.Code, rec.Body.String())
	}
	if active, _ := r.YoloStatus(); active {
		t.Fatal("runner yolo should be inactive after disable")
	}

	// Rate-limiting triggers 429 after repeated bad tokens.
	got429 := false
	for i := 0; i < loginMaxFailures+2; i++ {
		rec := doReq(ui.handleEnableYolo, http.MethodPost, "/api/yolo/enable", `{"durationMinutes":5,"token":"wrong"}`)
		if rec.Code == http.StatusTooManyRequests {
			got429 = true
			break
		}
	}
	if !got429 {
		t.Fatal("expected rate-limiter to return 429 after repeated invalid tokens")
	}

	// Verify lazy expiry records yolo_expired.
	ui.clearLoginFailures(throttleKey("127.0.0.1"))
	if err := r.EnableYolo(5 * time.Minute); err != nil {
		t.Fatal(err)
	}
	ui.yoloMu.Lock()
	ui.yoloWasActive = true
	ui.yoloMu.Unlock()
	r.DisableYolo()
	_ = doReq(ui.handleGetYolo, http.MethodGet, "/api/yolo", "")

	// Verify audit trail recorded enable, disable, and expired events.
	for _, want := range []string{"yolo_enabled", "yolo_disabled", "yolo_expired"} {
		if !sink.hasTool(want) {
			t.Fatalf("audit sink missing %s: %+v", want, sink.entries)
		}
	}
}
