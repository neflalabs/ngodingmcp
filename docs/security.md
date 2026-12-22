# Keamanan

## Jaringan dan auth

- Auth token untuk MCP dan REST (`Authorization: Bearer` atau `X-API-Key`).
  `/mcp` **hanya** menerima header kredensial itu; cookie browser tidak diterima,
  jadi cookie yang bocor tidak bisa dipakai replay ke `/mcp`.
- Login browser memakai cookie sesi **opaque server-side** (ID acak 32 byte),
  bukan token: HttpOnly, `SameSite=Lax`, `Secure` saat TLS/https, sliding
  TTL 7 hari. `Lax` (bukan `Strict`) agar cookie ikut pada navigasi top-level
  lintas-situs menuju halaman consent OAuth; POST lintas-situs tetap tidak
  membawa cookie, dan consent POST dilindungi CSRF token. Logout mencabut sesi
  di server. Restart server = semua sesi Web UI hilang. Login dibatasi 5
  percobaan gagal per menit per IP (throttle diperiksa sebelum validasi token).
  Jalur header `Authorization: Bearer` / `X-API-Key` juga dibatasi 5 kegagalan
  per menit per IP (atau `/64` untuk IPv6).
- Endpoint `/api/*` menerapkan otorisasi *fail-closed* per method dan rute:
  `/settings*`, `/restart`, dan mutasi `/processes*` wajib `workspace:admin`,
  `GET`/`HEAD` lainnya wajib `workspace:read`, dan mutasi lainnya wajib
  `workspace:write`. `clientTokens` ditolak (`403`) di `/api/*` karena hanya
  diperuntukkan bagi `/mcp`.
- Semua respons HTTP membawa header hardening: `Content-Security-Policy`
  (`default-src 'self'; script-src 'self'; style-src 'self'; connect-src 'self';
  frame-ancestors 'none'; base-uri 'self'; form-action 'self'`),
  `X-Frame-Options: DENY`, `X-Content-Type-Options: nosniff`,
  `Referrer-Policy: no-referrer`, `Cross-Origin-Opener-Policy: same-origin`.
  Halaman consent menambahkan origin `redirect_uri` klien yang sudah tervalidasi
  ke `form-action`, karena Chrome juga memeriksa directive itu pada redirect
  setelah submit form.
  Browser menolak request state-changing dari origin lain
  (`http.CrossOriginProtection`). Endpoint REST yang menerima JSON wajib
  `Content-Type: application/json` (yang lain 415).
- Token kustom baru yang di-set lewat Web UI minimal 32 karakter. Token lama
  yang sudah tersimpan boleh tetap dipakai selama tidak diubah (grandfather);
  ganti ke token ≥32 karakter disarankan.
- `clientTokens` di `config.json` (dikelola dari **⚙ Settings**) berisi token
  tambahan per-client yang diterima di `/mcp` (Bearer atau X-API-Key) dan di
  form consent OAuth, tetapi **tidak** untuk login Web UI. `GET /api/settings`
  memasking token sebagai `"••••••••"`; nilai asli hanya dikirim on-demand
  lewat `POST /api/settings/reveal-token` (`Cache-Control: no-store`) saat
  tombol mata diklik. Token per-client
  dipetakan ke session ID stabil dari hash token (`tok-<hex>`), sehingga
  workspace tiap client terisolasi: client A bisa di workspace 1 sementara
  client B di workspace 2, atau keduanya di workspace 1 dengan lock tulis
  per-workspace. OAuth token yang di-approve dengan token per-client menyimpan
  session tersebut di klaim `sid` (access) dan refresh token, jadi isolasinya
  bertahan saat refresh. Jika ada token per-client, consent OAuth mewajibkan
  pengisian token (approve kosong dengan cookie Web UI ditolak). Mencabut token
  dari Settings langsung menolak request `/mcp` berikutnya, termasuk request
  dengan OAuth JWT yang terikat ke token tersebut. `DELETE /mcp` hanya boleh
  menghapus sesi milik pemanggil (ID sesi harus sama dengan client ID/OAuth
  sid-nya); token lain dibalas `403`, dan token utama tanpa identitas sesi
  tidak bisa menghapus registry.
- `/mcp` juga mendukung OAuth 2.1 sesuai MCP spec: resource server + authorization
  server embedded. Access token ES256 terikat audience ke server ini (RFC 8707),
  PKCE S256 wajib untuk code exchange, refresh token rotasi setiap dipakai.
  Rotasi dan deteksi replay berada dalam satu critical section; penanda token
  yang sudah dipakai bertahan selama penerusnya masih valid, jadi replay
  paralel maupun replay terlambat mencabut seluruh keluarga token. Refresh token
  disimpan di `oauth.json` hanya sebagai hash SHA-256 (file `0600`), jadi restart
  server tidak memaksa consent ulang dan isi file tidak bisa dipakai untuk
  refresh. Detail: [oauth.md](oauth.md).
- OAuth tetap menggunakan token statis sebagai jalur autentikasi tambahan.
- Token dikirim sebagai header biasa. Jalankan di `localhost`, atau taruh di
  belakang reverse proxy TLS kalau diakses dari jaringan lain (lihat `trusted-proxy`
  di [oauth.md](oauth.md)).
- Token tersimpan plaintext di `config.json` dan file env service, keduanya dengan
  mode `0600`.
- Proses yang di-spawn tool (`run_command`, background process) menerima environment
  yang sudah disaring: variabel dengan nama mengandung `TOKEN`, `SECRET`, `PASSWORD`,
  `PASSWD`, `PASSPHRASE`, `API_KEY`, `ACCESS_KEY`, `PRIVATE_KEY`, `CREDENTIAL`,
  `AUTH_TOKEN`, dan sejenisnya dihapus (mis. `NGODINGMCP_TOKEN`, `GITHUB_TOKEN`,
  `AWS_*`). `PATH`, `HOME`, `SSH_AUTH_SOCK` tetap ada untuk toolchain.

## Sandbox workspace

- Root workspace adalah batas keamanan. Semua path relatif ke root; `..` dan
  symlink yang keluar root ditolak saat diakses. Jangan menaruh symlink ke luar
  root kalau tidak yakin.
- Write atomik (temp file lalu `rename`), batas ukuran baca, dan deteksi file biner.
  FIFO, device, dan socket ditolak saat resolusi path: `open` pada FIFO bisa
  menunggu penulis tanpa batas dan `rename` bisa menimpa pipe tanpa sadar.
  Symlink ke file khusus ikut ditolak.
- `move_path` menolak menimpa tujuan yang sudah ada (file, direktori, atau symlink);
  hapus tujuan dulu atau pilih nama lain.
- **Error tanpa path host**: pesan error tool tidak pernah memuat path absolut
  workspace di host; path diganti menjadi path relatif terhadap root.
- `write_file` bersifat destruktif (menimpa file). Gunakan `replace_text` untuk
  edit kecil.
- Skills: `write_skill` memeriksa setiap komponen parent terhadap symlink
  sebelum membuat direktori, dan `import_skill` memvalidasi seluruh isi zip lalu
  melakukan swap transaksional dengan rollback, jadi kegagalan tidak
  meninggalkan file parsial atau menimpa skill lama sebagian.

## File sensitif

Diblokir secara default:

- `.env` dan `.env.*` (kecuali template seperti `.env.example`, `.env.sample`,
  `.env.template`, `.env.dist`);
- `.envrc` dan varian `.env.*` lainnya;
- folder `.git`, `.ssh`, `.aws`, `.gnupg`, `.kube`, `.docker`;
- file `.npmrc`, `.pypirc`, `.netrc`, `.git-credentials`, `.htpasswd`,
  `id_rsa`/`id_dsa`/`id_ecdsa`/`id_ed25519`, `.pgpass`, `.my.cnf`, `.dockercfg`,
  `.terraformrc`, `credentials`, `credentials.json`, `kubeconfig`;
- ekstensi `.pem`, `.key`, `.p12`, `.pfx`, `.jks`, `.keystore`, `.tfvars`,
  `.tfstate`, `.p8`, `.gpg`, `.kdbx`;
- symlink di dalam root yang menunjuk ke file/folder sensitif ikut diblokir
  (nama netral seperti `link.txt -> .env` tidak bisa dipakai membaca isinya).

File ini tidak bisa dibaca/ditulis/diedit, disembunyikan dari list, search, stats,
dan count, dan delete rekursif ditolak kalau foldernya berisi file tersebut.
Matikan dengan `--allow-sensitive` (atau `NGODINGMCP_ALLOW_SENSITIVE=true`, field
`allowSensitive` di `config.json` lewat toggle TUI/Web UI, atau setelan per workspace
di Web UI) hanya kalau perlu. Field `config.json` ikut aturan urutan flag > env >
config, jadi tetap aktif setelah restart service.

Catatan: pencarian & statistik melewati direktori dependensi/cache build
(`node_modules`, `.next`, `.venv`, `__pycache__`, dll.) terlepas dari pengaturan
ini — itu bukan batas keamanan. `delete_path` tetap memindai seluruh subtree
incl. direktori tersebut supaya penghapusan tidak sengaja terdeteksi.

## Git

- Tool git **bisa menulis**: `git_init`, `git_add`, `git_unstage`, `git_commit`,
  `git_create_branch`, `git_switch_branch`, dan tool remote `git_remote`,
  `git_fetch`, `git_pull`, `git_push`, `git_merge`, `git_github_create_repo`.
- Push tidak pernah force, tidak menghapus branch remote, dan tidak push tag.
  Pull hanya fast-forward. Merge butuh tree bersih dan konflik di-abort otomatis.
- Tidak ada rebase, `reset --hard`, clean, checkout file, hapus branch, amend,
  atau force.
- Hook repo (`core.hooksPath`, husky) dan GPG signing tidak pernah dijalankan;
  fsmonitor dan pager dimatikan. Tool baca juga mematikan external diff dan
  textconv, jadi tidak ada program dari config repo yang ikut jalan. **Semua
  tool git** (baca dan tulis) menolak jalan kalau `.git/config` sendiri
  mengatur credential helper, ssh command, askpass, `insteadOf`,
  upload/receive-pack, filter, merge driver, include, `http.*`
  (proxy/`sslVerify`/`sslCAInfo`/`extraHeader`, termasuk varian per-URL),
  `remote.*.proxy`, atau `extensions.worktreeConfig` — bukan hanya tool
  remote dan merge. `config.worktree` ikut ditolak karena guard `--local` tidak
  membacanya.
- Subprocess git menerima environment **tanpa variabel `GIT_*`** yang mengarahkan
  git (fsmonitor, diff.external, config path, ssh variant, template dir, dst.).
  Variabel rahasia umum (mis. `GITHUB_TOKEN`) tetap diwariskan ke subprocess
  git — yang menghentikan eksekusi kode dari repo adalah penonaktifan hook/
  filter/fsmonitor/external diff di atas dan penolakan `CheckLocalConfig`,
  bukan penyaringan environment.
- `GIT_SSH_COMMAND` dan `GIT_SSH` dari environment sengaja dibuang: keduanya
  berisi string shell yang bisa menjalankan program. Default ssh aman
  (`BatchMode=yes`, `ConnectTimeout=20`) selalu dipakai kecuali
  `core.sshCommand` di config global menggantinya. Butuh opsi ssh kustom?
  Taruh di `~/.gitconfig` atau `~/.ssh/config`, bukan di environment.
- Remote hanya https dan ssh (`GIT_ALLOW_PROTOCOL=https:ssh`) dengan host publik:
  loopback, private, link-local (termasuk `169.254.169.254`), `localhost`, dan
  hostname yang resolve ke alamat non-publik ditolak saat add/set-url serta
  dicek ulang sebelum fetch/pull/push. Redirect HTTP dimatikan. Kredensial di URL
  disensor dari output dan URL remote tidak masuk log aktivitas. Tool remote tidak
  pernah meminta input (tanpa prompt, ssh BatchMode, timeout 2 menit).
- `git_add` melewati file sensitif dan file ignored; commit ditolak kalau ada file
  sensitif yang ter-stage.

Detail: [tools.md](tools.md#git).

## Eksekusi dan download (opt-in)

- `run_command` dan background process memberi akses eksekusi sebagai user yang
  menjalankan server, dibatasi oleh **3 tier kumulatif** (`read` / `build` /
  `ops`) serta aturan `customDeny` → `customAllow` (lihat
  [run-and-processes.md](run-and-processes.md)). Aktifkan hanya dengan tier
  minimal dan di workspace tepercaya. Allowlist adalah batas kepercayaan:
  `go test` tetap bisa menjalankan kode dari workspace. Guard flag bawaan
  mematikan flag berbahaya meski lolos allowlist: `-w`/`--write`/`-lw` untuk
  `gofmt` dan `-fix` untuk `go vet` di tier `read`; `-e`/`--eval`/`-p`/`--print`/`-r`/`--require`/`--import`
  (termasuk short-flag gabungan) untuk `node` di tier `build`; serta
  `-exec`/`-toolexec`, `--no-index` untuk `git diff`, `-vettool` untuk
  `go vet`, dan `--output`. Argumen path absolut, `..`, dan symlink yang keluar
  root juga ditolak. Ini tetap bukan sandbox OS, jadi aktifkan hanya untuk
  workspace tepercaya.
- `list_processes`/`process_logs` tersedia di semua tier; `start_process`
  mengikuti tier aktif + custom rules; `stop_process`/`restart_process`/`stop_all_processes`
  hanya aktif di tier `ops`. Seluruh proses dimatikan saat server shutdown.
- `download_file` hanya ke host https publik; alamat privat/loopback/metadata cloud
  ditolak saat dial.

Detail: [run-and-processes.md](run-and-processes.md), [tools.md](tools.md#download_file).

## Pindah workspace

Pindah workspace tersedia dari Web UI dan dari tool MCP `list_workspaces` /
`switch_workspace`. Tool MCP hanya menerima nama workspace yang sudah tersimpan
di config (bukan path bebas) dan hanya mengubah binding session MCP tersebut:
session MCP lain serta workspace Web UI tidak ikut pindah. Sesi yang belum
pernah memanggil `switch_workspace` belum terikat dan mengikuti workspace aktif
Web UI. Web UI menampilkan
session aktif di workspace selector, lengkap dengan label token per-client
(tanpa token mentah). Tool `session_info` juga hanya mengembalikan session ID
pendek, label, dan nama workspace, tanpa path host. Proses latar yang berjalan
di workspace lama dibiarkan hidup di pool entry-nya masing-masing (parameter
`stop_processes` di MCP dipertahankan sebagai no-op kompatibilitas). Lihat
[web-ui.md](web-ui.md#workspace-selector) dan
[configuration.md](configuration.md#configjson).
