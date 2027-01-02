# Web UI

[English](web-ui.md) · **Bahasa Indonesia**

Buka alamat server (default `http://127.0.0.1:8080/`), login dengan token utama, lalu edit file langsung di browser. Autentikasi browser memakai cookie sesi opaque server-side (32 byte acak, `HttpOnly`, `SameSite=Lax`, sliding TTL 7 hari; dicabut saat logout, dibatasi 5 percobaan gagal/menit/IP). `/mcp` tidak menerima cookie. Semua respons membawa header hardening (CSP, `X-Frame-Options: DENY`, `nosniff`, `no-referrer`).

## Fitur

UI tertanam langsung di binary Go (tanpa build frontend terpisah):

- File tree, editor dengan syntax highlight, serta global search & replace.
- **Preview Markdown & Mermaid:** file Markdown (`.md`, `.markdown`, `.mdown`, `.mkd`) dibuka dalam mode **Preview** lengkap dengan render diagram Mermaid; tombol **Edit / Preview** ada di toolbar editor. Klik hasil search dengan nomor baris tetap membuka mode Edit.
- Buat, rename, copy, move, dan hapus file; simpan dengan `Ctrl+S`.
- **Modal History & Logs:** hub terpadu yang menggabungkan **Changes** (log diff sesi MCP dengan summary card operasi + Git working tree & staged changes read-only, termasuk flag `?` untuk untracked), **Git History** (pill tracking branch `↑N` ahead / `↓N` behind / `gone` / `no upstream` / `detached`, badge `unpushed` pada commit lokal, dan diff Unified/Split), serta **System Logs** (stream SSE live dengan metrik, filter, redaksi rahasia, dan tautan **`View Diff →`**).
- **Keyboard shortcut & popup bantuan:** tekan `?` atau `Ctrl+/` (atau `Ctrl+Shift+P` di mode PWA) untuk membuka panduan shortcut dengan filter pencarian. Mendukung profil otomatis **PWA / Common** dan **Browser-safe**. Lihat bagian [Shortcut keyboard](#shortcut-keyboard) di bawah.
- Dark/light theme, ikon SVG outline seragam, sidebar collapsible (`Ctrl+B`), responsif penuh (breakpoint ≤720px dan ≤480px), dialog modal kustom (tanpa `alert`/`confirm`/`prompt`), dan versi build di status bar.
- Viewer log proses dengan tombol stop/restart (lihat [run-and-processes.id.md](run-and-processes.id.md)).
- Badge countdown mode YOLO sementara di topbar dengan tombol **Stop**.
- **⚙ Settings (5 tab):** **General & Auth**, **Commands & Tier**, **Tools & Security**, **Network & OAuth**, **Updates**: mengatur `token` (dimask; tombol mata memanggil `POST /api/settings/reveal-token` dengan `Cache-Control: no-store`), `clientTokens` (isolasi sesi saja; tanpa scope per token), `run.enabled`, `run.tier`, `run.customAllow`, `run.customDeny`, `allowSensitive` (langsung berlaku), `allowDownload`, `disableTools`, `addr` (di **Network & OAuth**), `publicUrl` (hot-reload langsung), `trustedProxies`, `oauth`, dan card **Cloudflare Quick Tunnel** (dengan download/hapus `cloudflared` terkelola), serta cek update, *release notes* aman CSP (hingga `32768` byte dengan link eksternal GitHub), dan backup/restore konfigurasi portabel di tab **Updates**.
- Aset statis di-bundle server-side dan di-cache dengan ETag/gzip (`/static/style.css`, `/static/hljs.bundle.js`).
- **PWA offline shell:** service worker mem-precache `/` dan shell JS/CSS yang berversi, menyajikan aset statis cache-first, dan memakai cached shell saat navigasi offline. Route API, auth, OAuth, MCP, dan SSE tetap network-only.
- Mode read-only lewat `--ui-read-only` (membatasi sesi Web UI ke `workspace:read`).

## Onboarding awal

Sebelum setup awal selesai, NgodingMCP menampilkan wizard setup di
`GET /onboarding` (akses langsung dari loopback langsung diizinkan). Untuk akses
non-loopback:

- Startup membuat dan mencatat bootstrap token sekali pakai (`?bootstrap=<token>`
  atau header `X-Bootstrap-Token`, TTL 30 menit).
- Saat dijalankan dengan `ngodingmcp -d --lan` atau `ngodingmcp tui --lan`
  (bind wildcard), PIN pairing 6 digit disimpan secara atomik di
  `~/.config/ngodingmcp/onboarding_pin` (mode `0600`, TTL 30 menit) dan ditukar
  lewat `POST /api/onboarding/pair` untuk mendapat cookie sesi setup.
- Pemeriksaan PIN memakai perbandingan constant-time, memvalidasi same-origin
  dan `Content-Type: application/json`, serta mengunci selama 5 menit setelah
  5 kali gagal. Regenerasi `onboarding_pin` otomatis mereset counter gagal dan
  lockout di memori tanpa perlu restart service.
- Menyelesaikan `POST /api/onboarding/complete` menormalisasi dan membuat folder
  `workspaceRoots` melalui `workspace.ResolveRoot`, menghapus default root kosong
  yang dibuat otomatis saat user memilih folder lain, serta menghapus bootstrap
  token dan file `onboarding_pin`.

## Shortcut keyboard

Tekan **`?`** (di luar input) atau **`Ctrl+/`** (`⌘/` di macOS) dari mana saja untuk membuka modal **Keyboard Shortcuts** yang bisa dicari/difilter.

### Profil keymap (`Auto` / `PWA / Common` / `Browser-safe`)

Saat dibuka sebagai PWA standalone (`display-mode: standalone`), NgodingMCP otomatis mengaktifkan profil **PWA / Common** dengan shortcut bergaya desktop/editor (`Ctrl+P`, `Ctrl+Shift+P`, `Ctrl+Shift+G`, `Ctrl+Shift+O`, `Ctrl+,`, `Alt+←/→`, `Ctrl+PageUp/Down`, `Ctrl+Alt+N`). Shortcut yang dicadangkan browser (`Ctrl+W`, `Ctrl+T`, `Ctrl+N`, `Ctrl+Tab`) sengaja tidak dipakai. Profil bisa diganti manual dari dropdown di header modal Shortcuts (`localStorage`: `ngodingmcp_keymap_mode`).

| Scope | Shortcut | Aksi |
|---|---|---|
| **Global** | `?` / `Ctrl+/` (`Ctrl+Shift+P` di PWA) | Buka / tutup panduan shortcut |
| **Global** | `Esc` | Tutup dialog, modal, hasil search, atau sidebar mobile |
| **Global** | `Ctrl+B` | Toggle sidebar |
| **Global** | `Ctrl+K` / `/` (`Ctrl+P` di PWA) | Fokus pencarian isi file (membuka sidebar jika tertutup) |
| **Global** | `Ctrl+Shift+F` | Buka modal Global Search & Replace |
| **Global** | `Alt+T` | Toggle theme gelap / terang |
| **Global** | `Alt+U` | Buka modal Upload |
| **Global** | `Alt+Shift+Y` | Nonaktifkan mode YOLO (saat aktif) |
| **Global** | `Alt+Shift+R` | Restart server NgodingMCP (dengan konfirmasi) |
| **Navigasi** | `g h` / `Alt+H` (`Ctrl+Shift+G` di PWA) | Buka modal History & Logs |
| **Navigasi** | `g c` / `g g` / `g l` | Langsung ke History → Changes / Git History / System Logs |
| **Navigasi** | `g w` / `Alt+W` (`Ctrl+Shift+O` di PWA) | Buka modal Workspaces & fokus filter |
| **Navigasi** | `g s` / `Alt+,` (`Ctrl+,` di PWA) | Buka modal Settings |
| **Navigasi** | `g e` / `g f` / `g p` | Fokus Editor / File Tree / daftar Processes |
| **Editor & Tab** | `Ctrl+S` | Simpan file aktif |
| **Editor & Tab** | `Alt+[` / `Alt+]` (`Alt+←/→` di PWA) | Tab sebelumnya / berikutnya |
| **Editor & Tab** | `Alt+X` | Tutup tab aktif |
| **Editor & Tab** | `Alt+N` (`Ctrl+Alt+N` di PWA) / `Alt+Shift+N` | File baru / Folder baru |
| **Editor & Tab** | `Alt+E` / `Alt+P` | Mode Edit / Preview Markdown |
| **Editor & Tab** | `Alt+R` / `Alt+Delete` / `Alt+L` | Rename / Hapus file aktif / Reload saat konflik |
| **File Tree & Search** | `↓`/`j`, `↑`/`k`, `→`/`←`, `Enter`, `F2`, `Delete` | Navigasi, expand/collapse, buka, rename, atau hapus |
| **Modal & Panel** | `1`–`4`, `/`, `j`/`k`, `o`/`Enter`, `r` | Pindah tab, filter, geser pilihan, buka, atau refresh |
| **History & Logs** | `u`, `c`, `p` | Toggle diff Unified/Split, salin diff/path, pause/resume log |
| **Search & Replace** | `Alt+D`, `Ctrl+Enter` | Dry Run / Execute Replace (dengan konfirmasi) |
| **Process Logs** | `r`, `c`, `s` | Restart / Clear view / Stop proses |

Catatan: shortcut single-key dan chord `g` otomatis nonaktif saat fokus di `INPUT`, `TEXTAREA`, `SELECT`, `contentEditable`, saat komposisi IME, saat menahan modifier, serta saat dialog konfirmasi atau re-auth YOLO sedang terbuka.

## Upload file

Klik **↑ Upload** di sidebar untuk drag & drop atau pilih file (folder tujuan relatif ke root, opsi *overwrite*).

Endpoint: `POST /api/upload?dir=<folder>&overwrite=true|false` (multipart field `file`, maks 20 file per request, wajib auth). Menegakkan sandbox path, guard file sensitif, `--upload-max-bytes` (default 20 MiB/file), write atomik, dan catatan *Changes* (`source: webui`). Mengembalikan `409` jika bentrok (kecuali `overwrite=true`), `413` bila terlalu besar, `403` bila sensitif/di luar root.

## Workspace selector & Active Sessions

Gunakan workspace switcher (di topbar atau sidebar) untuk mengelola workspace tersimpan (`workspaces` di `config.json`) dan melihat kartu **Active Sessions** (update real-time via SSE `{"op":"sessions"}`). Tiap kartu menampilkan session ID pendek (`tok-<hex>`), nama workspace, waktu terakhir aktif, dan label `clientTokens` bila ada (token mentah tidak pernah ditampilkan).

Saat pindah workspace di Web UI:

- Menunggu hingga 15 detik untuk request yang sedang berjalan (`409` "busy" jika timeout).
- Meminta konfirmasi sebelum menghentikan proses workspace lama atau membuang perubahan editor yang belum disimpan.
- Saat menambah workspace, masukkan path folder absolut. Jika folder belum ada, klik **Create folder** di form untuk membuatnya dari Web UI; server men-resolve symlink dan mewajibkan scope admin.
- Sesi MCP yang belum memanggil `switch_workspace` mengikuti workspace aktif Web UI secara dinamis; sesi yang sudah memilih via `switch_workspace` tetap terisolasi.

## Endpoint REST

Semua endpoint `/api/*` wajib autentikasi (`401` tanpa kredensial; `clientTokens` ditolak `403`).

| Endpoint | Fungsi |
|---|---|
| `GET /api/info` | Info server termasuk `version` dan `built` |
| `GET /api/events` | SSE stream: `hello`, perubahan workspace (`seq`, `op`, `path`, `from`), `{"op":"sessions"}` |
| `GET /api/tree` | File tree (`?recursive=1`: maks 2000 entri) |
| `GET /api/file`, `PUT /api/file`, `DELETE /api/file`, `GET /api/raw` | Baca, simpan, hapus, dan raw file |
| `POST /api/mkdir`, `POST /api/rename` | Buat folder, rename/pindah |
| `GET /api/search`, `POST /api/search-replace` | Search, global search & replace |
| `GET /api/stats`, `GET /api/validate` | Statistik workspace, cek sintaks |
| `POST /api/upload?dir=…&overwrite=…` | Upload file |
| `GET /api/settings`, `PUT /api/settings` | Baca (token dimask) dan simpan `config.json` |
| `POST /api/settings/reveal-token` | Ambil nilai token asli on-demand (`Cache-Control: no-store`) |
| `POST /api/restart` | Jadwalkan restart service systemd |
| `GET /api/logs`, `GET /api/logs/stream` | Riwayat dan stream SSE log aktivitas & koneksi (wajib `workspace:admin`) |
| `GET /api/db/backup`, `GET /api/db/audit` | Unduh backup SQLite `VACUUM INTO` dan viewer/ekspor CSV audit read-only (wajib `workspace:admin`) |
| `GET /api/changes` | Riwayat diff |
| `GET /api/git/status` | Ringkasan status Git read-only (branch, upstream, ahead/behind/gone/detached, file working & staged dengan flag `?` untracked) |
| `GET /api/git/log?limit=50&path=` | Riwayat commit Git read-only (`limit` 1–200, filter path opsional, penanda `unpushed` terhadap `@{u}`) |
| `GET /api/git/show/{ref}?path=` | Metadata & daftar file commit Git read-only, atau diff per file |
| `GET /api/git/diff?staged=true\|false&path=` | Diff Git read-only untuk working tree atau staged |
| `GET /api/workspaces`, `POST /api/workspaces` | Daftar / tambah workspace |
| `PUT /api/workspaces/{name}`, `DELETE /api/workspaces/{name}` | Ubah / hapus entri workspace |
| `POST /api/workspaces/{name}/activate` | Pindah workspace aktif (opsional `{"stopProcesses": true}`) |
| `GET /api/processes` | Daftar background process (khusus `--allow-run`) |
| `GET /api/processes/{name}/logs?tail=200` atau `?after=<nextSeq>` | Log proses |
| `POST /api/processes/{name}/stop`, `POST /api/processes/{name}/restart` | Stop / restart proses |
| `DELETE /api/processes/{name}`, `POST /api/processes/clear-exited`, `POST /api/processes/stop-all` | Hapus proses keluar atau hentikan semua |
