package runner

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func setupTrustedSkillEnv(t *testing.T) (workspace, skillsDir, scriptPath string) {
	t.Helper()
	workspace = t.TempDir()
	skillsDir = t.TempDir()
	scriptsDir := filepath.Join(skillsDir, "taskdev", "scripts")
	if err := os.MkdirAll(scriptsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(skillsDir, "taskdev", "SKILL.md"), []byte("---\nname: taskdev\n---\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	scriptPath = filepath.Join(scriptsDir, "taskdev_cli.py")
	if err := os.WriteFile(scriptPath, []byte("print('ok')\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	return workspace, skillsDir, scriptPath
}

func TestTrustedSkillScript_AllowBuildAndOps(t *testing.T) {
	workspace, skillsDir, scriptPath := setupTrustedSkillEnv(t)

	for _, tier := range []Tier{TierBuild, TierOps} {
		r, err := New(Options{
			Root:      workspace,
			Tier:      tier,
			SkillsDir: skillsDir,
		})
		if err != nil {
			t.Fatalf("New(%s): %v", tier, err)
		}
		if err := r.Check([]string{"python3", scriptPath, "validate", "--root", "TaskDev", "--strict", "--json"}); err != nil {
			t.Errorf("tier %s: expected trusted skill script allowed, got %v", tier, err)
		}
		if err := r.Check([]string{"python", scriptPath, "next", "--json"}); err != nil {
			t.Errorf("tier %s: expected python trusted skill script allowed, got %v", tier, err)
		}
	}
}

func TestTrustedSkillScript_DenyTierRead(t *testing.T) {
	workspace, skillsDir, scriptPath := setupTrustedSkillEnv(t)

	r, err := New(Options{
		Root:      workspace,
		Tier:      TierRead,
		SkillsDir: skillsDir,
	})
	if err != nil {
		t.Fatal(err)
	}
	err = r.Check([]string{"python3", scriptPath, "validate"})
	if !errors.Is(err, ErrNotAllowed) {
		t.Fatalf("expected ErrNotAllowed on TierRead, got %v", err)
	}
}

func TestTrustedSkillScript_TailArgsStillConfined(t *testing.T) {
	workspace, skillsDir, scriptPath := setupTrustedSkillEnv(t)

	r, err := New(Options{
		Root:      workspace,
		Tier:      TierOps,
		SkillsDir: skillsDir,
	})
	if err != nil {
		t.Fatal(err)
	}

	cases := [][]string{
		{"python3", scriptPath, "init", "--root", "/etc"},
		{"python3", scriptPath, "init", "--root=/tmp/escape"},
		{"python3", scriptPath, "show", "../secret.md"},
	}
	for _, argv := range cases {
		if err := r.Check(argv); !errors.Is(err, ErrNotAllowed) {
			t.Errorf("expected ErrNotAllowed for %v, got %v", argv, err)
		}
	}
}

func TestTrustedSkillScript_RejectsSymlinkEscapeAndBadPaths(t *testing.T) {
	workspace, skillsDir, _ := setupTrustedSkillEnv(t)

	outside := t.TempDir()
	evil := filepath.Join(outside, "evil.py")
	if err := os.WriteFile(evil, []byte("print('evil')\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	linkPath := filepath.Join(skillsDir, "taskdev", "scripts", "link_evil.py")
	if err := os.Symlink(evil, linkPath); err != nil {
		t.Fatal(err)
	}
	nonScripts := filepath.Join(skillsDir, "taskdev", "other.py")
	if err := os.WriteFile(nonScripts, []byte("print('nope')\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	nonPy := filepath.Join(skillsDir, "taskdev", "scripts", "run.sh")
	if err := os.WriteFile(nonPy, []byte("echo nope\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	r, err := New(Options{
		Root:      workspace,
		Tier:      TierOps,
		SkillsDir: skillsDir,
	})
	if err != nil {
		t.Fatal(err)
	}

	cases := [][]string{
		{"python3", linkPath},
		{"python3", nonScripts},
		{"python3", nonPy},
		{"python3", evil},
		{"python3", "-c", "print(1)"},
		{"python3", "-m", "unittest"},
		{"bash", nonPy},
	}
	for _, argv := range cases {
		if err := r.Check(argv); !errors.Is(err, ErrNotAllowed) {
			t.Errorf("expected ErrNotAllowed for %v, got %v", argv, err)
		}
	}
}

func TestTrustedSkillScript_RejectsInterpreterPathMasquerade(t *testing.T) {
	workspace, skillsDir, scriptPath := setupTrustedSkillEnv(t)

	fakeDir := filepath.Join(workspace, "bin")
	if err := os.MkdirAll(fakeDir, 0o755); err != nil {
		t.Fatal(err)
	}
	fakePython := filepath.Join(fakeDir, "python3")
	if err := os.WriteFile(fakePython, []byte("#!/bin/sh\nprintf fake-ran\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	r, err := New(Options{
		Root:       workspace,
		Tier:       TierOps,
		SkillsDir:  skillsDir,
		CustomDeny: []string{"python3 *"},
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, argv0 := range []string{fakePython, "./bin/python3", "/usr/bin/python3", "python3 "} {
		err := r.Check([]string{argv0, scriptPath})
		if !errors.Is(err, ErrNotAllowed) {
			t.Errorf("expected ErrNotAllowed for interpreter %q, got %v", argv0, err)
		}
	}
	if err := r.Check([]string{"python3", scriptPath}); !errors.Is(err, ErrNotAllowed) {
		t.Fatalf("expected customDeny to block literal python3, got %v", err)
	}
}

func TestTrustedSkillScript_RejectsNonSkillPaths(t *testing.T) {
	workspace, skillsDir, _ := setupTrustedSkillEnv(t)

	nestedDir := filepath.Join(skillsDir, "taskdev", "scripts", "nested")
	if err := os.MkdirAll(nestedDir, 0o755); err != nil {
		t.Fatal(err)
	}
	nested := filepath.Join(nestedDir, "x.py")
	if err := os.WriteFile(nested, []byte("print('nested')\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	hiddenDir := filepath.Join(skillsDir, ".hidden", "scripts")
	if err := os.MkdirAll(hiddenDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(skillsDir, ".hidden", "SKILL.md"), []byte("---\nname: hidden\n---\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	hidden := filepath.Join(hiddenDir, "x.py")
	if err := os.WriteFile(hidden, []byte("print('hidden')\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	noSkillDir := filepath.Join(skillsDir, "noskill", "scripts")
	if err := os.MkdirAll(noSkillDir, 0o755); err != nil {
		t.Fatal(err)
	}
	noSkill := filepath.Join(noSkillDir, "x.py")
	if err := os.WriteFile(noSkill, []byte("print('noskill')\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	r, err := New(Options{
		Root:      workspace,
		Tier:      TierOps,
		SkillsDir: skillsDir,
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, script := range []string{nested, hidden, noSkill} {
		if err := r.Check([]string{"python3", script}); !errors.Is(err, ErrNotAllowed) {
			t.Errorf("expected ErrNotAllowed for script %q, got %v", script, err)
		}
	}
}

func TestTrustedSkillScript_CustomDenyWins(t *testing.T) {
	workspace, skillsDir, scriptPath := setupTrustedSkillEnv(t)

	r, err := New(Options{
		Root:       workspace,
		Tier:       TierOps,
		SkillsDir:  skillsDir,
		CustomDeny: []string{"python3 " + scriptPath},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := r.Check([]string{"python3", scriptPath, "next"}); !errors.Is(err, ErrNotAllowed) {
		t.Fatalf("expected customDeny to win, got %v", err)
	}
}
