package mcpserver_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func callSkillTool(t *testing.T, s *mcp.ClientSession, name string, args map[string]any) (string, bool) {
	t.Helper()
	res, err := s.CallTool(context.Background(), &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		t.Fatalf("CallTool %s: %v", name, err)
	}
	var b strings.Builder
	for _, c := range res.Content {
		if tc, ok := c.(*mcp.TextContent); ok {
			b.WriteString(tc.Text)
		}
	}
	return b.String(), res.IsError
}

func TestSkillTools(t *testing.T) {
	tmpConfig := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", tmpConfig)

	skillDir := filepath.Join(tmpConfig, "ngodingmcp", "skills", "go-review")
	if err := os.MkdirAll(skillDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(skillDir, "SKILL.md"), []byte("---\nname: go-review\ndescription: Review Go\n---\nCheck tests.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(skillDir, "notes.md"), []byte("note content\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	s, _ := newExtraSession(t)

	out, isErr := callSkillTool(t, s, "list_skills", map[string]any{})
	if isErr || !strings.Contains(out, "go-review: Review Go") {
		t.Fatalf("list_skills = %q (error %v)", out, isErr)
	}

	out, isErr = callSkillTool(t, s, "read_skill", map[string]any{"name": "go-review"})
	if isErr || !strings.Contains(out, "Check tests.") || strings.Contains(out, "description:") {
		t.Fatalf("read_skill = %q (error %v)", out, isErr)
	}

	out, isErr = callSkillTool(t, s, "read_skill", map[string]any{"name": "go-review", "path": "notes.md"})
	if isErr || !strings.Contains(out, "note content") {
		t.Fatalf("read_skill path = %q (error %v)", out, isErr)
	}

	out, isErr = callSkillTool(t, s, "read_skill", map[string]any{"name": "go-review", "path": "../../config.json"})
	if !isErr || strings.Contains(out, tmpConfig) {
		t.Fatalf("traversal not rejected: %q (error %v)", out, isErr)
	}

	out, isErr = callSkillTool(t, s, "read_skill", map[string]any{"name": "missing"})
	if !isErr || !strings.Contains(out, "list_skills") {
		t.Fatalf("missing skill = %q (error %v)", out, isErr)
	}

	// Verify skills_list and skills_read wrappers around internal/skills.
	out, isErr = callSkillTool(t, s, "skills_list", map[string]any{})
	if isErr || !strings.Contains(out, "go-review: Review Go") {
		t.Fatalf("skills_list = %q (error %v)", out, isErr)
	}

	out, isErr = callSkillTool(t, s, "skills_read", map[string]any{"name": "go-review"})
	if isErr || !strings.Contains(out, "Check tests.") || strings.Contains(out, "description:") {
		t.Fatalf("skills_read = %q (error %v)", out, isErr)
	}

	out, isErr = callSkillTool(t, s, "skills_read", map[string]any{"name": "go-review", "path": "notes.md"})
	if isErr || !strings.Contains(out, "note content") {
		t.Fatalf("skills_read path = %q (error %v)", out, isErr)
	}

	out, isErr = callSkillTool(t, s, "skills_read", map[string]any{"name": "go-review", "path": "../../config.json"})
	if !isErr || strings.Contains(out, tmpConfig) {
		t.Fatalf("skills_read traversal not rejected: %q (error %v)", out, isErr)
	}

	// Verify write_skill and delete_skill.
	out, isErr = callSkillTool(t, s, "write_skill", map[string]any{
		"name":    "new-skill",
		"content": "---\nname: new-skill\ndescription: Added via tool\n---\nHello.\n",
	})
	if isErr || !strings.Contains(out, "wrote new-skill/SKILL.md") {
		t.Fatalf("write_skill = %q (error %v)", out, isErr)
	}

	out, isErr = callSkillTool(t, s, "list_skills", map[string]any{})
	if isErr || !strings.Contains(out, "new-skill: Added via tool") {
		t.Fatalf("list_skills after write = %q (error %v)", out, isErr)
	}

	out, isErr = callSkillTool(t, s, "write_skill", map[string]any{
		"name":    "new-skill",
		"path":    "notes.md",
		"content": "extra note\n",
	})
	if isErr || !strings.Contains(out, "wrote new-skill/notes.md") {
		t.Fatalf("write_skill path = %q (error %v)", out, isErr)
	}

	out, isErr = callSkillTool(t, s, "write_skill", map[string]any{
		"name":    "new-skill",
		"path":    "../escape.md",
		"content": "nope",
	})
	if !isErr {
		t.Fatalf("write_skill traversal not rejected: %q", out)
	}

	out, isErr = callSkillTool(t, s, "delete_skill", map[string]any{"name": "new-skill", "path": "notes.md"})
	if isErr || !strings.Contains(out, "deleted new-skill/notes.md") {
		t.Fatalf("delete_skill path = %q (error %v)", out, isErr)
	}

	out, isErr = callSkillTool(t, s, "delete_skill", map[string]any{"name": "new-skill"})
	if isErr || !strings.Contains(out, "deleted skill new-skill") {
		t.Fatalf("delete_skill dir = %q (error %v)", out, isErr)
	}
}
