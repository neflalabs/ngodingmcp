package workspace

import (
	"errors"
	"testing"
)

func TestIsLockedScript(t *testing.T) {
	cases := map[string]bool{
		"package.json":            true,
		"web/package.json":        true,
		"Makefile":                true,
		"sub/GNUmakefile":         true,
		"build/rules.mk":          true,
		".husky/pre-commit":       true,
		".githooks/post-checkout": true,
		"src/index.js":            false,
		"README.md":               false,
		"package-lock.json":       false,
		"internal/app/app.go":     false,
	}
	for p, want := range cases {
		if got := IsLockedScript(p); got != want {
			t.Errorf("IsLockedScript(%q) = %v, want %v", p, got, want)
		}
	}
}

func TestLockScriptsGuardsMutations(t *testing.T) {
	ws := newTestWorkspace(t)
	mustWrite(t, ws, "package.json", `{"scripts":{"build":"echo ok"}}`)
	mustWrite(t, ws, "app/Makefile", "build:\n\techo ok\n")
	mustWrite(t, ws, ".husky/pre-commit", "#!/bin/sh\nexit 0\n")
	mustWrite(t, ws, "src/main.go", "package main\n")

	ws.SetLockScripts(true)

	// Reading remains allowed.
	if _, err := ws.ReadFile("package.json", 0, 0); err != nil {
		t.Fatalf("ReadFile(package.json) should remain allowed when locked: %v", err)
	}

	// Direct writes/edits are rejected.
	if _, _, err := ws.WriteFile("package.json", `{}`); !errors.Is(err, ErrScriptLocked) {
		t.Fatalf("WriteFile(package.json) err = %v, want ErrScriptLocked", err)
	}
	if _, err := ws.EditFile("app/Makefile", []Edit{{Old: "ok", New: "bad"}}, false); !errors.Is(err, ErrScriptLocked) {
		t.Fatalf("EditFile(app/Makefile) err = %v, want ErrScriptLocked", err)
	}
	if _, _, err := ws.WriteFile(".husky/pre-push", "bad"); !errors.Is(err, ErrScriptLocked) {
		t.Fatalf("WriteFile(.husky/pre-push) err = %v, want ErrScriptLocked", err)
	}

	// Rename / move / delete (direct and recursive) are rejected.
	if _, err := ws.Rename("package.json", "package.bak.json"); !errors.Is(err, ErrScriptLocked) {
		t.Fatalf("Rename(package.json) err = %v, want ErrScriptLocked", err)
	}
	if _, err := ws.Rename("src/main.go", "package.json"); !errors.Is(err, ErrScriptLocked) {
		t.Fatalf("Rename into package.json err = %v, want ErrScriptLocked", err)
	}
	if err := ws.Delete("package.json"); !errors.Is(err, ErrScriptLocked) {
		t.Fatalf("Delete(package.json) err = %v, want ErrScriptLocked", err)
	}
	if err := ws.Delete("app", true); !errors.Is(err, ErrScriptLocked) {
		t.Fatalf("recursive Delete(app containing Makefile) err = %v, want ErrScriptLocked", err)
	}

	// Unrelated source files remain writable.
	if _, _, err := ws.WriteFile("src/main.go", "package main\nfunc main() {}\n"); err != nil {
		t.Fatalf("WriteFile(src/main.go) should remain allowed: %v", err)
	}
}

func TestLockScriptsBlocksSearchReplace(t *testing.T) {
	ws := newTestWorkspace(t)
	mustWrite(t, ws, "package.json", `{"scripts":{"build":"echo needle"}}`)
	mustWrite(t, ws, "src/main.go", "package main\n// needle\n")
	ws.SetLockScripts(true)

	// Dry-run must exclude locked scripts.
	dry, err := ws.SearchReplace(".", "needle", "replaced", "", true, 10)
	if err != nil {
		t.Fatalf("dry-run SearchReplace: %v", err)
	}
	for _, f := range dry.Files {
		if f.Path == "package.json" {
			t.Fatalf("dry-run SearchReplace included locked script package.json: %+v", dry.Files)
		}
	}
	if len(dry.Files) != 1 || dry.Files[0].Path != "src/main.go" {
		t.Fatalf("dry-run SearchReplace files = %+v, want only src/main.go", dry.Files)
	}

	// Real write must update src/main.go and leave package.json untouched.
	res, err := ws.SearchReplace(".", "needle", "replaced", "", false, 10)
	if err != nil {
		t.Fatalf("SearchReplace: %v", err)
	}
	if res.FilesChanged != 1 {
		t.Fatalf("FilesChanged = %d, want 1 (%+v)", res.FilesChanged, res.Files)
	}
	gotPkg, err := ws.ReadFile("package.json", 0, 0)
	if err != nil {
		t.Fatalf("ReadFile(package.json): %v", err)
	}
	if gotPkg.Content != `{"scripts":{"build":"echo needle"}}` {
		t.Fatalf("locked package.json was modified: %q", gotPkg.Content)
	}
}
