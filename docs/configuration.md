# Configuration

**English** · [Bahasa Indonesia](configuration.id.md)

## Subcommands

| Command | Description |
|---|---|
| `ngodingmcp` | Print CLI usage help |
| `ngodingmcp serve [flags]` | Start the HTTP server in the foreground without the TUI (used by systemd) |
| `ngodingmcp tui [flags]` | Open the interactive terminal control panel (`--root`, `--addr`, `--token` presets) |
| `ngodingmcp install` / `-d` | Install/refresh the systemd user service and start it (alias `--daemon`) |
| `ngodingmcp status` / `logs` / `restart` / `stop` / `uninstall` | Manage the systemd service, see [service.md](service.md) |
| `ngodingmcp key <create\|list\|revoke>` | Manage API keys (stored in SQLite `ngodingmcp.db`) |
| `ngodingmcp version` | Print version, commit, and build time (also `-v`, `-version`, `--version`) |
| `ngodingmcp help` | Show help (also `-h`, `--help`) |

Legacy flags remain supported: `ngodingmcp --addr ... --root ...` still starts the server. Unknown subcommands fail with an error.

Example:

```sh
./ngodingmcp serve \
  --addr 127.0.0.1:8080 \
  --root /path/to/workspace \
  --token a-long-secret
```

- If `--token` is empty, the server generates a random token and prints it to stderr.
- `--root` is created automatically if it does not exist.

## Precedence

`serve` reads `config.json` first, environment variables override the file, and flags override both: **flag > environment > config.json**.

Invalid environment values (unparseable duration/int/bool or non-positive values) **fail startup with an error naming the variable** instead of silently falling back to defaults. For example, `NGODINGMCP_OAUTH=yes` aborts boot with `NGODINGMCP_OAUTH: invalid boolean "yes" ...` rather than silently disabling OAuth.

## Flags and environment variables

| Flag | Env | Default |
|---|---|---|
| `--addr` | `NGODINGMCP_ADDR` | `127.0.0.1:8080` |
| `--root` | `NGODINGMCP_ROOT` | `~/ngodingmcp-workspace` |
| `--token` | `NGODINGMCP_TOKEN` | generated |
| `--max-file-bytes` | – | `2097152` (2 MiB) |
| `--allow-run` | `NGODINGMCP_ALLOW_RUN` | `false` |
| `--run-tier` | `NGODINGMCP_RUN_TIER` | `ops` (`read`, `build`, `ops`) |
| `--run-allow` | `NGODINGMCP_RUN_ALLOWLIST` | empty (use built-in) |
| `--run-allow-exact` | `NGODINGMCP_RUN_ALLOWLIST_EXACT` | empty (use built-in) |
| `--run-timeout` | `NGODINGMCP_RUN_TIMEOUT` | `1m` |
| `--allow-sensitive` | `NGODINGMCP_ALLOW_SENSITIVE` | `false` (sensitive files blocked) |
| `--allow-download` | `NGODINGMCP_ALLOW_DOWNLOAD` | `false` |
| `--download-allow-host` | `NGODINGMCP_DOWNLOAD_ALLOW_HOSTS` | empty (any public host) |
| `--download-max-bytes` | `NGODINGMCP_DOWNLOAD_MAX_BYTES` | `20971520` (20 MiB) |
| `--upload-max-bytes` | `NGODINGMCP_UPLOAD_MAX_BYTES` | `20971520` (20 MiB per file) |
| `--public-url` | `NGODINGMCP_PUBLIC_URL` | empty (issuer derived from `Host`) |
| `--quick-tunnel` | – | `false` (foreground ephemeral Cloudflare Quick Tunnel via `cloudflared`) |
| `--trusted-proxy` | `NGODINGMCP_TRUSTED_PROXIES` | `loopback` (peers whose `X-Forwarded-Proto` is trusted) |
| `--oauth` | `NGODINGMCP_OAUTH` | `true` (`--oauth=false` disables) |
| `--disable-tools` | `NGODINGMCP_DISABLE_TOOLS` | empty (all core modules enabled) |
| `--auth-mode` | `NGODINGMCP_AUTH_MODE` | `mixed` (`mixed`, `token`, `apikey`, `oauth`) |
| – | `NGODINGMCP_DB_PATH` | `~/.config/ngodingmcp/ngodingmcp.db` (`off` to disable) |
| `--ui-read-only` | – | `false` (restrict Web UI to `workspace:read`) |
| `--audit-file` | `NGODINGMCP_AUDIT_FILE` | default audit JSONL (`off` to disable) |

See [run-and-processes.md](run-and-processes.md) for run/allowlist details, [oauth.md](oauth.md) for OAuth, [tools.md](tools.md#download_file) for `download_file`, and [tools.md](tools.md#profiles-disabling-tool-modules) for tool modules.

## Cloudflare Quick Tunnel (ephemeral)

For temporary HTTPS testing without configuring a domain, NgodingMCP can expose the local server through a system `cloudflared` binary found in `PATH` or `~/.local/bin`:

- **CLI**: run `ngodingmcp serve --quick-tunnel` (foreground only; never persisted into the systemd unit).
- **Web UI**: open **⚙ Settings → Network & OAuth** and use the **Cloudflare Quick Tunnel** card (requires an active `ui_session`, same-origin request, admin scope, and completed onboarding).
- **Ephemeral URL**: `trycloudflare.com` URLs are never written to `publicUrl` in `config.json`; the OAuth issuer is overridden in memory only when the request `Host` matches the active tunnel host.
- **Restarts**: Quick Tunnels stop when the server stops or restarts and do not auto-restart. Start a new tunnel afterward and reconnect MCP clients to the new URL.
- **Install (managed or manual)**: download/delete managed `cloudflared` (`2026.12.2`, verified with pinned SHA-256) directly from the **Cloudflare Quick Tunnel** card in Web UI, or run a manual rate-limited check for the latest release (with pinned fallback). You can also install a system `cloudflared` binary in `PATH` or `~/.local/bin` manually (for example on Linux arm64: `https://github.com/cloudflare/cloudflared/releases/latest/download/cloudflared-linux-arm64.deb`).

## Unified SQLite storage (`ngodingmcp.db`)

By default, config, workspaces, `clientTokens`, API keys, Web UI sessions, OAuth refresh/consumed token hashes, logs, audit events, and change history are stored in a single SQLite database at `~/.config/ngodingmcp/ngodingmcp.db` (WAL mode, `0600` file permissions, outside all workspaces).

- Override the location with `NGODINGMCP_DB_PATH`, or set `NGODINGMCP_DB_PATH=off` to disable SQLite and use legacy JSON files.
- `LoadForRead` fails closed when the SQLite backend is active and returns an error, rather than falling back to a stale legacy `config.json`.
- Config updates use optimistic CAS (`settings.version`) inside a single SQLite transaction; `BackupTo` writes atomically via `VACUUM INTO` to a temp file before renaming.
- Bundle export/import (`ngodingmcp export` / `import`) honors `NGODINGMCP_DB_PATH`, exports SQLite-only OAuth tokens even if `oauth.json` is absent, and applies staged files before committing SQLite with rollback on failure.

## `config.json` (legacy / bootstrap)

Location: `~/.config/ngodingmcp/config.json` (mode `0600`, directory `0700`, stored **outside all workspaces** so agents cannot modify it).

- Persists TUI/Web UI settings (`root`, `addr`, `token`, `allowSensitive`, `allowDownload`, `disableTools`, `publicUrl`, `trustedProxies`, `oauth`, `workspaces`, `workspaceRoots`, `clientTokens`) and execution policy nested under `run`: `{"run": {"enabled": true, "tier": "ops", "customAllow": [...], "customDeny": [...]}}`.
- The last workspace opened in the Web UI becomes the default root on the next startup.
- `publicUrl`: absolute external base URL for the OAuth issuer (e.g. `https://mcp.example.com`). `oauth`: `false` disables the embedded authorization server (static token only). `trustedProxies`: string array of peers trusted for `X-Forwarded-Proto` (`loopback`, `private`, `none`, or CIDR/IP list). When omitted, `oauth` defaults to `true` and `trustedProxies` defaults to `loopback`.
- All persistent settings can be edited from the Web UI (**⚙ Settings**): `addr` (`host:port`), `token` (empty generates a random token on start), `run.enabled`, `run.tier` (`read`/`build`/`ops`), `run.customAllow`, `run.customDeny`, `allowSensitive` (takes effect live without restart), `allowDownload`, `disableTools`, `publicUrl`, `trustedProxies` (takes effect live for auth throttling and OAuth issuer derivation), `oauth`, and `clientTokens`.
- `GET /api/settings` masks tokens as `"••••••••"`; the Web UI reveal button fetches the real value on demand via `POST /api/settings/reveal-token` (`Cache-Control: no-store`).
- Server-side validation rejects invalid `addr` (`host:port`, port 1–65535) and tokens containing `;`, `,`, `"`, `\`, control characters, or fewer than 32 characters (new custom tokens; empty still means auto-generate). Existing stored tokens shorter than 32 characters are grandfathered if unchanged.
- `clientTokens`: array of `{"label": "...", "token": "..."}` per-client tokens accepted at `/mcp` (`Authorization: Bearer` / `X-API-Key`) and the OAuth consent form, **never** for Web UI login or `/api/*`. Each token maps to a stable session ID derived from its hash (`tok-<hex>`), isolating each client's workspace binding. Before a client calls `switch_workspace`, it dynamically follows the active Web UI workspace. Labels appear in **Active Sessions** and `session_info` (raw tokens are never returned). Changes take effect on the next `/mcp` or `/oauth/authorize` request without restart; revoking a token immediately blocks it, including bound OAuth JWTs.
- **Note on scopes:** `clientTokens` only carries `label` and `token` (session isolation). Action-aware scopes (`workspace:read`, `workspace:write`, `workspace:run`, `workspace:admin`) apply to **API keys** (`ngodingmcp key`, stored in SQLite `ngodingmcp.db`) and `--ui-read-only`.
- `disableTools`: array of core module names to omit from `tools/list` (`inspect`, `git_write`, `git_remote`). Unknown names abort startup with the list of valid names.
- OAuth signing keys and registered clients live in `~/.config/ngodingmcp/oauth.json`, while refresh/consumed token hashes live in SQLite `ngodingmcp.db` when enabled. See [oauth.md](oauth.md).
- Reused on subsequent runs, including `ngodingmcp serve` without flags. Older looser file permissions are tightened to `0600`/`0700` on save.

## Service env file

`~/.config/ngodingmcp/env` is loaded by the systemd user service using the same `KEY=value` variables listed above. See [service.md](service.md).
