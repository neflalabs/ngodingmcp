package webui

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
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
	u := New(ws, auth.New("tok", "session"), "test")
	u.SetWorkspaces(&stubWorkspacesList{list: WorkspaceList{}})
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

	target := filepath.Join(t.TempDir(), "workspace", "webumkm")
	payload, _ := json.Marshal(map[string]string{"path": target})
	rec := do(admin, string(payload))
	if rec.Code != http.StatusOK {
		t.Fatalf("mkdir status = %d: %s", rec.Code, rec.Body.String())
	}
	var out map[string]string
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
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

	filePath := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(filePath, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	fileBody, _ := json.Marshal(map[string]string{"path": filePath})
	if rec := do(admin, string(fileBody)); rec.Code != http.StatusBadRequest {
		t.Fatalf("existing file status = %d, want 400", rec.Code)
	}
	if rec := do(admin, `{"path":"relative/folder"}`); rec.Code != http.StatusBadRequest {
		t.Fatalf("relative path status = %d, want 400", rec.Code)
	}
	if rec := do(admin, `{"path":""}`); rec.Code != http.StatusBadRequest {
		t.Fatalf("empty path status = %d, want 400", rec.Code)
	}

	ro := auth.ReadOnlyPrincipal("key:ro", "ro", "api_key")
	readOnlyBody, _ := json.Marshal(map[string]string{"path": filepath.Join(t.TempDir(), "nope")})
	if rec := do(ro, string(readOnlyBody)); rec.Code != http.StatusForbidden {
		t.Fatalf("read-only mkdir status = %d, want 403", rec.Code)
	}
}
