package webui

import (
	"bufio"
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"ngodingmcp/internal/auth"
	"ngodingmcp/internal/workspace"
)

type sessionEventStub struct {
	ch chan struct{}
}

func (s *sessionEventStub) List() (WorkspaceList, error) {
	return WorkspaceList{}, nil
}
func (s *sessionEventStub) Save(string, WorkspaceInput) (WorkspaceList, error) {
	return WorkspaceList{}, nil
}
func (s *sessionEventStub) Delete(string) (WorkspaceList, error) {
	return WorkspaceList{}, nil
}
func (s *sessionEventStub) Switch(context.Context, string, bool) (SwitchResult, error) {
	return SwitchResult{}, nil
}
func (s *sessionEventStub) SubscribeSessions() (<-chan struct{}, func()) {
	return s.ch, func() {}
}

func TestEventsPushSessionUpdates(t *testing.T) {
	ws, err := workspace.New(t.TempDir(), 0)
	if err != nil {
		t.Fatal(err)
	}
	ui := New(ws, auth.New("secret-token", "session"), "test")
	stub := &sessionEventStub{ch: make(chan struct{}, 1)}
	ui.SetWorkspaces(stub)

	srv := httptest.NewServer(ui.API())
	defer srv.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL+"/events", nil)
	if err != nil {
		t.Fatal(err)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		t.Fatalf("GET /events status=%d", res.StatusCode)
	}

	lines := make(chan string, 128)
	go func() {
		sc := bufio.NewScanner(res.Body)
		for sc.Scan() {
			if line := sc.Text(); strings.HasPrefix(line, "data: ") {
				lines <- line
			}
		}
	}()

	nextData := func() string {
		t.Helper()
		select {
		case line := <-lines:
			return line
		case <-ctx.Done():
			t.Fatal("timed out waiting for SSE data")
			return ""
		}
	}
	if got := nextData(); !strings.Contains(got, `"op":"hello"`) {
		t.Fatalf("first frame = %q, want hello", got)
	}

	stub.ch <- struct{}{}
	if got := nextData(); got != `data: {"op":"sessions"}` {
		t.Fatalf("session frame = %q, want sessions event", got)
	}
}
