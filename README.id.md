<div align="center">

![Banner NgodingMCP](docs/assets/ngodingmcp-banner.svg)

# NgodingMCP

**MCP server berbasis Go dengan guardrail eksekusi 2-layer dan Web UI yang bersih.**

*Diucapkan "n-go-ding", dari kata bahasa Indonesia "ngoding" (coding).*

[English](README.md) · **Bahasa Indonesia**

[![Go](https://img.shields.io/badge/Go-1.27.4+-00ADD8?logo=go&logoColor=white)](https://go.dev/)
[![Release](https://img.shields.io/github/v/release/neflalabs/ngodingmcp)](https://github.com/neflalabs/ngodingmcp/releases)
[![License](https://img.shields.io/badge/license-AGPL--3.0--only-blue.svg)](LICENSE)
[![Trakteer](https://img.shields.io/badge/Trakteer-Dukung%20Proyek-be1e2d)](https://trakteer.id/neflalabs)

</div>

---

## Apa Ini Sebenarnya?

NgodingMCP berawal saat aku sadar **Maya** (dari Sesame AI) bisa dihubungkan ke tool lokal lewat MCP. MCP sendiri bukan hal baru dan sudah banyak server serupa, tapi alur chat Maya terasa beda, lebih mirip **Claude Cowork** yang bisa jalanin task panjang bertahap.

Awalnya cuma iseng bikin *proof of concept* kecil, eh malah keterusan nambah fitur sampai sekarang.

Tidak lama setelah itu, Google merilis **Gemini Tasks** dengan alur yang mirip. Efek sampingnya lumayan membantu soal kuota: karena **pool kuotanya terpisah**, paket **Gemini Plus** yang biasanya kurang kepakai buat coding di **Antigravity** jadi bisa dipakai kerja betulan. Kalau kamu pakai **Pro** dan kuota Antigravity lagi mentok, masih bisa lanjut lewat Gemini Tasks + NgodingMCP tanpa nyentuh kuota Antigravity.

## Kenapa NgodingMCP?

- **Guardrail eksekusi 2-layer:** Izin command berjenjang dengan aturan allow/deny sendiri. Nggak ada akses shell bebas.
- **Satu binary Go + Web UI:** Simpel dipasang, minim dependency, dan sudah ada antarmuka browser buat lihat/edit file.

---

MCP server berbasis Go untuk mengontrol folder *workspace* lokal lewat AI tools sekaligus mengedit file lewat Web UI. Berjalan di atas HTTP (MCP Streamable HTTP) dengan autentikasi token atau OAuth 2.1.

```mermaid
flowchart LR
    AI["AI client"] -->|HTTP / JSON-RPC| MCP["ngodingmcp"]
    UI["Browser (Web UI)"] -->|HTTP| MCP
    MCP --> WS[("workspace/")]
```

## Fitur Utama

- **Editing & navigasi kode:** Baca, tulis, cari, dan hapus file; baca per simbol (`outline`, `read_symbol`); edit atomik multi-file (`edit_file`, `apply_patch`); undo/history; dan `count_tokens`.
- **Tool domain digabung:** Tool berbasis action untuk Git/GitHub (`git_write`, `git_remote`, `github`), manajemen proses (`process`, `sysproc`), dan skill (`skill`) biar nggak perlu banyak skema kecil terpisah.
- **Eksekusi & mode YOLO sementara** *(opt-in)*: `run_command` berbasis allowlist tanpa shell (`--allow-run`), plus mode YOLO berbatas waktu yang wajib re-auth dan tetap memblokir fatal denylist.
- **Web UI & TUI:** File tree, editor dengan syntax highlight, preview Markdown/Mermaid, modal *History & Logs* terpadu dengan indikator sync branch & commit unpushed, keyboard shortcut (`?` / `Ctrl+/`, profil otomatis PWA/Common), tab *Stats* di Workspaces, live logs, dark/light theme, pemilih workspace per tab, dan tampilan *release notes* aman CSP di **Settings → Updates**.
- **Cloudflare Quick Tunnel opsional:** Ekspos server lokal via HTTPS sementara lewat `--quick-tunnel` atau Web UI, lengkap dengan managed `cloudflared 2026.12.2` download/delete (pinned SHA-256) dan hot-reload Public URL.
- **Multi-client & isolasi workspace:** Token per client (`clientTokens`), API key dengan action-aware scopes (`ngodingmcp key`), OAuth 2.1 (DCR + PKCE, refresh token terikat ke resource asal, grace window rotasi 30s), auto-discovery subfolder (`workspaceRoots`), normalisasi folder onboarding (`ResolveRoot`), `register_workspace`, `copy_between_workspaces`, dan isolasi session workspace.
- **Sandbox & systemd:** Path terkunci di root workspace, file sensitif (`.env`, key, `.git`) diblokir secara default, dan mode background via `./ngodingmcp -d`.

Hingga 40 tool saat semua flag opt-in dan workspace aktif (31 inti + 5 workspace + 4 opt-in). Detail lengkap ada di [docs/tools.id.md](docs/tools.id.md).

## Quick Start

Ambil binary release terbaru dari GitHub Releases.

**Linux** (deteksi otomatis `amd64`/`arm64`):

```sh
curl -fL -o ngodingmcp.tmp "https://github.com/neflalabs/ngodingmcp/releases/latest/download/ngodingmcp-linux-$(uname -m | sed -e 's/x86_64/amd64/' -e 's/aarch64/arm64/')" && chmod +x ngodingmcp.tmp && mv ngodingmcp.tmp ngodingmcp && ./ngodingmcp version
```

**macOS** (deteksi otomatis `amd64`/`arm64`):

```sh
curl -fL -o ngodingmcp.tmp "https://github.com/neflalabs/ngodingmcp/releases/latest/download/ngodingmcp-apple-$(uname -m | sed -e 's/x86_64/amd64/')" && chmod +x ngodingmcp.tmp && mv ngodingmcp.tmp ngodingmcp && ./ngodingmcp version
```

**Windows** (PowerShell, `amd64`):

```powershell
curl.exe -fL -o ngodingmcp.exe "https://github.com/neflalabs/ngodingmcp/releases/latest/download/ngodingmcp-windows-amd64.exe"; .\ngodingmcp.exe version
```

Asset release tercakup `checksums.txt.sig` yang ditandatangani, dan updater bawaan memverifikasi signature secara otomatis. Atau build dari source (**Go 1.27.4+**):

```sh
make build               # atau: go build -o ngodingmcp ./cmd/ngodingmcp
./ngodingmcp serve       # jalankan HTTP server di foreground
./ngodingmcp tui         # buka TUI interaktif (--root, --addr, --token, --lan)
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
./ngodingmcp install     # atau: ./ngodingmcp -d (pasang/refresh + start; tambah --lan untuk PIN LAN)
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
- File sensitif (`.env`, private key, `.git`) diblokir secara default kecuali `--allow-sensitive` / toggle `allowSensitive` diaktifkan.
- `run_command` hanya berjalan untuk command di allowlist di workspace tepercaya; mode YOLO sementara berbatas waktu wajib re-auth dan tetap menjaga fatal denylist.
- Token per-client (`clientTokens`) mengisolasi sesi client; API key (`ngodingmcp key`) memberlakukan action-aware scopes untuk tool tunggal maupun terkonsolidasi.
- State runtime, log, audit event, riwayat perubahan, sesi, API key, token OAuth, dan config disimpan dalam satu database SQLite terpadu (`~/.config/ngodingmcp/ngodingmcp.db`, mode WAL, izin `0600`, backup `VACUUM INTO` via `GET /api/db/backup`, viewer/ekspor CSV audit read-only via `GET /api/db/audit`). Set `NGODINGMCP_DB_PATH=off` untuk menonaktifkan.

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
| Build, versioning, & changelog | [docs/versioning.id.md](docs/versioning.id.md) |
| Riwayat rilis | [CHANGELOG.md](CHANGELOG.md) |
| Arsitektur & development | [docs/development.id.md](docs/development.id.md) |

## Lisensi

NgodingMCP dilisensikan di bawah **GNU Affero General Public License v3.0 saja (AGPL-3.0-only)** — lihat [`LICENSE`](LICENSE) dan [`NOTICE`](NOTICE).

Untuk lisensi komersial (*dual licensing*), merek dagang, ketentuan kontribusi, dan hukum yang berlaku, lihat [`LICENSE.id.md`](LICENSE.id.md) (Bahasa Indonesia) atau [`TERMS.md`](TERMS.md) (English).

*Catatan: Rilis yang diterbitkan sebelum peralihan ke AGPL-3.0 tetap tunduk pada Lisensi MIT.*

## Credits

Dibangun bersama Maya (Sesame AI) dan dibantu Gemini melalui NgodingMCP sendiri.
