# Pengembangan

[English](development.md) · **Bahasa Indonesia**

Membutuhkan **Go 1.27.4+**.

## Struktur

```text
ngodingmcp/
├── main.go                     # entrypoint + routing subcommand: serve, tui, key, version, help
├── service_cmd.go              # subcommand: install/-d, uninstall, stop, restart, status, logs
├── key_cmd.go                  # subcommand: key (create, list, revoke)
├── AGENTS.md                   # panduan proyek, juga resource ngodingmcp://agents
├── Makefile                    # build, release, version, test, check, clean
├── docs/                       # dokumentasi bilingual (*.md & *.id.md)
├── internal/
│   ├── app/                    # wiring server HTTP/MCP & workspace manager
│   │   └── core.go             #   NewCore: inti MCP (workspace + tools) tanpa HTTP/auth/UI
│   ├── audit/                  # JSONL audit logger (rotasi otomatis)
│   ├── auth/                   # auth token/API key + session store Web UI opaque
│   ├── buildinfo/              # versi binary: CalVer + commit git + waktu build
│   ├── bundle/                 # export/import bundle konfigurasi portabel (tar.gz, SQLite-aware)
│   ├── changehistory/          # unified diff & pelacakan riwayat perubahan
│   ├── config/                 # config.json, workspaces, run policy (di luar workspace)
│   ├── store/                  # store SQLite terpadu (WAL, migrasi, CAS, backup atomik)
│   ├── fetch/                  # download_file: HTTPS + guard IP saat dial
│   ├── gitread/                # git status/diff/log read-only
│   ├── gitwrite/               # git write/remote/merge & gh repo/actions
│   ├── logbuf/                 # ring buffer activity & connection logs untuk Web UI
│   ├── mcpserver/              # definisi tool MCP, satu file per domain:
│   │   ├── server.go           #   Options, konstruktor, registrasi tool, middleware
│   │   ├── workspace.go        #   batas interface Workspace
│   │   ├── helpers.go          #   textResult, preset anotasi, helper kecil
│   │   ├── register.go         #   addTextTool / addUntypedTool
│   │   ├── modules.go          #   modul tool inti yang bisa dimatikan (--disable-tools)
│   │   ├── safe_error.go       #   scrub path host dari error, tahan workspace saat call
│   │   ├── activity.go         #   activity logging per tool call
│   │   ├── scope.go            #   middleware action-aware scope
│   │   ├── session.go          #   resolusi session ID
│   │   ├── run_compact.go      #   pemadatan output run_command
│   │   ├── resources.go        #   resource ngodingmcp://agents & ngodingmcp://skills
│   │   ├── tools_file.go       #   operasi file & riwayat
│   │   ├── tools_read.go       #   outline, read_symbol, read_files
│   │   ├── tools_edit.go       #   replace_text, edit_file, apply_patch, edit baris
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
│   │   └── testdata/tools.golden.json  # snapshot kontrak tool (TestToolContract)
│   ├── oauth/                  # embedded OAuth 2.1 AS+RS untuk /mcp (RFC 9728/8414/7591)
│   ├── procman/                # background process manager (opt-in)
│   ├── runner/                 # runner command allowlist, tier, mode YOLO sementara
│   ├── service/                # wrapper systemd user service (Commander testable)
│   ├── skills/                 # discovery & pembacaan aman user skills
│   ├── tui/                    # panel kontrol terminal Bubble Tea
│   ├── webui/                  # REST API (/api/*), bundle statis, UI HTML/CSS/JS
│   └── workspace/              # operasi file sandbox, atomic write, guard sensitif, outline
├── main_test.go, service_cmd_test.go
└── internal/*/*_test.go
```

Folder `TaskDev/` (catatan pengembangan) dan `dist/` di-gitignore.

## Core vs appliance

Konstruksi inti MCP sengaja dipisah dari lapisan *appliance* (HTTP, auth, Web UI, TUI, systemd):

- `app.NewCore(Config)` mengembalikan `Core{Workspace, MCPServer, Runner, Processes, Downloader, ToolCount, Logger, Disabled}` tanpa membuka listener atau mengimpor auth/UI/service. `app.New` menggabungkannya dengan auth token/OAuth, Web UI, mux HTTP, dan transport Streamable HTTP stateless.
- `mcpserver.NewWithOptions(ws Workspace, version, Options)` menerima interface, bukan `*workspace.Workspace` konkret.
- `mcpserver.Options` mengatur opsi tool (`Runner`, `Processes`, `Downloader`, `Workspaces`, `Disabled`, `Logger`, `Audit`), identitas (`Name`, `Title`, `Instructions`, `AgentsURI`), dan `MetaNamespace`.
- `*mcp.Server` yang dikembalikan bersifat transport-agnostic (bisa lewat HTTP atau `mcp.StdioTransport`).

## Tes & kontrak tool

```sh
go test ./...        # atau: make test
make check           # sama dengan CI: gofmt, go vet, staticcheck, go test -race
```

`make check` menjalankan `staticcheck` lewat `go run` dengan versi yang dikunci di `Makefile` (`STATICCHECK_VERSION`, sama dengan `.github/workflows/ci.yml`).

Nama, deskripsi, anotasi, dan schema tool dikunci oleh `TestToolContract` (`internal/mcpserver/testdata/tools.golden.json`). Saat mengubah kontrak tool secara sengaja, perbarui snapshot lalu review diff-nya:

```sh
go test ./internal/mcpserver -run TestToolContract -args -update
```

Cek anggaran ukuran `tools/list`:

```sh
go test ./internal/mcpserver -run 'TestToolsListTokens|TestToolsListBudget' -v
```
