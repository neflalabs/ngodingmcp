package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"ngodingmcp/internal/config"
	"ngodingmcp/internal/store"
)

func TestExportImportCLI(t *testing.T) {
	srcXDG := t.TempDir()
	dstXDG := t.TempDir()
	archive := filepath.Join(t.TempDir(), "cli-bundle.tar.gz")

	t.Setenv("XDG_CONFIG_HOME", srcXDG)
	cfgDir := filepath.Join(srcXDG, "ngodingmcp")
	if err := os.MkdirAll(cfgDir, 0o700); err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(config.Config{Root: "/src/root", Token: "cli-tok", AllowDownload: true})
	if err := os.WriteFile(filepath.Join(cfgDir, "config.json"), raw, 0o600); err != nil {
		t.Fatal(err)
	}

	var out, errBuf bytes.Buffer
	if code := runExportCommand([]string{"--out", archive}, &out, &errBuf); code != 0 {
		t.Fatalf("export failed (%d): %s", code, errBuf.String())
	}

	t.Setenv("XDG_CONFIG_HOME", dstXDG)
	out.Reset()
	errBuf.Reset()
	if code := runImportCommand([]string{"--dry-run", archive}, strings.NewReader(""), &out, &errBuf); code != 0 {
		t.Fatalf("import --dry-run failed (%d): %s", code, errBuf.String())
	}
	if !strings.Contains(out.String(), "Dry-run OK") {
		t.Fatalf("unexpected dry-run output: %s", out.String())
	}
}

func TestExportImportCLISchemaV2Modes(t *testing.T) {
	srcXDG := t.TempDir()
	dstXDG := t.TempDir()
	archive := filepath.Join(t.TempDir(), "v2-full.tar.gz")

	t.Setenv("XDG_CONFIG_HOME", srcXDG)
	cfgDir := filepath.Join(srcXDG, "ngodingmcp")
	st, err := store.Open(filepath.Join(cfgDir, store.DefaultDBFile))
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SaveConfigAtomic(t.Context(), "config", `{"addr":"127.0.0.1:8080"}`, []store.WorkspaceRecord{{Name: "ws-cli", Path: "/tmp/ws-cli"}}, nil); err != nil {
		_ = st.Close()
		t.Fatal(err)
	}
	_ = st.Close()

	var out, errBuf bytes.Buffer
	if code := runExportCommand([]string{"--mode", "full", "--out", archive}, &out, &errBuf); code != 0 {
		t.Fatalf("export --mode full failed (%d): %s", code, errBuf.String())
	}
	if !strings.Contains(out.String(), "schema 2 full backup") {
		t.Fatalf("unexpected export output: %s", out.String())
	}

	t.Setenv("XDG_CONFIG_HOME", dstXDG)
	out.Reset()
	errBuf.Reset()
	if code := runImportCommand([]string{"--dry-run", "--mode", "full", archive}, strings.NewReader(""), &out, &errBuf); code != 0 {
		t.Fatalf("import --dry-run --mode full failed (%d): %s", code, errBuf.String())
	}
	if !strings.Contains(out.String(), "canFull=true") {
		t.Fatalf("expected canFull=true in output: %s", out.String())
	}
}
