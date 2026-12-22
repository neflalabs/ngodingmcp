package webui

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"ngodingmcp/internal/workspace"
)

func TestHandleCopy(t *testing.T) {
	root := t.TempDir()
	ws, err := workspace.New(root, 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := ws.WriteFile("dir/a.txt", "abc"); err != nil {
		t.Fatal(err)
	}
	ui := New(ws, nil, "test")
	api := ui.API()

	body, _ := json.Marshal(map[string]string{"from": "dir/a.txt", "to": "dir2/b.txt"})
	req := httptest.NewRequest(http.MethodPost, "/copy", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	api.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /copy status=%d body=%s", rec.Code, rec.Body.String())
	}
	data, err := os.ReadFile(filepath.Join(root, "dir2/b.txt"))
	if err != nil || string(data) != "abc" {
		t.Fatalf("copied content mismatch: %q err=%v", data, err)
	}
}
