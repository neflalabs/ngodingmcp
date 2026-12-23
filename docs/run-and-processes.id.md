# Eksekusi Command dan Background Process (opt-in)

[English](run-and-processes.md) · **Bahasa Indonesia**

`run_command`, `process`, dan `sysproc` hanya terdaftar kalau diaktifkan lewat toggle **Enable run_command & processes** di TUI/Web UI, `NGODINGMCP_ALLOW_RUN=true`, atau:

```sh
./ngodingmcp serve --allow-run
```

Tanpa `--allow-run`, server penuh mengekspos 36 tool (31 inti + 5 workspace). Dengan `--allow-run`, menjadi 39 tool (`+ run_command`, `process`, `sysproc`), atau 40 kalau `--allow-download` juga aktif.

## Allowlist (policy 2-layer)

Saat aktif, policy memakai **skema 2 lapis**: 3 tier kumulatif (`read`, `build`, `ops`) di `internal/runner/policy.go` ditambah aturan kustom (`run.customAllow` / `run.customDeny`) di `config.json`.

| Tier | Cakupan | Prefix Bawaan | Exact Bawaan |
|---|---|---|---|
| **`read`** | Audit & cek saja (tanpa mutasi) | `git status`, `git diff`, `git log`, `git branch`, `git show`, `go vet`, `go list`, `gofmt -l`, `staticcheck`, `docker ps`, `docker logs`, `docker images`, `docker info`, `docker version`, `docker compose ps`, `docker compose logs`, `docker compose config` | `go version`, `node -v`, `make taskdev-validate` |
| **`build`** | `read` + format, build, test, & install lokal | `gofmt`, `go build`, `go test`, `node`, `make build`, `make test`, `make check` | `go generate`, `go mod tidy`, `go mod download`, `go mod verify`, `make taskdev-sync`, `make taskdev-next`, `bun init -y`, `bun install`, `bun install --frozen-lockfile`, `bun test`, `bun run build`, `bun run lint`, `bun run typecheck`, `bun run check`, `bun run format`, `bun run format:check`, `bun run generate`, `npm init -y`, `npm install`, `npm ci`, `npm test`, `npm run build`, `npm run lint`, `npm run typecheck`, `npm run check`, `npm run format`, `npm run format:check`, `npm run generate`, `pnpm install`, `pnpm install --frozen-lockfile`, `pnpm test`, `pnpm run build`, `pnpm run lint`, `pnpm run typecheck`, `pnpm run check`, `pnpm run format`, `pnpm run format:check`, `pnpm run generate` |
| **`ops`** | `build` + kontrol runtime, dev server, & lifecycle proses | `docker compose up`, `docker compose down`, `docker compose start`, `docker compose stop`, `docker compose restart`, `docker compose build` | `bun run dev`, `npm run dev`, `pnpm run dev`, `pnpm run dev:hybrid`, `ngodingmcp restart` |

`bun install` dan `npm install` bersifat exact (tanpa argumen paket tambahan). `bunx`, `npx`, `bun add <pkg>`, `npm install <pkg>`, dan `-g`/`--global` sengaja tidak dimasukkan.

`ngodingmcp restart` tidak dijalankan sebagai program: hasil tool dikirim dulu, lalu sekitar 1 detik kemudian server menjalankan `systemctl --user --no-block restart ngodingmcp.service` (hanya valid saat berjalan sebagai systemd user service). `process` dengan `action: "start"` menolak command ini.

Override daftar bawaan hanya kalau perlu (advanced):

```sh
./ngodingmcp serve --allow-run --run-allow "go build,go test,make"
./ngodingmcp serve --allow-run --run-allow-exact "bun install --frozen-lockfile"
```

Simpan tier dan aturan kustom di bawah objek `run` pada `~/.config/ngodingmcp/config.json`:

```json
{
  "run": {
    "enabled": true,
    "tier": "build",
    "customAllow": ["pnpm run db:*", "make lint"],
    "customDeny": ["docker compose down"]
  }
}
```

Aturan evaluasi: `disableTools` → `customDeny` → cek YOLO → flag terblokir → script skill tepercaya (`python3`/`python` literal + `<skillsDir>/<skill>/scripts/*.py` dengan `SKILL.md` di `build`/`ops`, `argv[2:]` tetap terkunci) → `checkOutsidePaths` → `customAllow` → guard flag tier → allowlist tier.

- **Guard tier:** `read` memblokir `gofmt -w`/`-lw`/`--write` dan `go vet -fix`; `build` memblokir flag eval/preload `node` (`-e`, `--eval`, `-p`, `--print`, `-r`, `--require`, `--import`, termasuk short-flag gabungan); `ops` mengaktifkan lifecycle Docker Compose, dev server, `ngodingmcp restart`, serta `process` `stop`/`restart`/`stop_all`.
- **Aturan kustom:** mendukung exact, prefix, atau satu trailing wildcard `*`. Pola kosong, `*` tunggal, wildcard awal/tengah, dan operator shell (`;`, `&&`, `||`, `|`, `` ` ``, `$(`) ditolak.
- **Precedence:** **flag > environment > config**.
- **Web UI:** atur tier dan custom rules di **⚙ Settings → Commands & Tier**. Badge `Locked by flag/env` atau `Overridden by allowlist` muncul saat di-override.

## Mode YOLO Sementara

Untuk kebutuhan eksekusi command tanpa batas sementara, Web UI menyediakan **mode YOLO sementara berbatas waktu**:

- Wajib re-auth sebelum diaktifkan.
- Otomatis kedaluwarsa setelah durasi yang ditentukan (badge countdown di topbar dengan tombol **Stop**).
- Tetap menjaga **fatal denylist** untuk memblokir perintah sistem yang destruktif.

## `run_command`

- **Tanpa shell:** dijalankan langsung, jadi metacharacter shell tidak pernah diinterpretasi.
- **Guard flag & path:** flag berbahaya (`-exec`, `-toolexec`, `git diff --no-index`, `go vet -vettool`, `--output`) serta argumen path absolut/`..`/symlink keluar root ditolak.
- **Output:** stdout+stderr digabung dan dipotong pada 256 KiB. Default diringkas (`go test` hanya blok gagal + baris ringkasan; command lain 40 baris awal + 40 baris akhir). Kirim `full: true` untuk output lengkap.
- **Timeout:** default `1m` (`--run-timeout` / `NGODINGMCP_RUN_TIMEOUT`). Exit code non-zero dikembalikan sebagai hasil biasa dengan `_meta` (`ngodingmcp/exitCode`, `ngodingmcp/timedOut`). Deadline/cancel dari pemanggil mengembalikan error `caller deadline exceeded`, bukan `timedOut`.

## Background process (`process`) & inspeksi host (`sysproc`)

Tool terkonsolidasi yang aktif bersama `--allow-run`:

- **`process`** action: `start`, `list`, `logs`, `stop`, `restart`, `stop_all`. Mendukung `cwd`, `env` terbatas (`PORT`, `HOST`, `HOSTNAME`, `NODE_ENV`, `BUN_ENV`, `CI`), regex `wait_for_log`, cek TCP `wait_for_port` (menolak port yang sudah dipakai), dan log incremental via `after_seq`/`nextSeq` (`tail_lines`, `timestamps`).
- **`sysproc`** action: `port_check`, `find`, `kill_pid` (Linux `/proc`; `kill_pid` mewajibkan `cwd` proses berada di dalam workspace aktif).

Batasan desain:

- Maksimal 8 proses berjalan bersamaan dan 64 entri terlacak.
- Ring buffer log 128 KiB per proses dengan cursor per baris.
- Nama proses: huruf, angka, `_`, `-` (maks 32 karakter); kosong = `proc-N`.
- `stop` mengirim sinyal ke seluruh process group/tree (Job Object di Windows). Semua proses berhenti saat server shutdown (grace 3 detik, lalu force kill).
- Endpoint REST Web UI (wajib auth): `GET /api/processes`, `GET /api/processes/{name}/logs?tail=200` atau `?after=<nextSeq>`, `POST /api/processes/{name}/stop`, `POST /api/processes/{name}/restart`, `DELETE /api/processes/{name}`, `POST /api/processes/clear-exited`, `POST /api/processes/stop-all`.
