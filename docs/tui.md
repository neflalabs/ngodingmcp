# TUI control panel

**English** · [Bahasa Indonesia](tui.id.md)

Interactive terminal control panel so you do not have to memorize flags:

```sh
go build -o ngodingmcp .
./ngodingmcp tui             # optional presets: --root, --addr, --token, --lan
```

Passing `--lan` binds the default listen address to `0.0.0.0:<port>` (preserving
the configured port when `--addr` is empty). When starting on a wildcard address
(`0.0.0.0`, `::`, or empty host) before first-run onboarding completes, the TUI
generates a 6-digit pairing PIN (`~/.config/ngodingmcp/onboarding_pin`, valid
for 30 minutes) and prints it in the status line and activity log so another
device on the LAN can complete `/onboarding`.

Running `./ngodingmcp` with no arguments prints CLI usage help.

## Keybindings

| Key | Action |
|---|---|
| `Tab` / `Shift+Tab` | Move between fields |
| `Space` | Flip the focused toggle (`run_command` + processes, sensitive files, download) |
| `Enter` | Start / stop server |
| `Ctrl+R` | Restart |
| `Ctrl+O` | Open Web UI in browser |
| `Ctrl+X` | Stop all background processes |
| `Ctrl+T` | Show / hide token |
| `Ctrl+L` | Clear logs |
| `Ctrl+Q` | Quit (stops server) |

## Fields and toggles

- Set *Workspace root*, *Listen address*, and *Auth token* (leave token empty to
  auto-generate).
- **Enable run_command & processes**: uses the allowlist and tier rules in
  [run-and-processes.md](run-and-processes.md).
- **Enable download_file**: same as `--allow-download`.
- **Allow sensitive files** (off by default): same as `--allow-sensitive`. When
  enabled, the TUI shows a red warning because AI clients can read/write `.env`,
  private keys, and `.git` internals.

Settings are saved in `~/.config/ngodingmcp/config.json` and reused on the next
run, including `ngodingmcp serve` without flags. See
[configuration.md](configuration.md).

## Summary and activity log

While running, the TUI displays a compact summary line (active tool count,
`run` state, and `sensitive guard` state) along with the build version and
timestamp in the header.

Each AI tool call appears as a single compact line in the log:

```text
09:41:02 ▸ edit_file internal/app/app.go ✓ 4ms
09:41:05 ▸ run_command go test ./... ✗ exit 1 3.2s
```

Only the tool name, primary target, status, and duration are logged. File
contents, edit text, env vars, tokens, and error messages are never logged.

## Background service conflict

If the systemd service is already running on the same address, the TUI reports
that the background service owns the port and prints its Web UI URL. See
[service.md](service.md).
