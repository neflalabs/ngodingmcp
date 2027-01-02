# Build & Versioning

**English** · [Bahasa Indonesia](versioning.id.md)

Version format: `<CalVer>+<commit>[.dirty]`, for example:

| Version | Meaning |
|---|---|
| `v2026.11.3+4deb6fa` | release build (tag `v2026.11.3` or `VERSION=v2026.11.3`) of commit `4deb6fa` |
| `v2026.11.19-dev+4deb6fa` | development build of a commit made on 2026-11-19 (UTC) |
| `v2026.11.19-dev+4deb6fa.dirty` | same, built with uncommitted changes |
| `v0.0.0+dev` | no git information (`go run`, `go test`, source copy outside git) |

- **CalVer** is never bumped by hand. Precedence:
  1. exact git tag `v20*` on `HEAD` (read by `make build`/`make release`);
  2. `VERSION=...` passed to `make` (used by the release workflow: `make release VERSION=v2026.12.0`);
  3. otherwise: `v<commit-date>-dev`, derived in `internal/buildinfo` from the `HEAD` commit date (UTC). Because it comes from the commit date rather than the build clock, `go build -o ngodingmcp .` and `make build` produce the same version for the same untagged commit.
- **Commit** and the `.dirty` suffix come automatically from the VCS stamp embedded by `go build` inside a git checkout.
- **Build time** updates on every rebuild even when the commit stays the same. Plain `go build` uses the executable's modification time; `make build` injects it via `-ldflags`.

## Where the version appears

All from a single source (`internal/buildinfo`):

- TUI header (plus build time);
- Web UI status bar (tooltip shows build time; hidden on small mobile screens);
- `version` and `built` fields in `GET /api/info`;
- `serverInfo.version` in the MCP handshake;
- stderr startup banner for `serve`;
- `ngodingmcp version`:

```text
$ ./ngodingmcp version
ngodingmcp v2026.11.13-dev+4deb6fa.dirty
  commit:    4deb6fa (with uncommitted changes)
  committed: 2026-11-13 17:20 WIT
  built:     2026-11-13 17:45 WIT
  go:        go1.27.x linux/amd64
```

## How to build

```sh
go build -o ngodingmcp .              # dev: v<commit-date>-dev + commit automatically
make build                            # static binary, build time injected
make version                          # build and print version
```

## Releases & Changelog

The `release.yml` workflow computes release CalVer `vYYYY.MM.N`: pushes to `main` (outside `docs/`, `README.md`, `README.id.md`, and `CHANGELOG.md`) take the next patch number for that month, `v20*` tag pushes use that tag, and manual runs accept an explicit version. The workflow creates the tag, runs `make release VERSION=<version>`, and generates structured English release notes via `go run ./scripts/changelog --release --version <version> --out /tmp/release-notes.md` (written outside `dist/` with `generate_release_notes: false`).

To update `CHANGELOG.md` locally from `v20*` tags while preserving any manual notes under `## [Unreleased]`:

```sh
make changelog
```

Release notes in `latest.json` and the Web UI (**Settings → Updates**) allow up to `32768` bytes (`trimNotes`), rendered with a CSP-safe DOM-only mini-renderer and an external GitHub release link.

Locally:

```sh
make release VERSION=v2026.12.0       # cross-compile into dist/
git tag v2026.12.0 && make build      # or: tag first, make build reads HEAD tag
```

`make release` builds binaries for linux (`amd64`, `arm64`), darwin (`amd64`, `arm64`), and windows (`amd64`) into `dist/`.

All fields can be overridden at link time (e.g., outside a git checkout):

```sh
go build -ldflags "-X ngodingmcp/internal/buildinfo.version=v2026.12.0 \
  -X ngodingmcp/internal/buildinfo.commit=abc1234 \
  -X ngodingmcp/internal/buildinfo.buildTime=2026-12-01T00:00:00Z" -o ngodingmcp .
```

## Clean up

```sh
make clean
```

Removes `dist/` and `./ngodingmcp`. If `ngodingmcp.service` (`ngodingmcp install` / `-d`) runs the binary from this folder, the binary is **kept** (`kept ./ngodingmcp`) so the running service is not broken. To replace it, run `make build` (or `go build -o ngodingmcp .`) and then `ngodingmcp restart`.
