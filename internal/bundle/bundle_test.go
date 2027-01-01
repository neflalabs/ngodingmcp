package bundle

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"ngodingmcp/internal/config"
	"ngodingmcp/internal/store"

	_ "modernc.org/sqlite"
)

func TestExportAndImportRoundTrip(t *testing.T) {
	srcDir := t.TempDir()
	dstDir := t.TempDir()
	archive := filepath.Join(t.TempDir(), "portable.tar.gz")

	// Seed source config with workspace paths, auth, and forbidden runtime files.
	srcCfg := config.Config{
		Root:           "/old/root",
		Addr:           "127.0.0.1:8080",
		Token:          "src-token",
		AllowSensitive: true,
		Workspaces:     []config.SavedWorkspace{{Name: "old", Path: "/old/ws"}},
		WorkspaceRoots: []string{"/old/dev"},
	}
	rawCfg, _ := json.MarshalIndent(srcCfg, "", "  ")
	if err := os.WriteFile(filepath.Join(srcDir, "config.json"), rawCfg, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(srcDir, "keys.json"), []byte(`{"keys":[]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(srcDir, "oauth.json"), []byte(`{"clients":{}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(srcDir, "env"), []byte("GH_TOKEN=abc\nSSH_AUTH_SOCK=/tmp/sock\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	// Forbidden files must NOT be exported.
	for _, f := range []string{"processes.json", "ui-sessions.json", "audit.jsonl", "onboarding_pin", "updater.json"} {
		_ = os.WriteFile(filepath.Join(srcDir, f), []byte("secret"), 0o600)
	}
	skillDir := filepath.Join(srcDir, "skills", "demo")
	if err := os.MkdirAll(skillDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(skillDir, "run.sh"), []byte("#!/bin/sh\necho ok\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	// Symlink inside skills must be skipped on export.
	_ = os.Symlink("/etc/passwd", filepath.Join(skillDir, "evil-link"))

	exp, err := Export(ExportOptions{ConfigDir: srcDir, OutPath: archive})
	if err != nil {
		t.Fatalf("Export: %v", err)
	}
	if fi, err := os.Stat(archive); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("expected archive mode 0600, err=%v mode=%o", err, fi.Mode().Perm())
	}
	for _, f := range exp.Files {
		if strings.Contains(f, "processes.json") || strings.Contains(f, "audit.jsonl") || strings.Contains(f, "evil-link") {
			t.Fatalf("forbidden file leaked into bundle: %s", f)
		}
	}

	// Seed destination with local workspace and local-only skill.
	dstCfg := config.Config{
		Root:           "/new/root",
		Token:          "dst-token",
		Addr:           "0.0.0.0:9090",
		Workspaces:     []config.SavedWorkspace{{Name: "new", Path: "/new/ws"}},
		WorkspaceRoots: []string{"/new/dev"},
	}
	rawDst, _ := json.MarshalIndent(dstCfg, "", "  ")
	if err := os.WriteFile(filepath.Join(dstDir, "config.json"), rawDst, 0o600); err != nil {
		t.Fatal(err)
	}
	localSkill := filepath.Join(dstDir, "skills", "local-only")
	_ = os.MkdirAll(localSkill, 0o700)
	_ = os.WriteFile(filepath.Join(localSkill, "SKILL.md"), []byte("keep me"), 0o600)

	// DryRun must not write oauth.json or keys.json.
	dry, err := Import(ImportOptions{
		ConfigDir:   dstDir,
		ArchivePath: archive,
		DryRun:      true,
	})
	if err != nil || !dry.DryRun {
		t.Fatalf("DryRun failed: %v %+v", err, dry)
	}
	if _, err := os.Stat(filepath.Join(dstDir, "keys.json")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("DryRun unexpectedly created keys.json")
	}

	// Full import with --new-identity and --keep-local-auth.
	imp, err := Import(ImportOptions{
		ConfigDir:     dstDir,
		ArchivePath:   archive,
		NewIdentity:   true,
		KeepLocalAuth: true,
	})
	if err != nil {
		t.Fatalf("Import: %v", err)
	}
	if imp.RootEmpty {
		t.Fatalf("expected RootEmpty=false when destination has /new/root")
	}
	if _, err := os.Stat(filepath.Join(dstDir, "oauth.json")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("--new-identity must skip oauth.json")
	}
	gotRaw, err := os.ReadFile(filepath.Join(dstDir, "config.json"))
	if err != nil {
		t.Fatal(err)
	}
	var gotCfg config.Config
	if err := json.Unmarshal(gotRaw, &gotCfg); err != nil {
		t.Fatal(err)
	}
	if gotCfg.Root != "/new/root" || len(gotCfg.Workspaces) != 1 || gotCfg.Workspaces[0].Name != "new" {
		t.Fatalf("local workspaces were not preserved: %+v", gotCfg)
	}
	if gotCfg.Token != "dst-token" {
		t.Fatalf("--keep-local-auth did not preserve local token: %+v", gotCfg)
	}
	if !gotCfg.AllowSensitive {
		t.Fatalf("portable AllowSensitive was not applied")
	}
	// Check executable bit preserved on skill script.
	runInfo, err := os.Stat(filepath.Join(dstDir, "skills", "demo", "run.sh"))
	if err != nil || runInfo.Mode().Perm() != 0o700 {
		t.Fatalf("expected skill run.sh mode 0700, err=%v mode=%o", err, runInfo.Mode().Perm())
	}
	// Local-only skill must remain untouched.
	if _, err := os.Stat(filepath.Join(localSkill, "SKILL.md")); err != nil {
		t.Fatalf("local-only skill was removed")
	}
}

func TestImportRefusesWhenServerRunning(t *testing.T) {
	_, err := Import(ImportOptions{
		ConfigDir:     t.TempDir(),
		ArchivePath:   "nonexistent.tar.gz",
		ServerRunning: func() bool { return true },
	})
	if !errors.Is(err, ErrServerRunning) {
		t.Fatalf("expected ErrServerRunning, got %v", err)
	}
}

func TestRejectsTraversalAndSymlink(t *testing.T) {
	makeArchive := func(name string, typeflag byte) string {
		var buf bytes.Buffer
		gw := gzip.NewWriter(&buf)
		tw := tar.NewWriter(gw)
		_ = tw.WriteHeader(&tar.Header{Name: name, Typeflag: typeflag, Mode: 0o600, Size: 2})
		_, _ = tw.Write([]byte("hi"))
		_ = tw.Close()
		_ = gw.Close()
		p := filepath.Join(t.TempDir(), "bad.tar.gz")
		_ = os.WriteFile(p, buf.Bytes(), 0o600)
		return p
	}

	if _, err := Inspect(makeArchive("../escape", tar.TypeReg)); !errors.Is(err, ErrInvalidBundle) {
		t.Fatalf("expected ErrInvalidBundle for traversal, got %v", err)
	}
	if _, err := Inspect(makeArchive("skills/link", tar.TypeSymlink)); !errors.Is(err, ErrInvalidBundle) {
		t.Fatalf("expected ErrInvalidBundle for symlink, got %v", err)
	}
	if _, err := Inspect(makeArchive("processes.json", tar.TypeReg)); !errors.Is(err, ErrInvalidBundle) {
		t.Fatalf("expected ErrInvalidBundle for disallowed file, got %v", err)
	}
}

func makeValidBundle(t *testing.T, files map[string][]byte) string {
	t.Helper()
	sums := make(map[string]string, len(files))
	for name, data := range files {
		h := sha256.Sum256(data)
		sums[name] = hex.EncodeToString(h[:])
	}
	manifest, err := json.MarshalIndent(Manifest{
		Schema:    SchemaVersion,
		CreatedAt: time.Now().UTC(),
		Version:   "test",
		Files:     sums,
	}, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	gw := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gw)
	write := func(name string, data []byte) {
		if err := tw.WriteHeader(&tar.Header{Name: name, Typeflag: tar.TypeReg, Mode: 0o600, Size: int64(len(data))}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write(data); err != nil {
			t.Fatal(err)
		}
	}
	write(ManifestFile, manifest)
	for name, data := range files {
		write(name, data)
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gw.Close(); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(t.TempDir(), "bundle.tar.gz")
	if err := os.WriteFile(p, buf.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestImportSQLiteRollbackOnKeysFailure(t *testing.T) {
	cfgDir := t.TempDir()
	dbPath := filepath.Join(cfgDir, store.DefaultDBFile)
	st, err := store.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	oldCfg := `{"root":"/local/root","addr":"127.0.0.1:8080","token":"old-token","allowSensitive":false}`
	if err := st.SaveConfigAtomic(ctx, bundleConfigSettingKey, oldCfg, nil, []store.ClientTokenRecord{{Label: "local", TokenValue: "tok-old"}}); err != nil {
		t.Fatal(err)
	}
	if err := st.ReplaceAPIKeysAtomic(ctx, []store.APIKeyRecord{{ID: "k-old", Name: "old", Prefix: "p", KeyHash: "hash-old", Scopes: []string{"workspace:read"}}}); err != nil {
		t.Fatal(err)
	}
	_ = st.Close()
	if err := os.WriteFile(filepath.Join(cfgDir, "config.json"), []byte(oldCfg), 0o600); err != nil {
		t.Fatal(err)
	}

	archive := makeValidBundle(t, map[string][]byte{
		PortableConfigFile: []byte(`{"allowSensitive":true,"token":"new-token","clientTokens":[{"label":"new","token":"tok-new"}]}`),
		"keys.json":        []byte(`{invalid-json`),
	})

	if _, err := Import(ImportOptions{ConfigDir: cfgDir, ArchivePath: archive}); err == nil {
		t.Fatal("expected Import to fail on invalid keys.json")
	}

	st, err = store.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	rec, ok, err := st.GetSetting(ctx, bundleConfigSettingKey)
	if err != nil || !ok {
		t.Fatalf("GetSetting = (%v, %v, %v)", rec, ok, err)
	}
	if strings.Contains(rec.ValueJSON, "new-token") {
		t.Fatalf("F-01 reproduced: SQLite settings committed despite failed Import: %s", rec.ValueJSON)
	}
	toks, err := st.ListClientTokens(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(toks) != 1 || toks[0].Label != "local" {
		t.Fatalf("F-01 reproduced: SQLite client_tokens mutated despite failed Import: %+v", toks)
	}
}

func TestExportSQLiteFailsClosedOnImportMarkerError(t *testing.T) {
	cfgDir := t.TempDir()
	dbPath := filepath.Join(cfgDir, store.DefaultDBFile)
	st, err := store.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	_ = st.Close()

	// Drop import_markers so HasImportMarker returns a SQLite error.
	rawDB, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := rawDB.Exec("DROP TABLE import_markers"); err != nil {
		_ = rawDB.Close()
		t.Fatal(err)
	}
	_ = rawDB.Close()

	if err := os.WriteFile(filepath.Join(cfgDir, "config.json"), []byte(`{"token":"stale-disk"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cfgDir, "keys.json"), []byte(`{"keys":[]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(t.TempDir(), "export.tar.gz")
	if _, err := Export(ExportOptions{ConfigDir: cfgDir, OutPath: out}); err == nil {
		t.Fatal("F-02 reproduced: Export succeeded by silently swallowing HasImportMarker error")
	}
}

func TestImportSQLiteRollbackOnDuplicateKeyHash(t *testing.T) {
	cfgDir := t.TempDir()
	dbPath := filepath.Join(cfgDir, store.DefaultDBFile)
	st, err := store.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	oldCfg := `{"root":"/local/root","token":"old-token","allowSensitive":false}`
	if err := st.SaveConfigAtomic(ctx, bundleConfigSettingKey, oldCfg, nil, []store.ClientTokenRecord{{Label: "local", TokenValue: "tok-old"}}); err != nil {
		t.Fatal(err)
	}
	if err := st.ReplaceAPIKeysAtomic(ctx, []store.APIKeyRecord{{ID: "k-old", Name: "old", Prefix: "p", KeyHash: "hash-old", Scopes: []string{"workspace:read"}}}); err != nil {
		t.Fatal(err)
	}
	_ = st.Close()
	if err := os.WriteFile(filepath.Join(cfgDir, "config.json"), []byte(oldCfg), 0o600); err != nil {
		t.Fatal(err)
	}

	dupKeys := `{"keys":[{"id":"k1","name":"a","prefix":"p1","hash":"dup-hash"},{"id":"k2","name":"b","prefix":"p2","hash":"dup-hash"}]}`
	archive := makeValidBundle(t, map[string][]byte{
		PortableConfigFile: []byte(`{"allowSensitive":true,"token":"new-token","clientTokens":[{"label":"new","token":"tok-new"}]}`),
		"keys.json":        []byte(dupKeys),
	})

	if _, err := Import(ImportOptions{ConfigDir: cfgDir, ArchivePath: archive}); err == nil {
		t.Fatal("expected Import to fail on duplicate API key hash")
	}

	entries, _ := os.ReadDir(cfgDir)
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), "backup-") {
			t.Fatalf("expected backup dir to be cleaned up on failed Import, found %s", e.Name())
		}
	}

	st, err = store.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	rec, ok, err := st.GetSetting(ctx, bundleConfigSettingKey)
	if err != nil || !ok || strings.Contains(rec.ValueJSON, "new-token") {
		t.Fatalf("expected SQLite settings unchanged after duplicate hash rollback, got (%v, %v, %v)", rec, ok, err)
	}
	keys, err := st.ListAPIKeys(ctx)
	if err != nil || len(keys) != 1 || keys[0].ID != "k-old" {
		t.Fatalf("expected api_keys unchanged, got %+v err=%v", keys, err)
	}
}

func TestImportSQLiteInvalidOAuthAndNewIdentity(t *testing.T) {
	cfgDir := t.TempDir()
	dbPath := filepath.Join(cfgDir, store.DefaultDBFile)
	st, err := store.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	oldCfg := `{"root":"/local/root","token":"old-token"}`
	if err := st.SaveConfigAtomic(ctx, bundleConfigSettingKey, oldCfg, nil, nil); err != nil {
		t.Fatal(err)
	}
	future := time.Now().UTC().Add(24 * time.Hour)
	if err := st.ReplaceOAuthTokensAtomic(ctx, []store.OAuthRefreshTokenRecord{{
		TokenHash: "h-keep", ClientID: "c1", Scope: "read", FamilyID: "f1", ExpiresAt: future,
	}}, nil, time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	_ = st.Close()
	if err := os.WriteFile(filepath.Join(cfgDir, "config.json"), []byte(oldCfg), 0o600); err != nil {
		t.Fatal(err)
	}

	archive := makeValidBundle(t, map[string][]byte{
		PortableConfigFile: []byte(`{"allowSensitive":true,"token":"new-token"}`),
		"oauth.json":       []byte(`{invalid-json`),
	})

	if _, err := Import(ImportOptions{ConfigDir: cfgDir, ArchivePath: archive}); err == nil {
		t.Fatal("expected Import to fail on invalid oauth.json when NewIdentity=false")
	}

	// With NewIdentity=true, oauth.json is skipped and existing SQLite OAuth tokens stay intact.
	if _, err := Import(ImportOptions{ConfigDir: cfgDir, ArchivePath: archive, NewIdentity: true}); err != nil {
		t.Fatalf("expected Import with NewIdentity=true to skip oauth.json, got %v", err)
	}
	st, err = store.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	live, _, err := st.LoadOAuthTokens(ctx, time.Now().UTC())
	if err != nil || len(live) != 1 || live[0].TokenHash != "h-keep" {
		t.Fatalf("expected existing OAuth token preserved with NewIdentity=true, got %+v err=%v", live, err)
	}
}
