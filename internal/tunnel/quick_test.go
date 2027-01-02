package tunnel

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func writeFakeCloudflared(t *testing.T, script string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "cloudflared")
	if err := os.WriteFile(p, []byte("#!/bin/sh\n"+script+"\n"), 0o755); err != nil {
		t.Fatalf("write fake cloudflared: %v", err)
	}
	return p
}

func TestNormalizeTargetURL(t *testing.T) {
	tests := []struct {
		in      string
		want    string
		wantErr bool
	}{
		{":8080", "http://127.0.0.1:8080", false},
		{"0.0.0.0:8080", "http://127.0.0.1:8080", false},
		{"[::]:9090", "http://127.0.0.1:9090", false},
		{"127.0.0.1:3000", "http://127.0.0.1:3000", false},
		{"http://127.0.0.1:8080", "http://127.0.0.1:8080", false},
		{"https://127.0.0.1:8080", "", true},
		{"", "", true},
		{"127.0.0.1:99999", "", true},
		{"not-an-addr", "", true},
	}
	for _, tc := range tests {
		got, err := NormalizeTargetURL(tc.in)
		if (err != nil) != tc.wantErr {
			t.Errorf("NormalizeTargetURL(%q) err=%v, wantErr=%v", tc.in, err, tc.wantErr)
			continue
		}
		if got != tc.want {
			t.Errorf("NormalizeTargetURL(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestParseTryCloudflareURL(t *testing.T) {
	tests := []struct {
		line string
		want string
		ok   bool
	}{
		{"INF failed to request quick Tunnel: Post \"https://api.trycloudflare.com/tunnel\": EOF", "", false},
		{"INF | https://rooms-authorized-claims-sticks.trycloudflare.com |", "https://rooms-authorized-claims-sticks.trycloudflare.com", true},
		{"https://api.trycloudflare.com/tunnel https://alpha-beta-123.trycloudflare.com", "https://alpha-beta-123.trycloudflare.com", true},
		{"https://-bad.trycloudflare.com", "", false},
		{"http://alpha-beta.trycloudflare.com", "", false},
		{"no url here", "", false},
	}
	for _, tc := range tests {
		got, ok := ParseTryCloudflareURL(tc.line)
		if ok != tc.ok || got != tc.want {
			t.Errorf("ParseTryCloudflareURL(%q) = (%q, %v), want (%q, %v)", tc.line, got, ok, tc.want, tc.ok)
		}
	}
}

func TestManagerMissingBinary(t *testing.T) {
	m := New(WithBinaryPath(filepath.Join(t.TempDir(), "missing")))
	_, err := m.Start(context.Background(), ":8080")
	if !errors.Is(err, ErrBinaryNotFound) {
		t.Fatalf("err = %v, want ErrBinaryNotFound", err)
	}
	if st := m.Status(); st.Available || st.State != StateStopped {
		t.Fatalf("status = %+v, want unavailable stopped", st)
	}
}

func TestManagerStartStopAndEnvClean(t *testing.T) {
	t.Setenv("TUNNEL_TOKEN", "should-be-stripped")
	fake := writeFakeCloudflared(t, `
if [ -n "$TUNNEL_TOKEN" ]; then
  echo "LEAKED TUNNEL_TOKEN" >&2
  exit 1
fi
echo "ERR Post https://api.trycloudflare.com/tunnel failed" >&2
echo "INF https://alpha-beta-gamma.trycloudflare.com" >&2
trap 'exit 0' TERM
while true; do sleep 0.1; done
`)
	var mu sync.Mutex
	var states []State
	m := New(
		WithBinaryPath(fake),
		WithStartupTimeout(3*time.Second),
		WithStopTimeout(3*time.Second),
		WithOnStateChange(func(st Status) {
			mu.Lock()
			states = append(states, st.State)
			mu.Unlock()
		}),
	)

	st, err := m.Start(context.Background(), "0.0.0.0:8080")
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	if st.State != StateRunning || st.URL != "https://alpha-beta-gamma.trycloudflare.com" || st.MCPURL != "https://alpha-beta-gamma.trycloudflare.com/mcp" {
		t.Fatalf("unexpected running status: %+v", st)
	}
	if _, err := m.Start(context.Background(), ":8080"); !errors.Is(err, ErrAlreadyRunning) {
		t.Fatalf("second Start err = %v, want ErrAlreadyRunning", err)
	}

	startStop := time.Now()
	if err := m.Stop(); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	if time.Since(startStop) > 3*time.Second {
		t.Fatalf("Stop took too long: %s", time.Since(startStop))
	}
	if err := m.Stop(); err != nil {
		t.Fatalf("idempotent Stop: %v", err)
	}
	after := m.Status()
	if after.State != StateStopped || after.URL != "" || after.MCPURL != "" {
		t.Fatalf("unexpected stopped status: %+v", after)
	}
	mu.Lock()
	gotStates := append([]State(nil), states...)
	mu.Unlock()
	if len(gotStates) < 3 || gotStates[0] != StateStarting || gotStates[1] != StateRunning || gotStates[len(gotStates)-1] != StateStopped {
		t.Fatalf("unexpected state transitions: %v", gotStates)
	}
}

func TestManagerTimeout(t *testing.T) {
	fake := writeFakeCloudflared(t, `
echo "INF starting without url" >&2
trap 'exit 0' TERM
while true; do sleep 0.1; done
`)
	m := New(WithBinaryPath(fake), WithStartupTimeout(250*time.Millisecond), WithStopTimeout(2*time.Second))
	_, err := m.Start(context.Background(), ":8080")
	if err == nil {
		t.Fatal("expected timeout error")
	}
	if st := m.Status(); st.State != StateError || st.URL != "" {
		t.Fatalf("status after timeout = %+v, want error with empty URL", st)
	}
}

func TestManagerUnexpectedExitClearsURL(t *testing.T) {
	fake := writeFakeCloudflared(t, `
echo "INF https://crash-test-tunnel.trycloudflare.com" >&2
sleep 0.15
exit 2
`)
	exited := make(chan Status, 4)
	m := New(
		WithBinaryPath(fake),
		WithStartupTimeout(2*time.Second),
		WithOnStateChange(func(st Status) {
			if st.State == StateError {
				select {
				case exited <- st:
				default:
				}
			}
		}),
	)
	if _, err := m.Start(context.Background(), ":8080"); err != nil {
		t.Fatalf("Start: %v", err)
	}
	select {
	case st := <-exited:
		if st.URL != "" || st.MCPURL != "" || !strings.Contains(st.Error, "exited") {
			t.Fatalf("unexpected error status on crash: %+v", st)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("did not observe StateError after child exited")
	}
}

func TestBoundedBuffer(t *testing.T) {
	b := &boundedBuffer{max: 10}
	b.Write("012345")
	b.Write("6789abcdef")
	if got := b.String(); got != "6789abcdef" {
		t.Fatalf("boundedBuffer = %q, want %q", got, "6789abcdef")
	}
}
