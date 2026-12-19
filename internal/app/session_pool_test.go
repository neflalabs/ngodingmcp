package app

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"ngodingmcp/internal/config"
	"ngodingmcp/internal/mcpserver"
	"ngodingmcp/internal/webui"
	"ngodingmcp/internal/workspace"
)

type memConfigStore struct {
	cfg config.Config
}

func (s *memConfigStore) Load() config.Config { return s.cfg }
func (s *memConfigStore) Update(fn func(*config.Config)) error {
	fn(&s.cfg)
	return nil
}

func TestSessionRegistryAndSweep(t *testing.T) {
	reg := newSessionRegistry()
	now := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)
	reg.now = func() time.Time { return now }

	notify, unsub := reg.subscribe()
	defer unsub()
	waitEvent := func(what string) {
		t.Helper()
		select {
		case <-notify:
		default:
			t.Fatalf("expected session notification after %s", what)
		}
	}
	noEvent := func(what string) {
		t.Helper()
		select {
		case <-notify:
			t.Fatalf("unexpected session notification after %s", what)
		default:
		}
	}

	reg.set("sess-aaaa-1111", "/repo/a", "alpha", "", false)
	waitEvent("new session")
	noEvent("unchanged session set")
	reg.set("sess-bbbb-2222", "/repo/b", "beta", "", false)
	waitEvent("second session")

	// Re-setting the same root/name must not wake UI subscribers.
	reg.set("sess-bbbb-2222", "/repo/b", "beta", "", false)
	noEvent("no-op update")

	// Moving a session to another workspace must notify.
	reg.set("sess-bbbb-2222", "/repo/c", "gamma", "", false)
	waitEvent("session workspace switch")
	reg.set("sess-bbbb-2222", "/repo/b", "beta", "", false)
	waitEvent("session workspace switch back")

	if !reg.hasRoot("/repo/a") {
		t.Fatal("expected hasRoot(/repo/a) = true")
	}
	if reg.count() != 2 {
		t.Fatalf("expected 2 sessions, got %d", reg.count())
	}

	// Advance clock past TTL for alpha only; touch beta.
	now = now.Add(90 * time.Minute)
	reg.touch("sess-bbbb-2222")
	now = now.Add(60 * time.Minute)

	removed := reg.sweepIdle(2 * time.Hour)
	if removed != 1 {
		t.Fatalf("expected 1 swept session, got %d", removed)
	}
	if reg.hasRoot("/repo/a") {
		t.Fatal("expected /repo/a session to be swept")
	}
	if !reg.hasRoot("/repo/b") {
		t.Fatal("expected /repo/b session to remain active")
	}
	waitEvent("idle sweep")

	reg.delete("sess-bbbb-2222")
	waitEvent("session delete")
}

func TestWorkspacePoolEvictionRespectsSessionsAndDefault(t *testing.T) {
	now := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)
	dirA := t.TempDir()
	dirB := t.TempDir()

	pool := newWorkspacePool(func(settings workspace.Settings) (*poolEntry, error) {
		ws, err := workspace.New(settings.Root, settings.MaxRead)
		if err != nil {
			return nil, err
		}
		return &poolEntry{root: ws.Root(), ws: ws}, nil
	})
	pool.now = func() time.Time { return now }

	if _, err := pool.getOrCreate(workspace.Settings{Root: dirA, MaxRead: 1024}); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.getOrCreate(workspace.Settings{Root: dirB, MaxRead: 1024}); err != nil {
		t.Fatal(err)
	}

	now = now.Add(45 * time.Minute)
	evicted := pool.sweepIdle(30*time.Minute, func(root string) bool {
		return root == dirB
	}, dirA)
	if evicted != 0 {
		t.Fatalf("expected 0 evicted (dirA is default, dirB has session), got %d", evicted)
	}

	evicted = pool.sweepIdle(30*time.Minute, func(string) bool { return false }, dirA)
	if evicted != 1 {
		t.Fatalf("expected 1 evicted (dirB idle without session), got %d", evicted)
	}
}

func TestMultiSessionSwitchIsolationAndProtection(t *testing.T) {
	dirA := t.TempDir()
	dirB := t.TempDir()
	rootA, err := workspace.ResolveRoot(dirA)
	if err != nil {
		t.Fatal(err)
	}
	rootB, err := workspace.ResolveRoot(dirB)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(rootA, "a.txt"), []byte("a"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(rootB, "b.txt"), []byte("b"), 0o644); err != nil {
		t.Fatal(err)
	}

	wsA, err := workspace.New(rootA, 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	sessions := newSessionRegistry()
	pool := newWorkspacePool(func(settings workspace.Settings) (*poolEntry, error) {
		w, err := workspace.New(settings.Root, settings.MaxRead)
		if err != nil {
			return nil, err
		}
		return &poolEntry{root: w.Root(), ws: w}, nil
	})
	pool.seed(&poolEntry{root: rootA, ws: wsA})

	store := &memConfigStore{cfg: config.Config{
		Root: rootA,
		Workspaces: []config.SavedWorkspace{
			{Name: "alpha", Path: rootA},
			{Name: "beta", Path: rootB},
		},
	}}
	mgr := &workspaceManager{
		store:    store,
		ws:       wsA,
		defaults: webui.WorkspaceDefaults{MaxFileBytes: 1 << 20},
		sessions: sessions,
		pool:     pool,
	}

	// Empty session ID falls back to switching the global workspace.
	if _, err := mgr.SwitchWorkspace(context.Background(), "beta", false); err != nil {
		t.Fatalf("expected SwitchWorkspace without session ID to fall back globally, got: %v", err)
	}
	if mgr.ws.Root() != rootB {
		t.Fatalf("expected global root %q after fallback switch, got %q", rootB, mgr.ws.Root())
	}
	if _, err := mgr.SwitchWorkspace(context.Background(), "alpha", false); err != nil {
		t.Fatalf("expected SwitchWorkspace restore to alpha to succeed, got: %v", err)
	}

	ctxA := mcpserver.WithSessionID(context.Background(), "sess-client-a")
	ctxB := mcpserver.WithSessionID(context.Background(), "sess-client-b")

	// Register client A without an explicit switch; it must follow the Web UI
	// active workspace whenever the Web UI switches.
	if _, ok := mgr.ResolveSession("sess-client-a"); !ok {
		t.Fatal("ResolveSession(client A) failed")
	}
	if _, err := mgr.SwitchWorkspace(ctxB, "beta", false); err != nil {
		t.Fatalf("client B switch failed: %v", err)
	}
	if _, err := mgr.Switch(context.Background(), "beta", false); err != nil {
		t.Fatalf("Web UI switch failed: %v", err)
	}
	listFollow, err := mgr.ListWorkspaces(ctxA)
	if err != nil {
		t.Fatal(err)
	}
	if listFollow.ActiveName != "beta" {
		t.Fatalf("unbound client A should follow Web UI to beta, got %q", listFollow.ActiveName)
	}
	if _, err := mgr.Switch(context.Background(), "alpha", false); err != nil {
		t.Fatalf("Web UI switch back failed: %v", err)
	}
	// Explicitly switching client A to alpha binds it to alpha.
	if _, err := mgr.SwitchWorkspace(ctxA, "alpha", false); err != nil {
		t.Fatalf("client A switch failed: %v", err)
	}
	if _, err := mgr.Switch(context.Background(), "beta", false); err != nil {
		t.Fatalf("Web UI switch failed: %v", err)
	}
	if _, err := mgr.Switch(context.Background(), "alpha", false); err != nil {
		t.Fatalf("Web UI switch restore failed: %v", err)
	}

	// Global default root must NOT change.
	if mgr.ws.Root() != rootA {
		t.Fatalf("expected global root %q to remain unchanged, got %q", rootA, mgr.ws.Root())
	}

	listA, err := mgr.ListWorkspaces(ctxA)
	if err != nil {
		t.Fatal(err)
	}
	if listA.ActiveName != "alpha" {
		t.Fatalf("expected client A active workspace 'alpha', got %q", listA.ActiveName)
	}

	listB, err := mgr.ListWorkspaces(ctxB)
	if err != nil {
		t.Fatal(err)
	}
	if listB.ActiveName != "beta" {
		t.Fatalf("expected client B active workspace 'beta', got %q", listB.ActiveName)
	}

	// Deleting a workspace bound to an active session must be rejected.
	if _, err := mgr.Delete("beta"); err == nil {
		t.Fatal("expected Delete(beta) to fail while client B is bound to it")
	}

	// Changing the folder of a workspace bound to an active session must be rejected.
	otherDir := t.TempDir()
	if _, err := mgr.Save("beta", webui.WorkspaceInput{Name: "beta", Path: otherDir}); err == nil {
		t.Fatal("expected Save(beta) folder change to fail while client B is bound to it")
	}
}
