package skills

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestListAndReadSkill(t *testing.T) {
	root := t.TempDir()

	// Missing root should be fail-soft.
	empty, err := ListFromDir(filepath.Join(root, "missing"))
	if err != nil {
		t.Fatalf("ListFromDir missing: %v", err)
	}
	if len(empty) != 0 {
		t.Fatalf("expected 0 skills, got %d", len(empty))
	}

	skillDir := filepath.Join(root, "go-review")
	if err := os.MkdirAll(skillDir, 0o755); err != nil {
		t.Fatal(err)
	}
	content := "---\nname: go-review\ndescription: Check Go diffs\n---\nRun go test ./...\n"
	if err := os.WriteFile(filepath.Join(skillDir, "SKILL.md"), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(skillDir, "checklist.md"), []byte("- check errors\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	list, err := ListFromDir(root)
	if err != nil {
		t.Fatalf("ListFromDir: %v", err)
	}
	if len(list) != 1 || list[0].Name != "go-review" || list[0].Description != "Check Go diffs" {
		t.Fatalf("unexpected list: %+v", list)
	}

	sk, err := ReadSkill(root, "go-review")
	if err != nil {
		t.Fatalf("ReadSkill: %v", err)
	}
	if sk.Body != "Run go test ./...\n" {
		t.Fatalf("unexpected body: %q", sk.Body)
	}

	ref, err := ReadFile(root, "go-review", "checklist.md")
	if err != nil || ref != "- check errors\n" {
		t.Fatalf("ReadFile = %q, %v", ref, err)
	}

	if _, err := ReadFile(root, "go-review", "../SKILL.md"); !errors.Is(err, ErrInvalidSkill) {
		t.Fatalf("expected ErrInvalidSkill, got %v", err)
	}
}

func TestWriteAndDeleteSkill(t *testing.T) {
	root := t.TempDir()

	rel, err := WriteFile(root, "new-skill", "", "---\nname: new-skill\ndescription: New\n---\nBody\n")
	if err != nil || rel != "SKILL.md" {
		t.Fatalf("WriteFile SKILL.md = %q, %v", rel, err)
	}

	rel, err = WriteFile(root, "new-skill", "refs/guide.md", "guide\n")
	if err != nil || rel != "refs/guide.md" {
		t.Fatalf("WriteFile supporting = %q, %v", rel, err)
	}

	got, err := ReadFile(root, "new-skill", "refs/guide.md")
	if err != nil || got != "guide\n" {
		t.Fatalf("ReadFile after write = %q, %v", got, err)
	}

	if _, err := WriteFile(root, "new-skill", "../evil.md", "bad"); !errors.Is(err, ErrInvalidSkill) {
		t.Fatalf("WriteFile traversal = %v, want ErrInvalidSkill", err)
	}
	if _, err := WriteFile(root, "../evil", "", "bad"); !errors.Is(err, ErrInvalidSkill) {
		t.Fatalf("WriteFile bad name = %v, want ErrInvalidSkill", err)
	}

	if err := Delete(root, "new-skill", "refs/guide.md"); err != nil {
		t.Fatalf("Delete file: %v", err)
	}
	if _, err := ReadFile(root, "new-skill", "refs/guide.md"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("ReadFile after delete = %v, want ErrNotFound", err)
	}

	if err := Delete(root, "new-skill", ""); err != nil {
		t.Fatalf("Delete dir: %v", err)
	}
	if _, err := ReadSkill(root, "new-skill"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("ReadSkill after dir delete = %v, want ErrNotFound", err)
	}
}

func TestSkillMarkdownSymlinkEscapeRejected(t *testing.T) {
	root := t.TempDir()
	skillDir := filepath.Join(root, "evil")
	if err := os.MkdirAll(skillDir, 0o755); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(t.TempDir(), "secret.txt")
	if err := os.WriteFile(outside, []byte("TOP SECRET"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(skillDir, "SKILL.md")); err != nil {
		t.Skipf("symlink unsupported: %v", err)
	}
	if _, err := ReadSkill(root, "evil"); err == nil {
		t.Fatal("ReadSkill followed a symlinked SKILL.md outside the skill dir")
	}
	list, err := ListFromDir(root)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 0 {
		t.Fatalf("ListFromDir included symlink-escaped skill: %+v", list)
	}
}
