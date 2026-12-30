package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"ngodingmcp/internal/config"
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
