# Running Commands & Background Processes (opt-in)

**English** · [Bahasa Indonesia](run-and-processes.id.md)

`run_command`, `process`, and `sysproc` are registered only when enabled via the **Enable run_command & processes** toggle in the TUI/Web UI, `NGODINGMCP_ALLOW_RUN=true`, or:

```sh
./ngodingmcp serve --allow-run
```

Without `--allow-run`, the full server exposes 36 tools (31 core + 5 workspace). With `--allow-run`, it exposes 39 tools (`+ run_command`, `process`, `sysproc`), or 40 if `--allow-download` is also enabled.

## Allowlist (2-layer policy)

When active, execution uses a **2-layer policy**: 3 cumulative tiers (`read`, `build`, `ops`) in `internal/runner/policy.go` plus custom rules (`run.customAllow` / `run.customDeny`) in `config.json`.

| Tier | Scope | Default Prefixes | Default Exact |
|---|---|---|---|
| **`read`** | Audit & inspection only (no mutations) | `git status`, `git diff`, `git log`, `git branch`, `git show`, `go vet`, `go list`, `gofmt -l`, `staticcheck`, `docker ps`, `docker logs`, `docker images`, `docker info`, `docker version`, `docker compose ps`, `docker compose logs`, `docker compose config` | `go version`, `node -v`, `make taskdev-validate` |
| **`build`** | `read` + format, build, test, & local install | `gofmt`, `go build`, `go test`, `node`, `make build`, `make test`, `make check` | `go generate`, `go mod tidy`, `go mod download`, `go mod verify`, `make taskdev-sync`, `make taskdev-next`, `bun init -y`, `bun install`, `bun install --frozen-lockfile`, `bun test`, `bun run build`, `bun run lint`, `bun run typecheck`, `bun run check`, `bun run format`, `bun run format:check`, `bun run generate`, `npm init -y`, `npm install`, `npm ci`, `npm test`, `npm run build`, `npm run lint`, `npm run typecheck`, `npm run check`, `npm run format`, `npm run format:check`, `npm run generate`, `pnpm install`, `pnpm install --frozen-lockfile`, `pnpm test`, `pnpm run build`, `pnpm run lint`, `pnpm run typecheck`, `pnpm run check`, `pnpm run format`, `pnpm run format:check`, `pnpm run generate` |
| **`ops`** | `build` + runtime control, dev servers, & process lifecycle | `docker compose up`, `docker compose down`, `docker compose start`, `docker compose stop`, `docker compose restart`, `docker compose build` | `bun run dev`, `npm run dev`, `pnpm run dev`, `pnpm run dev:hybrid`, `ngodingmcp restart` |

`bun install` and `npm install` are exact (no extra package arguments). `bunx`, `npx`, `bun add <pkg>`, `npm install <pkg>`, and `-g`/`--global` are intentionally excluded.

`ngodingmcp restart` is intercepted by the server: the tool result returns first, then ~1 second later it triggers `systemctl --user --no-block restart ngodingmcp.service` (only valid when running as a systemd user service). `process` with `action: "start"` rejects this command.

Override built-in lists only when needed (advanced):

```sh
./ngodingmcp serve --allow-run --run-allow "go build,go test,make"
./ngodingmcp serve --allow-run --run-allow-exact "bun install --frozen-lockfile"
```

Persist tier and custom rules under `run` in `~/.config/ngodingmcp/config.json`:

```json
{
  "run": {
    "enabled": true,
    "tier": "build",
    "customAllow": ["pnpm run db:*", "make lint"],
    "customDeny": ["docker compose down"]
  }
}
```

Evaluation order: `disableTools` → `customDeny` → YOLO check → blocked flags → trusted skill scripts (literal `python3`/`python` + `<skillsDir>/<skill>/scripts/*.py` with `SKILL.md` on `build`/`ops`, `argv[2:]` still confined) → `checkOutsidePaths` → `customAllow` → tier flag guards → tier allowlist.

- **Tier guards:** `read` blocks `gofmt -w`/`-lw`/`--write` and `go vet -fix`; `build` blocks `node` eval/preload flags (`-e`, `--eval`, `-p`, `--print`, `-r`, `--require`, `--import`, including combined short flags); `ops` enables Docker Compose lifecycle, dev servers, `ngodingmcp restart`, and `process` `stop`/`restart`/`stop_all`.
- **Custom rules:** support exact match, prefix, or a single trailing wildcard `*`. Empty patterns, lone `*`, leading/middle wildcards, and shell operators (`;`, `&&`, `||`, `|`, `` ` ``, `$(`) are rejected.
- **Precedence:** **flag > environment > config**.
- **Web UI:** edit tier and custom rules in **⚙ Settings → Commands & Tier**. Badges indicate `Locked by flag/env` or `Overridden by allowlist` when overridden.

## Temporary YOLO Mode

For short bursts of unrestricted command execution, the Web UI supports a **time-boxed temporary YOLO mode**:

- Requires re-authentication before activation.
- Automatically expires after the configured duration (countdown badge in the topbar with a **Stop** button).
- Still enforces a **fatal denylist** to block destructive system commands.

## `run_command`

- **No shell:** executed directly, so shell metacharacters are never interpreted.
- **Flag & path guards:** dangerous flags (`-exec`, `-toolexec`, `git diff --no-index`, `go vet -vettool`, `--output`) and absolute/`..`/symlink-escaping path arguments are rejected.
- **Output:** stdout+stderr merged and capped at 256 KiB. Compacted by default (`go test` keeps failing blocks + summary lines; other commands keep 40 head + 40 tail lines). Pass `full: true` for complete output.
- **Timeouts:** defaults to `1m` (`--run-timeout` / `NGODINGMCP_RUN_TIMEOUT`). Non-zero exit codes return normally with exit status in text and `_meta` (`ngodingmcp/exitCode`, `ngodingmcp/timedOut`). Caller cancellation/shorter deadlines return `caller deadline exceeded` instead of `timedOut`.

## Background processes (`process`) & host inspection (`sysproc`)

Consolidated tools enabled with `--allow-run`:

- **`process`** actions: `start`, `list`, `logs`, `stop`, `restart`, `stop_all`. Supports `cwd`, limited `env` (`PORT`, `HOST`, `HOSTNAME`, `NODE_ENV`, `BUN_ENV`, `CI`), `wait_for_log` regex, `wait_for_port` TCP check (rejects already-bound ports), and incremental logs via `after_seq`/`nextSeq` (`tail_lines`, `timestamps`).
- **`sysproc`** actions: `port_check`, `find`, `kill_pid` (Linux `/proc`; `kill_pid` requires process `cwd` inside the active workspace).

Design limits:

- Max 8 concurrent running processes and 64 tracked entries.
- 128 KiB ring buffer per process log with per-line cursor.
- Process names: letters, digits, `_`, `-` (max 32 chars); blank defaults to `proc-N`.
- `stop` kills the entire process group/tree (Job Object on Windows). All managed processes stop on server shutdown (3s grace, then force kill).
- Web UI REST endpoints (auth required): `GET /api/processes`, `GET /api/processes/{name}/logs?tail=200` or `?after=<nextSeq>`, `POST /api/processes/{name}/stop`, `POST /api/processes/{name}/restart`, `DELETE /api/processes/{name}`, `POST /api/processes/clear-exited`, `POST /api/processes/stop-all`.
