# Keamanan

[English](security.md) · **Bahasa Indonesia**

## Jaringan dan autentikasi

- **Mode auth (`--auth-mode`)**: `mixed` (default), `token`, `apikey`, `oauth`.
- Token statis dan API key dikirim lewat `Authorization: Bearer` atau `X-API-Key`. `/mcp` **hanya** menerima kredensial header atau token OAuth; cookie browser ditolak agar cookie yang bocor tidak bisa di-replay ke `/mcp`. Percobaan autentikasi header/OAuth yang gagal di `/mcp` memakai throttle per-IP yang sama, dengan konfigurasi trusted-proxy untuk alamat client.
- **Login Web UI** memakai cookie sesi opaque server-side (32 byte acak, bukan token): `HttpOnly`, `SameSite=Lax`, `Secure` saat TLS/HTTPS, sliding TTL 7 hari. Logout mencabut sesi di server; restart server menghapus sesi Web UI. Login dan auth header dibatasi 5 kegagalan per menit per IP (atau `/64` untuk IPv6).
- **Otorisasi `/api/*` *fail-closed***: `/settings*`, `/restart`, dan mutasi `/processes*` wajib `workspace:admin`; `GET`/`HEAD` lain wajib `workspace:read`; mutasi lain wajib `workspace:write`. `clientTokens` ditolak (`403`) di `/api/*`. Principal non-admin juga melihat root sesi aktif yang disamarkan, bukan hanya entri workspace.
- **Resource MCP**: `resources/list` dan `resources/read` wajib `workspace:read` (atau scope lebih tinggi). `process` `wait` wajib `workspace:run`; respons proses non-admin menampilkan working directory relatif terhadap workspace dan argv yang path-nya disamarkan, bukan path absolut host.
- **API key (`ngodingmcp key`)**: disimpan di `~/.config/ngodingmcp/keys.json` dengan **action-aware scopes** (`workspace:read`, `workspace:write`, `workspace:run`, `workspace:admin`) yang diberlakukan `ScopeMiddleware` untuk tool tunggal maupun domain terkonsolidasi, plus TTL opsional. Tool/action tak dikenal gagal tertutup ke `workspace:admin`.
- **Web UI read-only (`--ui-read-only`)**: membatasi sesi Web UI ke `workspace:read`.
- **Header hardening HTTP**: `Content-Security-Policy` (`default-src 'self'; script-src 'self'; style-src 'self'; connect-src 'self'; frame-ancestors 'none'; base-uri 'self'; form-action 'self'`), `X-Frame-Options: DENY`, `X-Content-Type-Options: nosniff`, `Referrer-Policy: no-referrer`, `Cross-Origin-Opener-Policy: same-origin`, plus `http.CrossOriginProtection`. Endpoint REST JSON wajib `Content-Type: application/json` (`415` selainnya). Server HTTP menegakkan `ReadHeaderTimeout=10s`, `ReadTimeout=30s`, dan `IdleTimeout=120s`; upload menimpa deadline baca/tulis menjadi 10 menit untuk request upload.
- **Token kustom baru** lewat Web UI minimal 32 karakter (token lama yang lebih pendek tetap berlaku selama tidak diubah).
- **`clientTokens` (`config.json`)**: token per-client (hanya `label` dan `token`, **tanpa** field scopes per token) yang diterima di `/mcp` dan form consent OAuth (bukan login Web UI atau `/api/*`) untuk mengisolasi sesi workspace client via hash stabil (`tok-<hex>`). Mencabut token langsung menolak request berikutnya termasuk OAuth JWT yang terikat.
- **OAuth 2.1**: access JWT ES256 terikat audience server (RFC 8707), PKCE S256 wajib, refresh token dirotasi dan disimpan hanya sebagai hash SHA-256 di `oauth.json` (`0600`). Lihat [oauth.id.md](oauth.id.md). Scope default `mcp` memberi read/write/run; tool admin wajib scope `workspace:admin` eksplisit.
- **Penyaringan secret di command**: env var yang mengandung `TOKEN`, `SECRET`, `PASSWORD`, `PASSWD`, `PASSPHRASE`, `API_KEY`, `ACCESS_KEY`, `PRIVATE_KEY`, `CREDENTIAL`, `AUTH_TOKEN`, dll. dihapus sebelum menjalankan `run_command` atau background process (`PATH`, `HOME`, `SSH_AUTH_SOCK` dipertahankan).
- **Audit log**: event JSONL terstruktur ke `--audit-file` (`off` untuk mematikan).
- `config.json` dan `env` disimpan di luar semua workspace dengan mode `0600`.

## Sandbox workspace

- Semua path tool diselesaikan relatif ke root workspace. Garis miring di depan diabaikan, dan `..` maupun symlink yang keluar root ditolak.
- Write atomik (temp file + `rename`), batas ukuran baca (`--max-file-bytes`), dan deteksi file biner.
- File khusus (FIFO, device, socket) ditolak sebelum `open`, termasuk lewat symlink.
- `move_path` menolak menimpa tujuan yang sudah ada (file, direktori, atau symlink).
- **Tanpa bocor path host**: pesan error tool menyaring path absolut host dan menggantinya dengan path relatif terhadap root.
- Skills: mutasi `skill` (`write`/`delete`/`import`) wajib `workspace:admin` karena skill bisa berisi script yang otomatis diizinkan runner; `write` memeriksa komponen parent terhadap symlink; `import` memvalidasi arsip zip dan melakukan swap transaksional dengan rollback.

## File sensitif (diblokir default)

Diblokir kecuali `--allow-sensitive` / `NGODINGMCP_ALLOW_SENSITIVE=true` / `allowSensitive` diaktifkan:

- `.env` dan `.env.*` (kecuali template seperti `.env.example`, `.env.sample`, `.env.template`, `.env.dist`); `.envrc`;
- folder `.git`, `.ssh`, `.aws`, `.gnupg`, `.kube`, `.docker`;
- file `.npmrc`, `.pypirc`, `.netrc`, `.git-credentials`, `.htpasswd`, `id_rsa`/`id_dsa`/`id_ecdsa`/`id_ed25519`, `.pgpass`, `.my.cnf`, `.dockercfg`, `.terraformrc`, `credentials`, `credentials.json`, `kubeconfig`;
- ekstensi `.pem`, `.key`, `.p12`, `.pfx`, `.jks`, `.keystore`, `.tfvars`, `.tfstate`, `.p8`, `.gpg`, `.kdbx`;
- symlink yang menunjuk ke file/folder sensitif.

Entri yang diblokir tidak bisa dibaca/ditulis/diedit, disembunyikan dari list/search/stats/count, dan memblokir hapus rekursif.

## Git

- Tool git mendukung read, write (`git_write`), remote (`git_remote`), dan GitHub (`github`).
- Push tidak pernah force, tidak menghapus branch remote, dan tidak push tag. Pull hanya fast-forward. Merge butuh tree bersih dan otomatis abort saat konflik.
- Tidak ada rebase, `reset --hard`, clean, checkout file, hapus branch, atau amend.
- Hook repo (`core.hooksPath`, husky), GPG signing, fsmonitor, pager, external diff, dan textconv dimatikan. File `.git/config` lokal yang mengatur credential helper, ssh command, askpass, `insteadOf`, filter, merge driver, `include`, `http.*`, `remote.*.proxy`, atau `extensions.worktreeConfig` ditolak.
- Env var `GIT_SSH_COMMAND` dan `GIT_SSH` dibuang; ssh default `BatchMode=yes` dan `ConnectTimeout=20`.
- Remote hanya mengizinkan host publik `https://` atau `ssh://` (tanpa IP loopback/privat/link-local, redirect HTTP mati, kredensial disensor di output/log, timeout 2 menit). Alamat publik yang di-resolve sebelum command jaringan dipin untuk command tersebut (`http.curloptResolve` untuk HTTPS, `HostName` plus `HostKeyAlias` untuk SSH), menutup celah DNS rebinding; command dengan lebih dari satu host SSH berbeda gagal tertutup.
- `git_write` `add` melewati file sensitif/ignored; `commit` menolak jika ada file sensitif yang ter-stage.

## Eksekusi & download (opt-in)

- `run_command`, `process`, dan `sysproc` mengikuti policy 2-layer (`read` / `build` / `ops` + `customDeny` → `customAllow`). Pada tier `build`/`ops`, script Python di `<skillsDir>/<skill>/scripts/*.py` (anak langsung, skill wajib punya `SKILL.md`, hasil resolve symlink) otomatis diizinkan hanya lewat nama interpreter literal `python3`/`python` (bukan path seperti `./python3`); argumen sisanya tetap terkunci di workspace root dan `customDeny` tetap menang. Mode YOLO sementara berbatas waktu, wajib re-auth, dan tetap menjaga fatal denylist. Lihat [run-and-processes.id.md](run-and-processes.id.md).
- Saat `run_command` menjalankan `git`, runner juga menyuntikkan `-c core.hooksPath=/dev/null`, `-c core.fsmonitor=false`, `-c core.pager=cat`, serta `--no-ext-diff --no-textconv` untuk `diff`/`show`/`log`. Proses latar yang dijalankan lewat `process` atau auto-promotion menerapkan hardening git yang sama dan membatasi transport git ke `https:ssh` dengan `GIT_PROTOCOL_FROM_USER=0`. `make taskdev-validate` berada di tier `build` karena `Makefile` dapat diedit di dalam workspace.
- **Batas *threat model* (`build` / `ops`):** allowlist membatasi *surface* command sistem, bukan kode yang berada di dalam workspace. Command seperti `npm run *`, `pnpm run *`, `bun run *`, `make`, `go test`, dan `go generate` mengeksekusi script atau source di dalam repo; gunakan isolasi container/VM untuk repo yang sepenuhnya *untrusted*.
- `download_file` hanya menerima host `https://` publik; IP loopback, privat, CGNAT, dan link-local/metadata cloud ditolak saat dial.

## Deployment

- Jalankan di `127.0.0.1` atau di belakang reverse proxy TLS dengan `--public-url`.
