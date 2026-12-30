# Jalan di background (systemd user service)

[English](service.md) · **Bahasa Indonesia**

## Download (Linux, macOS, Windows)

Ambil binary release terbaru. Lihat [Quick Start README](../README.id.md#quick-start)
untuk perintah macOS dan Windows; one-liner Linux:

```sh
curl -fL -o ngodingmcp.tmp "https://github.com/neflalabs/ngodingmcp/releases/latest/download/ngodingmcp-linux-$(uname -m | sed -e 's/x86_64/amd64/' -e 's/aarch64/arm64/')" && chmod +x ngodingmcp.tmp && mv ngodingmcp.tmp ngodingmcp && ./ngodingmcp version
```

Supaya NgodingMCP tetap jalan tanpa terminal terbuka, jadikan dia systemd user
service. Tidak perlu `sudo`/root. Kontrolnya lewat Web UI atau CLI.

```sh
./ngodingmcp install         # alias: -d, --daemon
./ngodingmcp install --lan   # bind 0.0.0.0 dan cetak PIN setup 6 digit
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
   mencetak alamat Web UI dan MCP. Saat `--lan` dipakai, perintah ini menyetel
   `NGODINGMCP_ADDR=0.0.0.0:<port>` (mempertahankan port dan token yang ada),
   mencetak hingga 3 URL LAN yang diprioritaskan untuk subnet privat
   (`192.168/16`, `10/8`, `172.16/12`) pada interface non-virtual di atas
   interface virtual (`docker*`, `veth*`, `br-*`, `virbr*`, `podman*`, `cni*`,
   `flannel*`, `tun*`, `tap*`), dan membuat PIN pairing 6 digit di
   `~/.config/ngodingmcp/onboarding_pin` (mode `0600`, TTL 30 menit) jika
   onboarding belum selesai.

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

## Auto-update (Web UI)

Buka **Settings → Updates** (atau klik badge versi di status bar) untuk
mengecek rilis CalVer terbaru dari `neflalabs/ngodingmcp`. Discovery memakai
manifest rilis bertanda tangan di
`https://github.com/neflalabs/ngodingmcp/releases/latest/download/latest.json`
dan `latest.json.sig`, fallback ke Atom feed GitHub Releases, lalu REST API
GitHub hanya sebagai pilihan terakhir. State, ETag, dan waktu reset rate limit
di-cache di `~/.config/ngodingmcp/updater.json` agar restart mempertahankan
update terakhir dan menghormati `Retry-After` / `X-RateLimit-Reset`.

Alur pembaruan berjalan aman secara *in-place*:

1. Binary baru diunduh ke file sementara di direktori yang sama dengan binary
   aktif agar `os.Rename` bersifat atomik dan bebas error `EXDEV`.
2. `checksums.txt` dan `latest.json` diverifikasi memakai public key Ed25519
   yang tertanam (`ngodingmcp/internal/updater.ReleasePublicKeyBase64`),
   dilanjutkan cek SHA-256 dan eksekusi pre-flight `<tmp> version`.
3. Binary lama disimpan sebagai hardlink `<executable>.prev` sebelum ditukar
   dengan `os.Rename`.
4. Jika berjalan di dalam `ngodingmcp.service`, service direstart memakai hook
   `systemctl --user --no-block restart` yang sudah ada dan Web UI mem-poll
   `/api/info` sampai versi baru aktif.

Build dev dan `.dirty` menonaktifkan auto-update secara default agar perubahan
lokal tidak tertimpa. Workflow rilis mewajibkan secret
`NGODINGMCP_RELEASE_ED25519_PRIVATE_KEY` dan mempublikasikan `checksums.txt.sig`,
`latest.json`, serta `latest.json.sig`; secret yang hilang menggagalkan rilis,
bukan menerbitkan rilis tanpa tanda tangan.
