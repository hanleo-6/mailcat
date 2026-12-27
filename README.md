# mailcat

[![CI](https://github.com/hanleo-6/mailcat/actions/workflows/ci.yml/badge.svg)](https://github.com/hanleo-6/mailcat/actions/workflows/ci.yml)

AirDrop but between iOS and Linux.

This tool is for you if:

1. You have an iOS device, with Shortcuts.
2. You have a Linux device.
3. And you want to AirDrop between them.

Service profile:
- Runs a Go daemon (~3.5 MB RAM at idle).
- Two iOS Shortcuts needed.
- \[Optional\] A Tailnet between the devices.

---

## How you would use it

### iPhone → Linux
1. Open a file (photo, video, PDF, etc.) on iOS device → **Share → Send to mailcat**.
2. `mailcat` streams to `~/Downloads/mailcat/`.
3. \[Optional\] If it's a `.heic`, `libvips` converts it in the background (to JPEG/PNG/AVIF by your choice).
4. A desktop notification pops up with **Open** and **Show in folder**.

### Linux → iPhone
Queue files from your terminal:

```sh
$ mailcat send notes.pdf cat.jpg
18f356e2b621dc8680ee684d  notes.pdf
18f356e2b68115c3d29be49e  cat.jpg

$ mailcat send --once wifi-password.txt   # once flag so deletes from disk right after your phone pulls it
18f356e30a91bc120f4e812a  wifi-password.txt

# To see what mailcat has:
$ mailcat ls
ID                        NAME               SIZE      AGE  STATE
18f356e2b621dc8680ee684d  notes.pdf          48.2 KiB  12s  pending
18f356e2b68115c3d29be49e  cat.jpg            3.1 MiB   12s  pending
18f356e30a91bc120f4e812a  wifi-password.txt  64 B      4s   once
```

Then tap **Get from mailcat** on your iPhone:
- Photos & videos go to **Photos**.
- Everything else lands in **Files** → **mailcat** folder.
- Items are only marked pulled *after* your phone saves them, so cancelling halfway never loses a file.

---

## Quick start (5 minutes)

### 1. Install
Requires Go 1.22+.
Optional: `libvips` + `libheif` for HEIC conversion.

```sh
go install github.com/hanleo-6/mailcat/cmd/mailcat@latest
# or from source:
make install
```

### 2. Initialise config & token
```sh
$ mailcat init
wrote /home/you/.config/mailcat/config.json
<your-random-bearer-token>
```
`config.json` is created with mode `0600`.
See [dist/config.example.json](dist/config.example.json) for all options.

### 3. Run it (as a `systemd` user service)
```sh
mkdir -p ~/.config/systemd/user
cp dist/mailcat.service ~/.config/systemd/user/
systemctl --user daemon-reload
systemctl --user enable --now mailcat.service
```
*(You can also run `mailcat serve` directly in a terminal to try it out.)*

### 4. Connect your iPhone
**Recommended: Tailscale (works on Wi-Fi, hotspot, and mobile data with HTTPS):**
```sh
# use an obscure port number
tailscale serve --bg 8766
```
Keep `"listen": ["127.0.0.1:8766"]` in `config.json`. Your `Host` is `https://<machine>.<tailnet>.ts.net`.

**LAN-only alternative:** add your machine's Wi-Fi IP to `listen` in `config.json` (e.g. `["127.0.0.1:8766", "192.168.1.20:8766"]`) and use `http://<hostname>.local:8766` via Avahi.

### 5. Set up the two iOS Shortcuts
Import the templates in [shortcuts/](shortcuts/) or build them in ~2 minutes following [shortcuts/README.md](shortcuts/README.md). Paste your `Host` and the output of `mailcat token`.

---

## Commands

| Command | What it does |
|---|---|
| `mailcat init [--force]` | Create `config.json`, inbox/outbox dirs, and print token |
| `mailcat serve` | Run the HTTP server in the foreground |
| `mailcat send [--once] <file>...` | Add files to the outbox (`--once` deletes immediately after pull) |
| `mailcat ls [--all]` | List pending outbox items (`--all` includes already-pulled items) |
| `mailcat rm <id>... \| --all` | Delete outbox items |
| `mailcat token` | Print your bearer token |
| `mailcat version` | Print the binary version |

---

## Good to know

- **Tailscale vs LAN:** Tailscale mode keeps `mailcat` bound to `127.0.0.1` only (no open Wi-Fi ports) and encrypts your token end-to-end.
- **HEIC conversion:** set `"heic_format"` in `config.json` to `"jpeg"` (fast, small), `"png"`, `"avif"`, or `"keep"` (no conversion). If you bulk-send 65+ HEICs faster than `vips` can keep up, overflow files are still saved intact as `.heic`.
- **Outbox cleanup:** queued files auto-expire after `outbox_ttl` (`24h` default). Use `mailcat send --once` for sensitive or large files you want deleted the moment your phone pulls them.
- **Gotchas:** `mailcat` refuses to start if `config.json` isn't `0600` or if `listen` binds a wildcard (`0.0.0.0` / `:port`).
- **More details:** [docs/SPEC.md](docs/SPEC.md) written for agents; [SECURITY.md](SECURITY.md) for reporting vulnerabilities.
