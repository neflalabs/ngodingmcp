package app

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"ngodingmcp/internal/config"
	"ngodingmcp/internal/store"
)

func TestConfigSinkImportAndRoundTrip(t *testing.T) {
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "ngodingmcp.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer db.Close()

	allow := true
	legacy := config.Config{
		Root:           "/tmp/proj",
		Addr:           "127.0.0.1:9999",
		Token:          "secret-main-token",
		AllowSensitive: true,
		ClientTokens: []config.ClientToken{
			{Label: "ide", Token: "tok-ide-1"},
		},
		Workspaces: []config.SavedWorkspace{
			{
				Name:           "proj",
				Path:           "/tmp/proj",
				AllowSensitive: &allow,
				MaxFileBytes:   1024,
				RunTier:        "build",
				CustomAllow:    []string{"go test"},
			},
		},
	}
	raw, err := json.Marshal(legacy)
	if err != nil {
		t.Fatalf("marshal legacy: %v", err)
	}
	legacyPath := filepath.Join(dir, "config.json")
	if err := os.WriteFile(legacyPath, raw, 0o600); err != nil {
		t.Fatalf("write legacy: %v", err)
	}

	// Import twice; second call must be a no-op.
	importLegacyConfig(db, legacyPath, nil)
	importLegacyConfig(db, legacyPath, nil)

	// Legacy file must remain untouched for rollback safety.
	if _, err := os.Stat(legacyPath); err != nil {
		t.Fatalf("legacy config.json should remain untouched: %v", err)
	}

	// Activate SQLite backend and restore afterward.
	config.SetBackend(newStoreConfigBackend(db))
	t.Cleanup(func() { config.SetBackend(nil) })

	got, err := config.LoadReadOnly()
	if err != nil {
		t.Fatalf("LoadReadOnly: %v", err)
	}
	if got.Token != "secret-main-token" || !got.AllowSensitive {
		t.Fatalf("unexpected base config: %+v", got)
	}
	if len(got.ClientTokens) != 1 || got.ClientTokens[0].Label != "ide" {
		t.Fatalf("unexpected client tokens: %+v", got.ClientTokens)
	}
	if len(got.Workspaces) != 1 || got.Workspaces[0].RunTier != "build" || got.Workspaces[0].AllowSensitive == nil || !*got.Workspaces[0].AllowSensitive {
		t.Fatalf("unexpected workspaces: %+v", got.Workspaces)
	}

	// Update via config.Update and verify persistence in normalized tables.
	if err := config.Update(func(c *config.Config) {
		c.ClientTokens = append(c.ClientTokens, config.ClientToken{Label: "cli", Token: "tok-cli-2"})
		c.Workspaces = append(c.Workspaces, config.SavedWorkspace{Name: "docs", Path: "/tmp/docs"})
		c.LockScripts = true
	}); err != nil {
		t.Fatalf("config.Update: %v", err)
	}

	toks, err := db.ListClientTokens(context.Background())
	if err != nil || len(toks) != 2 {
		t.Fatalf("expected 2 client_tokens in SQLite, got %d (err=%v)", len(toks), err)
	}
	wsList, err := db.ListWorkspaces(context.Background())
	if err != nil || len(wsList) != 2 {
		t.Fatalf("expected 2 workspaces in SQLite, got %d (err=%v)", len(wsList), err)
	}
	updated := config.LoadForRead()
	if !updated.LockScripts {
		t.Fatalf("expected LockScripts=true after Update")
	}
}

func TestNewCoreFailsClosedOnCorruptDB(t *testing.T) {
	cfgDir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", cfgDir)
	dbDir := filepath.Join(cfgDir, "ngodingmcp")
	if err := os.MkdirAll(dbDir, 0o700); err != nil {
		t.Fatal(err)
	}
	dbPath := filepath.Join(dbDir, store.DefaultDBFile)
	if err := os.WriteFile(dbPath, []byte("not a valid sqlite database"), 0o600); err != nil {
		t.Fatal(err)
	}
	// Legacy config.json exists, but NewCore must NOT fall back to it.
	if err := os.WriteFile(filepath.Join(dbDir, "config.json"), []byte(`{"token":"stale-revoked-token"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := NewCore(Config{Root: t.TempDir(), Version: "test"})
	if err == nil {
		t.Fatal("expected NewCore to fail closed when SQLite DB is corrupt, got nil")
	}
}

func TestNewCoreFailsClosedOnInvalidLegacyConfigImport(t *testing.T) {
	cfgDir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", cfgDir)
	dbDir := filepath.Join(cfgDir, "ngodingmcp")
	if err := os.MkdirAll(dbDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dbDir, "config.json"), []byte(`{invalid json`), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := NewCore(Config{Root: t.TempDir(), Version: "test"})
	if err == nil {
		t.Fatal("expected NewCore to fail closed when legacy config.json import fails, got nil")
	}
}
