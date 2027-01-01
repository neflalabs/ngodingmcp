package app

import (
	"context"
	"strings"
	"testing"
	"time"

	"ngodingmcp/internal/config"
)

func shutdownTestServer(t *testing.T, srv *Server) {
	t.Helper()
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(ctx)
		config.SetBackend(nil)
	})
}

func TestNewUsesDefaultRunPolicy(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	config.SetBackend(nil)
	t.Cleanup(func() { config.SetBackend(nil) })

	srv, err := New(Config{
		Root:     t.TempDir(),
		Addr:     "127.0.0.1:0",
		Version:  "test",
		AllowRun: true,
	})
	if err != nil {
		t.Fatalf("New with default run policy: %v", err)
	}
	shutdownTestServer(t, srv)
	if srv.Root() == "" {
		t.Error("empty root")
	}
}

func TestNewRunDisabledNeedsNoPolicy(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	config.SetBackend(nil)
	t.Cleanup(func() { config.SetBackend(nil) })

	srv, err := New(Config{Root: t.TempDir(), Addr: "127.0.0.1:0", Version: "test"})
	if err != nil {
		t.Fatalf("New without run policy: %v", err)
	}
	shutdownTestServer(t, srv)
}

func TestNewDisableTools(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	config.SetBackend(nil)
	t.Cleanup(func() { config.SetBackend(nil) })

	srv, err := New(Config{Root: t.TempDir(), Addr: "127.0.0.1:0", Version: "test",
		DisableTools: []string{"inspect", "git_remote"}})
	if err != nil {
		t.Fatalf("New with disabled modules: %v", err)
	}
	shutdownTestServer(t, srv)
	_, err = New(Config{Root: t.TempDir(), Addr: "127.0.0.1:0", Version: "test", DisableTools: []string{"gitremote"}})
	if err == nil || !strings.Contains(err.Error(), "unknown tool module") {
		t.Fatalf("unknown module: err = %v, want an error", err)
	}
}
