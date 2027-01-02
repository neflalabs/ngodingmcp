package bundle

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"ngodingmcp/internal/store"
)

func seedSnapshotFixture(t *testing.T, cfgDir string) *store.Store {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(cfgDir, "skills", "demo"), 0o700); err != nil {
		t.Fatalf("mkdir skills: %v", err)
	}
	if err := os.WriteFile(filepath.Join(cfgDir, "skills", "demo", "SKILL.md"), []byte("# Demo Skill\n"), 0o600); err != nil {
		t.Fatalf("write skill: %v", err)
	}
	if err := os.WriteFile(filepath.Join(cfgDir, "env"), []byte("NGODINGMCP_TOKEN=tok-secret\n"), 0o600); err != nil {
		t.Fatalf("write env: %v", err)
	}

	st, err := store.Open(filepath.Join(cfgDir, store.DefaultDBFile))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	ctx := context.Background()
	now := time.Now().UTC()
	if err := st.SaveConfigAtomic(ctx, bundleConfigSettingKey, `{"addr":"127.0.0.1:8080"}`, []store.WorkspaceRecord{{Name: "ws-src", Path: "/tmp/ws-src"}}, nil); err != nil {
		t.Fatalf("save config: %v", err)
	}
	if err := st.InsertAPIKey(ctx, store.APIKeyRecord{
		ID:        "k-src",
		Name:      "source",
		Prefix:    "ng_src",
		KeyHash:   "hash-src",
		Scopes:    []string{"read"},
		CreatedAt: now,
	}); err != nil {
		t.Fatalf("insert api key: %v", err)
	}
	if err := st.InsertAuditEvent(ctx, store.AuditEventRecord{
		TS:        now,
		Workspace: "ws-src",
		Tool:      "write_file",
		Result:    "ok",
	}); err != nil {
		t.Fatalf("insert audit: %v", err)
	}
	return st
}

func TestSnapshotV2FullExportInspectAndDualModeImport(t *testing.T) {
	srcDir := t.TempDir()
	srcStore := seedSnapshotFixture(t, srcDir)

	archive := filepath.Join(t.TempDir(), "full-backup.tar.gz")
	exp, err := Export(ExportOptions{
		ConfigDir: srcDir,
		OutPath:   archive,
		Mode:      ModeFull,
		Store:     srcStore,
	})
	if err != nil {
		t.Fatalf("Export full: %v", err)
	}
	if exp.Schema != SnapshotSchemaVersion || exp.Mode != ModeFull {
		t.Fatalf("unexpected export meta: %+v", exp)
	}

	info, err := Inspect(archive)
	if err != nil {
		t.Fatalf("Inspect full: %v", err)
	}
	if !info.CanFull || info.Mode != ModeFull || !info.HasEnv || !info.HasKeys {
		t.Fatalf("unexpected inspect flags: %+v", info)
	}
	if info.Workspaces != 1 || info.APIKeys != 1 || info.AuditEvents != 1 {
		t.Fatalf("unexpected inspect counts: %+v", info)
	}
	if len(info.Skills) != 1 || info.Skills[0] != "demo" {
		t.Fatalf("unexpected skills: %+v", info.Skills)
	}

	// 1. Portable restore into a target dir with an existing local workspace.
	dstPortable := t.TempDir()
	dstStore, err := store.Open(filepath.Join(dstPortable, store.DefaultDBFile))
	if err != nil {
		t.Fatalf("open dst portable store: %v", err)
	}
	if err := dstStore.SaveConfigAtomic(context.Background(), bundleConfigSettingKey, `{"addr":"127.0.0.1:9090"}`, []store.WorkspaceRecord{{Name: "ws-local", Path: "/tmp/ws-local"}}, nil); err != nil {
		_ = dstStore.Close()
		t.Fatalf("seed dst config: %v", err)
	}
	_ = dstStore.Close()

	excludeEnv := false
	repPortable, err := Import(ImportOptions{
		ConfigDir:   dstPortable,
		ArchivePath: archive,
		Mode:        ModePortable,
		IncludeEnv:  &excludeEnv,
	})
	if err != nil {
		t.Fatalf("Import portable from full: %v", err)
	}
	if repPortable.Mode != ModePortable {
		t.Fatalf("expected ModePortable, got %q", repPortable.Mode)
	}
	if _, err := os.Stat(filepath.Join(dstPortable, "env")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected env to be skipped when IncludeEnv=false")
	}
	if _, err := os.Stat(filepath.Join(dstPortable, "skills", "demo", "SKILL.md")); err != nil {
		t.Fatalf("expected skill restored: %v", err)
	}
	localCfg, ok, err := loadConfigFromStore(dstPortable)
	if err != nil || !ok {
		t.Fatalf("load local config: ok=%v err=%v", ok, err)
	}
	if len(localCfg.Workspaces) != 1 || localCfg.Workspaces[0].Name != "ws-local" {
		t.Fatalf("expected local workspace preserved, got %+v", localCfg.Workspaces)
	}

	// 2. Full restore replaces DB (with .pre-restore backup) and restores env.
	dstFull := t.TempDir()
	existing, err := store.Open(filepath.Join(dstFull, store.DefaultDBFile))
	if err != nil {
		t.Fatalf("open existing dstFull store: %v", err)
	}
	_ = existing.Close()

	repFull, err := Import(ImportOptions{
		ConfigDir:   dstFull,
		ArchivePath: archive,
		Mode:        ModeFull,
	})
	if err != nil {
		t.Fatalf("Import full: %v", err)
	}
	if repFull.BackupDB == "" {
		t.Fatalf("expected pre-restore DB backup path")
	}
	if _, err := os.Stat(repFull.BackupDB); err != nil {
		t.Fatalf("pre-restore backup missing: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dstFull, "env")); err != nil {
		t.Fatalf("expected env restored in full mode: %v", err)
	}
	counts, err := store.ReadSnapshotCounts(context.Background(), filepath.Join(dstFull, store.DefaultDBFile))
	if err != nil {
		t.Fatalf("read restored counts: %v", err)
	}
	if counts.Workspaces != 1 || counts.APIKeys != 1 || counts.AuditEvents != 1 {
		t.Fatalf("unexpected full restored counts: %+v", counts)
	}
}

func TestSnapshotV2PortableRejectsFullRestore(t *testing.T) {
	srcDir := t.TempDir()
	srcStore := seedSnapshotFixture(t, srcDir)

	archive := filepath.Join(t.TempDir(), "portable-backup.tar.gz")
	if _, err := Export(ExportOptions{
		ConfigDir: srcDir,
		OutPath:   archive,
		Mode:      ModePortable,
		Store:     srcStore,
	}); err != nil {
		t.Fatalf("Export portable: %v", err)
	}
	info, err := Inspect(archive)
	if err != nil {
		t.Fatalf("Inspect portable: %v", err)
	}
	if info.CanFull || info.Mode != ModePortable || info.Workspaces != 0 || info.AuditEvents != 0 {
		t.Fatalf("unexpected portable inspect: %+v", info)
	}
	if _, err := Import(ImportOptions{
		ConfigDir:   t.TempDir(),
		ArchivePath: archive,
		Mode:        ModeFull,
	}); !errors.Is(err, ErrInvalidBundle) {
		t.Fatalf("expected ErrInvalidBundle when full-restoring portable archive, got %v", err)
	}
}
