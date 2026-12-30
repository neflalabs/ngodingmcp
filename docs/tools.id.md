# Daftar Tool

[English](tools.md) · **Bahasa Indonesia**

Semua path relatif ke root workspace. Garis miring di depan diabaikan, dan `..` tidak bisa keluar dari root.

## Jumlah tool

| Mode | Jumlah | Isi |
|---|---|---|
| Core (`mcpserver.New`) | 31 | File (13), Edit (6), Search (2), Inspect (3), Git read (3), `git_write`, `git_remote`, `github`, `skill` |
| Default server (+ workspaces) | 36 | 31 inti + `list_workspaces`, `switch_workspace`, `session_info`, `register_workspace`, `copy_between_workspaces` |
| `--allow-run` | 39 | 36 + `run_command`, `process`, `sysproc` |
| `--allow-download` | 37 | 36 + `download_file` |
| `--allow-run --allow-download` | 40 | Semua tool aktif (`tools.golden.json` mengunci 38 di harness tes karena stub melewatkan `register_workspace` dan `copy_between_workspaces`) |

## Tool domain terkonsolidasi

Agar hemat token di context window LLM, NgodingMCP mengonsolidasikan 29 tool lama menjadi **6 tool domain berbasis action**:

| Tool domain | Action | Menggantikan |
|---|---|---|
| `git_write` | `init`, `add`, `unstage`, `commit`, `create_branch`, `switch_branch` | 6 tool `git_*` write terpisah |
| `git_remote` | `list`, `add`, `set_url`, `remove`, `fetch`, `pull`, `push`, `merge` | 5 tool `git_*` remote terpisah |
| `github` | `create_repo`, `repo_view`, `repo_edit`, `runs`, `run_view`, `run_rerun` | 4 tool `git_github_*` terpisah |
| `process` | `start`, `list`, `logs`, `wait`, `stop`, `restart`, `stop_all` | 6 tool proses terpisah |
| `sysproc` | `port_check`, `find`, `kill_pid` | 3 tool proses host terpisah |
| `skill` | `list`, `read`, `write`, `delete`, `import` | 5 tool skill terpisah |

Kontrak seluruh tool (nama, deskripsi, anotasi, schema) dikunci di `internal/mcpserver/testdata/tools.golden.json`.

### Profil: mematikan modul tool

Tiga modul inti bisa dimatikan lewat `--disable-tools`, `NGODINGMCP_DISABLE_TOOLS`, atau `disableTools` di `config.json` (dipisah koma):

| Modul | Tool |
|---|---|
| `inspect` | `workspace_stats`, `count_tokens` |
| `git_write` | `git_write` |
| `git_remote` | `git_remote`, `github` |

Contoh profil paling ringkas: `--disable-tools inspect,git_write,git_remote` (**25** inti / **30** dengan workspace).

### Resource MCP on-demand

Disajikan tanpa menambah biaya token tetap di `tools/list`:

- `ngodingmcp://agents` (`text/markdown`): `AGENTS.md` di root workspace
- `ngodingmcp://skills` (`application/json`): katalog skill user dari `~/.config/ngodingmcp/skills`
- `ngodingmcp://skills/{name}` (`text/markdown`): isi `SKILL.md`
- `ngodingmcp://skills/{name}/{path}` (`text/plain`): file pendukung di dalam folder skill

## Tool inti

| Domain | Tool |
|---|---|
| File (13) | `read_file`, `outline`, `read_symbol`, `read_files`, `write_file`, `list_files`, `project_tree`, `file_info`, `mkdir_path`, `move_path`, `delete_path`, `list_history`, `undo_file` |
| Edit (6) | `replace_text`, `edit_file`, `apply_patch`, `insert_text`, `delete_lines`, `replace_lines` |
| Search (2) | `search_text`, `search_and_replace` |
| Inspect (2) | `workspace_stats`, `count_tokens` |
| Git read (3) | `git_status`, `git_diff`, `git_log` |
| Git write (1) | `git_write` |
| Git remote (2) | `git_remote`, `github` |
| Skills (1) | `skill` |
| Workspaces (5, `Options.Workspaces`) | `list_workspaces`, `switch_workspace`, `session_info`, `register_workspace`, `copy_between_workspaces` |

Perilaku utama:

- **Melewati direktori berat:** `search_text`, `search_and_replace`, `workspace_stats`, dan `count_tokens` mengabaikan direktori dependensi/cache (`node_modules`, `.next`, `.venv`, `__pycache__`, dll.) kecuali ditunjuk langsung.
- **Walker paralel & urutan deterministik:** pemindaian massal memakai worker pool dengan budget global `max_results`/`max_files` dan output urut leksikografis.
- **Batas `list_files` rekursif:** default 300 entri (`max_entries` maks 2000), menyembunyikan symlink yang keluar root atau menunjuk file sensitif.
- **Write atomik & `expected_hash`:** temp file + `rename`, diserialisasi per workspace. `expected_hash` dicek di bawah lock tulis yang sama agar edit konkuren Web UI/upload ditolak dengan error hash mismatch.
- **Rollback pada `search_and_replace`:** jika satu file gagal ditulis, file lain yang sudah berubah dikembalikan ke isi semula.
- **Baca sebagian:** `read_file`, `outline`, `read_symbol`, dan `read_files` mendukung `hash` 16 hex + `if_changed_since` untuk melewati file yang tidak berubah.
- **`edit_file`:** multi-edit atomik dengan unified diff dan preview `dry_run: true`.
- **Git & GitHub:** output dibatasi 256 KiB; external diff/textconv/pager/fsmonitor/hook/GPG dimatikan; remote hanya host publik `https://` atau `ssh://` (tanpa force push, pull fast-forward saja, merge butuh tree bersih dan otomatis abort saat konflik).

## Estafet sesi (`handoff`)

Aktif saat `Options.Handoff` dipasang (default di `internal/app`). Memungkinkan lanjut kerja lintas client AI (misalnya Gemini → Claude → Codex) tanpa mengotori repo:

- **Action & scope:** `get` (`workspace:read`) mengembalikan fakta objektif live (branch/status/log git, riwayat edit terbaru, proses workspace) beserta catatan handoff tersimpan dan penanda *stale*; `save` dan `clear` (`workspace:write`) menyimpan atau menghapus catatan untuk slot client saat ini.
- **Field untuk `save`:** `summary`, `status` (`in_progress|blocked|done`), `task_ref`, `decisions`, `do_not`, `next_steps`, `blockers`, opsional `workspace`.
- **Penyimpanan & keamanan:** JSON atomik di `~/.config/ngodingmcp/handoffs/<hash>.json` (mode `0600`, diserialisasi dengan `flock`, multi-slot dengan backup `.bak` bila JSON korup). Redaksi secret/path diterapkan sebelum disimpan, dan teks catatan dari client sebelumnya bersifat advisory—selalu verifikasi terhadap kondisi live repo.

## Tool opt-in

- **`--allow-run`**: mendaftarkan `run_command`, `process`, dan `sysproc`. Lihat [run-and-processes.id.md](run-and-processes.id.md).
- **`--allow-download`**: mendaftarkan `download_file`.

### `download_file`

Untuk file biner (karena `write_file` hanya menerima teks):

```sh
./ngodingmcp serve --allow-download
# opsional: batasi host dan ukuran
./ngodingmcp serve --allow-download --download-allow-host "*.example.com" --download-max-bytes 52428800
```

Argumen: `source_url` (wajib, `https://`), `path` (wajib, relatif ke root), `overwrite` (default `false`), `sha256` (opsional, 64 hex).

Pengaman: hanya HTTPS (tanpa `user:pass@`), maks 5 redirect (tiap hop dicek ulang), IP privat/loopback/CGNAT/link-local ditolak saat dial, batas ukuran dihitung dari byte yang dibaca (timeout 2 menit), write atomik tercatat di *Changes* dengan `source: mcp`.
