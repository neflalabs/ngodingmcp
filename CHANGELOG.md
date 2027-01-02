# Changelog

All notable changes to NgodingMCP are documented in this file.
Format follows [Keep a Changelog](https://keepachangelog.com/en/1.1.0/) with [CalVer](https://calver.org/) (`vYYYY.MM.N`).

## [Unreleased]

### Added
- **Cloudflare Quick Tunnel (`--quick-tunnel`)**: Optional managed `cloudflared` tunnel manager with ephemeral issuer override, API endpoints, Settings card, and restart warnings.
- **Managed `cloudflared` lifecycle**: Download/delete `cloudflared 2026.12.2` with pinned SHA-256 verification and manual rate-limited latest version checks with pinned fallback.
- **Onboarding workspace management**: Auto-normalize and create `workspaceRoots` via `ResolveRoot`, flush pending input, fix `restartRequired`, and automatically remove an empty auto-created default root when another folder is chosen.
- **Structured Changelog & Release Notes**: Zero-dependency Go generator (`scripts/changelog`), `make changelog` (preserving `## [Unreleased]`), read-only CI release notes in `.github/workflows/release.yml`, and a CSP-safe DOM-only mini-renderer with external GitHub release link in **Settings → Updates**.
- **Public URL hot-reload**: Live Public URL updates without restarting, plus a `LIVE` badge for Client tokens.
- **Unified v2 backup & Web UI enhancements**: Unified v2 backup archive, mobile tree sheet, directory stats, destination picker, and redesigned stats view.
- **OAuth rotation grace window**: Added a 30s in-memory grace window for refresh token rotation.

### Security
- **OAuth resource binding**: Bound refresh tokens to their originating resource (`156c796`).
- **Reverse-proxy client IP handling**: Prioritized `CF-Connecting-IP` over `X-Forwarded-For` in `UI.clientIP` (`57c7964`).

### Fixed
- **Dialog copy fallback**: Copying Quick Tunnel URLs now works properly inside the active `<dialog>` (`Settings` modal) (`aa14bd0`).
- **Reverse-proxied `/mcp` compatibility**: Disabled MCP SDK localhost `Host` check for reverse-proxied `/mcp` traffic (`843f5e1`).
- **Updater release notes budget**: Raised `trimNotes` limit from `4096` to `32768` bytes to match the `latest.json` manifest budget so full release notes and compare links display in Web UI.
