package service

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDetectRunnerPATH_DiscoversGoAndDeduplicates(t *testing.T) {
	tmp := t.TempDir()
	goBin := filepath.Join(tmp, "custom-go", "bin")
	if err := os.MkdirAll(goBin, 0o755); err != nil {
		t.Fatal(err)
	}
	goExe := filepath.Join(goBin, "go")
	if err := os.WriteFile(goExe, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	got := detectRunnerPATH("/usr/bin", tmp, filepath.Join(tmp, "custom-go"), "")
	parts := filepath.SplitList(got)
	if len(parts) < 2 {
		t.Fatalf("expected discovered path in %q", got)
	}
	if parts[0] != "/usr/bin" {
		t.Fatalf("expected existing PATH first, got %q", parts[0])
	}

	count := 0
	for _, p := range parts {
		if p == goBin {
			count++
		}
	}
	if count != 1 {
		t.Fatalf("expected %q once, got %d in %q", goBin, count, got)
	}
}

func TestRenderUnitWithPath_IncludesEnvironment(t *testing.T) {
	unit := renderUnitWithPath("/usr/local/bin/ngodingmcp", "%h/.config/ngodingmcp/env", "/usr/local/go/bin:/usr/bin")
	if !strings.Contains(unit, `Environment="PATH=/usr/local/go/bin:/usr/bin"`) {
		t.Fatalf("expected Environment PATH line in unit:\n%s", unit)
	}
}
