# Web UI

**English** · [Bahasa Indonesia](web-ui.id.md)

Open the server address (default `http://127.0.0.1:8080/`), sign in with the main token, and edit files directly in the browser. Browser auth uses an opaque server-side session cookie (32 random bytes, `HttpOnly`, `SameSite=Lax`, 7-day sliding TTL; revoked on logout, throttled to 5 failed attempts/min/IP). `/mcp` never accepts cookies. All responses carry hardening headers (CSP, `X-Frame-Options: DENY`, `nosniff`, `no-referrer`).

## Features

The UI is embedded directly in the Go binary (zero frontend build step):

- File tree, syntax-highlighted editor, and global search & replace.
- **Markdown & Mermaid preview:** Markdown files (`.md`, `.markdown`, `.mdown`, `.mkd`) open in **Preview** mode with rendered Mermaid diagrams; toggle **Edit / Preview** in the editor toolbar. Clicking a search hit with a line number opens Edit mode.
- Create, rename, copy, move, delete files; save with `Ctrl+S`.
- **Activity & History modal:** unified hub combining **Changes & Git** (MCP session diff log + read-only Git working tree, staged changes, and commit history with Unified/Split diff and mobile 3-step drill-down) and **Activity & Logs** (live SSE stream with metrics, filtering, secret redaction, and `View Diff →` cross-links from MCP file-mutation logs). Keyboard shortcuts: `1`/`2`, `j`/`k`, `/`, `u`, `c`, `p`. Plus workspace **Stats** modal.
- Dark/light theme, uniform inline SVG icons, collapsible sidebar (`Ctrl+B`), responsive mobile layout (≤720px and ≤480px breakpoints), custom modal dialogs (no native `alert`/`confirm`/`prompt`), and build version in the status bar.
- Process log viewer with stop/restart (see [run-and-processes.md](run-and-processes.md)).
- Temporary YOLO mode countdown badge in the topbar with a **Stop** button.
- **⚙ Settings (4 tabs):** **General & Auth**, **Commands & Tier**, **Tools & Security**, **Network & OAuth**: configures `addr`, `token` (masked; reveal button calls `POST /api/settings/reveal-token` with `Cache-Control: no-store`), `clientTokens` (session isolation only; no per-token scopes), `run.enabled`, `run.tier`, `run.customAllow`, `run.customDeny`, `allowSensitive` (applied live), `allowDownload`, `disableTools`, `publicUrl`, `trustedProxies`, and `oauth`.
- Server-bundled static assets cached with ETag/gzip (`/static/style.css`, `/static/hljs.bundle.js`).
- Read-only mode via `--ui-read-only` (restricts Web UI sessions to `workspace:read`).

## File uploads

Click **↑ Upload** in the sidebar to drag & drop or pick files (destination relative to root, optional *overwrite*).

Endpoint: `POST /api/upload?dir=<folder>&overwrite=true|false` (multipart `file` field, up to 20 files per request, auth required). Enforces workspace sandbox, sensitive-file guard, `--upload-max-bytes` (default 20 MiB/file), atomic writes, and *Changes* logging (`source: webui`). Returns `409` on conflict (unless `overwrite=true`), `413` if too large, `403` on sensitive/outside-root paths.

## Workspace selector & Active Sessions

Click the workspace switcher in the topbar to manage saved workspaces (`workspaces` in `config.json`) and view **Active Sessions** (updated live via SSE `{"op":"sessions"}`). Each session row displays its short ID (`tok-<hex>`), workspace name, last-seen time, and optional `clientTokens` label (raw tokens are never exposed).

When switching workspaces in the Web UI:

- Waits up to 15s for in-flight requests (`409` "busy" on timeout).
- Prompts before stopping running processes belonging to the old workspace or discarding unsaved editor changes.
- MCP sessions that have not called `switch_workspace` follow the active Web UI workspace dynamically; sessions bound via `switch_workspace` stay independent.

## REST endpoints

All `/api/*` endpoints require authentication (`401` without credentials; `clientTokens` return `403`).

| Endpoint | Description |
|---|---|
| `GET /api/info` | Server info including `version` and `built` |
| `GET /api/events` | SSE stream: `hello`, workspace changes (`seq`, `op`, `path`, `from`), `{"op":"sessions"}` |
| `GET /api/tree` | File tree (`?recursive=1`: max 2000 entries) |
| `GET /api/file`, `PUT /api/file`, `DELETE /api/file`, `GET /api/raw` | Read, save, delete, and raw file access |
| `POST /api/mkdir`, `POST /api/rename` | Create folder, rename/move |
| `GET /api/search`, `POST /api/search-replace` | Search, global search & replace |
| `GET /api/stats`, `GET /api/validate` | Workspace stats, syntax check |
| `POST /api/upload?dir=…&overwrite=…` | Upload files |
| `GET /api/settings`, `PUT /api/settings` | Read (tokens masked) and save `config.json` |
| `POST /api/settings/reveal-token` | Reveal real token on demand (`Cache-Control: no-store`) |
| `POST /api/restart` | Schedule systemd service restart |
| `GET /api/logs`, `GET /api/logs/stream` | Activity & connection log history / SSE stream |
| `GET /api/changes` | Diff history |
| `GET /api/git/status` | Read-only Git status summary (active branch, working & staged files) |
| `GET /api/git/log?limit=50&path=` | Read-only Git commit history (`limit` 1–200, optional file path) |
| `GET /api/git/show/{ref}?path=` | Read-only Git commit metadata & changed files, or per-file unified diff |
| `GET /api/git/diff?staged=true\|false&path=` | Read-only Git working tree or staged diff |
| `GET /api/workspaces`, `POST /api/workspaces` | List / add workspaces |
| `PUT /api/workspaces/{name}`, `DELETE /api/workspaces/{name}` | Update / remove workspace entry |
| `POST /api/workspaces/{name}/activate` | Switch active workspace (`{"stopProcesses": true}` optional) |
| `GET /api/processes` | List background processes (`--allow-run` only) |
| `GET /api/processes/{name}/logs?tail=200` or `?after=<nextSeq>` | Process logs |
| `POST /api/processes/{name}/stop`, `POST /api/processes/{name}/restart` | Stop / restart process |
| `DELETE /api/processes/{name}`, `POST /api/processes/clear-exited`, `POST /api/processes/stop-all` | Remove exited or stop all processes |
