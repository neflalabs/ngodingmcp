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
