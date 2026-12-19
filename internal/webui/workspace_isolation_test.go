package webui

import (
	"bufio"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"ngodingmcp/internal/auth"
	"ngodingmcp/internal/changehistory"
	"ngodingmcp/internal/procman"
	"ngodingmcp/internal/runner"
	"ngodingmcp/internal/workspace"
)

type stubWorkspaceResolver struct {
	entries map[string]ResolvedWorkspace
}

func (r *stubWorkspaceResolver) ResolveWorkspace(name string) (ResolvedWorkspace, error) {
	e, ok := r.entries[name]
	if !ok {
		return ResolvedWorkspace{}, ErrWorkspaceNotFound
	}
	return e, nil
}

type stubWorkspacesList struct {
	list WorkspaceList
}

func (s *stubWorkspacesList) List() (WorkspaceList, error) {
	out := s.list
	out.Workspaces = append([]WorkspaceItem(nil), s.list.Workspaces...)
	return out, nil
}
func (s *stubWorkspacesList) Save(string, WorkspaceInput) (WorkspaceList, error) {
	return s.List()
}
func (s *stubWorkspacesList) Delete(string) (WorkspaceList, error) {
	return s.List()
}
func (s *stubWorkspacesList) Switch(context.Context, string, bool) (SwitchResult, error) {
	return SwitchResult{}, nil
}

func newTestIsolatedWorkspace(t *testing.T, content string) (*workspace.Workspace, *changehistory.Buffer) {
	t.Helper()
	ws, err := workspace.New(t.TempDir(), 0)
	if err != nil {
		t.Fatal(err)
	}
	buf, err := changehistory.New(changehistory.Options{Capacity: 20})
	if err != nil {
		t.Fatal(err)
	}
	ws.SetChangeHistory(buf)
	if _, _, err := ws.WriteFile("README.md", content); err != nil {
		t.Fatal(err)
	}
	return ws, buf
}

func TestPerTabWorkspaceIsolationRESTAndSSE(t *testing.T) {
	alphaWS, _ := newTestIsolatedWorkspace(t, "from alpha\n")
	betaWS, _ := newTestIsolatedWorkspace(t, "from beta\n")

	// Give beta one extra change so /changes responses differ.
	if _, _, err := betaWS.WriteFile("beta-only.txt", "beta\n"); err != nil {
		t.Fatal(err)
	}

	// Give beta its own process manager while alpha has none, so /info and
	// /processes clearly reflect per-workspace resolution.
	betaRunner, err := runner.New(runner.Options{Root: betaWS.Root(), Allowlist: []string{"echo"}})
	if err != nil {
		t.Fatal(err)
	}
	betaProcs, err := procman.New(procman.Options{Root: betaWS.Root(), Runner: betaRunner})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = betaProcs.StopAll(context.Background(), 200*time.Millisecond) })

	ui := New(alphaWS, auth.New("secret-token", "session"), "test")
	ui.SetWorkspaces(&stubWorkspacesList{
		list: WorkspaceList{
			ActiveName: "alpha",
			ActiveRoot: alphaWS.Root(),
			Workspaces: []WorkspaceItem{
				{Name: "alpha", Path: alphaWS.Root(), Active: true},
				{Name: "beta", Path: betaWS.Root(), Active: false},
			},
		},
	})
	ui.SetWorkspaceResolver(&stubWorkspaceResolver{
		entries: map[string]ResolvedWorkspace{
			"alpha": {Name: "alpha", Workspace: alphaWS, Processes: nil},
			"beta":  {Name: "beta", Workspace: betaWS, Processes: betaProcs},
		},
	})

	api := ui.API()

	// 1. Parallel /file reads with X-Workspace and fallback (empty header -> default alpha).
	t.Run("files_parallel", func(t *testing.T) {
		var wg sync.WaitGroup
		cases := []struct {
			wsHeader string
			wsQuery  string
			want     string
		}{
			{wsHeader: "alpha", want: "from alpha\n"},
			{wsHeader: "beta", want: "from beta\n"},
			{wsQuery: "beta", want: "from beta\n"},
			{want: "from alpha\n"}, // empty header/query falls back to default
		}
		for _, tc := range cases {
			wg.Add(1)
			go func(tc struct {
				wsHeader string
				wsQuery  string
				want     string
			}) {
				defer wg.Done()
				target := "/file?path=README.md"
				if tc.wsQuery != "" {
					target += "&ws=" + tc.wsQuery
				}
				req := httptest.NewRequest(http.MethodGet, target, nil)
				if tc.wsHeader != "" {
					req.Header.Set("X-Workspace", tc.wsHeader)
				}
				rec := httptest.NewRecorder()
				api.ServeHTTP(rec, req)
				if rec.Code != http.StatusOK {
					t.Errorf("GET %s (header=%q) status=%d body=%s", target, tc.wsHeader, rec.Code, rec.Body.String())
					return
				}
				var got struct {
					Content string `json:"content"`
				}
				if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
					t.Errorf("unmarshal: %v", err)
					return
				}
				if got.Content != tc.want {
					t.Errorf("content = %q, want %q", got.Content, tc.want)
				}
			}(tc)
		}
		wg.Wait()
	})

	// 2. /changes is isolated per workspace.
	t.Run("changes_isolated", func(t *testing.T) {
		getChangesCount := func(name string) int {
			t.Helper()
			req := httptest.NewRequest(http.MethodGet, "/changes", nil)
			if name != "" {
				req.Header.Set("X-Workspace", name)
			}
			rec := httptest.NewRecorder()
			api.ServeHTTP(rec, req)
			if rec.Code != http.StatusOK {
				t.Fatalf("GET /changes (%q) status=%d body=%s", name, rec.Code, rec.Body.String())
			}
			var resp struct {
				Changes []changehistory.Change `json:"changes"`
			}
			if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
				t.Fatal(err)
			}
			return len(resp.Changes)
		}
		if got := getChangesCount("alpha"); got != 1 {
			t.Fatalf("alpha changes = %d, want 1", got)
		}
		if got := getChangesCount("beta"); got != 2 {
			t.Fatalf("beta changes = %d, want 2", got)
		}
		if got := getChangesCount(""); got != 1 {
			t.Fatalf("default changes = %d, want 1", got)
		}
	})

	// 3. /info and /processes reflect the resolved workspace's process manager.
	t.Run("processes_isolated", func(t *testing.T) {
		checkEnabled := func(name string, want bool) {
			t.Helper()
			req := httptest.NewRequest(http.MethodGet, "/info", nil)
			req.Header.Set("X-Workspace", name)
			rec := httptest.NewRecorder()
			api.ServeHTTP(rec, req)
			if rec.Code != http.StatusOK {
				t.Fatalf("GET /info (%q) status=%d body=%s", name, rec.Code, rec.Body.String())
			}
			var info infoResponse
			if err := json.Unmarshal(rec.Body.Bytes(), &info); err != nil {
				t.Fatal(err)
			}
			if info.Processes != want {
				t.Fatalf("%s processesEnabled = %v, want %v", name, info.Processes, want)
			}
		}
		checkEnabled("alpha", false)
		checkEnabled("beta", true)

		req := httptest.NewRequest(http.MethodGet, "/processes", nil)
		req.Header.Set("X-Workspace", "beta")
		rec := httptest.NewRecorder()
		api.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET /processes (beta) status=%d body=%s", rec.Code, rec.Body.String())
		}
	})

	// 4. GET /workspaces with X-Workspace adjusts active metadata for that tab.
	t.Run("workspaces_list_scoped", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/workspaces", nil)
		req.Header.Set("X-Workspace", "beta")
		rec := httptest.NewRecorder()
		api.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET /workspaces status=%d body=%s", rec.Code, rec.Body.String())
		}
		var list WorkspaceList
		if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil {
			t.Fatal(err)
		}
		if list.ActiveName != "beta" || list.ActiveRoot != betaWS.Root() {
			t.Fatalf("got active=%q root=%q, want beta", list.ActiveName, list.ActiveRoot)
		}
		for _, item := range list.Workspaces {
			wantActive := item.Name == "beta"
			if item.Active != wantActive {
				t.Fatalf("item %q active=%v, want %v", item.Name, item.Active, wantActive)
			}
		}
	})

	// 5. Unknown/deleted workspace returns 404.
	t.Run("unknown_workspace_404", func(t *testing.T) {
		for _, path := range []string{"/file?path=README.md", "/changes", "/processes", "/workspaces"} {
			req := httptest.NewRequest(http.MethodGet, path, nil)
			req.Header.Set("X-Workspace", "missing")
			rec := httptest.NewRecorder()
			api.ServeHTTP(rec, req)
			if rec.Code != http.StatusNotFound {
				t.Fatalf("GET %s with unknown ws: status=%d, want 404", path, rec.Code)
			}
		}
	})

	// 6. SSE /events?ws=alpha receives only alpha events, not beta events.
	t.Run("events_sse_isolated", func(t *testing.T) {
		srv := httptest.NewServer(api)
		defer srv.Close()

		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()

		req, err := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL+"/events?ws=alpha", nil)
		if err != nil {
			t.Fatal(err)
		}
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		if res.StatusCode != http.StatusOK {
			t.Fatalf("GET /events?ws=alpha status=%d", res.StatusCode)
		}

		lines := make(chan string, 32)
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

		// Write to beta first, then alpha. Alpha's stream must see alpha.txt
		// without leaking beta-noise.txt.
		if _, _, err := betaWS.WriteFile("beta-noise.txt", "ignore\n"); err != nil {
			t.Fatal(err)
		}
		if _, _, err := alphaWS.WriteFile("alpha-signal.txt", "seen\n"); err != nil {
			t.Fatal(err)
		}

		got := nextData()
		if strings.Contains(got, "beta-noise.txt") {
			t.Fatalf("alpha SSE stream leaked beta event: %q", got)
		}
		if !strings.Contains(got, "alpha-signal.txt") {
			t.Fatalf("alpha SSE stream = %q, want alpha-signal.txt", got)
		}
	})
}
