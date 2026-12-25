# Security

**English** · [Bahasa Indonesia](security.id.md)

## Network and authentication

- **Auth modes (`--auth-mode`)**: `mixed` (default), `token`, `apikey`, `oauth`.
- Static tokens and API keys are passed via `Authorization: Bearer` or `X-API-Key`. `/mcp` **only** accepts header credentials or OAuth tokens; browser cookies are rejected so a leaked cookie cannot be replayed against `/mcp`. Failed header/OAuth authentication attempts on `/mcp` share the per-IP throttle, using the trusted-proxy configuration for client addresses.
- **Web UI login** uses an opaque server-side session ID cookie (32 random bytes, not the token): `HttpOnly`, `SameSite=Lax`, `Secure` over TLS/HTTPS, 7-day sliding TTL. Logout revokes the session server-side; server restart clears Web UI sessions. Login and header auth are throttled to 5 failed attempts per minute per IP (or `/64` for IPv6).
- **Fail-closed `/api/*` authorization**: `/settings*`, `/restart`, and `/processes*` mutations require `workspace:admin`; other `GET`/`HEAD` requests require `workspace:read`; other mutations require `workspace:write`. `clientTokens` are rejected (`403`) on `/api/*`. Non-admin principals also see masked roots for active sessions, not just workspace entries.
- **MCP resource reads**: `resources/list` and `resources/read` require `workspace:read` (or a higher scope). `process` `wait` requires `workspace:run`; non-admin process responses expose workspace-relative working directories and redacted argv paths instead of absolute host paths.
- **API keys (`ngodingmcp key`)**: stored in `~/.config/ngodingmcp/keys.json` with **action-aware scopes** (`workspace:read`, `workspace:write`, `workspace:run`, `workspace:admin`) enforced by `ScopeMiddleware` across both single and consolidated domain tools, plus optional TTL. Unknown tools/actions fail closed to `workspace:admin`.
- **Read-only Web UI (`--ui-read-only`)**: restricts Web UI sessions to `workspace:read`.
- **HTTP hardening headers**: `Content-Security-Policy` (`default-src 'self'; script-src 'self'; style-src 'self'; connect-src 'self'; frame-ancestors 'none'; base-uri 'self'; form-action 'self'`), `X-Frame-Options: DENY`, `X-Content-Type-Options: nosniff`, `Referrer-Policy: no-referrer`, `Cross-Origin-Opener-Policy: same-origin`, plus `http.CrossOriginProtection`. JSON REST endpoints require `Content-Type: application/json` (`415` otherwise). The HTTP server enforces `ReadHeaderTimeout=10s`, `ReadTimeout=30s`, and `IdleTimeout=120s`; uploads override the read/write deadline to 10 minutes for the upload request.
- **New custom tokens** set through the Web UI must be at least 32 characters (existing shorter tokens are grandfathered until changed).
- **`clientTokens` (`config.json`)**: per-client tokens (only `label` and `token`, **no** per-token scopes field) accepted at `/mcp` and the OAuth consent form (never Web UI login or `/api/*`) to isolate client workspace sessions via stable hash IDs (`tok-<hex>`). Revoking a token immediately rejects subsequent requests including bound OAuth JWTs.
- **OAuth 2.1**: ES256 access JWTs bound to server audience (RFC 8707), mandatory PKCE S256, rotating refresh tokens stored only as SHA-256 hashes in `oauth.json` (`0600`). See [oauth.md](oauth.md). Default `mcp` scope grants read/write/run; admin tools require an explicit `workspace:admin` scope.
- **Secrets filtered from spawned commands**: env vars matching `TOKEN`, `SECRET`, `PASSWORD`, `PASSWD`, `PASSPHRASE`, `API_KEY`, `ACCESS_KEY`, `PRIVATE_KEY`, `CREDENTIAL`, `AUTH_TOKEN`, etc. are stripped before running `run_command` or background processes (`PATH`, `HOME`, `SSH_AUTH_SOCK` are kept).
- **Audit logging**: structured JSONL events written to `--audit-file` (`off` to disable).
- `config.json` and `env` are stored outside all workspaces with mode `0600`.

## Workspace sandbox

- Every tool path is resolved relative to the workspace root. Leading slashes are stripped, and `..` or symlinks escaping the root are rejected.
- Atomic writes (temp file + `rename`), read size limits (`--max-file-bytes`), and binary file detection.
- Special files (FIFO, devices, sockets) are rejected before `open`, including through symlinks.
- `move_path` refuses to overwrite an existing destination (file, directory, or symlink).
- **No host path leaks**: tool errors scrub absolute host workspace paths and replace them with workspace-relative paths.
- Skills: `skill` mutations (`write`/`delete`/`import`) require `workspace:admin` because skills can contain scripts auto-allowed by the runner; `write` checks parent components against symlinks; `import` validates zip archives and swaps transactionally with rollback.

## Sensitive files (blocked by default)

Blocked unless `--allow-sensitive` / `NGODINGMCP_ALLOW_SENSITIVE=true` / `allowSensitive` is enabled:

- `.env` and `.env.*` (except templates like `.env.example`, `.env.sample`, `.env.template`, `.env.dist`); `.envrc`;
- directories `.git`, `.ssh`, `.aws`, `.gnupg`, `.kube`, `.docker`;
- files `.npmrc`, `.pypirc`, `.netrc`, `.git-credentials`, `.htpasswd`, `id_rsa`/`id_dsa`/`id_ecdsa`/`id_ed25519`, `.pgpass`, `.my.cnf`, `.dockercfg`, `.terraformrc`, `credentials`, `credentials.json`, `kubeconfig`;
- extensions `.pem`, `.key`, `.p12`, `.pfx`, `.jks`, `.keystore`, `.tfvars`, `.tfstate`, `.p8`, `.gpg`, `.kdbx`;
- symlinks pointing to sensitive files/directories.

Blocked entries cannot be read/written/edited, are hidden from listings/search/stats/count, and block recursive deletes.

## Git

- Git tools support read, write (`git_write`), remote (`git_remote`), and GitHub (`github`).
- Push is never force, never deletes remote branches, and never pushes tags. Pull is fast-forward only. Merge requires a clean tree and auto-aborts on conflict.
- No rebase, `reset --hard`, clean, file checkout, branch delete, or amend.
- Repo hooks (`core.hooksPath`, husky), GPG signing, fsmonitor, pager, external diff, and textconv are disabled. Local `.git/config` files configuring credential helpers, ssh commands, askpass, `insteadOf`, filters, merge drivers, `include`, `http.*`, `remote.*.proxy`, or `extensions.worktreeConfig` are rejected.
- `GIT_SSH_COMMAND` and `GIT_SSH` env vars are stripped; ssh defaults to `BatchMode=yes` and `ConnectTimeout=20`.
- Remotes allow only public `https://` or `ssh://` hosts (no loopback/private/link-local IPs, HTTP redirects disabled, credentials censored in output/logs, 2-minute timeout). Public addresses resolved before a network command are pinned for the command (`http.curloptResolve` for HTTPS, `HostName` plus `HostKeyAlias` for SSH), closing the DNS-rebinding window; a command using multiple distinct SSH hosts fails closed.
- `git_write` `add` skips sensitive/ignored files; `commit` refuses if any sensitive file is staged.

## Execution & downloads (opt-in)

- `run_command`, `process`, and `sysproc` follow the 2-layer policy (`read` / `build` / `ops` + `customDeny` → `customAllow`). On `build`/`ops`, Python scripts at `<skillsDir>/<skill>/scripts/*.py` (direct child, skill must have `SKILL.md`, symlink-resolved) are auto-allowed only via the literal interpreter names `python3`/`python` (never a path such as `./python3`); remaining arguments stay confined to the workspace root and `customDeny` still wins. Optional temporary YOLO mode is time-boxed, requires re-auth, and keeps a fatal denylist. See [run-and-processes.md](run-and-processes.md).
- When `run_command` executes `git`, it also injects `-c core.hooksPath=/dev/null`, `-c core.fsmonitor=false`, `-c core.pager=cat`, and (for `diff`/`show`/`log`) `--no-ext-diff --no-textconv`. Background processes launched through `process` or auto-promotion apply the same git hardening and restrict git transports to `https:ssh` with `GIT_PROTOCOL_FROM_USER=0`. `make taskdev-validate` requires `build` tier because `Makefile` can be edited inside the workspace.
- **Threat model boundary (`build` / `ops`):** allowlists restrict the system command surface, not code already inside the workspace. Commands such as `npm run *`, `pnpm run *`, `bun run *`, `make`, `go test`, and `go generate` execute repo-defined scripts or source files; use container/VM isolation when working with fully untrusted repositories.
- `download_file` accepts public `https://` hosts only; loopback, private, CGNAT, and link-local/cloud metadata IPs are rejected at dial time.

## Deployment

- Run on `127.0.0.1` or behind a TLS-terminating reverse proxy with `--public-url` set.
