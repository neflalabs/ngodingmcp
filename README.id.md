<div align="center">

# NgodingMCP

**MCP server berbasis Go yang hemat token, dengan guardrail eksekusi 2-layer dan Web UI yang bersih.**

*Diucapkan "n-go-ding" — dari kata bahasa Indonesia "ngoding" (coding).*

[English](README.md) · **Bahasa Indonesia**

[![Go](https://img.shields.io/badge/Go-1.26.10+-00ADD8?logo=go&logoColor=white)](https://go.dev/)
[![Release](https://img.shields.io/github/v/release/neflalabs/ngodingmcp)](https://github.com/neflalabs/ngodingmcp/releases)
[![License](https://img.shields.io/badge/license-MIT-blue.svg)](LICENSE)
[![Trakteer](https://img.shields.io/badge/Trakteer-Dukung%20Proyek-be1e2d)](https://trakteer.id/neflalabs)

</div>

---

## Apa Ini Sebenarnya?

NgodingMCP berawal dari rasa penasaran saat menemukan bahwa **Maya** (AI dari Sesame AI) bisa terhubung ke tool lokal lewat MCP. Koneksi MCP memang bukan hal baru dan sudah banyak yang bikin sebelumnya, tapi cara kerja Maya di dalam chat terasa beda — mirip **Claude Cowork**, bisa menjalankan task panjang secara otonom.

Singkat cerita, aku iseng bikin *proof of concept* sederhana… lalu keterusan masuk *rabbit hole* sampai jadi proyek ini.

Tak lama setelah itu, Google merilis **Gemini Tasks** dengan alur kerja yang serupa. Yang menarik justru efek sampingnya soal kuota: paket **Gemini Plus** yang biasanya kurang kepakai untuk coding di **Antigravity** malah jadi berguna banget, karena pool kuotanya terpisah. Bahkan buat pengguna **Pro**, saat kuota Antigravity sedang limit, kamu tetap bisa lanjut ngoding lewat Gemini Tasks + NgodingMCP tanpa memakan kuota Antigravity.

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

- **Editing & navigasi kode** — Baca/tulis/cari/hapus file, baca per simbol (`outline`, `read_symbol`), edit atomik multi-file (`edit_file`, `apply_patch`), undo/history, dan `count_tokens`.
- **Tool domain terkonsolidasi** — Tool berbasis action untuk Git/GitHub (`git_write`, `git_remote`, `github`), manajemen proses (`process`, `sysproc`), dan skill (`skill`) agar schema tetap hemat token.
- **Eksekusi & mode YOLO sementara** *(opt-in)* — `run_command` berbasis allowlist tanpa shell (`--allow-run`), plus mode YOLO sementara berbatas waktu dengan re-auth dan fatal denylist.
- **Web UI & TUI** — File tree, editor + syntax highlight, preview Markdown/Mermaid, modal *Changes*, *Stats*, live logs, dark/light theme, dan workspace selector per-tab.
- **Multi-client & isolasi workspace** — Token per-client (`clientTokens`), API key dengan action-aware scopes (`ngodingmcp key`), OAuth 2.1 (DCR + PKCE), auto-discovery subfolder (`workspaceRoots`), `register_workspace`, `copy_between_workspaces`, dan isolasi session workspace.
- **Sandbox & systemd** — Path terkunci di root workspace, file sensitif (`.env`, key, `.git`) diblokir default, dan mode background `./ngodingmcp -d`.

Hingga 40 tool saat semua flag opt-in dan workspace aktif (31 inti + 5 workspace + 4 opt-in). Detail lengkap ada di [docs/tools.id.md](docs/tools.id.md).

## Quick Start

Unduh binary dari [GitHub Releases](https://github.com/neflalabs/ngodingmcp/releases) atau build dari source (**Go 1.26.10+**):

```sh
make build               # atau: go build -o ngodingmcp .
./ngodingmcp serve       # jalankan HTTP server di foreground
./ngodingmcp tui         # buka TUI interaktif (--root, --addr, --token)
./ngodingmcp version     # tampilkan versi, commit, dan waktu build
```

Kelola API key (`workspace:read`, `workspace:write`, `workspace:run`, `workspace:admin`):

```sh
./ngodingmcp key create --name my-client --scopes workspace:read,workspace:write
./ngodingmcp key list
./ngodingmcp key revoke <id-or-prefix>
```

Atau jalankan sebagai systemd user service (Linux, tanpa root):

```sh
./ngodingmcp install     # atau: ./ngodingmcp -d (pasang/refresh + start)
./ngodingmcp status      # cek status dan URL
./ngodingmcp logs        # ikuti log (-n 50, --no-follow)
./ngodingmcp restart     # restart setelah rebuild/edit env
./ngodingmcp stop        # hentikan service (tetap enabled saat login berikutnya)
./ngodingmcp uninstall   # hapus unit (--purge, --yes/-y, --dry-run)
```

Buka Web UI di `http://127.0.0.1:8080/`. Untuk tetap hidup setelah logout: `loginctl enable-linger $USER`.

## Sambungkan AI Client

- **Endpoint:** `http://127.0.0.1:8080/mcp` (atau `https://<domain>/mcp` lewat reverse proxy TLS / tunnel)
- **Auth:** `Authorization: Bearer <token>`, `X-API-Key: <token>`, atau **OAuth 2.1** otomatis ([docs/oauth.id.md](docs/oauth.id.md))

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
- `run_command` hanya berjalan untuk command di allowlist di workspace tepercaya; mode YOLO sementara berbatas waktu wajib re-auth dan tetap menjaga fatal denylist.
- Token per-client (`clientTokens`) mengisolasi sesi client; API key (`ngodingmcp key`) memberlakukan action-aware scopes untuk tool tunggal maupun terkonsolidasi.

## Dokumentasi

| Topik | Dokumen |
| :--- | :--- |
| Daftar & parameter tool | [docs/tools.id.md](docs/tools.id.md) |
| Allowlist, `run_command`, & proses | [docs/run-and-processes.id.md](docs/run-and-processes.id.md) |
| Web UI, upload, & REST API | [docs/web-ui.id.md](docs/web-ui.id.md) |
| TUI control panel | [docs/tui.id.md](docs/tui.id.md) |
| systemd user service | [docs/service.id.md](docs/service.id.md) |
| Flag, env, & `config.json` | [docs/configuration.id.md](docs/configuration.id.md) |
| OAuth 2.1 untuk `/mcp` | [docs/oauth.id.md](docs/oauth.id.md) |
| Sandbox & keamanan | [docs/security.id.md](docs/security.id.md) |
| Build & versioning | [docs/versioning.id.md](docs/versioning.id.md) |
| Arsitektur & development | [docs/development.id.md](docs/development.id.md) |

## Credits

Dibangun bersama Maya (Sesame AI) dan dibantu Gemini melalui NgodingMCP sendiri.
