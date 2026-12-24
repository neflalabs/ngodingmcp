package webui

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"ngodingmcp/internal/auth"
	"ngodingmcp/internal/gitread"
	"ngodingmcp/internal/workspace"
)

func isolateGitTest(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", home)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_CONFIG_GLOBAL", filepath.Join(home, "gitconfig"))
	t.Setenv("GIT_AUTHOR_NAME", "Test")
	t.Setenv("GIT_AUTHOR_EMAIL", "test@example.com")
	t.Setenv("GIT_COMMITTER_NAME", "Test")
	t.Setenv("GIT_COMMITTER_EMAIL", "test@example.com")
}

func runGitCmd(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

func writeTestFile(t *testing.T, dir, rel, content string) {
	t.Helper()
	full := filepath.Join(dir, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestGitEndpointsNonRepo(t *testing.T) {
	isolateGitTest(t)
	ws, err := workspace.New(t.TempDir(), 0)
	if err != nil {
		t.Fatal(err)
	}
	ui := New(ws, auth.New("secret-token", "session"), "test")
	mux := ui.API()

	for _, path := range []string{"/git/status", "/git/log", "/git/diff", "/git/show/HEAD"} {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s status=%d body=%s", path, rec.Code, rec.Body.String())
		}
		var resp map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
			t.Fatal(err)
		}
		if resp["isRepo"] != false || resp["reason"] != "not_repo" {
			t.Fatalf("GET %s unexpected body: %s", path, rec.Body.String())
		}
	}
}

func TestGitEndpointsOnRepoAndAuth(t *testing.T) {
	isolateGitTest(t)
	root := t.TempDir()
	runGitCmd(t, root, "init", "-q", "-b", "main")
	writeTestFile(t, root, "app.go", "package main\n")
	runGitCmd(t, root, "add", ".")
	runGitCmd(t, root, "commit", "-qm", "init app")

	writeTestFile(t, root, "app.go", "package main // staged\n")
	runGitCmd(t, root, "add", "app.go")
	writeTestFile(t, root, "notes.txt", "untracked\n")

	ws, err := workspace.New(root, 0)
	if err != nil {
		t.Fatal(err)
	}
	ui := New(ws, auth.New("secret-token", "session"), "test")
	mux := ui.API()

	// ScopeRead principal must be allowed on GET /git/*
	readCtx := auth.WithPrincipal(httptest.NewRequest(http.MethodGet, "/git/status", nil).Context(), auth.Principal{
		Method: "session",
		Scopes: map[auth.Scope]bool{auth.ScopeRead: true},
	})
	req := httptest.NewRequest(http.MethodGet, "/git/status", nil).WithContext(readCtx)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /git/status status=%d body=%s", rec.Code, rec.Body.String())
	}
	var sum gitread.StatusSummary
	if err := json.Unmarshal(rec.Body.Bytes(), &sum); err != nil {
		t.Fatal(err)
	}
	if !sum.IsRepo || sum.Branch != "main" || len(sum.Staged) != 1 || len(sum.Working) != 1 {
		t.Fatalf("unexpected status summary: %+v", sum)
	}

	// GET /git/log?limit=5
	req = httptest.NewRequest(http.MethodGet, "/git/log?limit=5", nil)
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /git/log status=%d body=%s", rec.Code, rec.Body.String())
	}
	var logResp struct {
		IsRepo  bool                  `json:"isRepo"`
		Entries []gitread.CommitEntry `json:"entries"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &logResp); err != nil {
		t.Fatal(err)
	}
	if !logResp.IsRepo || len(logResp.Entries) != 1 || logResp.Entries[0].Subject != "init app" {
		t.Fatalf("unexpected log response: %+v", logResp)
	}

	// GET /git/log?limit=0 -> 400
	req = httptest.NewRequest(http.MethodGet, "/git/log?limit=0", nil)
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for invalid limit, got %d", rec.Code)
	}

	// GET /git/show/HEAD (summary) and per-file diff
	req = httptest.NewRequest(http.MethodGet, "/git/show/HEAD", nil)
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /git/show/HEAD status=%d body=%s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "app.go") {
		t.Fatalf("expected app.go in show summary: %s", rec.Body.String())
	}

	req = httptest.NewRequest(http.MethodGet, "/git/show/HEAD?path=app.go", nil)
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "+package main") {
		t.Fatalf("unexpected show diff: %d %s", rec.Code, rec.Body.String())
	}

	// Invalid ref -> 400
	req = httptest.NewRequest(http.MethodGet, "/git/show/--all", nil)
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for invalid ref, got %d body=%s", rec.Code, rec.Body.String())
	}

	// GET /git/diff?staged=true
	req = httptest.NewRequest(http.MethodGet, "/git/diff?staged=true", nil)
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "staged") {
		t.Fatalf("unexpected staged diff: %d %s", rec.Code, rec.Body.String())
	}

	// GET /git/diff?staged=nope -> 400
	req = httptest.NewRequest(http.MethodGet, "/git/diff?staged=nope", nil)
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for invalid staged flag, got %d", rec.Code)
	}

	// client_token must still be rejected on /api/git/*
	ctCtx := auth.WithPrincipal(httptest.NewRequest(http.MethodGet, "/git/status", nil).Context(), auth.Principal{
		Method: "client_token",
		Scopes: map[auth.Scope]bool{auth.ScopeRead: true},
	})
	req = httptest.NewRequest(http.MethodGet, "/git/status", nil).WithContext(ctCtx)
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for client_token, got %d", rec.Code)
	}
}
