# Web UI

[English](web-ui.md) · **Bahasa Indonesia**

Buka alamat server (default `http://127.0.0.1:8080/`), login dengan token utama, lalu edit file langsung di browser. Autentikasi browser memakai cookie sesi opaque server-side (32 byte acak, `HttpOnly`, `SameSite=Lax`, sliding TTL 7 hari; dicabut saat logout, dibatasi 5 percobaan gagal/menit/IP). `/mcp` tidak menerima cookie. Semua respons membawa header hardening (CSP, `X-Frame-Options: DENY`, `nosniff`, `no-referrer`).

## Fitur

UI tertanam langsung di binary Go (tanpa build frontend terpisah):

- File tree, editor dengan syntax highlight, serta global search & replace.
- **Preview Markdown & Mermaid:** file Markdown (`.md`, `.markdown`, `.mdown`, `.mkd`) dibuka dalam mode **Preview** lengkap dengan render diagram Mermaid; tombol **Edit / Preview** ada di toolbar editor. Klik hasil search dengan nomor baris tetap membuka mode Edit.
- Buat, rename, copy, move, dan hapus file; simpan dengan `Ctrl+S`.
- **Modal Activity & History:** hub terpadu yang menggabungkan **Changes & Git** (log diff sesi MCP + riwayat Git read-only untuk working tree, staged changes, dan commit history dengan mode diff Unified/Split serta drill-down mobile 3 langkah) dan **Activity & Logs** (stream SSE live dengan metrik, filter, redaksi rahasia, dan tautan **`View Diff →`** dari log mutasi file MCP). Shortcut keyboard: `1`/`2`, `j`/`k`, `/`, `u`, `c`, `p`. Plus modal **Stats** workspace.
- Dark/light theme, ikon SVG outline seragam, sidebar collapsible (`Ctrl+B`), responsif penuh (breakpoint ≤720px dan ≤480px), dialog modal kustom (tanpa `alert`/`confirm`/`prompt`), dan versi build di status bar.
- Viewer log proses dengan tombol stop/restart (lihat [run-and-processes.id.md](run-and-processes.id.md)).
- Badge countdown mode YOLO sementara di topbar dengan tombol **Stop**.
- **⚙ Settings (4 tab):** **General & Auth**, **Commands & Tier**, **Tools & Security**, **Network & OAuth**: mengatur `addr`, `token` (dimask; tombol mata memanggil `POST /api/settings/reveal-token` dengan `Cache-Control: no-store`), `clientTokens` (isolasi sesi saja; tanpa scope per token), `run.enabled`, `run.tier`, `run.customAllow`, `run.customDeny`, `allowSensitive` (langsung berlaku), `allowDownload`, `disableTools`, `publicUrl`, `trustedProxies`, dan `oauth`.
- Aset statis di-bundle server-side dan di-cache dengan ETag/gzip (`/static/style.css`, `/static/hljs.bundle.js`).
- Mode read-only lewat `--ui-read-only` (membatasi sesi Web UI ke `workspace:read`).

## Upload file

Klik **↑ Upload** di sidebar untuk drag & drop atau pilih file (folder tujuan relatif ke root, opsi *overwrite*).

Endpoint: `POST /api/upload?dir=<folder>&overwrite=true|false` (multipart field `file`, maks 20 file per request, wajib auth). Menegakkan sandbox path, guard file sensitif, `--upload-max-bytes` (default 20 MiB/file), write atomik, dan catatan *Changes* (`source: webui`). Mengembalikan `409` jika bentrok (kecuali `overwrite=true`), `413` bila terlalu besar, `403` bila sensitif/di luar root.

## Workspace selector & Active Sessions

Klik workspace switcher di topbar untuk mengelola workspace tersimpan (`workspaces` di `config.json`) dan melihat **Active Sessions** (update real-time via SSE `{"op":"sessions"}`). Tiap baris menampilkan session ID pendek (`tok-<hex>`), nama workspace, waktu terakhir aktif, dan label `clientTokens` bila ada (token mentah tidak pernah ditampilkan).

Saat pindah workspace di Web UI:

- Menunggu hingga 15 detik untuk request yang sedang berjalan (`409` "busy" jika timeout).
- Meminta konfirmasi sebelum menghentikan proses workspace lama atau membuang perubahan editor yang belum disimpan.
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
| `GET /api/logs`, `GET /api/logs/stream` | Riwayat dan stream SSE log aktivitas & koneksi |
| `GET /api/changes` | Riwayat diff |
| `GET /api/git/status` | Ringkasan status Git read-only (branch aktif, file working & staged) |
| `GET /api/git/log?limit=50&path=` | Riwayat commit Git read-only (`limit` 1–200, filter path opsional) |
| `GET /api/git/show/{ref}?path=` | Metadata & daftar file commit Git read-only, atau diff per file |
| `GET /api/git/diff?staged=true\|false&path=` | Diff Git read-only untuk working tree atau staged |
| `GET /api/workspaces`, `POST /api/workspaces` | Daftar / tambah workspace |
| `PUT /api/workspaces/{name}`, `DELETE /api/workspaces/{name}` | Ubah / hapus entri workspace |
| `POST /api/workspaces/{name}/activate` | Pindah workspace aktif (opsional `{"stopProcesses": true}`) |
| `GET /api/processes` | Daftar background process (khusus `--allow-run`) |
| `GET /api/processes/{name}/logs?tail=200` atau `?after=<nextSeq>` | Log proses |
| `POST /api/processes/{name}/stop`, `POST /api/processes/{name}/restart` | Stop / restart proses |
| `DELETE /api/processes/{name}`, `POST /api/processes/clear-exited`, `POST /api/processes/stop-all` | Hapus proses keluar atau hentikan semua |
