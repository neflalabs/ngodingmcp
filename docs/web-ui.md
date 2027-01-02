# Web UI

**English** · [Bahasa Indonesia](web-ui.id.md)

Open the server address (default `http://127.0.0.1:8080/`), sign in with the main token, and edit files directly in the browser. Browser auth uses an opaque server-side session cookie (32 random bytes, `HttpOnly`, `SameSite=Lax`, 7-day sliding TTL; revoked on logout, throttled to 5 failed attempts/min/IP). `/mcp` never accepts cookies. All responses carry hardening headers (CSP, `X-Frame-Options: DENY`, `nosniff`, `no-referrer`).

## Features

The UI is embedded directly in the Go binary (zero frontend build step):

- File tree, syntax-highlighted editor, and global search & replace.
- **Markdown & Mermaid preview:** Markdown files (`.md`, `.markdown`, `.mdown`, `.mkd`) open in **Preview** mode with rendered Mermaid diagrams; toggle **Edit / Preview** in the editor toolbar. Clicking a search hit with a line number opens Edit mode.
- Create, rename, copy, move, delete files; save with `Ctrl+S`.
- **History & Logs modal:** unified hub combining **Changes** (MCP session diff log with operation summary cards + read-only Git working tree & staged changes, including `?` untracked flag), **Git History** (branch tracking pills `↑N` ahead / `↓N` behind / `gone` / `no upstream` / `detached`, `unpushed` commit badge, and Unified/Split diff), and **System Logs** (live SSE stream with metrics, filtering, secret redaction, and `View Diff →` cross-links).
- **Keyboard shortcuts & helper popup:** press `?` or `Ctrl+/` (or `Ctrl+Shift+P` in PWA mode) to open the searchable guide. Includes an automatic **PWA / Common** vs **Browser-safe** profile switcher. See [Keyboard shortcuts](#keyboard-shortcuts) below.
- Dark/light theme, uniform inline SVG icons, collapsible sidebar (`Ctrl+B`), responsive mobile layout (≤720px and ≤480px breakpoints), custom modal dialogs (no native `alert`/`confirm`/`prompt`), and build version in the status bar.
- Process log viewer with stop/restart (see [run-and-processes.md](run-and-processes.md)).
- Temporary YOLO mode countdown badge in the topbar with a **Stop** button.
- **⚙ Settings (5 tabs):** **General & Auth**, **Commands & Tier**, **Tools & Security**, **Network & OAuth**, **Updates**: configures `token` (masked; reveal button calls `POST /api/settings/reveal-token` with `Cache-Control: no-store`), `clientTokens` (session isolation only; no per-token scopes), `run.enabled`, `run.tier`, `run.customAllow`, `run.customDeny`, `allowSensitive` (applied live), `allowDownload`, `disableTools`, `addr` (under **Network & OAuth**), `publicUrl` (hot-reloaded live), `trustedProxies`, `oauth`, and the **Cloudflare Quick Tunnel** card (with managed `cloudflared` download/delete), plus update checks, CSP-safe rendered release notes (up to `32768` bytes with external GitHub link), and portable config backup/restore under **Updates**.
- Server-bundled static assets cached with ETag/gzip (`/static/style.css`, `/static/hljs.bundle.js`).
- **PWA offline shell:** the service worker precaches `/` and the versioned app JS/CSS shell, serves static assets cache-first, and falls back to the cached shell when navigation is offline. API, auth, OAuth, MCP, and SSE routes stay network-only.
- Read-only mode via `--ui-read-only` (restricts Web UI sessions to `workspace:read`).

## First-run onboarding

Before initial setup completes, NgodingMCP serves a standalone setup wizard at
`GET /onboarding` (direct loopback access works immediately). For non-loopback
access:

- Startup generates and logs a one-time bootstrap token (`?bootstrap=<token>` or
  `X-Bootstrap-Token` header, 30-minute TTL).
- When started with `ngodingmcp -d --lan` or `ngodingmcp tui --lan` (wildcard
  bind), a 6-digit pairing PIN is stored atomically in
  `~/.config/ngodingmcp/onboarding_pin` (mode `0600`, 30-minute TTL) and
  exchanged at `POST /api/onboarding/pair` for the setup session cookie.
- Pairing checks use constant-time comparison, enforce same-origin and JSON
  content-type checks, and lock out for 5 minutes after 5 wrong attempts.
  Regenerating `onboarding_pin` automatically resets the in-memory failure
  counter and lockout timer without restarting the service.
- Completing `POST /api/onboarding/complete` normalizes and creates configured
  `workspaceRoots` via `workspace.ResolveRoot`, removes an empty auto-created
  default root when the user selects another folder, and clears both the
  bootstrap token and the `onboarding_pin` file.

## Keyboard shortcuts

Press **`?`** (outside inputs) or **`Ctrl+/`** (`⌘/` on macOS) anywhere to open the searchable **Keyboard Shortcuts** modal.

### Keymap profiles (`Auto` / `PWA / Common` / `Browser-safe`)

When launched as an installed standalone PWA (`display-mode: standalone`), NgodingMCP automatically activates the **PWA / Common** profile with desktop/editor-style shortcuts (`Ctrl+P`, `Ctrl+Shift+P`, `Ctrl+Shift+G`, `Ctrl+Shift+O`, `Ctrl+,`, `Alt+←/→`, `Ctrl+PageUp/Down`, `Ctrl+Alt+N`). Browser-reserved shortcuts (`Ctrl+W`, `Ctrl+T`, `Ctrl+N`, `Ctrl+Tab`) are intentionally avoided. You can override the profile anytime from the dropdown inside the Shortcuts modal header (`localStorage`: `ngodingmcp_keymap_mode`).

| Scope | Shortcut | Action |
|---|---|---|
| **Global** | `?` / `Ctrl+/` (`Ctrl+Shift+P` in PWA) | Open / close shortcuts guide |
| **Global** | `Esc` | Close active dialog, modal, search results, or mobile sidebar |
| **Global** | `Ctrl+B` | Toggle sidebar |
| **Global** | `Ctrl+K` / `/` (`Ctrl+P` in PWA) | Focus content search (opens sidebar if collapsed) |
| **Global** | `Ctrl+Shift+F` | Open Global Search & Replace modal |
| **Global** | `Alt+T` | Toggle dark / light theme |
| **Global** | `Alt+U` | Open Upload modal |
| **Global** | `Alt+Shift+Y` | Disable YOLO mode (when active) |
| **Global** | `Alt+Shift+R` | Restart NgodingMCP server (with confirmation dialog) |
| **Navigation** | `g h` / `Alt+H` (`Ctrl+Shift+G` in PWA) | Open History & Logs modal |
| **Navigation** | `g c` / `g g` / `g l` | Jump to History → Changes / Git History / System Logs |
| **Navigation** | `g w` / `Alt+W` (`Ctrl+Shift+O` in PWA) | Open Workspaces modal & focus filter |
| **Navigation** | `g s` / `Alt+,` (`Ctrl+,` in PWA) | Open Settings modal |
| **Navigation** | `g e` / `g f` / `g p` | Focus Editor / File Tree / Processes list |
| **Editor & Tabs** | `Ctrl+S` | Save active file |
| **Editor & Tabs** | `Alt+[` / `Alt+]` (`Alt+←/→` in PWA) | Previous / next open tab |
| **Editor & Tabs** | `Alt+X` | Close active tab |
| **Editor & Tabs** | `Alt+N` (`Ctrl+Alt+N` in PWA) / `Alt+Shift+N` | New file / New folder |
| **Editor & Tabs** | `Alt+E` / `Alt+P` | Markdown Edit / Preview mode |
| **Editor & Tabs** | `Alt+R` / `Alt+Delete` / `Alt+L` | Rename / Delete active file / Reload on conflict |
| **File Tree & Search** | `↓`/`j`, `↑`/`k`, `→`/`←`, `Enter`, `F2`, `Delete` | Navigate, expand/collapse, open, rename, or delete |
| **Modals & Panels** | `1`–`4`, `/`, `j`/`k`, `o`/`Enter`, `r` | Switch tabs, filter, move, open, or refresh |
| **History & Logs** | `u`, `c`, `p` | Toggle Unified/Split diff, copy diff/path, pause/resume logs |
| **Search & Replace** | `Alt+D`, `Ctrl+Enter` | Dry Run / Execute Replace (with confirm) |
| **Process Logs** | `r`, `c`, `s` | Restart / Clear view / Stop process |

Note: single-key and `g`-chord shortcuts ignore input fields (`INPUT`, `TEXTAREA`, `SELECT`, `contentEditable`), IME composition, modifier holds, and freeze while a confirmation or YOLO re-auth dialog is open.

## File uploads

Click **↑ Upload** in the sidebar to drag & drop or pick files (destination relative to root, optional *overwrite*).

Endpoint: `POST /api/upload?dir=<folder>&overwrite=true|false` (multipart `file` field, up to 20 files per request, auth required). Enforces workspace sandbox, sensitive-file guard, `--upload-max-bytes` (default 20 MiB/file), atomic writes, and *Changes* logging (`source: webui`). Returns `409` on conflict (unless `overwrite=true`), `413` if too large, `403` on sensitive/outside-root paths.

## Workspace selector & Active Sessions

Use the workspace switcher (in the topbar or sidebar) to manage saved workspaces (`workspaces` in `config.json`) and view **Active Sessions** cards (updated live via SSE `{"op":"sessions"}`). Each session card displays its short ID (`tok-<hex>`), workspace name, last-seen time, and optional `clientTokens` label (raw tokens are never exposed).

When switching workspaces in the Web UI:

- Waits up to 15s for in-flight requests (`409` "busy" on timeout).
- Prompts before stopping running processes belonging to the old workspace or discarding unsaved editor changes.
- When adding a workspace, enter an absolute folder path. If the folder does not exist yet, click **Create folder** in the form to create it from the Web UI; the server resolves symlinks and requires admin scope.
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
| `GET /api/logs`, `GET /api/logs/stream` | Activity & connection log history / SSE stream (`workspace:admin` required) |
| `GET /api/db/backup`, `GET /api/db/audit` | SQLite `VACUUM INTO` backup download and read-only audit viewer/CSV export (`workspace:admin` required) |
| `GET /api/changes` | Diff history |
| `GET /api/git/status` | Read-only Git status summary (branch, upstream, ahead/behind/gone/detached, working & staged files with `?` untracked flag) |
| `GET /api/git/log?limit=50&path=` | Read-only Git commit history (`limit` 1–200, optional file path, `unpushed` marker against `@{u}`) |
| `GET /api/git/show/{ref}?path=` | Read-only Git commit metadata & changed files, or per-file unified diff |
| `GET /api/git/diff?staged=true\|false&path=` | Read-only Git working tree or staged diff |
| `GET /api/workspaces`, `POST /api/workspaces` | List / add workspaces |
| `PUT /api/workspaces/{name}`, `DELETE /api/workspaces/{name}` | Update / remove workspace entry |
| `POST /api/workspaces/{name}/activate` | Switch active workspace (`{"stopProcesses": true}` optional) |
| `GET /api/processes` | List background processes (`--allow-run` only) |
| `GET /api/processes/{name}/logs?tail=200` or `?after=<nextSeq>` | Process logs |
| `POST /api/processes/{name}/stop`, `POST /api/processes/{name}/restart` | Stop / restart process |
| `DELETE /api/processes/{name}`, `POST /api/processes/clear-exited`, `POST /api/processes/stop-all` | Remove exited or stop all processes |
