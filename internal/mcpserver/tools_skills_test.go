package mcpserver_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func callSkillTool(t *testing.T, s *mcp.ClientSession, args map[string]any) (string, bool) {
	t.Helper()
	res, err := s.CallTool(context.Background(), &mcp.CallToolParams{Name: "skill", Arguments: args})
	if err != nil {
		t.Fatalf("CallTool skill: %v", err)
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

	out, isErr := callSkillTool(t, s, map[string]any{"action": "list"})
	if isErr || !strings.Contains(out, "go-review: Review Go") {
		t.Fatalf("skill list = %q (error %v)", out, isErr)
	}

	out, isErr = callSkillTool(t, s, map[string]any{"action": "read", "name": "go-review"})
	if isErr || !strings.Contains(out, "Check tests.") || strings.Contains(out, "description:") {
		t.Fatalf("skill read = %q (error %v)", out, isErr)
	}

	out, isErr = callSkillTool(t, s, map[string]any{"action": "read", "name": "go-review", "path": "notes.md"})
	if isErr || !strings.Contains(out, "note content") {
		t.Fatalf("skill read path = %q (error %v)", out, isErr)
	}

	out, isErr = callSkillTool(t, s, map[string]any{"action": "read", "name": "go-review", "path": "../../config.json"})
	if !isErr || strings.Contains(out, tmpConfig) {
		t.Fatalf("traversal not rejected: %q (error %v)", out, isErr)
	}

	out, isErr = callSkillTool(t, s, map[string]any{"action": "read", "name": "missing"})
	if !isErr || !strings.Contains(out, "action=list") {
		t.Fatalf("missing skill = %q (error %v)", out, isErr)
	}

	out, isErr = callSkillTool(t, s, map[string]any{
		"action":  "write",
		"name":    "new-skill",
		"content": "---\nname: new-skill\ndescription: Added via tool\n---\nHello.\n",
	})
	if isErr || !strings.Contains(out, "wrote new-skill/SKILL.md") {
		t.Fatalf("skill write = %q (error %v)", out, isErr)
	}

	out, isErr = callSkillTool(t, s, map[string]any{"action": "list"})
	if isErr || !strings.Contains(out, "new-skill: Added via tool") {
		t.Fatalf("skill list after write = %q (error %v)", out, isErr)
	}

	out, isErr = callSkillTool(t, s, map[string]any{
		"action":  "write",
		"name":    "new-skill",
		"path":    "notes.md",
		"content": "extra note\n",
	})
	if isErr || !strings.Contains(out, "wrote new-skill/notes.md") {
		t.Fatalf("skill write path = %q (error %v)", out, isErr)
	}

	out, isErr = callSkillTool(t, s, map[string]any{
		"action":  "write",
		"name":    "new-skill",
		"path":    "../escape.md",
		"content": "nope",
	})
	if !isErr {
		t.Fatalf("skill write traversal not rejected: %q", out)
	}

	out, isErr = callSkillTool(t, s, map[string]any{"action": "delete", "name": "new-skill", "path": "notes.md"})
	if isErr || !strings.Contains(out, "deleted new-skill/notes.md") {
		t.Fatalf("skill delete path = %q (error %v)", out, isErr)
	}

	out, isErr = callSkillTool(t, s, map[string]any{"action": "delete", "name": "new-skill"})
	if isErr || !strings.Contains(out, "deleted skill new-skill") {
		t.Fatalf("skill delete dir = %q (error %v)", out, isErr)
	}
}
