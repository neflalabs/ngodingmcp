package mcpserver

// Consolidated skill tool: skill (actions: list, read, write, delete, import).
// Mirrors the ngodingmcp://skills resources for clients that only surface tools.

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"ngodingmcp/internal/skills"
)

type skillArgs struct {
	Action  string `json:"action" jsonschema:"list, read, write, delete or import"`
	Name    string `json:"name,omitempty" jsonschema:"skill directory name under ~/.config/ngodingmcp/skills"`
	Path    string `json:"path,omitempty" jsonschema:"supporting file inside the skill (or subfolder for import); omit for SKILL.md"`
	Content string `json:"content,omitempty" jsonschema:"full file content (for write)"`
	URL     string `json:"url,omitempty" jsonschema:"public GitHub repo or folder URL (for import)"`
	Ref     string `json:"ref,omitempty" jsonschema:"branch or tag (for import)"`
}

// addSkillTools registers the consolidated skill tool.
func addSkillTools(s *mcp.Server) {
	var skillMu sync.Mutex
	addTextTool(s, &mcp.Tool{
		Name:        "skill",
		Description: "Manage user skills in ~/.config/ngodingmcp/skills. action: list, read, write, delete or import (from public GitHub URL).",
		Annotations: destructive(),
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in skillArgs) (*mcp.CallToolResult, any, error) {
		switch strings.ToLower(strings.TrimSpace(in.Action)) {
		case "list":
			res, err := runListSkills()
			return res, nil, err
		case "read":
			res, err := runReadSkill(in.Name, in.Path)
			return res, nil, err
		case "write":
			skillMu.Lock()
			defer skillMu.Unlock()
			res, err := runWriteSkill(in.Name, in.Path, in.Content)
			return res, nil, err
		case "delete":
			skillMu.Lock()
			defer skillMu.Unlock()
			res, err := runDeleteSkill(in.Name, in.Path)
			return res, nil, err
		case "import":
			skillMu.Lock()
			defer skillMu.Unlock()
			res, err := runImportSkill(ctx, in)
			return res, nil, err
		default:
			return nil, nil, fmt.Errorf("unknown action %q; use list, read, write, delete or import", in.Action)
		}
	})
}

func skillsRoot() (string, error) {
	dir, err := skills.DefaultDir()
	if err != nil || dir == "" {
		return "", errors.New("skills directory unavailable")
	}
	return dir, nil
}

func runListSkills() (*mcp.CallToolResult, error) {
	root, err := skillsRoot()
	if err != nil {
		return nil, err
	}
	list, err := skills.ListFromDir(root)
	if err != nil {
		return nil, errors.New("cannot read skills directory")
	}
	if len(list) == 0 {
		return textResult("no skills found (add <name>/SKILL.md under ~/.config/ngodingmcp/skills)"), nil
	}
	var b strings.Builder
	for _, sk := range list {
		if sk.Description != "" {
			fmt.Fprintf(&b, "%s: %s\n", sk.Name, sk.Description)
		} else {
			fmt.Fprintf(&b, "%s\n", sk.Name)
		}
	}
	return textResult(b.String()), nil
}

func runReadSkill(name, path string) (*mcp.CallToolResult, error) {
	root, err := skillsRoot()
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(path) != "" {
		content, err := skills.ReadFile(root, name, path)
		if err != nil {
			return nil, skillError("read", name, err)
		}
		return textResult(content), nil
	}
	sk, err := skills.ReadSkill(root, name)
	if err != nil {
		return nil, skillError("read", name, err)
	}
	return textResult(sk.Body), nil
}

func runWriteSkill(name, path, content string) (*mcp.CallToolResult, error) {
	root, err := skillsRoot()
	if err != nil {
		return nil, err
	}
	rel, err := skills.WriteFile(root, name, path, content)
	if err != nil {
		return nil, skillError("write", name, err)
	}
	return textResult(fmt.Sprintf("wrote %s/%s (%d bytes)", name, rel, len(content))), nil
}

func runDeleteSkill(name, path string) (*mcp.CallToolResult, error) {
	root, err := skillsRoot()
	if err != nil {
		return nil, err
	}
	if err := skills.Delete(root, name, path); err != nil {
		return nil, skillError("delete", name, err)
	}
	if strings.TrimSpace(path) != "" {
		return textResult(fmt.Sprintf("deleted %s/%s", name, strings.TrimSpace(path))), nil
	}
	return textResult(fmt.Sprintf("deleted skill %s", name)), nil
}

func runImportSkill(ctx context.Context, in skillArgs) (*mcp.CallToolResult, error) {
	root, err := skillsRoot()
	if err != nil {
		return nil, err
	}
	results, err := skills.ImportFromGitHub(ctx, root, skills.ImportOptions{
		URL:  in.URL,
		Name: in.Name,
		Path: in.Path,
		Ref:  in.Ref,
	})
	if err != nil {
		return nil, skillError("import", in.Name, err)
	}
	var b strings.Builder
	for _, r := range results {
		fmt.Fprintf(&b, "imported %s (%d files, %d bytes)\n", r.Name, r.Files, r.Bytes)
	}
	return textResult(strings.TrimSpace(b.String())), nil
}

// skillError maps skills errors to messages without host paths.
func skillError(action, name string, err error) error {
	switch {
	case errors.Is(err, skills.ErrNotFound):
		return fmt.Errorf("skill %q or file not found; call skill with action=list", name)
	case errors.Is(err, skills.ErrInvalidSkill):
		return fmt.Errorf("invalid skill name or path")
	case errors.Is(err, skills.ErrInvalidURL):
		return fmt.Errorf("invalid GitHub URL")
	case errors.Is(err, skills.ErrNoSkillFound):
		return fmt.Errorf("no SKILL.md found in repository")
	case errors.Is(err, skills.ErrArchiveTooBig):
		return fmt.Errorf("archive exceeds size limit")
	default:
		return fmt.Errorf("cannot %s skill %q", action, name)
	}
}
