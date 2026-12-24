package mcpserver

import (
	"context"
	"path/filepath"
	"testing"

	"ngodingmcp/internal/auth"
	"ngodingmcp/internal/procman"
	"ngodingmcp/internal/workspace"
)

func TestPublicProcessInfoRedactsHostPaths(t *testing.T) {
	root := t.TempDir()
	ws, err := workspace.New(root, 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	sub := filepath.Join(ws.Root(), "apps", "web")
	info := procman.Info{
		Dir:  sub,
		Argv: []string{filepath.Join(ws.Root(), "bin", "serve"), "/outside/secret/tool", "run"},
	}
	readCtx := auth.WithPrincipal(context.Background(), auth.ReadOnlyPrincipal("k", "ro", "api_key"))
	got := publicProcessInfo(readCtx, ws, info)
	if got.Dir != "apps/web" {
		t.Fatalf("Dir = %q, want apps/web", got.Dir)
	}
	if got.Argv[0] != "bin/serve" {
		t.Fatalf("workspace argv[0] = %q, want bin/serve", got.Argv[0])
	}
	if got.Argv[1] != "tool" {
		t.Fatalf("outside argv[1] = %q, want tool", got.Argv[1])
	}
	if info.Dir != sub {
		t.Fatal("input info was mutated")
	}
	adminCtx := auth.WithPrincipal(context.Background(), auth.AdminPrincipal("a", "admin", "shared_token"))
	adminGot := publicProcessInfo(adminCtx, ws, info)
	if adminGot.Dir != sub || adminGot.Argv[1] != "/outside/secret/tool" {
		t.Fatalf("admin info unexpectedly redacted: %+v", adminGot)
	}
}

func TestProcessWaitRequiresRunScope(t *testing.T) {
	if got := toolScopeForCall("process", []byte(`{"action":"wait"}`)); got != "workspace:run" {
		t.Fatalf("process wait scope = %q, want workspace:run", got)
	}
}
