# Web UI

Buka alamat server (default `http://127.0.0.1:8080/`), masukkan token, lalu edit
seperti editor biasa. Browser memakai login cookie — berisi **session ID**
server-side (bukan token), HttpOnly, `SameSite=Lax` (agar sesi ikut saat
browser diarahkan lintas-situs ke consent OAuth), sliding TTL 7 hari; logout
mencabut sesi. Login dibatasi 5 percobaan gagal per menit per IP. Halaman login
punya tombol show/hide token, label permanen, pesan error yang mudah diakses,
opsi Remember me (hingga 7 hari), dan versi build + identitas NeflaLabs;
tombol Sign in terkunci saat request berjalan.
MCP client dan REST API memakai `Authorization: Bearer` atau `X-API-Key`
(`/mcp` tidak menerima cookie). Semua respons membawa header hardening
(CSP, `X-Frame-Options: DENY`, `nosniff`, `no-referrer`).

UI-nya bawaan (embedded di binary, tanpa dependency frontend):

- file tree, editor, dan search;
- file Markdown (`.md`, `.markdown`, `.mdown`, `.mkd`) selalu dibuka dalam mode
  **Preview** — termasuk saat tab yang sudah pernah dibuka dipilih lagi;
  tombol **Edit / Preview** di toolbar editor untuk berpindah mode selama file
  itu aktif. Klik hasil search yang membawa nomor baris tetap membuka mode Edit
  agar barisnya terlihat;
- buat, rename, dan hapus file; save dengan `Ctrl+S` (indikator `unsaved` hanya
  muncul di bar editor saat ada perubahan yang belum disimpan);
- light/dark mode;
- ikon SVG outline yang seragam (sprite inline, tanpa dependency frontend) di
  semua kontrol: topbar, sidebar, toolbar editor, tab, dan dialog — mengikuti
  warna tema dan tetap tajam di layar kecil;
- viewer log proses dengan tombol stop/restart (lihat
  [run-and-processes.md](run-and-processes.md));
- upload file;
- konfirmasi, input, dan notifikasi (rename/hapus file, discard, stop proses,
  settings, dll.) memakai dialog UI sendiri, bukan `prompt`/`confirm`/`alert`
  bawaan browser; tombol **Cancel**, Escape, atau klik backdrop membatalkan;
- workspace selector;
- **⚙ Settings** — panel 4 tab (**General & Auth**, **Commands & Tier**, **Tools & Security**, **Network & OAuth**) yang tersimpan ke `config.json`: listen address, auth token (dimasking di `GET /api/settings`; tombol mata memanggil `POST /api/settings/reveal-token` on-demand dengan `Cache-Control: no-store`), per-client tokens (`clientTokens`), `run_command` & processes (termasuk selector tier `read` / `build` / `ops`, editor `customAllow` / `customDeny`, catatan cakupan global, dan badge `Locked by flag/env` / `Overridden by allowlist`), sensitive files (applied live), `download_file`, `disableTools` (`inspect`, `git_write`, `git_remote`), plus OAuth Public URL, trusted proxies, dan OAuth toggle. Perubahan berlaku setelah server restart, kecuali toggle sensitive-files dan client tokens (berlaku pada request `/mcp` berikutnya). Lihat [run-and-processes.md](run-and-processes.md) dan [oauth.md](oauth.md);
- aset statis di-bundle server-side dan di-cache dengan ETag/gzip: seluruh CSS digabung ke `/static/style.css`, sedangkan `highlight.js` core + 9 bahasa digabung ke `/static/hljs.bundle.js` (lihat `internal/webui/static.go`);
- sidebar yang bisa di-collapse (tombol ☰ atau `Ctrl+B`; statusnya diingat browser);
- responsif penuh: di layar ≤720px sidebar jadi overlay dengan backdrop, tombol-tombol
  topbar menyusut jadi ikon (ada breakpoint ekstra di ≤480px), tabel stats bisa
  di-scroll horizontal, dan semua modal memakai tinggi `dvh` serta tertutup saat
  klik backdrop atau Escape;
- versi build di status bar (tooltip berisi waktu build, lihat [versioning.md](versioning.md)).

## Upload

Tombol **↑ upload** di sidebar membuka dialog: drop file atau klik *choose files*,
isi folder tujuan (relatif ke root), centang *overwrite* kalau perlu.

Endpoint: `POST /api/upload?dir=<folder>&overwrite=true|false` (multipart, field
`file`, boleh banyak; maksimal 20 file per request), wajib login/token.

Aturannya sama dengan `download_file`:

- sandbox path dan guard file sensitif;
- batas ukuran per file (`--upload-max-bytes`, default 20 MiB);
- write atomik dan tercatat di riwayat **Changes** dengan `source: webui`;
- nama file harus nama polos (tanpa `/`, `\`, `..`).

Status: file yang sudah ada dibalas `409` kecuali `overwrite=true`, terlalu besar
`413`, path sensitif atau di luar root `403`. Respons memuat hasil per file.

## Workspace selector

Tombol **workspace ▾** di topbar membuka daftar workspace tersimpan. Tambah
workspace dengan nama + folder absolut (harus sudah ada; `~/` boleh), lalu klik
**open** untuk pindah. Tombol *use current folder* mengisi form dengan root yang
sedang aktif.

Daftar ini disimpan di config yang sama dengan TUI
(`~/.config/ngodingmcp/config.json`, field `workspaces`), dan workspace terakhir
yang dibuka jadi root default di start berikutnya, termasuk setelan
per-workspace-nya. Kalau server dijalankan dari TUI, kolom root di TUI ikut
ter-update.

Setiap workspace boleh punya setelan sendiri; yang dikosongkan ikut default
global saat server dinyalakan:

- **Sensitive files**: `inherit` / `block` / `allow` (override `--allow-sensitive`).
  Memilih *allow* meminta konfirmasi.
- **Max file size**: batas baca/tulis per file (override `--max-file-bytes`).

Yang terjadi saat pindah workspace:

- Server menunggu tool call MCP dan request Web UI yang sedang jalan selesai
  (maksimal 15 detik; kalau lewat dibalas `409` "busy"), jadi satu operasi tidak
  pernah tercampur dua root.
- Background process milik workspace lama tidak dibiarkan jalan diam-diam: kalau
  ada, Web UI minta konfirmasi dulu, lalu semuanya di-stop dan log-nya dibuang.
- Perubahan editor yang belum di-save memunculkan konfirmasi.
- `run_command` dan process tools Web UI ikut pindah ke root baru. Sandbox path
  dan guard file sensitif berlaku untuk workspace yang aktif.
- Pindah workspace di Web UI mengubah workspace Web UI dan diikuti oleh session
  MCP yang **belum pernah** memanggil `switch_workspace` (fallback default-nya
  dinamis mengikuti workspace aktif Web UI). Session MCP yang sudah eksplisit
  memilih workspace lewat `switch_workspace` **tidak ikut pindah**, dan proses
  latarnya tetap hidup di pool entry masing-masing.
- Pindah workspace bisa dilakukan dari Web UI maupun melalui tool MCP
  (`list_workspaces`, `switch_workspace`). Tool `switch_workspace` hanya
  mengubah binding session MCP pemanggilnya; daftar **Active Sessions** di
  panel workspace selector diperbarui real-time lewat event SSE
  `{"op":"sessions"}` saat client terdaftar, pindah workspace, keluar, atau
  di-sweep karena idle. Setiap baris menampilkan session ID pendek, nama
  workspace, waktu terakhir terlihat, dan label token per-client dalam tanda
  kurung, misalnya `tok-0ead · MayaMCP · 5:37:19 PM (Gemini allfine)`.
  Selama modal workspace terbuka, daftar juga di-refresh berkala supaya kolom
  `last seen` tetap segar.

### Multi-client dengan token berbeda

Tambahkan satu token per client di **⚙ Settings → Client tokens** (label unik +
token ≥32 karakter, atau klik Generate). Token hanya berlaku untuk `/mcp`, tidak
untuk login Web UI. Setiap token memiliki session ID stabil, sehingga:

- client A dan client B bisa memilih workspace berbeda lewat `switch_workspace`
  (misalnya A di workspace 1, B di workspace 2) dan bekerja paralel tanpa saling
  mengubah root;
- keduanya juga boleh memilih workspace yang sama; operasi tulis di workspace itu
  diserialisasi per-workspace;
- token yang sama tetap mengingat pilihan workspace-nya saat client reconnect
  selama server masih berjalan; selama belum pernah memanggil `switch_workspace`,
  session mengikuti workspace aktif Web UI (termasuk setelah pindah workspace di
  Web UI); setelah restart server, session kembali ke workspace aktif tersebut;
- token utama (shared) tetap tersedia dan berperilaku sebagai workspace global
  default, tetapi untuk dua connector yang berjalan bersamaan disarankan memakai
  token per-client;
- connector yang memakai OAuth (misalnya Gemini) mengambil token saat halaman
  consent: masukkan token per-client milik connector tersebut di field token.
  Jika belum ada token per-client (hanya token utama/Web UI), browser yang sudah
  login Web UI bisa langsung klik Approve tanpa mengisi token. Jika sudah ada
  satu atau lebih token per-client, field token **wajib diisi** (token utama atau
  token per-client) meskipun browser sedang login Web UI; approve tanpa token
  ditolak. Setelah approve, OAuth access dan refresh token membawa binding
  session sesuai token yang dimasukkan;
- client bisa memanggil tool `session_info` untuk mengetahui identitasnya
  sendiri (session ID pendek, label token, workspace aktif), sehingga saat
  ditanya "kamu session apa?" ia bisa menyebut misalnya `tok-0ead (Gemini
  allfine)` di workspace `MayaMCP`.

Folder workspace yang aktif tidak bisa diganti lewat *edit* (pindah dulu ke
workspace lain); setelan lain langsung berlaku. Hapus dari daftar tidak menyentuh
foldernya.

## Endpoint REST

Semua endpoint `/api/...` wajib login/token (tanpa itu dibalas `401`). Halaman
`/login`, `/logout`, dan aset `/static/` terbuka; `/mcp` menerima kredensial
lewat header (`Authorization: Bearer` / `X-API-Key`) atau OAuth 2.1 — cookie UI
tidak diterima di `/mcp` (lihat [oauth.md](oauth.md)). Endpoint
discovery dan flow OAuth (`/.well-known/...`, `/oauth/...`) terbuka.

| Endpoint | Fungsi |
|---|---|
| `GET /api/info` | info server, termasuk `version` dan `built` |
| `GET /api/events` | SSE: frame `hello` berisi `seq` revisions saat koneksi, event perubahan workspace (`seq`, `op`, `path`, `from`) secara berurutan, dan event `{"op":"sessions"}` saat daftar session MCP aktif berubah; heartbeat `: ping` tiap 25 detik |
| `GET /api/tree` | file tree (`?recursive=1`: maks 2000 entri, direktori berat diskip, respons `truncated: true` bila terpotong) |
| `GET /api/file`, `PUT /api/file`, `DELETE /api/file`, `GET /api/raw` | baca, simpan, hapus file, dan raw file |
| `POST /api/mkdir`, `POST /api/rename` | buat folder, rename/pindah |
| `GET /api/search`, `POST /api/search-replace` | search, search & replace |
| `GET /api/stats`, `GET /api/validate` | statistik workspace, cek sintaks |
| `POST /api/upload?dir=…&overwrite=…` | upload file (lihat di atas) |
| `GET /api/settings`, `PUT /api/settings` | baca (token dimasking) dan simpan setting ke `config.json` |
| `POST /api/settings/reveal-token` | tampilkan nilai token asli secara on-demand (`Cache-Control: no-store`) |
| `POST /api/restart` | jadwalkan restart service systemd |
| `GET /api/logs`, `GET /api/logs/stream` | riwayat dan stream SSE activity & connection logs |
| `GET /api/changes` | riwayat diff perubahan kode |
| `GET /api/workspaces` | daftar workspace tersimpan |
| `POST /api/workspaces` | tambah workspace |
| `PUT /api/workspaces/{name}` | ubah nama/setelan |
| `DELETE /api/workspaces/{name}` | hapus dari daftar (folder tidak disentuh) |
| `POST /api/workspaces/{name}/activate` | pindah workspace |
| `GET /api/processes` | daftar proses |
| `GET /api/processes/{name}/logs?tail=200` atau `?after=<nextSeq>` | log proses |
| `POST /api/processes/{name}/stop` | stop proses |
| `POST /api/processes/{name}/restart` | restart proses |
| `DELETE /api/processes/{name}`, `POST /api/processes/clear-exited` | hapus satu proses atau bersihkan semua proses yang sudah keluar |
| `POST /api/processes/stop-all` | stop semua proses |

Endpoint `/api/processes...` hanya ada kalau `--allow-run` aktif.

Event SSE diberi nomor saat mutasi workspace terjadi dan dimasukkan ke antrean dalam
urutan yang sama, jadi klien tidak pernah melihat `seq` mundur. Browser menjaga
`lastSeq` tetap monotonik kalau frame lama dari antrean sempat tiba setelah
`hello`. Ini hanya sinkronisasi Web UI; `/mcp` tetap stateless request/response.

`activate` menerima body opsional `{"stopProcesses": true}`. Tanpa itu, proses
yang masih jalan membuat switch dibalas `409` dengan `runningProcesses`.
