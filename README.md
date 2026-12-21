# NgodingMCP

MCP server berbasis Go yang menjadikan sebuah folder *workspace* yang bisa
dikontrol AI lewat tools, sekaligus bisa diedit manusia lewat Web UI.
Transport-nya HTTP (MCP Streamable HTTP) dengan autentikasi token.

```
AI client ──HTTP/JSON-RPC──┐
                           ├──► ngodingmcp ──► workspace/ (file di disk)
Browser (Web UI) ──────────┘
```

## Fitur

- **47 tool inti** yang selalu aktif: baca/tulis/list/pindah/hapus file
  (`project_tree`, `list_history`, `undo_file`), baca per simbol (`outline`,
  `read_symbol`, `read_files`), edit presisi (`replace_text`, `edit_file`,
  `apply_patch`), search & replace, statistik workspace, `validate_syntax`,
  `count_tokens`, git lokal & remote, serta skills (`list_skills`, `read_skill`,
  `write_skill`, `import_skill`, `delete_skill`). Di server utama ditambah 3
  tool switching workspace (`list_workspaces`, `switch_workspace`,
  `session_info`).
- **Edit atomik + diff**: `edit_file` menjalankan beberapa edit sekaligus (semua
  berhasil atau tidak ada yang ditulis) dan mengembalikan unified diff.
- **Panduan proyek & skills untuk AI**: resource `ngodingmcp://agents` menyajikan
  `AGENTS.md` root (struktur, konvensi, cara test) dan `ngodingmcp://skills`
  menyajikan katalog skill user dari `~/.config/ngodingmcp/skills` tanpa menambah
  `tools/list`; `write_file` menyarankan `replace_text`/`edit_file` saat menimpa
  file besar dengan perubahan kecil.
- **Git lokal, remote, & GitHub**: status/diff/log, init, add, unstage, commit,
  buat/pindah branch, remote, fetch, pull (fast-forward saja), push (tanpa force),
  merge (konflik di-abort otomatis), buat repo GitHub, serta pantau/rerun workflow
  GitHub Actions lewat `gh`. Tanpa rebase, reset, atau hook.
- **`run_command` + background process** (opt-in, `--allow-run`): command dari
  allowlist tanpa shell, plus dev server yang tetap hidup (`bun run dev`).
- **Download & upload**: `download_file` dari URL https (opt-in,
  `--allow-download`), upload drag-and-drop lewat Web UI.
- **Web UI**: file tree, multi-file tabs, editor dengan syntax highlight
  (`highlight.js`) dan Markdown preview default, search, modal *Changes*
  (riwayat diff), live *connection logs* stream (`/api/logs/stream`), log proses
  & tombol *clear exited processes*, tombol restart server, light/dark mode
  (tema pastel), dan workspace selector per-tab (pindah proyek tanpa restart).
- **Multi-client & isolasi workspace**: mendukung token per-client
  (`clientTokens`, dengan label yang bisa diedit) agar tiap AI client punya
  session workspace sendiri — baik lewat token statis maupun OAuth (claim `sid`).
- **TUI control panel** untuk start/stop server dan melihat aktivitas tool AI.
- **systemd user service**: `./ngodingmcp -d` agar jalan di background tanpa root.
- **Sandbox**: semua path dikunci di root workspace; file sensitif (`.env`,
  private key, `.git`) diblokir secara default.

Jumlah tool: **47** tool inti (`mcpserver.New`), **50** di server utama
(+ 3 tool workspace switching: `list_workspaces`, `switch_workspace`,
`session_info`), **60** dengan `--allow-run` (+ `run_command`, 6 tool proses,
dan 3 tool inspeksi proses/port OS: `port_check`, `process_find`,
`process_kill_pid`), **51** dengan `--allow-download` (+ `download_file`), atau
**61** kalau semua aktif (`tools.golden.json`). Modul `inspect`, `git_write`,
dan `git_remote` bisa dimatikan lewat Web UI (**⚙ Settings → Tools &
Security**), `--disable-tools`, `NGODINGMCP_DISABLE_TOOLS`, atau
`disableTools` di `config.json` (profil minimal: **29** tool inti / **32**
dengan workspace switching) supaya daftar tool yang dikirim ke model lebih hemat
token. Daftar lengkap ada di [docs/tools.md](docs/tools.md).

## Requirements

**Tingkat kesulitan deployment: Menengah (Medium)**  
Meskipun NgodingMCP dirancang untuk pengalaman *coding* kasual yang santai bersama AI, proses *setup* awalnya membutuhkan pemahaman teknis dasar. Oleh karena itu, bagi pengguna awam tahap instalasi awal mungkin terasa sedikit menantang. Untuk penggunaan penuh bersama AI client berbasis cloud, Anda perlu menyiapkan:

- **Server lokal yang terhubung ke internet** (PC, laptop, atau mini server/homelab yang menyala saat digunakan).
- **Akses HTTPS publik** agar endpoint MCP dapat dijangkau secara aman dari internet—misalnya melalui reverse proxy TLS (seperti Traefik/Caddy/Nginx), tunnel (seperti Cloudflare Tunnel), atau layanan sejenis.

**Persyaratan sistem:**

- **Go 1.26.10** atau lebih baru (lihat `go.mod`) untuk build dari source (atau unduh binary siap pakai di [GitHub Releases](https://github.com/neflalabs/ngodingmcp/releases)).
- **`git`** di `PATH` untuk tool git. **`gh`** (GitHub CLI, sudah `gh auth login`) untuk `git_github_create_repo`, tool GitHub Actions (`git_github_runs`, `git_github_run_view`, `git_github_run_rerun`), dan autentikasi HTTPS yang lebih mudah. Panduan auth, termasuk untuk mode `-d`, ada di [docs/tools.md](docs/tools.md#auth-untuk-remote).
- **Linux dengan `systemd`** untuk mode background (`-d`). Mode TUI dan `serve` tidak membutuhkan systemd.

## Quick start

Unduh binary rilis dari [GitHub Releases](https://github.com/neflalabs/ngodingmcp/releases)
(`linux-amd64`, `linux-arm64`, `apple-amd64`, `apple-arm64`, `windows-amd64.exe`
beserta `checksums.txt`), atau build sendiri dari source:

```sh
go build -o ngodingmcp .    # atau: make build (binary statis)
```

Jalankan TUI (control panel interaktif):

```sh
./ngodingmcp
```

Isi workspace root, address, dan token (kosongkan agar dibuat otomatis), lalu
tekan `Enter`. Buka `http://127.0.0.1:8080/` dan masukkan token untuk Web UI.

Atau jalankan di background sebagai systemd user service:

```sh
./ngodingmcp -d          # pasang + start, cetak alamat Web UI dan MCP
./ngodingmcp status      # nyala atau tidak, alamat, workspace
./ngodingmcp logs        # ikuti log service
./ngodingmcp restart     # setelah rebuild binary atau edit file env
./ngodingmcp stop        # stop (tetap enabled untuk login berikutnya)
```

Supaya service tetap jalan setelah logout: `loginctl enable-linger $USER` (sekali saja).

## Menyambungkan MCP client

- Endpoint: `http://127.0.0.1:8080/mcp`
- Auth: `Authorization: Bearer <token>` atau `X-API-Key: <token>` (token yang sama).

Contoh config client yang mendukung HTTP + header:

```json
{
  "mcpServers": {
    "ngodingmcp": {
      "type": "http",
      "url": "http://127.0.0.1:8080/mcp",
      "headers": { "Authorization": "Bearer rahasia-panjang" }
    }
  }
}
```

**OAuth (MCP spec)**: `/mcp` juga berfungsi sebagai OAuth 2.1 resource server sekaligus
authorization server embedded. Client MCP yang mendukung spec bisa discover (`/.well-known/oauth-protected-resource`),
registrasi (DCR), dan authorize dengan PKCE otomatis — lihat [docs/oauth.md](docs/oauth.md).
Token statis tetap diterima sebagai alternatif.

**Sesame AI** (custom MCP server): Awalnya NgodingMCP dibuat untuk menghubungkan salah satu AI dari Sesame AI agar dapat dipakai membantu *coding* di workspace lokal. Karena Sesame menyambung dari internet, NgodingMCP perlu diakses lewat HTTPS publik, misalnya di belakang reverse proxy TLS. Isi URL `https://<domain-kamu>/mcp`, lalu pilih autentikasi token (dikirim sebagai Bearer) atau API key dengan header `X-API-Key`. Alternatifnya: OAuth (lihat [docs/oauth.md](docs/oauth.md)) dengan `-public-url https://<domain-kamu>` (atau `-trusted-proxy` jika proxy dipercaya hanya untuk menurunkan scheme).

**Kompatibilitas lain (Google, Claude, & ChatGPT):** Seiring perkembangannya, NgodingMCP diperluas agar mengikuti standar MCP (Streamable HTTP & OAuth 2.1) sehingga juga kompatibel untuk dihubungkan ke ekosistem **Google**, **Claude** dari **Anthropic**, serta **ChatGPT** (memerlukan paket **ChatGPT Plus** untuk dapat terhubung ke custom MCP server).

## Konfigurasi

- Setelan TUI dan Web UI disimpan di `~/.config/ngodingmcp/config.json`
  (di luar workspace, mode `0600`), termasuk daftar workspace tersimpan.
- Signing key, daftar client OAuth, dan refresh token tersimpan di
  `~/.config/ngodingmcp/oauth.json` (mode `0600`; refresh token hanya disimpan
  sebagai hash, token mentahnya tidak pernah ditulis ke disk).
- Pemetaan session workspace per-client disimpan di
  `~/.config/ngodingmcp/sessions.json`.
- Service systemd membaca `~/.config/ngodingmcp/env` (format `KEY=value`).
- Urutan prioritas: **flag > environment > config.json**.

Tabel flag dan env lengkap: [docs/configuration.md](docs/configuration.md).

## Catatan keamanan

- Jalankan di `localhost`, atau di belakang reverse proxy TLS kalau diakses dari
  jaringan lain. Token dikirim sebagai header biasa.
- Login Web UI memakai session cookie opaque (bukan token), HttpOnly,
  `SameSite=Lax`, dan semua respons membawa CSP + header hardening; `/mcp`
  hanya menerima header kredensial (Bearer/X-API-Key).
- Tool git bisa commit, push, pull, dan merge, tapi push tidak pernah force,
  pull hanya fast-forward, merge yang konflik di-abort otomatis, dan hook serta
  program dari config repo tidak pernah jalan. **Semua** tool git menolak
  `.git/config` berbahaya. Tool remote tidak pernah meminta
  password; auth memakai ssh-agent/key, credential helper global, atau `gh`.
- File sensitif diblokir secara default. `--allow-sensitive` atau toggle
  `allowSensitive` di TUI/Web UI membuka akses AI ke `.env`, private key, dan isi
  `.git`; toggle yang tersimpan di `config.json` tetap aktif setelah restart.
- `run_command` dan background process memberi akses eksekusi sebagai user yang
  menjalankan server. Aktifkan hanya di workspace tepercaya.

Detail lengkap: [docs/security.md](docs/security.md).

## Dokumentasi

- [docs/tools.md](docs/tools.md): daftar tool dan parameter penting, git, `edit_file`, `validate_syntax`, `download_file`
- [docs/run-and-processes.md](docs/run-and-processes.md): allowlist, `run_command`, background process
- [docs/web-ui.md](docs/web-ui.md): Web UI, upload, workspace selector, endpoint REST
- [docs/tui.md](docs/tui.md): tombol TUI, toggle, log aktivitas
- [docs/service.md](docs/service.md): systemd user service, file env, linger, bentrok port
- [docs/configuration.md](docs/configuration.md): subcommand, flag, env, `config.json`
- [docs/oauth.md](docs/oauth.md): OAuth untuk `/mcp` (MCP spec), discovery, DCR, consent, `public-url`, `trusted-proxy`
- [docs/security.md](docs/security.md): sandbox, file sensitif, batasan git
- [docs/versioning.md](docs/versioning.md): format versi build dan cara build
- [docs/development.md](docs/development.md): struktur folder, batas core/appliance (`NewCore`), test, `TestToolContract`

## Credits

Built with Maya (Sesame AI) and assisted by Gemini via NgodingMCP, MCP server berbasis Go ini sendiri.
