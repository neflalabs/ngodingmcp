package app

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"ngodingmcp/internal/config"
)

func TestDeleteMCPSessionRequiresOwnership(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())

	dirA, dirB := t.TempDir(), t.TempDir()
	if err := os.WriteFile(filepath.Join(dirA, "a.txt"), []byte("alpha"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dirB, "b.txt"), []byte("beta"), 0o644); err != nil {
		t.Fatal(err)
	}
	rootA, _ := filepath.Abs(dirA)
	rootB, _ := filepath.Abs(dirB)
	tokA := "client-token-alpha-0123456789"
	tokB := "client-token-beta-0123456789"
	if err := config.Update(func(c *config.Config) {
		c.Workspaces = []config.SavedWorkspace{
			{Name: "alpha", Path: rootA},
			{Name: "beta", Path: rootB},
		}
		c.ClientTokens = []config.ClientToken{
			{Label: "client-alpha", Token: tokA},
			{Label: "client-beta", Token: tokB},
		}
	}); err != nil {
		t.Fatal(err)
	}
	srv, err := New(Config{
		Root:          rootA,
		Addr:          "127.0.0.1:0",
		Version:       "test",
		Token:         testToken,
		OAuthDisabled: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := srv.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(ctx)
	})

	clientA := connectTestClient(t, srv.BaseURL(), tokA)
	clientB := connectTestClient(t, srv.BaseURL(), tokB)
	callToolText(t, clientA, "session_info", map[string]any{})
	callToolText(t, clientB, "session_info", map[string]any{})

	var victimID string
	for _, s := range srv.sessions.list() {
		if s.Label == "client-alpha" {
			victimID = s.ID
		}
	}
	if victimID == "" {
		t.Fatal("victim session not registered")
	}
	before := len(srv.sessions.list())

	req, err := http.NewRequest(http.MethodDelete, srv.BaseURL()+"/mcp", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+tokB)
	req.Header.Set("Mcp-Session-Id", victimID)
	req.Header.Set("Accept", "application/json, text/event-stream")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusForbidden {
		t.Fatalf("cross-session DELETE status = %d, want %d", res.StatusCode, http.StatusForbidden)
	}
	afterList := srv.sessions.list()
	stillThere := false
	for _, s := range afterList {
		if s.ID == victimID {
			stillThere = true
		}
	}
	if !stillThere || len(afterList) != before {
		t.Fatalf("victim session deleted by another token: before=%d after=%d stillThere=%v", before, len(afterList), stillThere)
	}
}
