# OAuth 2.1 untuk `/mcp`

[English](oauth.md) · **Bahasa Indonesia**

NgodingMCP bisa bertindak sebagai *resource server* sekaligus *authorization server* OAuth 2.1 untuk endpoint MCP, sesuai MCP Authorization spec (2025-06-18 dan 2026-07-28). Client MCP yang spec-compliant (Claude, Cursor, Gemini, dll.) bisa discover, registrasi, dan login otomatis tanpa token statis. Token statis (`Authorization: Bearer` / `X-API-Key`) tetap diterima.

## Cara kerja

1. Client memanggil `POST /mcp` tanpa kredensial → server membalas `401 Unauthorized` dengan `WWW-Authenticate: Bearer realm="ngodingmcp", resource_metadata="<base>/.well-known/oauth-protected-resource", scope="mcp"`.
2. Client membaca **Protected Resource Metadata** (RFC 9728) di `GET /.well-known/oauth-protected-resource`.
3. Client membaca **Authorization Server Metadata** (RFC 8414) di `GET /.well-known/oauth-authorization-server`.
4. Client **mendaftarkan diri** lewat Dynamic Client Registration (RFC 7591) di `POST /oauth/register`, atau memakai `client_id` yang sudah terdaftar.
5. Client membuka `GET /oauth/authorize` dengan PKCE (`S256`) → browser menampilkan **halaman consent** NgodingMCP. Masukkan token utama atau token per-client (`clientTokens`). Token per-client mengikat OAuth token yang diterbitkan ke session workspace client tersebut (claim `sid`); token utama memakai session shared default. Jika belum ada `clientTokens`, browser yang sudah login Web UI boleh klik Approve langsung (memakai cookie sesi + CSRF). Jika `clientTokens` berisi satu atau lebih token, field token **wajib diisi** meskipun browser sedang login Web UI.
6. Setelah approve, browser menerima halaman perantara kecil yang meneruskan ke `redirect_uri` lewat meta refresh dan tautan **Continue** agar tidak terblokir `form-action`. URL tujuan berisi `code` dan `iss` (RFC 9207). Client menukarnya di `POST /oauth/token` dengan `code_verifier` (S256) dan wajib membawa `resource` (origin issuer atau `…/mcp`).
7. Server menerbitkan **access token** ES256 (`typ: at+jwt`; `aud` = resource yang diminta; scope sesuai permintaan, default `mcp`; berlaku 10 menit) dan **refresh token** opaque (berlaku 30 hari, rotasi setiap dipakai).

## Scope

- `mcp` adalah scope akses resource legacy/default yang memberi tool workspace `read`, `write`, dan `run`. Scope ini **tidak** memberi `workspace:admin`.
- `workspace:read`, `workspace:write`, `workspace:run`, dan `workspace:admin` dapat diminta secara eksplisit di parameter `scope`. `workspace:admin` juga mencakup read, write, dan run.
- Halaman consent menampilkan akses efektif (`read, write, run` atau ditambah `admin`) agar operator melihat persis apa yang disetujui.
- Endpoint metadata mengiklankan semua scope yang didukung; client yang hanya meminta `mcp` tetap jalan dengan default non-admin.

## Flag dan env

- `--public-url` (`NGODINGMCP_PUBLIC_URL`, `config.json` `publicUrl`, Web UI **⚙ Settings**): URL publik absolut server (misal `https://mcp.example.com`) sebagai issuer dan `resource`. Direkomendasikan untuk deployment internet.
- `--trusted-proxy` (`NGODINGMCP_TRUSTED_PROXIES`, `config.json` `trustedProxies`, Web UI **⚙ Settings**): daftar peer yang header `X-Forwarded-Proto`-nya dipercaya saat derivasi issuer. Default `loopback`. Keyword: `loopback` (`127.0.0.0/8` + `::1`), `private` (loopback + RFC 1918 + ULA), `none`, atau daftar CIDR/IP (misal range IP Cloudflare).
- `--oauth` (`NGODINGMCP_OAUTH`, `config.json` `oauth`, Web UI **⚙ Settings**): default **aktif**. `--oauth=false` mematikan authorization server; `/mcp` hanya menerima token statis. Cookie sesi Web UI tidak diterima di `/mcp`.

Tanpa `--public-url`, host diambil dari header `Host` yang dinormalisasi, dan scheme `https` hanya dipakai untuk koneksi TLS langsung atau bila `X-Forwarded-Proto` berasal dari trusted proxy.

## Reverse proxy dan TLS

Spesifikasi mewajibkan HTTPS untuk endpoint authorization server. NgodingMCP tidak terminasi TLS di dalam proses. Jalankan di `localhost`, atau taruh di belakang reverse proxy TLS (nginx/Caddy/Cloudflare) dan set `--public-url https://...` (atau `--trusted-proxy`).

## File `~/.config/ngodingmcp/oauth.json`

Berisi signing key ES256, daftar client terdaftar (DCR), dan hash refresh token. Mode direktori `0700`, file `0600`, ditulis atomik.

- Refresh token disimpan **hanya sebagai hash SHA-256** (`refreshTokens`) bersama client, scope, family, session binding (`session_id`), dan waktu kedaluwarsa. Restart service **tidak** memaksa client authorize ulang. Saat SQLite (`ngodingmcp.db`) aktif, hash token live dan consumed disimpan di sana (`oauth_refresh_tokens` / `oauth_consumed_tokens`), dan kegagalan persistensi akan fail-closed HTTP `500` disertai rollback state memori.
- Token yang sudah dirotasi juga disimpan sebagai hash (`consumedRefreshTokens`), sehingga token lama yang dipakai ulang setelah restart tetap mencabut seluruh keluarganya.
- File ditulis ulang setiap refresh token diterbitkan, dirotasi, atau dicabut. Entri kedaluwarsa dibuang saat baca dan tulis.
- Authorization code dan token CSRF tetap hanya di memori.
- Versi file saat ini `2` (file versi `1` lama tetap terbaca dan otomatis naik ke `2` saat disimpan).

Access token selalu bisa diverifikasi lewat `GET /oauth/jwks.json`.

## Batasan

- CIMD (Client ID Metadata Documents) belum didukung; hanya DCR.
- Jumlah client terdaftar dibatasi 200 (`maxRegisteredClients`). Saat penuh, server mengevakuasi client yang belum pernah dipakai (`last_used_at = 0`) terlama. Client yang pernah dipakai tidak pernah di-evict.
- Tidak ada endpoint revoke (RFC 7009). Refresh token terikat ke `resource` asalnya, dengan grace window in-memory 30 detik untuk retry rotasi bersamaan. Replay refresh token lama di luar grace window mencabut seluruh keluarga token (RFC 6819 §5.2.2.3). Untuk mencabut semuanya, hentikan server lalu hapus `oauth.json`.
- Hanya client publik (`token_endpoint_auth_method: none`); tanpa client secret.
- Audience token selalu resource milik server ini (origin issuer atau `…/mcp`); `resource` lain ditolak dengan `invalid_target`.
