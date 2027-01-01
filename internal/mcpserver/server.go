// Package mcpserver exposes the workspace as MCP tools over the official Go SDK.
//
// Layout: this file builds the server and decides which tools are active.
// Each tool domain lives in its own tools_<domain>.go file with an
// add<Domain>Tools entry point; shared helpers are in helpers.go and the
// cross-cutting middleware in safe_error.go and activity.go.
package mcpserver

import (
	"fmt"
	"log/slog"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	mayamcpapi "github.com/neflalabs/mayamcp/api"

	"ngodingmcp/internal/audit"
	"ngodingmcp/internal/fetch"
	"ngodingmcp/internal/handoff"
	"ngodingmcp/internal/procman"
	"ngodingmcp/internal/runner"
)

const (
	defaultName          = "ngodingmcp"
	defaultTitle         = "NgodingMCP"
	defaultAgentsURI     = "ngodingmcp://agents"
	defaultMetaNamespace = "ngodingmcp"
)

const defaultInstructions = `This server is a sandboxed text editor for a workspace on disk.

Paths are relative to the workspace root; leading slashes are ignored and ".."
cannot escape. If available, read the %s resource first: it
holds project structure, conventions and test commands.

Reading: list_files/search_text to locate; outline then read_symbol to read one
declaration; read_file for exact lines or read_files for several ranges. Pass
the returned hash as if_changed_since to skip unchanged files.

Editing: read first; prefer replace_text or edit_file; use replace_lines,
insert_text or delete_lines for line edits; write_file only for new files or a
wholesale rewrite.`

const handoffInstructions = `

Handoff: call handoff(action="get") when the user asks to continue prior work. Call handoff(action="save") at task start, each milestone, and with status="done" when finished.`

// Options selects the opt-in tools registered on top of the editor tools.
type Options struct {
	// Runner enables run_command when non-nil.
	Runner *runner.Runner
	// Processes enables start_process, list_processes, process_logs and
	// stop_process when non-nil. Manager must also have a Runner.
	Processes *procman.Manager
	// Downloader enables download_file when non-nil.
	Downloader *fetch.Client
	// Workspaces enables list_workspaces and switch_workspace when non-nil.
	Workspaces WorkspaceSwitcher
	// Handoff enables the cross-client handoff tool when non-nil.
	Handoff *handoff.Store
	// Disabled switches core tool modules off (see Module); validate user
	// input with ParseModules.
	Disabled []Module
	// Logger, when non-nil, receives one concise activity line per tool call
	// (tool, target, ✓/✗, duration). Contents and secrets are never logged.
	Logger *slog.Logger
	// Audit, when non-nil, receives one JSONL entry per tool call.
	Audit *audit.Logger
	// Name and Title override the MCP implementation identity. Empty keeps
	// the defaults, so existing clients see no change.
	Name  string
	Title string
	// Instructions overrides the handshake instructions; empty keeps the
	// editor workflow below.
	Instructions string
	// AgentsURI overrides the URI of the AGENTS.md resource (default
	// ngodingmcp://agents).
	AgentsURI string
	// MetaNamespace prefixes the implementation-specific _meta keys of
	// run_command (default "ngodingmcp"). The model does not see _meta, but
	// clients and the activity log do.
	MetaNamespace string
}

// New builds an MCP server bound to ws.
func New(ws Workspace, version string) *mcp.Server {
	return NewWithOptions(ws, version, Options{})
}

// NewWithRunner builds an MCP server bound to ws. When run is non-nil, the
// opt-in run_command tool is registered as well.
func NewWithRunner(ws Workspace, version string, run *runner.Runner) *mcp.Server {
	return NewWithOptions(ws, version, Options{Runner: run})
}

// NewWithOptions builds an MCP server bound to ws with the opt-in tools enabled
// by opts.
// ResolveDefaults returns the effective domain identity, resource URI,
// _meta namespace and handshake instructions for opts. A lifecycle owner can
// use these values without constructing a server itself.
func ResolveDefaults(opts Options) (name, title, uri, namespace, instructions string) {
	name, title = opts.Name, opts.Title
	uri, namespace = opts.AgentsURI, opts.MetaNamespace
	if name == "" {
		name = defaultName
	}
	if title == "" {
		title = defaultTitle
	}
	if uri == "" {
		uri = defaultAgentsURI
	}
	if namespace == "" {
		namespace = defaultMetaNamespace
	}
	instructions = opts.Instructions
	if instructions == "" {
		instructions = fmt.Sprintf(defaultInstructions, uri)
		if opts.Handoff != nil {
			instructions += handoffInstructions
		}
	}
	return name, title, uri, namespace, instructions
}

// RegisterTools adds every domain tool to s. It does not install identity or
// middleware: a lifecycle owner (mayamcpapi.NewCore) does that through hooks.
func RegisterTools(s *mcp.Server, ws Workspace, opts Options) {
	_, _, _, namespace, _ := ResolveDefaults(opts)
	// Core tools: registered unless their module is disabled.
	on := newModuleSet(opts.Disabled)
	addFileTools(s, ws)   // read_file, outline, read_symbol, read_files, write_file, list_files, file_info, mkdir_path, move_path, delete_path
	addEditTools(s, ws)   // replace_text, edit_file, insert_text, delete_lines, replace_lines
	addSearchTools(s, ws) // search_text, search_and_replace
	if on.enabled(ModuleInspect) {
		addInspectTools(s, ws) // workspace_stats, count_tokens
	}
	addGitTools(s, ws, on) // git_status, git_diff, git_log + modules git_write and git_remote
	addSkillTools(s)       // skill (list, read, write, delete, import)

	// Opt-in tools: registered only when the matching option is set.
	if opts.Runner != nil {
		addRunCommand(s, ws, opts.Runner, opts.Processes, namespace) // run_command
	}
	if opts.Processes != nil {
		addProcessTools(s, ws, opts.Processes, namespace) // process + sysproc
	}
	if opts.Downloader != nil {
		addDownloadFile(s, ws, opts.Downloader) // download_file
	}
	if opts.Workspaces != nil {
		addWorkspaceTools(s, opts.Workspaces) // list_workspaces, switch_workspace
	}
	if opts.Handoff != nil {
		addHandoffTool(s, ws, opts.Handoff, opts.Processes, opts.Workspaces, opts.Audit) // handoff
	}
}

// RegisterResources adds the AGENTS.md resource to s.
func RegisterResources(s *mcp.Server, ws Workspace, opts Options) {
	_, _, uri, _, _ := ResolveDefaults(opts)
	addResources(s, ws, uri)
}

// SafeErrorMiddleware is the exported form used by the app-level C-lite wrapper.
func SafeErrorMiddleware(ws Workspace) mcp.Middleware { return safeErrorMiddleware(ws) }

// HoldWorkspaceMiddleware is the exported form used by the app-level C-lite wrapper.
func HoldWorkspaceMiddleware(ws Workspace) mcp.Middleware { return holdWorkspaceMiddleware(ws) }

func NewWithOptions(ws Workspace, version string, opts Options) *mcp.Server {
	name, title, _, namespace, instructions := ResolveDefaults(opts)
	// Identity resolution is owned by mayamcp; values are already defaulted
	// above so the advertised implementation is byte-for-byte unchanged.
	impl := mayamcpapi.ResolveIdentity(mayamcpapi.Identity{
		Name: name, Title: title, Version: version,
	})
	s := mcp.NewServer(&impl, &mcp.ServerOptions{Instructions: instructions})
	RegisterResources(s, ws, opts)
	RegisterTools(s, ws, opts)

	// Middleware is passed in a single variadic call so the first element runs
	// outermost: audit and activity record calls rejected by scopeMiddleware,
	// and holdWorkspaceMiddleware wraps safeErrorMiddleware so path scrubbing
	// runs while the workspace is still held.
	var mw []mcp.Middleware
	if opts.Audit != nil {
		mw = append(mw, auditMiddleware(opts.Audit, namespace, ws.Root()))
	}
	if opts.Logger != nil {
		mw = append(mw, activityMiddleware(opts.Logger, namespace))
	}
	mw = append(mw,
		scopeMiddleware(false),
		holdWorkspaceMiddleware(ws),
		safeErrorMiddleware(ws),
	)
	s.AddReceivingMiddleware(mw...)

	return s
}
