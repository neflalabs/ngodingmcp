package mcpserver

// Skill tools (read-only): list_skills, read_skill, skills_list, and skills_read.
// They mirror the ngodingmcp://skills resources for clients that only surface tools.

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"ngodingmcp/internal/skills"
)

// addSkillTools registers list_skills, read_skill, skills_list, and skills_read.
func addSkillTools(s *mcp.Server) {
	addListSkills(s)
	addReadSkill(s)
	addSkillsListAlias(s)
	addSkillsReadAlias(s)
}

func skillsRoot() (string, error) {
	dir, err := skills.DefaultDir()
	if err != nil || dir == "" {
		return "", errors.New("skills directory unavailable")
	}
	return dir, nil
}

type listSkillsArgs struct{}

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

func addListSkills(s *mcp.Server) {
	addTextTool(s, &mcp.Tool{
		Name:        "list_skills",
		Description: "List user skills (name and description) from the ngodingmcp skills directory.",
		Annotations: readOnly(),
	}, func(_ context.Context, _ *mcp.CallToolRequest, _ listSkillsArgs) (*mcp.CallToolResult, any, error) {
		res, err := runListSkills()
		return res, nil, err
	})
}

func addSkillsListAlias(s *mcp.Server) {
	addTextTool(s, &mcp.Tool{
		Name:        "skills_list",
		Description: "Alias of list_skills: list user skills from ~/.config/ngodingmcp/skills.",
		Annotations: readOnly(),
	}, func(_ context.Context, _ *mcp.CallToolRequest, _ listSkillsArgs) (*mcp.CallToolResult, any, error) {
		res, err := runListSkills()
		return res, nil, err
	})
}

type readSkillArgs struct {
	Name string `json:"name" jsonschema:"skill directory name from list_skills"`
	Path string `json:"path,omitempty" jsonschema:"supporting file inside the skill; omit for SKILL.md"`
}

func runReadSkill(in readSkillArgs) (*mcp.CallToolResult, error) {
	root, err := skillsRoot()
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(in.Path) != "" {
		content, err := skills.ReadFile(root, in.Name, in.Path)
		if err != nil {
			return nil, skillError(in.Name, err)
		}
		return textResult(content), nil
	}
	sk, err := skills.ReadSkill(root, in.Name)
	if err != nil {
		return nil, skillError(in.Name, err)
	}
	return textResult(sk.Body), nil
}

func addReadSkill(s *mcp.Server) {
	addTextTool(s, &mcp.Tool{
		Name:        "read_skill",
		Description: "Read a skill's SKILL.md instructions, or a supporting file with path.",
		Annotations: readOnly(),
	}, func(_ context.Context, _ *mcp.CallToolRequest, in readSkillArgs) (*mcp.CallToolResult, any, error) {
		res, err := runReadSkill(in)
		return res, nil, err
	})
}

func addSkillsReadAlias(s *mcp.Server) {
	addTextTool(s, &mcp.Tool{
		Name:        "skills_read",
		Description: "Alias of read_skill: read SKILL.md or a supporting file inside a skill.",
		Annotations: readOnly(),
	}, func(_ context.Context, _ *mcp.CallToolRequest, in readSkillArgs) (*mcp.CallToolResult, any, error) {
		res, err := runReadSkill(in)
		return res, nil, err
	})
}

// skillError maps skills errors to messages without host paths.
func skillError(name string, err error) error {
	switch {
	case errors.Is(err, skills.ErrNotFound):
		return fmt.Errorf("skill %q or file not found; call list_skills", name)
	case errors.Is(err, skills.ErrInvalidSkill):
		return fmt.Errorf("invalid skill name or path")
	default:
		return fmt.Errorf("cannot read skill %q", name)
	}
}
