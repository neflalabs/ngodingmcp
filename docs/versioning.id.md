# Versi Build

[English](versioning.md) · **Bahasa Indonesia**

Format versi: `<CalVer>+<commit>[.dirty]`, misalnya:

| Versi | Artinya |
|---|---|
| `v2026.11.3+4deb6fa` | build rilis (tag `v2026.11.3` atau `VERSION=v2026.11.3`) dari commit `4deb6fa` |
| `v2026.11.19-dev+4deb6fa` | build development dari commit yang dibuat 19 November 2026 (UTC) |
| `v2026.11.19-dev+4deb6fa.dirty` | sama, tapi dibuild dengan perubahan yang belum di-commit |
| `v0.0.0+dev` | tanpa info git (`go run`, `go test`, source di luar repo git) |

- **CalVer** tidak pernah diganti manual. Urutannya:
  1. tag git eksak `v20*` di `HEAD` (dibaca `make build`/`make release`);
  2. `VERSION=...` yang diberikan ke `make` (dipakai workflow rilis: `make release VERSION=v2026.12.0`);
  3. kalau dua-duanya tidak ada: `v<tanggal commit>-dev`, dihitung di `internal/buildinfo` dari tanggal commit `HEAD` (UTC). Karena diambil dari tanggal commit, bukan jam build, `go build -o ngodingmcp .` dan `make build` menghasilkan versi yang sama untuk commit yang sama (selama HEAD belum punya tag rilis).
- **Commit** dan tanda `.dirty` diambil otomatis dari info VCS yang ditanam `go build` di dalam repo git.
- **Waktu build** selalu ikut berubah tiap rebuild, walaupun commit-nya sama. Build biasa memakai waktu file binary; `make build` menanam waktunya lewat `-ldflags`.

## Tempat versi muncul

Semua dari satu sumber (`internal/buildinfo`):

- header TUI (plus waktu build);
- status bar Web UI (tooltip berisi waktu build; disembunyikan di layar HP);
- field `version`/`built` di `GET /api/info`;
- `serverInfo.version` di handshake MCP;
- banner stderr saat `serve`;
- `ngodingmcp version`:

```text
$ ./ngodingmcp version
ngodingmcp v2026.11.13-dev+4deb6fa.dirty
  commit:    4deb6fa (with uncommitted changes)
  committed: 2026-11-13 17:20 WIT
  built:     2026-11-13 17:45 WIT
  go:        go1.27.x linux/amd64
```

## Cara build

```sh
go build -o ngodingmcp .              # dev: v<tanggal commit>-dev + commit otomatis
make build                            # binary statis, waktu build ditanam
make version                          # build lalu cetak versinya
```

## Rilis & Changelog

Workflow `release.yml` menentukan CalVer rilis `vYYYY.MM.N`: setiap push ke `main` (selain perubahan `docs/`, `README.md`, `README.id.md`, dan `CHANGELOG.md`) memakai nomor berikutnya di bulan itu, push tag `v20*` memakai tag itu, dan run manual boleh diberi versi. Workflow membuat tagnya, menjalankan `make release VERSION=<versi>`, dan men-generate *release notes* berbahasa Inggris terstruktur lewat `go run ./scripts/changelog --release --version <versi> --out /tmp/release-notes.md` (ditulis di luar `dist/` dengan `generate_release_notes: false`).

Untuk memperbarui `CHANGELOG.md` secara lokal dari tag `v20*` sambil mempertahankan catatan manual di bawah `## [Unreleased]`:

```sh
make changelog
```

Release notes di `latest.json` dan Web UI (**Settings → Updates**) mendukung hingga `32768` byte (`trimNotes`), ditampilkan dengan mini-renderer DOM murni yang aman CSP serta link eksternal ke GitHub Release.

Secara lokal:

```sh
make release VERSION=v2026.12.0       # cross-compile ke dist/ dengan CalVer itu
git tag v2026.12.0 && make build      # atau: tag dulu, make build memakai tag eksak di HEAD
```

`make release` membuat binary linux (`amd64`, `arm64`), darwin (`amd64`, `arm64`), dan windows (`amd64`) di `dist/`.

Semua bagian bisa ditimpa saat link, misalnya untuk build di luar repo git:

```sh
go build -ldflags "-X ngodingmcp/internal/buildinfo.version=v2026.12.0 \
  -X ngodingmcp/internal/buildinfo.commit=abc1234 \
  -X ngodingmcp/internal/buildinfo.buildTime=2026-12-01T00:00:00Z" -o ngodingmcp .
```

## Bersih-bersih

```sh
make clean
```

Menghapus `dist/` dan binary `./ngodingmcp`. Kalau `ngodingmcp.service` (`ngodingmcp install` / `-d`) menjalankan binary dari folder ini, binary-nya **tidak** dihapus supaya service tidak rusak; `make clean` mencetak `kept ./ngodingmcp`. Untuk menggantinya cukup `make build` (atau `go build -o ngodingmcp .`) lalu `ngodingmcp restart`.
