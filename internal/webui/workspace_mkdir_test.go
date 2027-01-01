package webui

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"ngodingmcp/internal/auth"
	"ngodingmcp/internal/workspace"
)

func TestCreateWorkspaceFolder(t *testing.T) {
	ws, err := workspace.New(t.TempDir(), 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	rootDir := t.TempDir()
	outsideDir := t.TempDir()
	u := New(ws, auth.New("tok", "session"), "test")
	u.SetWorkspaces(&stubWorkspacesList{list: WorkspaceList{
		WorkspaceRoots: []string{rootDir},
	}})
	api := u.API()
	admin := auth.AdminPrincipal("ui", "ui", "ui_session")

	do := func(p auth.Principal, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:8080/workspaces/mkdir", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req = req.WithContext(auth.WithPrincipal(req.Context(), p))
		rec := httptest.NewRecorder()
		api.ServeHTTP(rec, req)
		return rec
	}

	payload, _ := json.Marshal(map[string]string{"parent": rootDir, "name": "webumkm", "scope": "roots"})
	rec := do(admin, string(payload))
	if rec.Code != http.StatusOK {
		t.Fatalf("mkdir status = %d: %s", rec.Code, rec.Body.String())
	}
	var out map[string]string
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(rootDir, "webumkm")
	resolved, err := filepath.EvalSymlinks(target)
	if err != nil {
		t.Fatal(err)
	}
	if out["path"] != resolved {
		t.Fatalf("path = %q, want %q", out["path"], resolved)
	}
	info, err := os.Stat(target)
	if err != nil || !info.IsDir() {
		t.Fatalf("created path is not a directory: %v", err)
	}

	// Existing directory succeeds idempotently.
	if rec := do(admin, string(payload)); rec.Code != http.StatusOK {
		t.Fatalf("existing folder status = %d: %s", rec.Code, rec.Body.String())
	}

	// Non-recursive: nested name with separator is rejected.
	for _, bad := range []map[string]string{
		{"parent": rootDir, "name": "a/b", "scope": "roots"},
		{"parent": rootDir, "name": `a\b`, "scope": "roots"},
		{"parent": rootDir, "name": "..", "scope": "roots"},
		{"parent": rootDir, "name": ".", "scope": "roots"},
		{"parent": rootDir, "name": "", "scope": "roots"},
		{"parent": rootDir, "name": "bad\nname", "scope": "roots"},
		{"parent": rootDir, "name": strings.Repeat("a", maxFolderNameLen+1), "scope": "roots"},
		{"parent": outsideDir, "name": "escape", "scope": "roots"},
		{"parent": "relative/folder", "name": "child"},
	} {
		b, _ := json.Marshal(bad)
		if rec := do(admin, string(b)); rec.Code != http.StatusBadRequest {
			t.Fatalf("bad mkdir %v status = %d, want 400: %s", bad, rec.Code, rec.Body.String())
		}
	}

	// Outside root is allowed when scope=all for admin.
	allPayload, _ := json.Marshal(map[string]string{"parent": outsideDir, "name": "ok-outside", "scope": "all"})
	if rec := do(admin, string(allPayload)); rec.Code != http.StatusOK {
		t.Fatalf("scope=all mkdir status = %d: %s", rec.Code, rec.Body.String())
	}

	// Existing file at target returns 400.
	filePath := filepath.Join(rootDir, "file")
	if err := os.WriteFile(filePath, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	fileBody, _ := json.Marshal(map[string]string{"parent": rootDir, "name": "file", "scope": "roots"})
	if rec := do(admin, string(fileBody)); rec.Code != http.StatusBadRequest {
		t.Fatalf("existing file status = %d, want 400", rec.Code)
	}

	// Symlink escape on existing name is rejected in scope=roots.
	escapeLink := filepath.Join(rootDir, "escape-link")
	if err := os.Symlink(outsideDir, escapeLink); err != nil {
		t.Fatal(err)
	}
	symBody, _ := json.Marshal(map[string]string{"parent": rootDir, "name": "escape-link", "scope": "roots"})
	if rec := do(admin, string(symBody)); rec.Code != http.StatusBadRequest {
		t.Fatalf("symlink escape mkdir status = %d, want 400: %s", rec.Code, rec.Body.String())
	}

	ro := auth.ReadOnlyPrincipal("key:ro", "ro", "api_key")
	if rec := do(ro, string(payload)); rec.Code != http.StatusForbidden {
		t.Fatalf("read-only mkdir status = %d, want 403", rec.Code)
	}
}

func TestBrowseWorkspaceDirs(t *testing.T) {
	ws, err := workspace.New(t.TempDir(), 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	rootDir := t.TempDir()
	outsideDir := t.TempDir()
	savedDir := filepath.Join(rootDir, "repo-git")
	skillDir := filepath.Join(rootDir, "my-skill")
	hiddenDir := filepath.Join(rootDir, ".agents")
	gitDir := filepath.Join(rootDir, ".git")
	for _, d := range []string{savedDir, skillDir, hiddenDir, gitDir} {
		if err := os.Mkdir(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Mkdir(filepath.Join(savedDir, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(skillDir, "SKILL.md"), []byte("# skill"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outsideDir, filepath.Join(rootDir, "outside-link")); err != nil {
		t.Fatal(err)
	}

	u := New(ws, auth.New("tok", "session"), "test")
	u.SetWorkspaces(&stubWorkspacesList{list: WorkspaceList{
		WorkspaceRoots: []string{rootDir},
		Workspaces: []WorkspaceItem{
			{Name: "repo-git", Path: savedDir},
		},
	}})
	api := u.API()
	admin := auth.AdminPrincipal("ui", "ui", "ui_session")

	get := func(p auth.Principal, rawURL string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8080"+rawURL, nil)
		req = req.WithContext(auth.WithPrincipal(req.Context(), p))
		rec := httptest.NewRecorder()
		api.ServeHTTP(rec, req)
		return rec
	}

	// Default scope=roots opens root itself, clears parent, hides dotfiles and escaping symlinks.
	rec := get(admin, "/workspaces/browse?scope=roots&mode=form")
	if rec.Code != http.StatusOK {
		t.Fatalf("browse roots status = %d: %s", rec.Code, rec.Body.String())
	}
	var res browseDirsResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &res); err != nil {
		t.Fatal(err)
	}
	resolvedRoot, _ := filepath.EvalSymlinks(rootDir)
	if res.Path != resolvedRoot {
		t.Fatalf("path = %q, want %q", res.Path, resolvedRoot)
	}
	if res.Parent != "" {
		t.Fatalf("boundary root parent = %q, want empty", res.Parent)
	}
	var names []string
	var repoEntry, skillEntry browseDirEntry
	for _, d := range res.Dirs {
		names = append(names, d.Name)
		if d.Name == "repo-git" {
			repoEntry = d
		}
		if d.Name == "my-skill" {
			skillEntry = d
		}
	}
	if !slices.Equal(names, []string{"my-skill", "repo-git"}) {
		t.Fatalf("dirs = %v, want [my-skill repo-git]", names)
	}
	if repoEntry.Registered != "saved" || !slices.Contains(repoEntry.Markers, "git") {
		t.Fatalf("repoEntry = %+v, want saved + git", repoEntry)
	}
	if !slices.Contains(skillEntry.Markers, "skill") {
		t.Fatalf("skillEntry = %+v, want skill marker", skillEntry)
	}

	// Child folder inside root has parent set back to root.
	recChild := get(admin, "/workspaces/browse?scope=roots&mode=form&path="+url.QueryEscape(savedDir))
	if recChild.Code != http.StatusOK {
		t.Fatalf("browse child status = %d: %s", recChild.Code, recChild.Body.String())
	}
	var childRes browseDirsResponse
	_ = json.Unmarshal(recChild.Body.Bytes(), &childRes)
	if childRes.Parent != resolvedRoot {
		t.Fatalf("child parent = %q, want %q", childRes.Parent, resolvedRoot)
	}

	// Outside root is rejected in scope=roots.
	if recOut := get(admin, "/workspaces/browse?scope=roots&path="+url.QueryEscape(outsideDir)); recOut.Code != http.StatusBadRequest {
		t.Fatalf("outside browse status = %d, want 400", recOut.Code)
	}

	// hidden=1 shows .agents but still hides .git in mode=form.
	recHidden := get(admin, "/workspaces/browse?scope=roots&mode=form&hidden=1&path="+url.QueryEscape(rootDir))
	if recHidden.Code != http.StatusOK {
		t.Fatalf("hidden browse status = %d: %s", recHidden.Code, recHidden.Body.String())
	}
	var hiddenRes browseDirsResponse
	_ = json.Unmarshal(recHidden.Body.Bytes(), &hiddenRes)
	var hiddenNames []string
	for _, d := range hiddenRes.Dirs {
		hiddenNames = append(hiddenNames, d.Name)
	}
	if !slices.Contains(hiddenNames, ".agents") || slices.Contains(hiddenNames, ".git") {
		t.Fatalf("hidden dirs = %v, want .agents present and .git hidden", hiddenNames)
	}

	// Non-admin is forbidden.
	ro := auth.ReadOnlyPrincipal("key:ro", "ro", "api_key")
	if recRO := get(ro, "/workspaces/browse?scope=roots"); recRO.Code != http.StatusForbidden {
		t.Fatalf("read-only browse status = %d, want 403", recRO.Code)
	}
}
