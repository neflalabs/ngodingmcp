# Tool Reference

**English** · [Bahasa Indonesia](tools.id.md)

All paths are relative to the workspace root. Leading slashes are ignored, and `..` cannot escape the root.

## Tool counts

| Mode | Count | Contents |
|---|---|---|
| Core (`mcpserver.New`) | 31 | File (13), Edit (6), Search (2), Inspect (3), Git read (3), `git_write`, `git_remote`, `github`, `skill` |
| Default server (+ workspaces) | 36 | 31 core + `list_workspaces`, `switch_workspace`, `session_info`, `register_workspace`, `copy_between_workspaces` |
| `--allow-run` | 39 | 36 + `run_command`, `process`, `sysproc` |
| `--allow-download` | 37 | 36 + `download_file` |
| `--allow-run --allow-download` | 40 | All tools enabled (`tools.golden.json` locks 38 in the test harness where the stub omits `register_workspace` and `copy_between_workspaces`) |

## Consolidated domain tools

To keep LLM context overhead low, NgodingMCP consolidates 29 legacy tools into **6 action-based domain tools**:

| Domain tool | Actions | Replaces |
|---|---|---|
| `git_write` | `init`, `add`, `unstage`, `commit`, `create_branch`, `switch_branch` | 6 separate `git_*` write tools |
| `git_remote` | `list`, `add`, `set_url`, `remove`, `fetch`, `pull`, `push`, `merge` | 5 separate `git_*` remote tools |
| `github` | `create_repo`, `repo_view`, `repo_edit`, `runs`, `run_view`, `run_rerun` | 4 separate `git_github_*` tools |
| `process` | `start`, `list`, `logs`, `wait`, `stop`, `restart`, `stop_all` | 6 separate process tools |
| `sysproc` | `port_check`, `find`, `kill_pid` | 3 separate host-process tools |
| `skill` | `list`, `read`, `write`, `delete`, `import` | 5 separate skill tools |

Active tool contracts (names, descriptions, annotations, schemas) are locked in `internal/mcpserver/testdata/tools.golden.json`.

### Profiles: disabling tool modules

Three core modules can be disabled via `--disable-tools`, `NGODINGMCP_DISABLE_TOOLS`, or `disableTools` in `config.json` (comma-separated):

| Module | Tools |
|---|---|
| `inspect` | `workspace_stats`, `count_tokens` |
| `git_write` | `git_write` |
| `git_remote` | `git_remote`, `github` |

Minimal profile example: `--disable-tools inspect,git_write,git_remote` (**25** core / **30** with workspaces).

### On-demand MCP resources

Served without adding to `tools/list` token overhead:

- `ngodingmcp://agents` (`text/markdown`): workspace root `AGENTS.md`
- `ngodingmcp://skills` (`application/json`): user skill catalog from `~/.config/ngodingmcp/skills`
- `ngodingmcp://skills/{name}` (`text/markdown`): `SKILL.md` contents
- `ngodingmcp://skills/{name}/{path}` (`text/plain`): supporting files inside a skill directory

## Core tools

| Domain | Tools |
|---|---|
| File (13) | `read_file`, `outline`, `read_symbol`, `read_files`, `write_file`, `list_files`, `project_tree`, `file_info`, `mkdir_path`, `move_path`, `delete_path`, `list_history`, `undo_file` |
| Edit (6) | `replace_text`, `edit_file`, `apply_patch`, `insert_text`, `delete_lines`, `replace_lines` |
| Search (2) | `search_text`, `search_and_replace` |
| Inspect (2) | `workspace_stats`, `count_tokens` |
| Git read (3) | `git_status`, `git_diff`, `git_log` |
| Git write (1) | `git_write` |
| Git remote (2) | `git_remote`, `github` |
| Skills (1) | `skill` |
| Workspaces (5, `Options.Workspaces`) | `list_workspaces`, `switch_workspace`, `session_info`, `register_workspace`, `copy_between_workspaces` |

Key behaviors:

- **Skip heavy directories:** `search_text`, `search_and_replace`, `workspace_stats`, and `count_tokens` skip dependency/cache folders (`node_modules`, `.next`, `.venv`, `__pycache__`, etc.) unless explicitly targeted.
- **Parallel walkers & deterministic order:** bulk scans use a worker pool with global `max_results`/`max_files` budgets and lexicographical output.
- **`list_files` recursive limits:** default 300 entries (`max_entries` up to 2000), hides symlinks escaping root or pointing to sensitive files.
- **Atomic writes & `expected_hash`:** temp file + `rename`, serialized per workspace. `expected_hash` is verified under the same write lock so concurrent Web UI/upload edits fail cleanly with a hash mismatch instead of being overwritten.
- **Rollback on `search_and_replace`:** if writing any file fails, already-modified files are restored.
- **Partial reads:** `read_file`, `outline`, `read_symbol`, and `read_files` support 16-hex `hash` + `if_changed_since` to skip unchanged files.
- **`edit_file`:** atomic multi-edit with unified diff and `dry_run: true` preview.
- **Git & GitHub:** outputs capped at 256 KiB; external diff/textconv/pager/fsmonitor/hooks/GPG disabled; remote URLs restricted to public `https://` or `ssh://` hosts (no force push, fast-forward-only pull, clean-tree merge with auto-abort on conflict).

## Session handoff (`handoff`)

Registered when `Options.Handoff` is configured (default in `internal/app`). Enables cross-client pickup (for example, Gemini → Claude → Codex) without polluting the repository:

- **Actions & scopes:** `get` (`workspace:read`) returns live objective facts (git branch/status/log, recent edit history, workspace processes) merged with the saved handoff note and staleness flags; `save` and `clear` (`workspace:write`) write or clear the note for the current client slot.
- **Fields for `save`:** `summary`, `status` (`in_progress|blocked|done`), `task_ref`, `decisions`, `do_not`, `next_steps`, `blockers`, optional `workspace`.
- **Storage & safety:** atomic JSON files under `~/.config/ngodingmcp/handoffs/<hash>.json` (mode `0600`, `flock`-serialized, multi-slot with corrupt-file `.bak` fallback). Secret/path scrubbing applies before persistence, and client-authored note text is advisory data—always verify against live repo state.

## Opt-in tools

- **`--allow-run`**: registers `run_command`, `process`, and `sysproc`. See [run-and-processes.md](run-and-processes.md).
- **`--allow-download`**: registers `download_file`.

### `download_file`

For binary files (since `write_file` accepts text only):

```sh
./ngodingmcp serve --allow-download
# optional: restrict hosts and max size
./ngodingmcp serve --allow-download --download-allow-host "*.example.com" --download-max-bytes 52428800
```

Arguments: `source_url` (required, `https://`), `path` (required, workspace-relative), `overwrite` (default `false`), `sha256` (optional, 64 hex).

Guards: HTTPS only (no `user:pass@`), max 5 redirects (each hop re-checked), private/loopback/CGNAT/link-local IPs rejected at dial time, size enforced on bytes read (2-minute timeout), atomic write logged to *Changes* with `source: mcp`.
