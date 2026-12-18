package webui

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"ngodingmcp/internal/auth"
	"ngodingmcp/internal/changehistory"
	"ngodingmcp/internal/workspace"
	"strings"
	"testing"
)

func TestChangesEndpointsAndWorkspaceHooks(t *testing.T) {
	ws, err := workspace.New(t.TempDir(), 0)
	if err != nil {
		t.Fatal(err)
	}
	buf, err := changehistory.New(changehistory.Options{Capacity: 20})
	if err != nil {
		t.Fatal(err)
	}
	ws.SetChangeHistory(buf)

	ui := New(ws, auth.New("secret-token", "session"), "test")
	mux := ui.API()

	// Record mutations via both MCP and Web UI paths.
	if _, _, err := ws.WriteFile("a.txt", "hello\n"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := ws.WriteFileFrom("webui", "a.txt", "hello\nworld\n"); err != nil {
		t.Fatal(err)
	}
	if _, err := ws.Mkdir("sub"); err != nil {
		t.Fatal(err)
	}
	if _, err := ws.Rename("a.txt", "sub/b.txt"); err != nil {
		t.Fatal(err)
	}
	if err := ws.Delete("sub/b.txt"); err != nil {
		t.Fatal(err)
	}

	// GET /api/changes
	req := httptest.NewRequest(http.MethodGet, "/changes", nil)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /changes status=%d body=%s", rec.Code, rec.Body.String())
	}
	var listResp struct {
		Changes []changehistory.Change `json:"changes"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &listResp); err != nil {
		t.Fatal(err)
	}
	if len(listResp.Changes) != 5 {
		t.Fatalf("len=%d, want 5: %+v", len(listResp.Changes), listResp.Changes)
	}
	if listResp.Changes[0].Op != "delete" || listResp.Changes[0].Diff != "" {
		t.Fatalf("unexpected newest summary: %+v", listResp.Changes[0])
	}
	if listResp.Changes[3].Op != "edit" || listResp.Changes[3].Source != "webui" {
		t.Fatalf("expected webui edit, got: %+v", listResp.Changes[3])
	}

	// GET /api/changes/{id}
	editID := listResp.Changes[3].ID
	req = httptest.NewRequest(http.MethodGet, "/changes/"+editID, nil)
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /changes/%s status=%d body=%s", editID, rec.Code, rec.Body.String())
	}
	var detail changehistory.Change
	if err := json.Unmarshal(rec.Body.Bytes(), &detail); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(detail.Diff, "+world") {
		t.Fatalf("expected +world in diff, got:\n%s", detail.Diff)
	}

	// GET /api/changes/{unknown} -> 404
	req = httptest.NewRequest(http.MethodGet, "/changes/nonexistent", nil)
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("expected 404, got %d", rec.Code)
	}

	// DELETE /api/changes -> clears buffer
	req = httptest.NewRequest(http.MethodDelete, "/changes", nil)
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("DELETE /changes status=%d body=%s", rec.Code, rec.Body.String())
	}
	if buf.Len() != 0 {
		t.Fatalf("expected empty buffer after DELETE, got %d", buf.Len())
	}
}
