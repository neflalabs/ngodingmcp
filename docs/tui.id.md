# TUI control panel

[English](tui.md) · **Bahasa Indonesia**

Control panel terminal interaktif, jadi kamu tidak perlu hafal flag:

```sh
go build -o ngodingmcp .
./ngodingmcp tui             # preset opsional: --root, --addr, --token
```

Menjalankan `./ngodingmcp` tanpa argumen akan mencetak bantuan penggunaan CLI.

## Tombol

| Tombol | Fungsi |
|---|---|
| `Tab` / `Shift+Tab` | Pindah field |
| `Space` | Ubah toggle yang sedang disorot (`run_command` + processes, file sensitif, download) |
| `Enter` | Start / stop server |
| `Ctrl+R` | Restart |
| `Ctrl+O` | Buka UI di browser |
| `Ctrl+X` | Hentikan semua background process |
| `Ctrl+T` | Tampilkan/sembunyikan token |
| `Ctrl+L` | Bersihkan log |
| `Ctrl+Q` | Keluar (server ikut dimatikan) |

## Field dan toggle

- Isi *Workspace root*, *Listen address*, dan *Auth token* (kosongkan token agar
  dibuat otomatis).
- **Enable run_command & processes**: memakai aturan allowlist dan tier di
  [run-and-processes.id.md](run-and-processes.id.md).
- **Enable download_file**: sama dengan `--allow-download`.
- **Allow sensitive files** (default mati): sama dengan `--allow-sensitive`. Saat
  dinyalakan, TUI menampilkan peringatan merah karena AI bisa membaca/menulis
  `.env`, private key, dan isi `.git`.

Semua setting disimpan di `~/.config/ngodingmcp/config.json` dan dipakai lagi
pada run berikutnya, termasuk saat menjalankan `ngodingmcp serve` tanpa flag.
Lihat [configuration.id.md](configuration.id.md).

## Ringkasan dan log aktivitas

Saat server jalan, TUI menampilkan satu baris ringkasan (jumlah tool aktif,
status `run`, dan `sensitive guard`) serta versi dan waktu build di header.

Setiap tool call dari AI muncul di log sebagai satu baris ringkas:

```text
09:41:02 ▸ edit_file internal/app/app.go ✓ 4ms
09:41:05 ▸ run_command go test ./... ✗ exit 1 3.2s
```

Yang dicatat hanya nama tool, target utama, berhasil/gagal, dan durasi. Isi file,
teks edit, env, token, dan pesan error tidak pernah ditulis ke log.

## Bentrok dengan service background

Kalau service systemd sedang jalan dan kamu menekan start di alamat yang sama,
TUI menampilkan pesan bahwa background service sudah berjalan beserta alamat Web
UI-nya. Lihat [service.id.md](service.id.md).
