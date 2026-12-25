package mcpserver

// Git tools. Read-only: git_status, git_diff, git_log (internal/gitread).
// Write (consolidated): git_write (init, add, unstage, commit, create_branch,
// switch_branch in internal/gitwrite). Remote and GitHub tools live in
// tools_git_remote.go.
//
// The write actions cover the local, non-destructive part of a git workflow.
// Nothing can discard work: there is no reset --hard, clean, checkout of files,
// branch delete, amend or force option.

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"ngodingmcp/internal/gitread"
	"ngodingmcp/internal/gitwrite"
)

// addGitTools registers the read-only git tools, plus the write and remote
// tools unless their module is disabled.
func addGitTools(s *mcp.Server, ws Workspace, on moduleSet) {
	addGitReadTools(s, gitread.New(ws))
	gw := gitwrite.New(ws)
	if on.enabled(ModuleGitWrite) {
		addGitWriteTools(s, ws, gw)
	}
	if on.enabled(ModuleGitRemote) {
		addGitRemoteTools(s, ws, gw)
	}
}

// ===========================================================================
// Read-only git
// ===========================================================================

const notRepoMessage = "The workspace is not a git repository, so there is no git status, diff or log to show. " +
	"Call git_write with action=init to create a repository at the workspace root, then git_status, git_diff and git_log will work."

type gitOut struct {
	Repository bool   `json:"repository"`
	Output     string `json:"output"`
	Truncated  bool   `json:"truncated"`
}

type gitStatusArgs struct{}

type gitDiffArgs struct {
	Path   string `json:"path,omitempty" jsonschema:"path relative to workspace root"`
	Staged bool   `json:"staged,omitempty" jsonschema:"staged changes (index vs HEAD)"`
	Stat   bool   `json:"stat,omitempty" jsonschema:"only show a per-file summary"`
	Ref    string `json:"ref,omitempty" jsonschema:"commit or branch to compare against, e.g. HEAD~1"`
	Full   bool   `json:"full,omitempty" jsonschema:"return the full patch instead of the default summary"`
}

type gitLogArgs struct {
	Path  string `json:"path,omitempty" jsonschema:"path relative to workspace root"`
	Limit int    `json:"limit,omitempty" jsonschema:"number of commits to show (default 10, max 200)"`
	Body  bool   `json:"body,omitempty" jsonschema:"include the commit body below the subject"`
}

func sessionGitRead(ctx context.Context, fallback *gitread.Git) *gitread.Git {
	if sc := SessionContextFromContext(ctx); sc != nil && sc.Workspace != nil {
		return gitread.New(sc.Workspace)
	}
	return fallback
}

func sessionGitWrite(ctx context.Context, fallback *gitwrite.Git) *gitwrite.Git {
	if sc := SessionContextFromContext(ctx); sc != nil && sc.Workspace != nil {
		return gitwrite.New(sc.Workspace)
	}
	return fallback
}

func addGitReadTools(s *mcp.Server, g *gitread.Git) {
	addTextTool(s, &mcp.Tool{
		Name:        "git_status",
		Description: "`git status --short --branch`; sensitive files are hidden.",
		Annotations: readOnly(),
	}, func(ctx context.Context, _ *mcp.CallToolRequest, _ gitStatusArgs) (*mcp.CallToolResult, gitOut, error) {
		res, err := sessionGitRead(ctx, g).Status(ctx)
		return gitResult(res, err, "(clean)")
	})

	addTextTool(s, &mcp.Tool{
		Name:        "git_diff",
		Description: "Summarize changes with --stat by default; full=true or a path returns the patch. Sensitive files are excluded.",
		Annotations: readOnly(),
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in gitDiffArgs) (*mcp.CallToolResult, gitOut, error) {
		stat := in.Stat
		summaryOnly := !in.Stat && !in.Full && strings.TrimSpace(in.Path) == ""
		if summaryOnly {
			stat = true
		}
		res, err := sessionGitRead(ctx, g).Diff(ctx, gitread.DiffOptions{Path: in.Path, Staged: in.Staged, Stat: stat, Ref: in.Ref})
		if summaryOnly {
			return gitResult(res, err, "(no differences)", "[patch omitted; set full=true or pass path for file contents]")
		}
		return gitResult(res, err, "(no differences)")
	})

	addTextTool(s, &mcp.Tool{
		Name:        "git_log",
		Description: "Recent commits, one line each (default 10); body=true adds commit bodies. Optionally for one path.",
		Annotations: readOnly(),
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in gitLogArgs) (*mcp.CallToolResult, gitOut, error) {
		res, err := sessionGitRead(ctx, g).Log(ctx, gitread.LogOptions{Path: in.Path, Limit: in.Limit, Body: in.Body})
		return gitResult(res, err, "(no commits)")
	})
}

// gitResult turns a gitread result into a tool result. A missing repository
// is not an error: it returns a friendly explanation instead. Notes are
// appended only when there is output to explain.
func gitResult(res gitread.Result, err error, empty string, notes ...string) (*mcp.CallToolResult, gitOut, error) {
	if errors.Is(err, gitread.ErrNotRepo) {
		return textResult(notRepoMessage), gitOut{Repository: false}, nil
	}
	if err != nil {
		return nil, gitOut{}, err
	}
	text := res.Output
	if strings.TrimSpace(text) == "" {
		text = empty
	} else {
		for _, note := range notes {
			if note != "" {
				text = strings.TrimRight(text, "\n") + "\n" + note
			}
		}
	}
	if res.Truncated {
		text += "\n[output truncated]"
	}
	return textResult(text), gitOut{Repository: true, Output: res.Output, Truncated: res.Truncated}, nil
}

// ===========================================================================
// Git write (consolidated)
// ===========================================================================

type gitWriteArgs struct {
	Action      string   `json:"action" jsonschema:"init, add, unstage, commit, create_branch or switch_branch"`
	Branch      string   `json:"branch,omitempty" jsonschema:"initial branch name (init, default main)"`
	Paths       []string `json:"paths,omitempty" jsonschema:"paths to stage or unstage (add/unstage)"`
	All         bool     `json:"all,omitempty" jsonschema:"stage/unstage all when paths is empty (add/unstage)"`
	Message     string   `json:"message,omitempty" jsonschema:"commit message (commit)"`
	AuthorName  string   `json:"author_name,omitempty" jsonschema:"author name (commit)"`
	AuthorEmail string   `json:"author_email,omitempty" jsonschema:"author email (commit)"`
	Name        string   `json:"name,omitempty" jsonschema:"branch name (create_branch/switch_branch)"`
	Start       string   `json:"start,omitempty" jsonschema:"commit or branch to start from (create_branch, default HEAD)"`
	Switch      bool     `json:"switch,omitempty" jsonschema:"switch to the new branch after creating (create_branch)"`
}

type gitWriteOut struct {
	Message string `json:"message"`
}

// messageOut builds a one-line text result paired with a typed output struct.
func messageOut[T any](msg string, err error, wrap func(string) T) (*mcp.CallToolResult, T, error) {
	if err != nil {
		var zero T
		return nil, zero, err
	}
	return textResult(msg), wrap(msg), nil
}

// gitMessageResult is the shared result shape for git write actions that only
// report one line.
func gitMessageResult(msg string, err error) (*mcp.CallToolResult, any, error) {
	return messageOut(msg, err, func(m string) any { return gitWriteOut{Message: m} })
}

func notifyGitChange(ctx context.Context, fallback Workspace, action string) {
	target := fallback
	if sc := SessionContextFromContext(ctx); sc != nil && sc.Workspace != nil {
		target = sc.Workspace
	}
	if n, ok := target.(interface {
		Notify(op, relPath, from string)
	}); ok {
		n.Notify("git", action, "")
	}
}

func addGitWriteTools(s *mcp.Server, ws Workspace, g *gitwrite.Git) {
	addUntypedTool(s, &mcp.Tool{
		Name:        "git_write",
		Description: "Local git write operations. action: init, add, unstage, commit, create_branch or switch_branch. Sensitive files are skipped/refused.",
		Annotations: destructive(),
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in gitWriteArgs) (*mcp.CallToolResult, any, error) {
		unlock := lockWrite(ctx)
		defer unlock()
		active := sessionGitWrite(ctx, g)
		switch strings.ToLower(strings.TrimSpace(in.Action)) {
		case "init":
			msg, err := active.Init(ctx, in.Branch)
			if err == nil {
				notifyGitChange(ctx, ws, "init")
			}
			return gitMessageResult(msg, err)
		case "add":
			res, err := active.Add(ctx, gitwrite.AddOptions{Paths: in.Paths, All: in.All})
			if err != nil {
				return nil, nil, err
			}
			if len(res.Staged) > 0 {
				notifyGitChange(ctx, ws, "add")
			}
			var b strings.Builder
			if len(res.Staged) == 0 {
				b.WriteString("nothing to stage\n")
			} else {
				fmt.Fprintf(&b, "staged %d file(s):\n", len(res.Staged))
				for _, p := range res.Staged {
					b.WriteString("  " + p + "\n")
				}
			}
			if len(res.Skipped) > 0 {
				fmt.Fprintf(&b, "skipped %d sensitive file(s) (never staged):\n", len(res.Skipped))
				for _, p := range res.Skipped {
					b.WriteString("  " + p + "\n")
				}
			}
			return textResult(b.String()), res, nil
		case "unstage":
			err := active.Unstage(ctx, in.Paths, in.All)
			if err == nil {
				notifyGitChange(ctx, ws, "unstage")
			}
			return gitMessageResult("unstaged; workspace files unchanged", err)
		case "commit":
			res, err := active.Commit(ctx, gitwrite.CommitOptions{Message: in.Message, AuthorName: in.AuthorName, AuthorEmail: in.AuthorEmail})
			if err != nil {
				return nil, nil, err
			}
			notifyGitChange(ctx, ws, "commit")
			branch := res.Branch
			if branch == "" {
				branch = "detached HEAD"
			}
			text := fmt.Sprintf("[%s %s] %s\n%d file(s) committed", branch, res.Hash, res.Subject, len(res.Files))
			return textResult(text), res, nil
		case "create_branch":
			msg, err := active.CreateBranch(ctx, in.Name, in.Start, in.Switch)
			if err == nil {
				notifyGitChange(ctx, ws, "create_branch")
			}
			return gitMessageResult(msg, err)
		case "switch_branch":
			msg, err := active.Switch(ctx, in.Name)
			if err == nil {
				notifyGitChange(ctx, ws, "switch_branch")
			}
			return gitMessageResult(msg, err)
		default:
			return nil, nil, fmt.Errorf("unknown action %q; use init, add, unstage, commit, create_branch or switch_branch", in.Action)
		}
	})
}
