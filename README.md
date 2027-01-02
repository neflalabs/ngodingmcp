<div align="center">

![NgodingMCP Banner](docs/assets/ngodingmcp-banner.svg)

# NgodingMCP

**A Go-based MCP server with 2-layer command guardrails and a clean Web UI.**

*Pronounced "n-go-ding", from the Indonesian word for "coding."*

**English** · [Bahasa Indonesia](README.id.md)

[![Go](https://img.shields.io/badge/Go-1.27.4+-00ADD8?logo=go&logoColor=white)](https://go.dev/)
[![Release](https://img.shields.io/github/v/release/neflalabs/ngodingmcp)](https://github.com/neflalabs/ngodingmcp/releases)
[![License](https://img.shields.io/badge/license-AGPL--3.0--only-blue.svg)](LICENSE)
[![Trakteer](https://img.shields.io/badge/Trakteer-Support%20Me-be1e2d)](https://trakteer.id/neflalabs)

</div>

---

## What Is This?

NgodingMCP started when I noticed that **Maya** (by Sesame AI) could connect to local tools over MCP. MCP itself wasn't new and plenty of servers already existed, but the way Maya handled chat and MCP felt closer to **Claude Cowork**, able to work through longer multi-step tasks.

It started as a small proof of concept, and I just kept adding things to it.

Not long after, Google rolled out **Gemini Tasks** with a similar workflow. One nice side effect is **separate quota pools**. Even a **Gemini Plus** plan (which doesn't go very far for coding in **Antigravity**) becomes usable for real work. If you're on **Pro** and hit your Antigravity limit, you can keep working through Gemini Tasks + NgodingMCP without touching Antigravity quota.

## Why NgodingMCP?

- **2-layer command guardrails:** Tiered permissions plus custom allow/deny rules. No open shell.
- **One Go binary + Web UI:** Easy to deploy, minimal dependencies, and a simple browser UI for browsing and editing files.

---

A Go-based MCP server for controlling local *workspace* folders through AI tools while editing files via a built-in Web UI. Runs over HTTP (MCP Streamable HTTP) with token or OAuth 2.1 authentication.

```mermaid
flowchart LR
    AI["AI client"] -->|HTTP / JSON-RPC| MCP["ngodingmcp"]
    UI["Browser (Web UI)"] -->|HTTP| MCP
    MCP --> WS[("workspace/")]
```

## Key Features

- **Code editing & navigation:** Read, write, search, and delete files; read by symbol (`outline`, `read_symbol`); atomic multi-file edits (`edit_file`, `apply_patch`); undo/history; and `count_tokens`.
- **Grouped domain tools:** Action-based tools for Git/GitHub (`git_write`, `git_remote`, `github`), process management (`process`, `sysproc`), and skills (`skill`) instead of dozens of tiny separate schemas.
- **Command execution & temporary YOLO mode** *(opt-in)*: Allowlist-based `run_command` without a shell (`--allow-run`), plus a time-boxed YOLO mode that requires re-auth and still blocks a fatal denylist.
- **Web UI & TUI:** File tree, syntax-highlighted editor, Markdown/Mermaid preview, unified *History & Logs* modal with Git branch sync & unpushed indicators, keyboard shortcuts (`?` / `Ctrl+/`, auto PWA/Common profile), *Stats* tab in Workspaces, live logs, dark/light theme, per-tab workspace selector, and CSP-safe rendered release notes in **Settings → Updates**.
- **Optional Cloudflare Quick Tunnel:** Expose a local server over temporary HTTPS via `--quick-tunnel` or the Web UI, with managed `cloudflared 2026.12.2` download/delete (pinned SHA-256) and live Public URL hot-reload.
- **Multi-client & workspace isolation:** Per-client tokens (`clientTokens`), API keys with action-aware scopes (`ngodingmcp key`), OAuth 2.1 (DCR + PKCE, resource-bound refresh tokens, 30s rotation grace window), subfolder auto-discovery (`workspaceRoots`), onboarding folder normalization (`ResolveRoot`), `register_workspace`, `copy_between_workspaces`, and per-session workspace isolation.
- **Sandbox & systemd:** Paths stay locked to the workspace root, sensitive files (`.env`, keys, `.git`) are blocked by default, and `./ngodingmcp -d` runs it in the background.

Up to 40 tools when all opt-in flags and workspaces are enabled (31 core + 5 workspace + 4 opt-in). Full details are in [docs/tools.md](docs/tools.md).

## Quick Start

Grab the latest release binary from GitHub Releases.

**Linux** (auto-detects `amd64`/`arm64`):

```sh
curl -fL -o ngodingmcp.tmp "https://github.com/neflalabs/ngodingmcp/releases/latest/download/ngodingmcp-linux-$(uname -m | sed -e 's/x86_64/amd64/' -e 's/aarch64/arm64/')" && chmod +x ngodingmcp.tmp && mv ngodingmcp.tmp ngodingmcp && ./ngodingmcp version
```

**macOS** (auto-detects `amd64`/`arm64`):

```sh
curl -fL -o ngodingmcp.tmp "https://github.com/neflalabs/ngodingmcp/releases/latest/download/ngodingmcp-apple-$(uname -m | sed -e 's/x86_64/amd64/')" && chmod +x ngodingmcp.tmp && mv ngodingmcp.tmp ngodingmcp && ./ngodingmcp version
```

**Windows** (PowerShell, `amd64`):

```powershell
curl.exe -fL -o ngodingmcp.exe "https://github.com/neflalabs/ngodingmcp/releases/latest/download/ngodingmcp-windows-amd64.exe"; .\ngodingmcp.exe version
```

Release assets are covered by signed `checksums.txt.sig`, and the built-in updater verifies signatures automatically. Or build from source (**Go 1.27.4+**):

```sh
make build               # or: go build -o ngodingmcp ./cmd/ngodingmcp
./ngodingmcp serve       # start HTTP server in the foreground
./ngodingmcp tui         # launch interactive TUI (--root, --addr, --token, --lan)
./ngodingmcp version     # print version, commit, and build time
```

Manage API keys (`workspace:read`, `workspace:write`, `workspace:run`, `workspace:admin`):

```sh
./ngodingmcp key create --name my-client --scopes workspace:read,workspace:write
./ngodingmcp key list
./ngodingmcp key revoke <id-or-prefix>
```

Or run it as a systemd user service (Linux, no root required):

```sh
./ngodingmcp install     # or: ./ngodingmcp -d (install/refresh + start; add --lan for LAN PIN)
./ngodingmcp status      # check service status and URLs
./ngodingmcp logs        # follow logs (-n 50, --no-follow)
./ngodingmcp restart     # restart after rebuild/env changes
./ngodingmcp stop        # stop service (stays enabled for next login)
./ngodingmcp uninstall   # remove unit (--purge, --yes/-y, --dry-run)
```

Open the Web UI at `http://127.0.0.1:8080/`. To keep it running after logout: `loginctl enable-linger $USER`.

## Connect an AI Client

- **Endpoint:** `http://127.0.0.1:8080/mcp` (or `https://<domain>/mcp` behind a TLS reverse proxy / tunnel)
- **Auth:** `Authorization: Bearer <token>`, `X-API-Key: <token>`, or automatic **OAuth 2.1** ([docs/oauth.md](docs/oauth.md))

```json
{
  "mcpServers": {
    "ngodingmcp": {
      "type": "http",
      "url": "http://127.0.0.1:8080/mcp",
      "headers": { "Authorization": "Bearer <token>" }
    }
  }
}
```

Compatible with **Sesame AI**, **Google**, **Claude (Anthropic)**, and **ChatGPT** (Plus).

## Security Overview

- Run on `localhost` or behind public HTTPS; Web UI login uses an opaque `HttpOnly` + `SameSite=Lax` cookie.
- Sensitive files (`.env`, private keys, `.git`) are blocked by default unless `--allow-sensitive` / `allowSensitive` is enabled.
- `run_command` only runs allowlisted commands in trusted workspaces; optional time-boxed temporary YOLO mode requires re-auth and enforces a fatal denylist.
- Per-client tokens (`clientTokens`) isolate client sessions; API keys (`ngodingmcp key`) enforce action-aware scopes across single and consolidated tools.
- Runtime state, logs, audit events, change history, sessions, API keys, OAuth tokens, and config are persisted in a single unified SQLite database (`~/.config/ngodingmcp/ngodingmcp.db`, WAL mode, `0600` permissions, `VACUUM INTO` backup via `GET /api/db/backup`, read-only audit viewer/CSV export via `GET /api/db/audit`). Set `NGODINGMCP_DB_PATH=off` to disable.

## Documentation

| Topic | Document |
| :--- | :--- |
| Tool list & parameters | [docs/tools.md](docs/tools.md) |
| Allowlist, `run_command`, & processes | [docs/run-and-processes.md](docs/run-and-processes.md) |
| Web UI, upload, & REST API | [docs/web-ui.md](docs/web-ui.md) |
| TUI control panel | [docs/tui.md](docs/tui.md) |
| systemd user service | [docs/service.md](docs/service.md) |
| Flags, env, & `config.json` | [docs/configuration.md](docs/configuration.md) |
| OAuth 2.1 for `/mcp` | [docs/oauth.md](docs/oauth.md) |
| Sandbox & security | [docs/security.md](docs/security.md) |
| Build, versioning, & changelog | [docs/versioning.md](docs/versioning.md) |
| Release history | [CHANGELOG.md](CHANGELOG.md) |
| Architecture & development | [docs/development.md](docs/development.md) |

## License

NgodingMCP is licensed under the **GNU Affero General Public License v3.0 only (AGPL-3.0-only)** — see [`LICENSE`](LICENSE) and [`NOTICE`](NOTICE).

For commercial / dual licensing, trademarks, contributor terms, and governing law, see [`TERMS.md`](TERMS.md) (English) or [`LICENSE.id.md`](LICENSE.id.md) (Bahasa Indonesia).

*Note: Releases published prior to the AGPL-3.0 transition remain under the MIT License.*

## Credits

Built with Maya (Sesame AI) and assisted by Gemini via NgodingMCP itself.
