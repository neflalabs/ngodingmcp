# Konfigurasi

[English](configuration.md) · **Bahasa Indonesia**

## Subcommand

| Command | Fungsi |
|---|---|
| `ngodingmcp` | Cetak bantuan penggunaan CLI |
| `ngodingmcp serve [flags]` | Start server HTTP di foreground tanpa TUI (yang dijalankan systemd) |
| `ngodingmcp tui [flags]` | Buka control panel interaktif (`--root`, `--addr`, `--token` sebagai preset) |
| `ngodingmcp install` / `-d` | Pasang/perbarui systemd user service lalu start (alias `--daemon`) |
| `ngodingmcp status` / `logs` / `restart` / `stop` / `uninstall` | Kelola service, lihat [service.id.md](service.id.md) |
| `ngodingmcp key <create\|list\|revoke>` | Kelola API key (disimpan di SQLite `ngodingmcp.db`) |
| `ngodingmcp version` | Cetak versi, commit, dan waktu build (juga `-v`, `-version`, `--version`) |
| `ngodingmcp help` | Tampilkan bantuan (juga `-h`, `--help`) |

Flag lama tetap kompatibel: `ngodingmcp --addr ... --root ...` masih menjalankan server. Subcommand yang tidak dikenal ditolak dengan pesan error.

Contoh:

```sh
./ngodingmcp serve \
  --addr 127.0.0.1:8080 \
  --root /path/ke/workspace \
  --token rahasia-panjang
```

- Kalau `--token` kosong, server membuat token acak dan mencetaknya ke stderr.
- `--root` dibuat otomatis kalau belum ada.

## Precedence

`serve` membaca `config.json` lebih dulu, environment menimpa config, dan flag menimpa keduanya: **flag > environment > config.json**.

Environment yang bernilai invalid (durasi/integer/boolean tak bisa di-parse, atau nilai tidak positif) **menggagalkan startup dengan pesan yang menyebut nama variabelnya**, bukan diam-diam memakai default. Contoh: `NGODINGMCP_OAUTH=yes` menolak jalan dengan error `NGODINGMCP_OAUTH: invalid boolean "yes" ...`, bukan mematikan OAuth diam-diam.

## Flag dan environment

| Flag | Env | Default |
|---|---|---|
| `--addr` | `NGODINGMCP_ADDR` | `127.0.0.1:8080` |
| `--root` | `NGODINGMCP_ROOT` | `~/ngodingmcp-workspace` |
| `--token` | `NGODINGMCP_TOKEN` | dibuat acak |
| `--max-file-bytes` | – | `2097152` (2 MiB) |
| `--allow-run` | `NGODINGMCP_ALLOW_RUN` | `false` |
| `--run-tier` | `NGODINGMCP_RUN_TIER` | `ops` (`read`, `build`, `ops`) |
| `--run-allow` | `NGODINGMCP_RUN_ALLOWLIST` | kosong (pakai predefined) |
| `--run-allow-exact` | `NGODINGMCP_RUN_ALLOWLIST_EXACT` | kosong (pakai predefined) |
| `--run-timeout` | `NGODINGMCP_RUN_TIMEOUT` | `1m` |
| `--allow-sensitive` | `NGODINGMCP_ALLOW_SENSITIVE` | `false` (file sensitif diblokir) |
| `--allow-download` | `NGODINGMCP_ALLOW_DOWNLOAD` | `false` |
| `--download-allow-host` | `NGODINGMCP_DOWNLOAD_ALLOW_HOSTS` | kosong (semua host publik) |
| `--download-max-bytes` | `NGODINGMCP_DOWNLOAD_MAX_BYTES` | `20971520` (20 MiB) |
| `--upload-max-bytes` | `NGODINGMCP_UPLOAD_MAX_BYTES` | `20971520` (20 MiB per file) |
| `--public-url` | `NGODINGMCP_PUBLIC_URL` | kosong (issuer diturunkan dari header `Host`) |
| `--quick-tunnel` | – | `false` (Cloudflare Quick Tunnel sementara di foreground via `cloudflared`) |
| `--trusted-proxy` | `NGODINGMCP_TRUSTED_PROXIES` | `loopback` (peer yang `X-Forwarded-Proto`-nya dipercaya) |
| `--oauth` | `NGODINGMCP_OAUTH` | `true` (OAuth aktif; `--oauth=false` mematikan) |
| `--disable-tools` | `NGODINGMCP_DISABLE_TOOLS` | kosong (semua modul tool inti aktif) |
| `--auth-mode` | `NGODINGMCP_AUTH_MODE` | `mixed` (`mixed`, `token`, `apikey`, `oauth`) |
| – | `NGODINGMCP_DB_PATH` | `~/.config/ngodingmcp/ngodingmcp.db` (`off` untuk mematikan) |
| `--ui-read-only` | – | `false` (batasi Web UI ke `workspace:read`) |
| `--audit-file` | `NGODINGMCP_AUDIT_FILE` | JSONL audit default (`off` untuk mematikan) |

Penjelasan run/allowlist: [run-and-processes.id.md](run-and-processes.id.md). Penjelasan OAuth: [oauth.id.md](oauth.id.md). Penjelasan download: [tools.id.md](tools.id.md#download_file). Modul yang bisa dimatikan: [tools.id.md](tools.id.md#profil-mematikan-modul-tool).

## Cloudflare Quick Tunnel (sementara)

Untuk pengujian HTTPS sementara tanpa menyiapkan domain, NgodingMCP dapat mengekspos server lokal memakai binary `cloudflared` sistem yang terdeteksi di `PATH` atau `~/.local/bin`:

- **CLI**: jalankan `ngodingmcp serve --quick-tunnel` (hanya foreground; tidak pernah disimpan ke unit systemd).
- **Web UI**: buka **⚙ Settings → Network & OAuth** lalu gunakan card **Cloudflare Quick Tunnel** (mewajibkan `ui_session` aktif, same-origin, scope admin, dan onboarding selesai).
- **URL sementara**: URL `trycloudflare.com` tidak pernah menimpa `publicUrl` di `config.json`; issuer OAuth hanya di-override di memori saat header `Host` cocok persis dengan host tunnel aktif.
- **Restart**: Quick Tunnel berhenti saat server berhenti atau restart dan tidak di-restart otomatis. Jalankan tunnel baru setelah restart lalu sambungkan ulang klien MCP ke URL baru.
- **Instalasi (managed atau manual)**: download/hapus `cloudflared` terkelola (`2026.12.2`, terverifikasi pinned SHA-256) langsung dari card **Cloudflare Quick Tunnel** di Web UI, atau jalankan cek versi terbaru manual (rate-limited, dengan fallback versi pinned). Kamu juga bisa memasang binary `cloudflared` sistem di `PATH` atau `~/.local/bin` secara manual (misalnya di Linux arm64: `https://github.com/cloudflare/cloudflared/releases/latest/download/cloudflared-linux-arm64.deb`).

## Penyimpanan SQLite terpadu (`ngodingmcp.db`)

Secara default, config, workspace, `clientTokens`, API key, sesi Web UI, hash refresh/consumed token OAuth, log, audit event, dan riwayat perubahan disimpan di satu database SQLite `~/.config/ngodingmcp/ngodingmcp.db` (mode WAL, izin file `0600`, di luar semua workspace).

- Ubah lokasi dengan `NGODINGMCP_DB_PATH`, atau set `NGODINGMCP_DB_PATH=off` untuk mematikan SQLite dan kembali ke file JSON lama.
- `LoadForRead` bersifat fail-closed saat backend SQLite aktif dan mengalami error, tidak pernah fallback ke `config.json` lama yang basi.
- Pembaruan config memakai CAS optimistik (`settings.version`) dalam satu transaksi SQLite; `BackupTo` menulis atomik via `VACUUM INTO` ke file temp sebelum rename.
- Export/import bundle (`ngodingmcp export` / `import`) menghormati `NGODINGMCP_DB_PATH`, mengekspor token OAuth yang hanya ada di SQLite walau `oauth.json` tidak ada, serta menerapkan file staged sebelum commit SQLite dengan rollback jika gagal.

## `config.json` (legacy / bootstrap)

Lokasi: `~/.config/ngodingmcp/config.json` (mode `0600`, folder `0700`, **di luar workspace** agar agent tidak bisa mengubahnya).

- Menyimpan setting TUI/Web UI (`root`, `addr`, `token`, `allowSensitive`, `allowDownload`, `disableTools`, `publicUrl`, `trustedProxies`, `oauth`, `workspaces`, `workspaceRoots`, `clientTokens`) serta kebijakan eksekusi di bawah objek `run`: `{"run": {"enabled": true, "tier": "ops", "customAllow": [...], "customDeny": [...]}}`.
- Workspace terakhir yang dibuka di Web UI menjadi root default di start berikutnya.
- `publicUrl`: URL publik absolut untuk issuer OAuth (misal `https://mcp.example.com`). `oauth`: `false` mematikan embedded authorization server (mode static token saja). `trustedProxies`: array string peer yang `X-Forwarded-Proto`-nya dipercaya (`loopback`, `private`, `none`, atau CIDR/IP). Jika kosong, `oauth` default `true` dan `trustedProxies` default `loopback`.
- Semua setting persistent ini juga bisa di-edit dari Web UI (**⚙ Settings**): `addr` (`host:port`), `token` (kosong = generate acak saat start), `run.enabled`, `run.tier` (`read`/`build`/`ops`), `run.customAllow`, `run.customDeny`, `allowSensitive` (berlaku langsung tanpa restart), `allowDownload`, `disableTools`, `publicUrl`, `trustedProxies` (berlaku langsung untuk throttle auth dan derivasi issuer OAuth), `oauth`, dan daftar `clientTokens`.
- `GET /api/settings` memasking token sebagai `"••••••••"`; tombol mata di Web UI mengambil nilai asli secara on-demand lewat `POST /api/settings/reveal-token` (`Cache-Control: no-store`).
- Validasi server menolak `addr` tidak valid (`host:port`, port 1–65535) dan token yang memuat `;`, `,`, `"`, `\`, karakter kontrol, atau lebih pendek dari 32 karakter (token kustom baru; kosong tetap berarti generate acak). Token lama yang sudah tersimpan tetap diterima kalau tidak diubah (grandfather).
- `clientTokens`: array `{"label": "...", "token": "..."}` untuk token per-client. Diterima di `/mcp` (`Authorization: Bearer` / `X-API-Key`) dan di form consent OAuth, **tidak** untuk login Web UI atau `/api/*`. Setiap token dipetakan ke session ID stabil dari hash token (`tok-<hex>`), sehingga workspace tiap client terisolasi. Sebelum client memanggil `switch_workspace`, fallback-nya mengikuti workspace aktif Web UI secara dinamis. Label token tampil di **Active Sessions** dan `session_info` (token mentah tidak pernah dikirim balik). Perubahan berlaku pada request `/mcp` dan `/oauth/authorize` berikutnya tanpa restart; token yang dicabut langsung ditolak, termasuk OAuth JWT yang terikat ke token tersebut.
- **Catatan soal scope:** `clientTokens` hanya berisi `label` dan `token` (isolasi sesi). Action-aware scopes (`workspace:read`, `workspace:write`, `workspace:run`, `workspace:admin`) berlaku untuk **API key** (`ngodingmcp key`, disimpan di SQLite `ngodingmcp.db`) dan `--ui-read-only`.
- `disableTools`: array nama modul tool inti yang tidak didaftarkan (`inspect`, `git_write`, `git_remote`). Nama tidak dikenal membuat start gagal dengan daftar nama valid.
- Signing key dan client OAuth terdaftar disimpan di `~/.config/ngodingmcp/oauth.json`, sedangkan hash refresh/consumed token disimpan di SQLite `ngodingmcp.db` saat aktif. Lihat [oauth.id.md](oauth.id.md).
- Dipakai lagi pada run berikutnya, termasuk `ngodingmcp serve` tanpa flag. Permission config lama yang lebih longgar ikut diperketat ke `0600`/`0700` saat disimpan.

## File env service

`~/.config/ngodingmcp/env` dibaca oleh systemd user service (format `KEY=value`, memakai env var di tabel atas). Lihat [service.id.md](service.id.md).
