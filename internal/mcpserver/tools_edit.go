package mcpserver

// Editing tools for existing text files: replace_text, edit_file (atomic
// multi-edit with a unified diff), insert_text, delete_lines and
// replace_lines. Every write is atomic and goes through internal/workspace.

import (
	"context"
	"fmt"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"ngodingmcp/internal/workspace"
)

// addEditTools registers the in-place editing tools.
func addEditTools(s *mcp.Server, ws Workspace) {
	addReplaceText(s, ws)
	addEditFile(s, ws)
	addApplyPatch(s, ws)
	addInsertText(s, ws)
	addDeleteLines(s, ws)
	addReplaceLines(s, ws)
}

// --- replace_text ----------------------------------------------------------

type replaceTextArgs struct {
	Path         string `json:"path" jsonschema:"path relative to workspace root"`
	Old          string `json:"old" jsonschema:"exact text; unique unless replace_all"`
	New          string `json:"new" jsonschema:"replacement text"`
	ReplaceAll   bool   `json:"replace_all,omitempty" jsonschema:"replace every occurrence"`
	ExpectedHash string `json:"expected_hash,omitempty" jsonschema:"optional hash from read_file"`
}

type replaceTextOut struct {
	Path  string `json:"path"`
	Count int    `json:"count"`
}

func addReplaceText(s *mcp.Server, ws Workspace) {
	addUntypedTool(s, &mcp.Tool{
		Name:        "replace_text",
		Description: "Replace an exact substring; it must occur once unless replace_all=true.",
		Annotations: destructive(),
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in replaceTextArgs) (*mcp.CallToolResult, replaceTextOut, error) {
		unlock := lockWrite(ctx)
		defer unlock()
		activeWS := resolveWorkspace(ctx, ws)
		if err := activeWS.CheckHash(in.Path, in.ExpectedHash); err != nil {
			return nil, replaceTextOut{}, err
		}
		p, n, err := activeWS.ReplaceTextIfHash(in.Path, in.Old, in.New, in.ReplaceAll, in.ExpectedHash)
		if err != nil {
			return nil, replaceTextOut{}, err
		}
		out := replaceTextOut{Path: p, Count: n}
		return textResult(fmt.Sprintf("replaced %d occurrence(s) in %s", n, p)), out, nil
	})
}

// --- edit_file -------------------------------------------------------------

type editFileArgs struct {
	Path         string           `json:"path" jsonschema:"path relative to workspace root"`
	Edits        []workspace.Edit `json:"edits" jsonschema:"edits in order; old must be unique unless replace_all"`
	DryRun       bool             `json:"dry_run,omitempty" jsonschema:"return the diff without writing"`
	ExpectedHash string           `json:"expected_hash,omitempty" jsonschema:"optional hash from read_file"`
}

type editFileOut struct {
	workspace.EditResult
}

func addEditFile(s *mcp.Server, ws Workspace) {
	addTextTool(s, &mcp.Tool{
		Name:        "edit_file",
		Description: "Apply exact-text edits to one file, all or nothing; returns a unified diff. dry_run=true previews.",
		Annotations: destructive(),
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in editFileArgs) (*mcp.CallToolResult, editFileOut, error) {
		if !in.DryRun {
			unlock := lockWrite(ctx)
			defer unlock()
		}
		activeWS := resolveWorkspace(ctx, ws)
		if err := activeWS.CheckHash(in.Path, in.ExpectedHash); err != nil {
			return nil, editFileOut{}, err
		}
		res, err := activeWS.EditFileIfHash(in.Path, in.Edits, in.DryRun, in.ExpectedHash)
		if err != nil {
			return nil, editFileOut{}, err
		}
		var b strings.Builder
		if res.DryRun {
			fmt.Fprintf(&b, "[DRY RUN] %d edit(s), %d replacement(s) in %s (not written)\n", res.Edits, res.Replacements, res.Path)
		} else {
			fmt.Fprintf(&b, "applied %d edit(s), %d replacement(s) to %s; %d lines total\n", res.Edits, res.Replacements, res.Path, res.TotalLines)
		}
		if res.Diff == "" {
			b.WriteString("(no changes)\n")
		} else {
			b.WriteString("\n")
			b.WriteString(res.Diff)
		}
		return textResult(b.String()), editFileOut{EditResult: res}, nil
	})
}

// --- insert_text -----------------------------------------------------------

type insertTextArgs struct {
	Path         string `json:"path" jsonschema:"path relative to workspace root"`
	Line         int    `json:"line" jsonschema:"1-based line; total_lines+1 appends"`
	Text         string `json:"text" jsonschema:"text; newline added if missing"`
	ExpectedHash string `json:"expected_hash,omitempty" jsonschema:"optional hash from read_file"`
}

type insertTextOut struct {
	Path string `json:"path"`
	Line int    `json:"line"`
}

func addInsertText(s *mcp.Server, ws Workspace) {
	addUntypedTool(s, &mcp.Tool{
		Name:        "insert_text",
		Description: "Insert text before a 1-based line; line = total_lines + 1 appends.",
		Annotations: additive(),
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in insertTextArgs) (*mcp.CallToolResult, insertTextOut, error) {
		unlock := lockWrite(ctx)
		defer unlock()
		activeWS := resolveWorkspace(ctx, ws)
		if err := activeWS.CheckHash(in.Path, in.ExpectedHash); err != nil {
			return nil, insertTextOut{}, err
		}
		p, err := activeWS.InsertTextIfHash(in.Path, in.Line, in.Text, in.ExpectedHash)
		if err != nil {
			return nil, insertTextOut{}, err
		}
		out := insertTextOut{Path: p, Line: in.Line}
		return textResult(fmt.Sprintf("inserted text at line %d in %s", in.Line, p)), out, nil
	})
}

// --- delete_lines ----------------------------------------------------------

type deleteLinesArgs struct {
	Path         string `json:"path" jsonschema:"path relative to workspace root"`
	From         int    `json:"from" jsonschema:"first line (1-based)"`
	To           int    `json:"to" jsonschema:"last line (1-based)"`
	ExpectedHash string `json:"expected_hash,omitempty" jsonschema:"optional hash from read_file"`
}

type deleteLinesOut struct {
	Path       string `json:"path"`
	TotalLines int    `json:"totalLines"`
}

func addDeleteLines(s *mcp.Server, ws Workspace) {
	addUntypedTool(s, &mcp.Tool{
		Name:        "delete_lines",
		Description: "Delete an inclusive range of 1-based lines from a file.",
		Annotations: destructive(),
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in deleteLinesArgs) (*mcp.CallToolResult, deleteLinesOut, error) {
		unlock := lockWrite(ctx)
		defer unlock()
		activeWS := resolveWorkspace(ctx, ws)
		if err := activeWS.CheckHash(in.Path, in.ExpectedHash); err != nil {
			return nil, deleteLinesOut{}, err
		}
		p, remaining, err := activeWS.DeleteLinesIfHash(in.Path, in.From, in.To, in.ExpectedHash)
		if err != nil {
			return nil, deleteLinesOut{}, err
		}
		out := deleteLinesOut{Path: p, TotalLines: remaining}
		return textResult(fmt.Sprintf("deleted lines %d-%d in %s; %d lines remain", in.From, in.To, p, remaining)), out, nil
	})
}

// --- replace_lines ---------------------------------------------------------

type replaceLinesArgs struct {
	Path         string `json:"path" jsonschema:"path relative to workspace root"`
	From         int    `json:"from" jsonschema:"first line (1-based)"`
	To           int    `json:"to" jsonschema:"last line (1-based)"`
	NewContent   string `json:"new_content" jsonschema:"replacement text for the range"`
	ExpectedHash string `json:"expected_hash,omitempty" jsonschema:"optional hash from read_file"`
}

type replaceLinesOut struct {
	Path       string `json:"path"`
	TotalLines int    `json:"totalLines"`
}

func addReplaceLines(s *mcp.Server, ws Workspace) {
	addUntypedTool(s, &mcp.Tool{
		Name:        "replace_lines",
		Description: "Replace an inclusive range of 1-based lines with new content.",
		Annotations: destructive(),
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in replaceLinesArgs) (*mcp.CallToolResult, replaceLinesOut, error) {
		unlock := lockWrite(ctx)
		defer unlock()
		activeWS := resolveWorkspace(ctx, ws)
		if err := activeWS.CheckHash(in.Path, in.ExpectedHash); err != nil {
			return nil, replaceLinesOut{}, err
		}
		p, total, err := activeWS.ReplaceLinesIfHash(in.Path, in.From, in.To, in.NewContent, in.ExpectedHash)
		if err != nil {
			return nil, replaceLinesOut{}, err
		}
		out := replaceLinesOut{Path: p, TotalLines: total}
		return textResult(fmt.Sprintf("replaced lines %d-%d in %s; %d lines total", in.From, in.To, p, total)), out, nil
	})
}

// --- apply_patch -----------------------------------------------------------

type applyPatchArgs struct {
	Patch          string            `json:"patch" jsonschema:"unified diff patch"`
	DryRun         bool              `json:"dry_run,omitempty" jsonschema:"preview without writing"`
	ExpectedHashes map[string]string `json:"expected_hashes,omitempty" jsonschema:"optional path to read_file hash map"`
}

type applyPatchOut struct {
	Files  []workspace.PatchFileResult `json:"files"`
	DryRun bool                        `json:"dryRun"`
}

func addApplyPatch(s *mcp.Server, ws Workspace) {
	addTextTool(s, &mcp.Tool{
		Name:        "apply_patch",
		Description: "Apply a unified diff atomically across files; dry_run=true previews.",
		Annotations: destructive(),
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in applyPatchArgs) (*mcp.CallToolResult, applyPatchOut, error) {
		if !in.DryRun {
			unlock := lockWrite(ctx)
			defer unlock()
		}
		results, err := resolveWorkspace(ctx, ws).ApplyPatch(in.Patch, in.DryRun, in.ExpectedHashes)
		if err != nil {
			return nil, applyPatchOut{}, err
		}
		var b strings.Builder
		if in.DryRun {
			fmt.Fprintf(&b, "[DRY RUN] %d file(s) validated (not written)\n", len(results))
		} else {
			fmt.Fprintf(&b, "applied patch to %d file(s)\n", len(results))
		}
		for _, r := range results {
			fmt.Fprintf(&b, "- %s: %s (%d hunk(s), +%d -%d)\n", r.Path, r.Status, r.Hunks, r.Added, r.Removed)
		}
		return textResult(b.String()), applyPatchOut{Files: results, DryRun: in.DryRun}, nil
	})
}
