# Jalan di background (systemd user service)

[English](service.md) · **Bahasa Indonesia**

Supaya NgodingMCP tetap jalan tanpa terminal terbuka, jadikan dia systemd user
service. Tidak perlu `sudo`/root. Kontrolnya lewat Web UI atau CLI.

```sh
go build -o ngodingmcp .     # atau: make build
./ngodingmcp install         # alias: -d, --daemon
```

## Yang dilakukan `install` / `-d`

1. Menulis `~/.config/systemd/user/ngodingmcp.service` dengan
   `ExecStart="<path absolut binary ini>" serve`,
   `EnvironmentFile=-%h/.config/ngodingmcp/env`, `Restart=on-failure`,
   `WantedBy=default.target`.
2. Kalau belum ada, membuat `~/.config/ngodingmcp/env` (mode 0600) berisi
   `NGODINGMCP_TOKEN`. Env var di file ini divalidasi ketat saat startup: nilai
   yang gagal di-parse atau tidak positif menggagalkan boot dengan error yang
   menyebut nama variabelnya.
3. Menjalankan `systemctl --user daemon-reload` dan
   `systemctl --user enable --now ngodingmcp`, menunggu port-nya menjawab, lalu
   mencetak alamat Web UI dan MCP.

Aman dijalankan berulang. Kalau binary dipindah atau di-build di folder lain,
jalankan `install` / `-d` lagi dari lokasi baru: path di unit file diperbarui dan
service di-restart.

Menolak jalan kalau port-nya sedang dipakai `ngodingmcp tui` atau `serve` manual,
dan kalau binary-nya hasil `go run`.

## Mengelola service

| Perintah | Fungsi |
|---|---|
| `ngodingmcp status` | Status jalan/tidak, alamat Web UI + MCP, workspace, binary, status linger, plus peringatan |
| `ngodingmcp logs` | Log service (`-n 50` default, `--no-follow` untuk cetak lalu keluar) |
| `ngodingmcp restart` | Restart setelah rebuild binary atau edit file env |
| `ngodingmcp stop` | Stop. Service tetap enabled, jadi nyala lagi saat login berikutnya |
| `ngodingmcp uninstall` | Stop, disable, dan hapus unit (`--purge`, `--yes`/`-y`, `--dry-run`) |

## Jalan tanpa login (linger)

User service biasanya hanya hidup selama kamu login. Supaya tetap jalan setelah
logout dan ikut nyala saat boot, jalankan sekali:

```sh
loginctl enable-linger $USER
```

`install` / `-d` tidak menjalankan ini otomatis; `ngodingmcp status` menunjukkan
linger on/off.

## Setelan service (file env)

Setelan service ada di `~/.config/ngodingmcp/env` (format `KEY=value`, sama
dengan env var CLI di [configuration.id.md](configuration.id.md)), misalnya
`NGODINGMCP_ADDR=0.0.0.0:8080`, `NGODINGMCP_ALLOW_RUN=true`, atau
`NGODINGMCP_PUBLIC_URL=https://mcp.example.com` untuk OAuth. Setelah diedit,
jalankan `ngodingmcp restart`.

Jangan isi `NGODINGMCP_ROOT` di sana: workspace yang dipilih di Web UI disimpan di
`config.json` dan dipakai lagi setelah restart; `NGODINGMCP_ROOT` akan menimpanya
di setiap restart.

## Bentrok port

Kalau service sedang jalan lalu kamu buka `ngodingmcp tui` di alamat yang sama,
TUI menampilkan pesan bahwa background service sudah berjalan. Pakai service itu
atau `ngodingmcp stop` dulu. Sebaliknya, `install` / `-d` menolak jalan kalau
port-nya sedang dipakai `tui` atau `serve` manual.

## `serve`

`ngodingmcp serve` adalah mode headless di foreground yang dijalankan systemd:
tanpa TUI, log ke stdout/stderr (masuk journald). Kalau port-nya sudah dipakai,
`serve` mencetak pesan error yang jelas.
