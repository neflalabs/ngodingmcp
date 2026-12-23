<div align="center">

# NgodingMCP

**MCP server berbasis Go yang hemat token, dengan guardrail eksekusi 2-layer dan Web UI yang bersih.**

*Diucapkan "n-go-ding" — dari kata bahasa Indonesia "ngoding" (coding).*

[English](README.md) · **Bahasa Indonesia**

[![Go](https://img.shields.io/badge/Go-1.26.10+-00ADD8?logo=go&logoColor=white)](https://go.dev/)
[![Release](https://img.shields.io/github/v/release/neflalabs/ngodingmcp)](https://github.com/neflalabs/ngodingmcp/releases)
[![License](https://img.shields.io/badge/license-MIT-blue.svg)](LICENSE)

</div>

---

## Kenapa NgodingMCP?

- **Hemat Token dari Desainnya:** Skema tool ringkas dan output yang dipangkas agar context window LLM tetap fokus dan irit.
- **Guardrail Eksekusi 2-Layer:** Izin command berjenjang dengan aturan allow/deny kustom — tanpa akses shell bebas.
- **Satu Binary Go + Web UI:** Performa ringan tanpa bloat, dipadukan antarmuka manajemen yang bersih dan minimalis.

---

MCP server berbasis Go untuk mengontrol folder *workspace* lokal lewat AI tools sekaligus mengedit file lewat Web UI. Berjalan di atas HTTP (MCP Streamable HTTP) dengan autentikasi token atau OAuth 2.1.

```mermaid
flowchart LR
    AI["AI client"] -->|HTTP / JSON-RPC| MCP["ngodingmcp"]
    UI["Browser (Web UI)"] -->|HTTP| MCP
    MCP --> WS[("workspace/")]
```

## Fitur Utama

- **Editing & navigasi kode** — Baca/tulis/cari/hapus file, baca per simbol (`outline`, `read_symbol`), edit atomik multi-file (`edit_file`, `apply_patch`), undo/history, `validate_syntax`, dan `count_tokens`.
- **Git & GitHub** — Status/diff/log, commit, branch, fetch/pull (fast-forward), push (tanpa force), merge, buat repo, dan pantau/rerun GitHub Actions (`gh`).
- **Eksekusi & proses** *(opt-in)* — `run_command` berbasis allowlist tanpa shell (`--allow-run`) plus background process manager.
- **Web UI & TUI** — File tree, editor + syntax highlight, preview Markdown, modal *Changes*, *Stats*, live logs, dark/light theme, dan workspace selector per-tab.
- **Multi-client & isolasi** — Token per-client (`clientTokens`), OAuth 2.1 (DCR + PKCE), auto-discovery subfolder (`workspaceRoots`), dan isolasi session workspace.
- **Sandbox & systemd** — Path terkunci di root workspace, file sensitif (`.env`, key, `.git`) diblokir default, dan mode background `./ngodingmcp -d`.

Detail jumlah & daftar lengkap tool ada di [docs/tools.md](docs/tools.md).

## Quick Start

Unduh binary dari [GitHub Releases](https://github.com/neflalabs/ngodingmcp/releases) atau build dari source (**Go 1.26.10+**):

```sh
make build               # atau: go build -o ngodingmcp .
./ngodingmcp             # jalankan TUI interaktif
```

Atau jalankan sebagai systemd user service (Linux):

```sh
./ngodingmcp -d          # pasang + start
./ngodingmcp status      # cek status
./ngodingmcp logs        # ikuti log
./ngodingmcp restart     # restart setelah rebuild/edit env
./ngodingmcp stop        # hentikan service
```

Buka Web UI di `http://127.0.0.1:8080/`. Untuk tetap hidup setelah logout: `loginctl enable-linger $USER`.

## Sambungkan AI Client

- **Endpoint:** `http://127.0.0.1:8080/mcp` (atau `https://<domain>/mcp` lewat reverse proxy TLS / tunnel)
- **Auth:** `Authorization: Bearer <token>`, `X-API-Key: <token>`, atau **OAuth 2.1** otomatis ([docs/oauth.md](docs/oauth.md))

```json
{
  "mcpServers": {
    "ngodingmcp": {
      "type": "http",
      "url": "http://127.0.0.1:8080/mcp",
      "headers": { "Authorization": "Bearer <token>" }
    }
  }
}
```

Kompatibel dengan **Sesame AI**, **Google**, **Claude (Anthropic)**, dan **ChatGPT** (Plus).

## Keamanan Singkat

- Jalankan di `localhost` atau di belakang HTTPS publik; login Web UI memakai cookie opaque `HttpOnly` + `SameSite=Lax`.
- File sensitif (`.env`, private key, `.git`) diblokir secara default — hanya terbuka jika `--allow-sensitive` / toggle `allowSensitive` diaktifkan.
- `run_command` hanya berjalan untuk command di allowlist dan aktif hanya di workspace tepercaya.

## Dokumentasi

| Topik | Dokumen |
| :--- | :--- |
| Daftar & parameter tool | [docs/tools.md](docs/tools.md) |
| Allowlist, `run_command`, & proses | [docs/run-and-processes.md](docs/run-and-processes.md) |
| Web UI, upload, & REST API | [docs/web-ui.md](docs/web-ui.md) |
| TUI control panel | [docs/tui.md](docs/tui.md) |
| systemd user service | [docs/service.md](docs/service.md) |
| Flag, env, & `config.json` | [docs/configuration.md](docs/configuration.md) |
| OAuth 2.1 untuk `/mcp` | [docs/oauth.md](docs/oauth.md) |
| Sandbox & keamanan | [docs/security.md](docs/security.md) |
| Build & versioning | [docs/versioning.md](docs/versioning.md) |
| Arsitektur & development | [docs/development.md](docs/development.md) |

## Credits

Built with Maya (Sesame AI) and assisted by Gemini via NgodingMCP, MCP server berbasis Go ini sendiri.
