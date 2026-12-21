package skills

import (
	"errors"
	"testing"
)

func TestBatch1RejectsDuplicateSkillBaseName(t *testing.T) {
	root := t.TempDir()
	archive := buildTestZip(t, map[string]string{
		"repo-main/a/foo/SKILL.md": "---\nname: foo\ndescription: first\n---\nbody A\n",
		"repo-main/b/foo/SKILL.md": "---\nname: foo\ndescription: second\n---\nbody B\n",
	})
	if _, err := ExtractSkillsFromZip(root, archive, "repo", "", ""); !errors.Is(err, ErrInvalidSkill) {
		t.Fatalf("err = %v, want ErrInvalidSkill for duplicate basename", err)
	}
}
