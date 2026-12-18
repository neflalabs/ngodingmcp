package mcpserver_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestAgentsResource(t *testing.T) {
	s, ws := newExtraSession(t)
	ctx := context.Background()

	list, err := s.ListResources(ctx, nil)
	if err != nil {
		t.Fatalf("ListResources: %v", err)
	}
	found := false
	for _, r := range list.Resources {
		if r.URI == "ngodingmcp://agents" {
			found = true
			if r.MIMEType != "text/markdown" {
				t.Errorf("mime type = %q", r.MIMEType)
			}
		}
	}
	if !found {
		t.Fatalf("ngodingmcp://agents not listed: %+v", list.Resources)
	}

	if _, err := s.ReadResource(ctx, &mcp.ReadResourceParams{URI: "ngodingmcp://agents"}); err == nil {
		t.Fatal("reading without AGENTS.md should fail")
	}

	writeWorkspaceFile(t, ws, "AGENTS.md", "# Guide\n\nRun make check.\n")
	res, err := s.ReadResource(ctx, &mcp.ReadResourceParams{URI: "ngodingmcp://agents"})
	if err != nil {
		t.Fatalf("ReadResource: %v", err)
	}
	if len(res.Contents) != 1 || !strings.Contains(res.Contents[0].Text, "make check") {
		t.Fatalf("unexpected contents: %+v", res.Contents)
	}

	if err := os.Remove(filepath.Join(ws.Root(), "AGENTS.md")); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ReadResource(ctx, &mcp.ReadResourceParams{URI: "ngodingmcp://agents"}); err == nil {
		t.Fatal("reading a removed AGENTS.md should fail")
	}
}

func TestInstructionsMentionReadWorkflow(t *testing.T) {
	s, _ := newExtraSession(t)
	text := s.InitializeResult().Instructions
	for _, want := range []string{"ngodingmcp://agents", "outline", "read_symbol", "if_changed_since", "replace_text"} {
		if !strings.Contains(text, want) {
			t.Errorf("instructions miss %q:\n%s", want, text)
		}
	}
}

func TestSkillsResources(t *testing.T) {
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
	ctx := context.Background()

	catalog, err := s.ReadResource(ctx, &mcp.ReadResourceParams{URI: "ngodingmcp://skills"})
	if err != nil {
		t.Fatalf("ReadResource catalog: %v", err)
	}
	if len(catalog.Contents) != 1 || !strings.Contains(catalog.Contents[0].Text, "go-review") {
		t.Fatalf("unexpected catalog: %+v", catalog.Contents)
	}

	skillRes, err := s.ReadResource(ctx, &mcp.ReadResourceParams{URI: "ngodingmcp://skills/go-review"})
	if err != nil {
		t.Fatalf("ReadResource skill: %v", err)
	}
	if len(skillRes.Contents) != 1 || !strings.Contains(skillRes.Contents[0].Text, "Check tests.") {
		t.Fatalf("unexpected skill content: %+v", skillRes.Contents)
	}

	fileRes, err := s.ReadResource(ctx, &mcp.ReadResourceParams{URI: "ngodingmcp://skills/go-review/notes.md"})
	if err != nil {
		t.Fatalf("ReadResource skill file: %v", err)
	}
	if len(fileRes.Contents) != 1 || !strings.Contains(fileRes.Contents[0].Text, "note content") {
		t.Fatalf("unexpected skill file content: %+v", fileRes.Contents)
	}
}
