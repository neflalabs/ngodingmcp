# Background Service (systemd user service)

**English** · [Bahasa Indonesia](service.id.md)

## Download (Linux, macOS, Windows)

Grab the latest release binary. See [README Quick Start](../README.md#quick-start)
for the macOS and Windows commands; the Linux one-liner is:

```sh
curl -fL -o ngodingmcp.tmp "https://github.com/neflalabs/ngodingmcp/releases/latest/download/ngodingmcp-linux-$(uname -m | sed -e 's/x86_64/amd64/' -e 's/aarch64/arm64/')" && chmod +x ngodingmcp.tmp && mv ngodingmcp.tmp ngodingmcp && ./ngodingmcp version
```

Run NgodingMCP as a systemd user service so it stays up without an open terminal. No `sudo`/root required. Manage it from the Web UI or CLI.

```sh
./ngodingmcp install         # aliases: -d, --daemon
./ngodingmcp install --lan   # bind 0.0.0.0 and print a 6-digit setup PIN
```

## What `install` / `-d` does

1. Writes `~/.config/systemd/user/ngodingmcp.service` with
   `ExecStart="<absolute path to binary>" serve`,
   `EnvironmentFile=-%h/.config/ngodingmcp/env`, `Restart=on-failure`,
   `WantedBy=default.target`.
2. Creates `~/.config/ngodingmcp/env` (mode `0600`) with `NGODINGMCP_TOKEN` if it
   does not exist yet.
   Environment variables in this file are strictly validated at startup: invalid
   or non-positive values fail boot with an error naming the variable.
3. Runs `systemctl --user daemon-reload` and
   `systemctl --user enable --now ngodingmcp`, waits for the port to respond, and
   prints the Web UI and MCP URLs. When `--lan` is passed, it sets
   `NGODINGMCP_ADDR=0.0.0.0:<port>` (preserving the existing port and token),
   prints up to 3 ranked LAN URLs preferring private subnets (`192.168/16`,
   `10/8`, `172.16/12`) on non-virtual interfaces over container/bridge/tunnel
   interfaces (`docker*`, `veth*`, `br-*`, `virbr*`, `podman*`, `cni*`,
   `flannel*`, `tun*`, `tap*`), and generates a 6-digit pairing PIN in
   `~/.config/ngodingmcp/onboarding_pin` (mode `0600`, 30-minute TTL) if
   onboarding has not completed yet.

Safe to re-run. If you move or rebuild the binary elsewhere, run `install` / `-d`
again from the new location to update the unit path and restart the service.

It refuses to run if the port is already used by `ngodingmcp tui` or a manual
`ngodingmcp serve`, or if the binary came from `go run`.

## Managing the service

| Command | Description |
|---|---|
| `ngodingmcp status` | Running state, Web UI + MCP URLs, workspace, binary path, linger status, and warnings |
| `ngodingmcp logs` | Service logs (`-n 50` default, `--no-follow` to print and exit) |
| `ngodingmcp restart` | Restart after rebuilding or editing the env file |
| `ngodingmcp stop` | Stop the service (stays enabled for the next login) |
| `ngodingmcp uninstall` | Stop, disable, and remove the unit (`--purge`, `--yes`/`-y`, `--dry-run`) |

## Keep running after logout (linger)

User services normally stop when you log out. To keep it running after logout
and start at boot, run once:

```sh
loginctl enable-linger $USER
```

`install` / `-d` does not run this automatically; `ngodingmcp status` reports
whether linger is on or off.

## Service settings (env file)

Settings live in `~/.config/ngodingmcp/env` (`KEY=value`, matching the CLI env
vars in [configuration.md](configuration.md)), for example
`NGODINGMCP_ADDR=0.0.0.0:8080`, `NGODINGMCP_ALLOW_RUN=true`, or
`NGODINGMCP_PUBLIC_URL=https://mcp.example.com` for OAuth. After editing, run
`ngodingmcp restart`.

Avoid setting `NGODINGMCP_ROOT` there: the workspace chosen in the Web UI is
saved in `config.json` and restored on restart; `NGODINGMCP_ROOT` overrides it
every time.

## Port conflicts

If the service is running and you launch `ngodingmcp tui` on the same address,
the TUI reports that the background service already owns the port. Use the
service or run `ngodingmcp stop` first. Conversely, `install` / `-d` refuses to
start if `tui` or a manual `serve` is already listening on that port.

## `serve`

`ngodingmcp serve` is the headless foreground mode used by systemd: no TUI,
logs go to stdout/stderr (captured by journald). If the port is already taken,
`serve` prints a clear error message.

## Auto-update (Web UI)

Open **Settings → Updates** (or click the version badge in the status bar) to
check for newer CalVer binaries of `neflalabs/ngodingmcp`. Discovery uses the
signed release manifest at
`https://github.com/neflalabs/ngodingmcp/releases/latest/download/latest.json`
and `latest.json.sig`, falls back to the GitHub releases Atom feed, and uses the
GitHub REST API only as a last resort. State, ETag, and rate-limit reset times
are cached in `~/.config/ngodingmcp/updater.json` so restarts keep the last
known update and honor `Retry-After` / `X-RateLimit-Reset`.

When an update is applied:

1. The new binary is downloaded to a temporary file in the same directory as the
   running executable (preventing cross-device `EXDEV` rename errors).
2. `checksums.txt` and `latest.json` are verified with the embedded Ed25519
   public key (`ngodingmcp/internal/updater.ReleasePublicKeyBase64`) and the
   binary's SHA-256 digest and `<tmp> version` output are checked before
   replacement.
3. The previous binary is kept as `<executable>.prev` (hardlink) and swapped via
   atomic `os.Rename`.
4. When running inside `ngodingmcp.service`, the service restarts via the
   existing detached `systemctl --user --no-block restart` hook and the Web UI
   polls `/api/info` until the new version responds.

Local dev and `.dirty` builds disable auto-update by default so uncommitted
changes are not overwritten. The release workflow requires the
`NGODINGMCP_RELEASE_ED25519_PRIVATE_KEY` secret and publishes
`checksums.txt.sig`, `latest.json`, and `latest.json.sig`; a missing secret
fails the release instead of publishing an unsigned release.
