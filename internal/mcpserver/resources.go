package mcpserver

// MCP resources. They are fetched on demand and therefore do not add to the
// tools/list budget. ngodingmcp://agents exposes AGENTS.md from the workspace
// root, and ngodingmcp://skills exposes user skills from
// ~/.config/ngodingmcp/skills.

import (
	"context"
	"encoding/json"
	"net/url"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"ngodingmcp/internal/skills"
)

func addResources(s *mcp.Server, ws Workspace, uri string) {
	s.AddResource(&mcp.Resource{
		URI:         uri,
		Name:        "AGENTS.md",
		Title:       "Project guide (AGENTS.md)",
		Description: "Project structure, conventions and test commands from AGENTS.md at the workspace root.",
		MIMEType:    "text/markdown",
	}, func(ctx context.Context, req *mcp.ReadResourceRequest) (*mcp.ReadResourceResult, error) {
		res, err := resolveWorkspace(ctx, ws).ReadFile("AGENTS.md", 0, 0)
		if err != nil {
			return nil, mcp.ResourceNotFoundError(req.Params.URI)
		}
		return &mcp.ReadResourceResult{Contents: []*mcp.ResourceContents{{
			URI:      req.Params.URI,
			MIMEType: "text/markdown",
			Text:     res.Content,
		}}}, nil
	})

	skillsDir := func() (string, error) {
		dir, err := skills.DefaultDir()
		if err != nil || dir == "" {
			return "", skills.ErrNotFound
		}
		return dir, nil
	}
	s.AddResource(&mcp.Resource{
		URI:         "ngodingmcp://skills",
		Name:        "skills",
		Title:       "User skills catalog",
		Description: "Discovered skills under ~/.config/ngodingmcp/skills.",
		MIMEType:    "application/json",
	}, func(_ context.Context, req *mcp.ReadResourceRequest) (*mcp.ReadResourceResult, error) {
		dir, err := skillsDir()
		if err != nil {
			return nil, mcp.ResourceNotFoundError(req.Params.URI)
		}
		list, err := skills.ListFromDir(dir)
		if err != nil {
			return nil, mcp.ResourceNotFoundError(req.Params.URI)
		}
		payload, err := json.MarshalIndent(list, "", "  ")
		if err != nil {
			return nil, err
		}
		return &mcp.ReadResourceResult{Contents: []*mcp.ResourceContents{{
			URI:      req.Params.URI,
			MIMEType: "application/json",
			Text:     string(payload),
		}}}, nil
	})

	s.AddResourceTemplate(&mcp.ResourceTemplate{
		URITemplate: "ngodingmcp://skills/{name}",
		Name:        "skill",
		Title:       "Skill instructions (SKILL.md)",
		Description: "Read SKILL.md for a named skill from ~/.config/ngodingmcp/skills.",
		MIMEType:    "text/markdown",
	}, func(_ context.Context, req *mcp.ReadResourceRequest) (*mcp.ReadResourceResult, error) {
		name, ok := parseSkillNameFromURI(req.Params.URI)
		if !ok {
			return nil, mcp.ResourceNotFoundError(req.Params.URI)
		}
		dir, err := skillsDir()
		if err != nil {
			return nil, mcp.ResourceNotFoundError(req.Params.URI)
		}
		sk, err := skills.ReadSkill(dir, name)
		if err != nil {
			return nil, mcp.ResourceNotFoundError(req.Params.URI)
		}
		return &mcp.ReadResourceResult{Contents: []*mcp.ResourceContents{{
			URI:      req.Params.URI,
			MIMEType: "text/markdown",
			Text:     sk.Body,
		}}}, nil
	})

	s.AddResourceTemplate(&mcp.ResourceTemplate{
		URITemplate: "ngodingmcp://skills/{name}/{path}",
		Name:        "skill_file",
		Title:       "Skill supporting file",
		Description: "Read a supporting file inside a named skill directory.",
		MIMEType:    "text/plain",
	}, func(_ context.Context, req *mcp.ReadResourceRequest) (*mcp.ReadResourceResult, error) {
		name, relPath, ok := parseSkillFileFromURI(req.Params.URI)
		if !ok {
			return nil, mcp.ResourceNotFoundError(req.Params.URI)
		}
		dir, err := skillsDir()
		if err != nil {
			return nil, mcp.ResourceNotFoundError(req.Params.URI)
		}
		content, err := skills.ReadFile(dir, name, relPath)
		if err != nil {
			return nil, mcp.ResourceNotFoundError(req.Params.URI)
		}
		return &mcp.ReadResourceResult{Contents: []*mcp.ResourceContents{{
			URI:      req.Params.URI,
			MIMEType: "text/plain",
			Text:     content,
		}}}, nil
	})
}

func parseSkillNameFromURI(raw string) (string, bool) {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "ngodingmcp" || u.Host != "skills" {
		return "", false
	}
	trimmed := strings.Trim(u.Path, "/")
	if trimmed == "" || strings.Contains(trimmed, "/") {
		return "", false
	}
	return trimmed, true
}

func parseSkillFileFromURI(raw string) (string, string, bool) {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "ngodingmcp" || u.Host != "skills" {
		return "", "", false
	}
	trimmed := strings.Trim(u.Path, "/")
	name, rel, ok := strings.Cut(trimmed, "/")
	if !ok || name == "" || rel == "" {
		return "", "", false
	}
	return name, rel, true
}
