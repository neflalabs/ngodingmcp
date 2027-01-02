# OAuth 2.1 for `/mcp`

**English** · [Bahasa Indonesia](oauth.id.md)

NgodingMCP can act as both an OAuth 2.1 *resource server* and *authorization server* for the MCP endpoint, following the MCP Authorization spec (2025-06-18 and 2026-07-28). Spec-compliant MCP clients (Claude, Cursor, Gemini, etc.) can discover, register, and sign in automatically without static tokens. Static tokens (`Authorization: Bearer` / `X-API-Key`) remain accepted.

## How it works

1. A client calls `POST /mcp` without credentials → the server returns `401 Unauthorized` with `WWW-Authenticate: Bearer realm="ngodingmcp", resource_metadata="<base>/.well-known/oauth-protected-resource", scope="mcp"`.
2. The client reads **Protected Resource Metadata** (RFC 9728) at `GET /.well-known/oauth-protected-resource`.
3. The client reads **Authorization Server Metadata** (RFC 8414) at `GET /.well-known/oauth-authorization-server`.
4. The client **registers** via Dynamic Client Registration (RFC 7591) at `POST /oauth/register`, or reuses an existing `client_id`.
5. The client opens `GET /oauth/authorize` with PKCE (`S256`) → the browser shows the NgodingMCP **consent page**. Enter the main server token or a per-client token (`clientTokens`). Per-client tokens bind the issued OAuth token to that client's isolated workspace session (`sid`); the main token uses the default shared session. If no `clientTokens` are configured, an authenticated Web UI session may click Approve directly (via session cookie + CSRF). When one or more `clientTokens` exist, the token field is **required** even when signed into the Web UI.
6. After approval, the browser receives a small interstitial page that forwards to `redirect_uri` via meta refresh and a **Continue** link, avoiding `form-action` blocks after form submission. The redirect carries `code` and `iss` (RFC 9207). The client exchanges it at `POST /oauth/token` with `code_verifier` (S256) and must include `resource` (matching either the issuer origin or `…/mcp`).
7. The server issues an ES256 **access token** (`typ: at+jwt`; `aud` = requested resource; scope as requested, default `mcp`; 10-minute lifetime) and an opaque **refresh token** (30-day lifetime, rotated on every use).

## Scopes

- `mcp` is the legacy/default resource-access scope and grants `read`, `write`, and `run` workspace tools. It does **not** grant `workspace:admin`.
- `workspace:read`, `workspace:write`, `workspace:run`, and `workspace:admin` can be requested explicitly in the `scope` parameter. `workspace:admin` also includes read, write, and run.
- The consent page lists the effective access (`read, write, run` or with `admin`) so operators can see exactly what they approve.
- Metadata endpoints advertise all supported scopes; clients that request only `mcp` keep working with the non-admin default.

## Flags and environment variables

- `--public-url` (`NGODINGMCP_PUBLIC_URL`, `config.json` `publicUrl`, Web UI **⚙ Settings**): absolute external base URL (e.g., `https://mcp.example.com`) used as issuer and `resource`. Recommended for internet deployments.
- `--trusted-proxy` (`NGODINGMCP_TRUSTED_PROXIES`, `config.json` `trustedProxies`, Web UI **⚙ Settings**): peers whose `X-Forwarded-Proto` header is trusted when deriving the issuer. Default: `loopback`. Keywords: `loopback` (`127.0.0.0/8` + `::1`), `private` (loopback + RFC 1918 + ULA), `none`, or CIDR/IP lists (e.g., Cloudflare IP ranges).
- `--oauth` (`NGODINGMCP_OAUTH`, `config.json` `oauth`, Web UI **⚙ Settings**): enabled by default. `--oauth=false` disables the embedded authorization server so `/mcp` only accepts static tokens. Web UI cookies are never accepted at `/mcp`.

When `--public-url` is unset, the issuer host is taken from the normalized `Host` header, and the scheme is `https` only for direct TLS connections or when `X-Forwarded-Proto` comes from a trusted proxy.

## Reverse proxy and TLS

The spec requires HTTPS for authorization server endpoints. NgodingMCP does not terminate TLS in-process. Run on `localhost`, or place it behind a TLS-terminating reverse proxy (nginx/Caddy/Cloudflare) with `--public-url https://...` (or `--trusted-proxy`).

## `~/.config/ngodingmcp/oauth.json`

Stores the ES256 signing key, DCR-registered clients, and refresh token hashes. Directory mode `0700`, file mode `0600`, written atomically.

- Refresh tokens are stored **only as SHA-256 hashes** (`refreshTokens`) along with client, scope, family, session binding (`session_id`), and expiration. Service restarts do **not** force clients to re-authorize. When SQLite (`ngodingmcp.db`) is enabled, live and consumed refresh token hashes are persisted there (`oauth_refresh_tokens` / `oauth_consumed_tokens`), and persistence failures fail closed with HTTP `500` plus in-memory rollback.
- Rotated tokens are also recorded as hashes (`consumedRefreshTokens`) so replaying an old token after a restart still revokes the entire token family.
- Rewritten whenever a refresh token is issued, rotated, or revoked. Expired entries are pruned on read and write.
- Authorization codes and CSRF tokens remain in memory only.
- Current file version is `2` (legacy v1 files are still read and upgraded on the next save).

Access tokens can always be verified via `GET /oauth/jwks.json`.

## Limitations

- CIMD (Client ID Metadata Documents) is not yet supported; DCR only.
- Maximum registered clients is 200 (`maxRegisteredClients`). When full, the server evicts the oldest unused client (`last_used_at = 0`). Used clients are never evicted.
- No revocation endpoint (RFC 7009). Refresh tokens are bound to their originating `resource`, with a 30-second in-memory grace window for concurrent rotation retries. Replaying a rotated refresh token outside the grace window revokes the entire token family (RFC 6819 §5.2.2.3). To revoke all tokens, stop the server and remove `oauth.json`.
- Public clients only (`token_endpoint_auth_method: none`); no client secrets.
- Token audience is always this server's resource (issuer origin or `…/mcp`); other `resource` values fail with `invalid_target`.
