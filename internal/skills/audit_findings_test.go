package skills

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

func TestExtractSkillsFromZipTransactionalOnLimit(t *testing.T) {
	root := t.TempDir()
	entries := map[string]string{
		"repo-main/skill1/SKILL.md": "---\nname: skill1\ndescription: demo\n---\nbody\n",
	}
	for i := 0; i < maxExtractFiles+5; i++ {
		entries[fmt.Sprintf("repo-main/skill1/f%03d.txt", i)] = "x"
	}
	archive := buildTestZip(t, entries)
	if _, err := ExtractSkillsFromZip(root, archive, "repo", "", ""); !errors.Is(err, ErrArchiveTooBig) {
		t.Fatalf("err = %v, want ErrArchiveTooBig", err)
	}
	written := 0
	if err := filepath.Walk(root, func(_ string, info os.FileInfo, err error) error {
		if err == nil && !info.IsDir() {
			written++
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if written != 0 {
		t.Fatalf("failed import left %d file(s) under skills root", written)
	}
}

func TestExtractSkillsFromZipPreservesExistingOnFailure(t *testing.T) {
	root := t.TempDir()
	if _, err := WriteFile(root, "existing", "", "old SKILL.md\n"); err != nil {
		t.Fatal(err)
	}
	if _, err := WriteFile(root, "existing", "old.txt", "old support\n"); err != nil {
		t.Fatal(err)
	}
	entries := map[string]string{
		"repo-main/existing/SKILL.md": "new SKILL.md\n",
	}
	for i := 0; i < maxExtractFiles+2; i++ {
		entries[fmt.Sprintf("repo-main/existing/f%03d.txt", i)] = "x"
	}
	archive := buildTestZip(t, entries)
	if _, err := ExtractSkillsFromZip(root, archive, "repo", "", ""); !errors.Is(err, ErrArchiveTooBig) {
		t.Fatalf("err = %v, want ErrArchiveTooBig", err)
	}
	got, err := ReadSkill(root, "existing")
	if err != nil {
		t.Fatal(err)
	}
	if got.Body != "old SKILL.md\n" {
		t.Fatalf("SKILL.md body = %q, want old content", got.Body)
	}
	oldSupport, err := ReadFile(root, "existing", "old.txt")
	if err != nil || oldSupport != "old support\n" {
		t.Fatalf("old supporting file = %q, %v", oldSupport, err)
	}
	entriesDir, err := os.ReadDir(filepath.Join(root, "existing"))
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entriesDir {
		if e.Name() != "SKILL.md" && e.Name() != "old.txt" {
			t.Fatalf("failed import left extra file %q", e.Name())
		}
	}
}

func TestWriteFileRejectsSymlinkEscapeWithoutSideEffects(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "skill1"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(root, "skill1", "escape")); err != nil {
		t.Skipf("symlink unsupported: %v", err)
	}
	_, err := WriteFile(root, "skill1", "escape/created-by-writefile/sub/file.txt", "x")
	if !errors.Is(err, ErrInvalidSkill) {
		t.Fatalf("WriteFile err = %v, want ErrInvalidSkill", err)
	}
	created := filepath.Join(outside, "created-by-writefile")
	if _, statErr := os.Stat(created); statErr == nil {
		t.Fatalf("WriteFile created outside directory %s before rejecting escape", created)
	}
}
