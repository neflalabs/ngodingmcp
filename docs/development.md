# Development

**English** · [Bahasa Indonesia](development.id.md)

Requires **Go 1.27.4+**.

## Structure

```text
ngodingmcp/
├── main.go                     # entrypoint + subcommand routing: serve, tui, key, version, help
├── service_cmd.go              # subcommands: install/-d, uninstall, stop, restart, status, logs
├── key_cmd.go                  # subcommand: key (create, list, revoke)
├── AGENTS.md                   # project guide, also exposed as ngodingmcp://agents
├── Makefile                    # build, release, version, test, check, clean
├── docs/                       # bilingual documentation (*.md & *.id.md)
├── internal/
│   ├── app/                    # shared HTTP/MCP server wiring & workspace manager
│   │   └── core.go             #   NewCore: MCP core (workspace + tools) without HTTP/auth/UI
│   ├── audit/                  # JSONL audit logger (auto-rotation)
│   ├── auth/                   # token/API key auth + opaque Web UI session store
│   ├── buildinfo/              # binary version: CalVer + git commit + build time
│   ├── bundle/                 # portable config bundle export/import (tar.gz, SQLite-aware)
│   ├── changehistory/          # unified diff & edit history tracking
│   ├── config/                 # config.json, workspaces, run policy (outside workspace)
│   ├── store/                  # unified SQLite store (WAL, migrations, CAS, atomic backup)
│   ├── fetch/                  # download_file: HTTPS + dial-time IP guard
│   ├── gitread/                # read-only git status/diff/log
│   ├── gitwrite/               # git write/remote/merge & gh repo/actions
│   ├── logbuf/                 # activity & connection log ring buffer for Web UI
│   ├── mcpserver/              # MCP tool definitions, one file per domain:
│   │   ├── server.go           #   Options, constructors, tool registration, middleware
│   │   ├── workspace.go        #   Workspace interface boundary
│   │   ├── helpers.go          #   textResult, annotation presets, small helpers
│   │   ├── register.go         #   addTextTool / addUntypedTool
│   │   ├── modules.go          #   disableable core modules (--disable-tools)
│   │   ├── safe_error.go       #   scrub host paths from errors, hold workspace during calls
│   │   ├── activity.go         #   per-call activity logging
│   │   ├── scope.go            #   action-aware scope middleware
│   │   ├── session.go          #   session ID resolution
│   │   ├── run_compact.go      #   run_command output compaction
│   │   ├── resources.go        #   ngodingmcp://agents & ngodingmcp://skills resources
│   │   ├── tools_file.go       #   file & history operations
│   │   ├── tools_read.go       #   outline, read_symbol, read_files
│   │   ├── tools_edit.go       #   replace_text, edit_file, apply_patch, line edits
│   │   ├── tools_search.go     #   search_text, search_and_replace
│   │   ├── tools_inspect.go    #   workspace_stats, count_tokens
│   │   ├── tools_git.go        #   git_status, git_diff, git_log, git_write
│   │   ├── tools_git_remote.go #   git_remote, github
│   │   ├── tools_skills.go     #   skill (list/read/write/delete/import)
│   │   ├── tools_workspace.go  #   list/switch/session_info/register/copy_between_workspaces
│   │   ├── tools_run.go        #   run_command (opt-in)
│   │   ├── tools_process.go    #   process (opt-in)
│   │   ├── tools_sysproc.go    #   sysproc (opt-in)
│   │   ├── tools_download.go   #   download_file (opt-in)
│   │   └── testdata/tools.golden.json  # tool contract snapshot (TestToolContract)
│   ├── oauth/                  # embedded OAuth 2.1 AS+RS for /mcp (RFC 9728/8414/7591)
│   ├── procman/                # background process manager (opt-in)
│   ├── runner/                 # allowlisted command runner, tiers, temporary YOLO mode
│   ├── service/                # systemd user service wrapper (testable Commander)
│   ├── skills/                 # user skill discovery & safe reads
│   ├── tui/                    # Bubble Tea terminal control panel
│   ├── webui/                  # REST API (/api/*), static bundle, embedded HTML/CSS/JS UI
│   └── workspace/              # sandboxed file ops, atomic writes, sensitive guard, outline
├── main_test.go, service_cmd_test.go
└── internal/*/*_test.go
```

`TaskDev/` (internal notes) and `dist/` are gitignored.

## Core vs appliance

MCP core construction is intentionally separated from the *appliance* layer (HTTP, auth, Web UI, TUI, systemd):

- `app.NewCore(Config)` returns `Core{Workspace, MCPServer, Runner, Processes, Downloader, ToolCount, Logger, Disabled}` without opening a listener or importing auth/UI/service. `app.New` wraps it with token/OAuth auth, Web UI, HTTP mux, and stateless Streamable HTTP transport.
- `mcpserver.NewWithOptions(ws Workspace, version, Options)` accepts interfaces rather than concrete `*workspace.Workspace`.
- `mcpserver.Options` configures tool options (`Runner`, `Processes`, `Downloader`, `Workspaces`, `Disabled`, `Logger`, `Audit`), identity (`Name`, `Title`, `Instructions`, `AgentsURI`), and `MetaNamespace`.
- The returned `*mcp.Server` is transport-agnostic (works over HTTP or `mcp.StdioTransport`).

## Tests & tool contracts

```sh
go test ./...        # or: make test
make check           # matches CI: gofmt, go vet, staticcheck, go test -race
```

`make check` runs `staticcheck` via `go run` with the version pinned in `Makefile` (`STATICCHECK_VERSION`, matching `.github/workflows/ci.yml`).

Tool names, descriptions, annotations, and schemas are locked by `TestToolContract` (`internal/mcpserver/testdata/tools.golden.json`). When intentionally changing a tool contract, update the snapshot and review the diff:

```sh
go test ./internal/mcpserver -run TestToolContract -args -update
```

Check `tools/list` size budgets with:

```sh
go test ./internal/mcpserver -run 'TestToolsListTokens|TestToolsListBudget' -v
```
