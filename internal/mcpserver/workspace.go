package mcpserver

import (
	"io"

	"ngodingmcp/internal/changehistory"
	"ngodingmcp/internal/workspace"
)

// Workspace is the part of workspace behaviour the MCP layer needs. The
// concrete workspace.Workspace satisfies it; a template can supply another
// implementation without changing the server or the tool registrations.
type Workspace interface {
	Root() string
	CleanPath(rel string) (string, error)
	AllowSensitive() bool
	CheckWritable(rel string, overwrite bool) (string, error)
	WriteStream(rel string, r io.Reader, opts workspace.StreamOptions) (workspace.StreamResult, error)
	ReadFile(rel string, offset, limit int) (workspace.ReadResult, error)
	CheckHash(rel, expected string) error
	WriteFile(rel, content string) (string, int, error)
	WriteFileIfHash(rel, content, expected string) (string, int, error)
	ReplaceText(rel, old, new string, all bool) (string, int, error)
	ReplaceTextIfHash(rel, old, new string, all bool, expected string) (string, int, error)
	EditFile(rel string, edits []workspace.Edit, dryRun bool) (workspace.EditResult, error)
	EditFileIfHash(rel string, edits []workspace.Edit, dryRun bool, expected string) (workspace.EditResult, error)
	ApplyPatch(patch string, dryRun bool, expectedHashes map[string]string) ([]workspace.PatchFileResult, error)
	InsertText(rel string, line int, text string) (string, error)
	InsertTextIfHash(rel string, line int, text, expected string) (string, error)
	DeleteLines(rel string, from, to int) (string, int, error)
	DeleteLinesIfHash(rel string, from, to int, expected string) (string, int, error)
	ReplaceLines(rel string, from, to int, newContent string) (string, int, error)
	ReplaceLinesIfHash(rel string, from, to int, newContent, expected string) (string, int, error)
	ListFilesWithOptions(rel string, o workspace.ListOptions) ([]workspace.Entry, bool, error)
	Stat(rel string) (workspace.Info, error)
	Mkdir(rel string) (string, error)
	Rename(from, to string) (string, error)
	RenameIfHash(from, to, expected string) (string, error)
	Delete(rel string, recursive ...bool) error
	DeleteIfHash(rel string, recursive bool, expected string) error
	ListHistory(rel string, limit int) ([]changehistory.Change, error)
	UndoFile(rel, changeID string) (workspace.UndoResult, error)
	ProjectTree(rel string, maxDepth, maxEntries int) (string, error)
	SearchText(rel, pattern, glob string, maxResults int) ([]workspace.Match, error)
	SearchTextWithOptions(rel, pattern, glob string, opts workspace.SearchOptions) (workspace.SearchResult, error)
	SearchReplace(rel, pattern, replacement, glob string, dryRun bool, maxFiles int) (workspace.SearchReplaceResult, error)
	Stats() (workspace.WorkspaceStats, error)
	ValidateSyntax(rel string) (workspace.SyntaxResult, error)
	CountTokens(rels []string) ([]workspace.TokenCount, error)
	Outline(rel string) (workspace.Outline, error)
	ReadSymbol(rel, name string) (workspace.ReadResult, workspace.Symbol, error)
	SafeError(err error) error
	ScrubPaths(s string) string
	Hold() (release func())
}
