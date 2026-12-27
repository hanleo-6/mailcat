# mailcat specification

`mailcat` is an AirDrop-style file transfer tool between an iOS device and a Linux machine. A single Go daemon runs on Linux; two iOS Shortcuts handle the phone side.

The phone always initiates: it **pushes** files to the laptop's inbox, and **pulls** files the laptop has placed in its outbox.

---

## 1. Goals and non-goals

**Goals**
- One-tap iOS Share Sheet → Linux inbox, with a desktop notification on arrival.
- Terminal `mailcat send` → iOS pull Shortcut, working even if the server isn't running yet.
- Never corrupt, overwrite, or expose a half-written file.
- Work over home Wi-Fi, Personal Hotspot, and cellular (via Tailscale HTTPS).
- Single static Go binary; ~3.5 MB private RAM and near-zero CPU at idle.

**Non-goals**
- Appearing in Apple's native AirDrop UI (requires AWDL and Apple-signed identity).
- Working with no network link at all.
- Multi-user or multi-device sync in v1 (see [Future work](#11-future-work)).
- A native iOS app.

---

## 2. Components

| Component | Role |
|---|---|
| `mailcat` binary | Go 1.22+, stdlib + `github.com/godbus/dbus/v5`. CLI subcommands in [6](#6-cli). |
| `dist/mailcat.service` | Hardened `systemd` user unit running `mailcat serve`. |
| **Send to mailcat** Shortcut | Share Sheet action; streams files to `POST /upload`. |
| **Get from mailcat** Shortcut | Pulls pending outbox items, saves them, and acks each item. |
| External tools | `vips` + `libheif` (optional, for HEIC conversion), `xdg-open`, Tailscale (recommended). |

---

## 3. Configuration

Path: `$XDG_CONFIG_HOME/mailcat/config.json` (default `~/.config/mailcat/config.json`), mode `0600`. Created by `mailcat init`. The server refuses to start if permissions aren't `0600` or if `listen` binds a wildcard (`0.0.0.0`, `[::]`, `:port`).

| Key | Type | Default | Meaning |
|---|---|---|---|
| `listen` | `string[]` | `["127.0.0.1:8766"]` | Specific `host:port` addresses to bind. |
| `token` | `string` | 32 random bytes, base64url | Bearer token required on authenticated routes. |
| `inbox_dir` | `string` | `$XDG_DOWNLOAD_DIR/mailcat` or `~/Downloads/mailcat` | Where received files land. |
| `outbox_dir` | `string` | `$XDG_STATE_HOME/mailcat/outbox` | Items queued for the phone. |
| `max_upload_bytes` | `int` | `4294967296` (4 GiB) | Per-request upload body limit. |
| `outbox_ttl` | `duration` | `"24h"` | Items older than this are ignored and pruned. |
| `prune_interval` | `duration` | `"15m"` | How often the background pruner runs. |
| `delete_on_pull` | `bool` | `false` | Treat every outbox item as `--once`. |
| `heic_format` | `enum` | `"png"` | `keep`, `png`, `jpeg`, `avif`. |
| `jpeg_quality` | `int` | `90` | Quality used when `heic_format` is `jpeg` (1–100). |
| `keep_heic` | `bool` | `false` | Move original HEICs to `inbox_dir/.originals/` instead of deleting them. |
| `convert_workers` | `int` | `1` | Max concurrent `vips` processes. |

Durations use Go `time.ParseDuration` syntax (`"15m"`, `"24h"`, etc.). Unknown JSON keys are rejected.

---

## 4. Filesystem layout

```text
inbox_dir/
  IMG_0412.jpg
  report.pdf
  .partial-<rand>           # in-flight writes; cleaned up on startup
  .originals/IMG_0412.HEIC  # only when keep_heic is true
outbox_dir/
  <id>/
    <filename>
    meta.json
  .tmp-<id>/                # staging dir; ignored by readers and pruner
```

### 4.1 Inbox publish protocol

1. Stream bytes to `inbox_dir/.partial-<rand>`, then `fsync(2)` and close.
2. Publish via `link(2)` to `name.ext`, then `name (1).ext`, `name (2).ext`, … until `link` doesn't return `EEXIST` (up to 1000 attempts).
3. Remove the `.partial-*` file (always, on both success and failure).

Because `link(2)` fails atomically on `EEXIST`, concurrent uploads of the same filename never clobber each other and no file is ever visible under its final name until complete. HEIC conversion outputs use the same protocol.

### 4.2 Outbox items

- **ID:** 16 lowercase hex digits of `UnixNano` + 8 random hex digits (24 chars, `^[0-9a-f]{24}$`). Alphabetical directory sort = chronological order (oldest first).
- **`meta.json`:**
  ```json
  {"name": "notes.pdf", "size": 48213, "created": "2026-11-20T11:33:00Z", "once": false, "acked_at": null}
  ```
- **Creation (`OutboxAdd`):** create `.tmp-<id>/`, hardlink the source file in (falling back to streaming copy + `fsync` on `EXDEV`), write `meta.json`, then atomically `rename(".tmp-<id>", "<id>")`.
- **Updates (`OutboxAck`):** write to a temp file inside `<id>/`, `fsync`, and `rename` over `meta.json`.

### 4.3 Filename sanitisation

Applied to every uploaded filename:
- Strip invalid UTF-8, take `filepath.Base`, strip `/`, `\`, and control characters (including NUL).
- Strip leading dots (`.hidden` → `hidden`; `.` and `..` become empty).
- Truncate to 255 bytes on a UTF-8 rune boundary while preserving the extension.
- If nothing survives, fall back to `mailcat-YYYYMMDD-HHMMSS.<ext>`, deriving `<ext>` from `Content-Type` via `mime.ExtensionsByType` (`.bin` if unknown).

---

## 5. HTTP API

Responses are JSON unless noted. Errors use `{"error": "<message>"}`. Authenticated routes require `Authorization: Bearer <token>`, compared with `crypto/subtle.ConstantTimeCompare`. Because iOS Shortcuts ignores HTTP status codes, clients check the response body.

| Method | Path | Auth | Success | Errors |
|---|---|---|---|---|
| `GET` | `/health` | no | `200` `ok` (`text/plain`) | |
| `POST` | `/upload` | yes | `200` ([5.1](#51-post-upload)) | 400, 401, 413, 500 |
| `GET` | `/outbox` | yes | `200` ([5.2](#52-get-outbox)) | 401, 500 |
| `GET` | `/outbox/{id}` | yes | `200`/`206` file bytes | 401, 404, 500 |
| `POST` | `/outbox/{id}/ack` | yes | `200` ([5.3](#53-get-outboxid-and-post-outboxidack)) | 401, 404, 500 |

### 5.1 `POST /upload`

- Expects `multipart/form-data` with one or more `file` parts (other form fields are ignored).
- Streams via `MultipartReader` wrapped in `http.MaxBytesReader(max_upload_bytes)` — never buffers a whole file in RAM.
- Each part is sanitised ([4.3](#43-filename-sanitisation)) and published ([4.1](#41-inbox-publish-protocol)).
- HEIC parts (`.heic`/`.heif` or `image/heic`/`image/heif`) are queued for background conversion ([7](#7-heic-conversion)) unless `heic_format` is `"keep"`. The response returns immediately without waiting for `vips`:
  ```json
  {"saved": [{"name": "IMG_0412.HEIC", "converting": true}]}
  ```
- Mid-stream failure leaves already-published parts on disk and returns `500` with both `saved` and `error`. Oversize bodies return `413` with no leftover partial files.

### 5.2 `GET /outbox`

- Reads `outbox_dir` fresh on every request (no cache), returning oldest-first JSON (`[]` when empty).
- Ignores `.tmp-*` and expired items; hides acked items unless `?all=1` is passed:
  ```json
  [{"id": "18f3...", "name": "notes.pdf", "size": 48213, "created": "2026-11-20T11:33:00Z", "once": false, "acked": false}]
  ```

### 5.3 `GET /outbox/{id}` and `POST /outbox/{id}/ack`

- `id` is validated against `^[0-9a-f]{24}$` before touching the filesystem; invalid, missing, or expired IDs return `404`.
- Downloads stream via `http.ServeContent` (supports `Range` / `206` and `Last-Modified`) with `Content-Disposition: attachment; filename*=UTF-8''<url-escaped-name>`.
- **`ack`:** if `once` or `delete_on_pull` is true, deletes `<id>/` and returns `{"status": "deleted"}`. Otherwise atomically sets `acked_at` and returns `{"status": "acked"}`. Acking an already-acked item is idempotent (`200`, preserves original `acked_at`).
- Clients ack only *after* saving, giving at-least-once delivery.

---

## 6. CLI

| Command | Behaviour |
|---|---|
| `mailcat init [--force]` | Create `config.json` (`0600`) with a fresh token, create inbox/outbox dirs, print token. Refuses to overwrite without `--force`. |
| `mailcat serve` | Run the HTTP server in the foreground; clean stale partials and prune expired outbox items on startup. |
| `mailcat send [--once] <file>...` | Add files directly to `outbox_dir` (server need not be running). |
| `mailcat ls [--all]` | List outbox items: ID, name, size, age, state (`pending`, `once`, `pulled`). |
| `mailcat rm <id>... \| --all` | Delete specific outbox items or all published items. |
| `mailcat token` | Print the bearer token from `config.json`. |
| `mailcat version` | Print the binary version (`-v` / `--version`). |

Exit codes: `0` success, `1` runtime error, `2` usage error.

---

## 7. HEIC conversion

- Uses `vips copy` as an external process (`png`, `jpeg` with `[Q=<jpeg_quality>]`, or `avif`).
- Writes to `inbox_dir/.partial-<rand>.<ext>`, then publishes via [4.1](#41-inbox-publish-protocol).
- Only the primary image of a multi-image HEIC (e.g. Portrait mode) is converted; `libvips` preserves EXIF and ICC profiles natively.
- On success: deletes the original (or moves it to `inbox_dir/.originals/` if `keep_heic` is true) and sends a notification pointing at the converted file.
- On failure: keeps the original in place, logs the error, and sends a failure notification.
- Runs in a bounded pool of `convert_workers` goroutines with queue size `max(64, convert_workers*16)`. If the queue overflows during a huge bulk upload, overflow HEICs are kept intact unconverted rather than blocking uploads.

---

## 8. Notifications

- Uses one long-lived session D-Bus connection (`org.freedesktop.Notifications`) via `godbus` — no `notify-send`.
- Checks `GetCapabilities` on startup. When `actions` is supported, attaches `open` ("Open" → `xdg-open <path>`) and `show` ("Show in folder" → `org.freedesktop.FileManager1.ShowItems`, falling back to `xdg-open <dir>`). Otherwise includes the path in the notification body.
- Tracks notification ID → path in memory and cleans up entries on `NotificationClosed`.
- Multi-file uploads produce a single notification (`"Received N files"`) pointing at `inbox_dir`. Converting HEICs notify once conversion finishes.
- If no session D-Bus is available, notifications disable cleanly and transfers still succeed.

---

## 9. iOS Shortcuts

Both Shortcuts start with two Text variables: `Host` (e.g. `https://<host>.<tailnet>.ts.net`, no trailing slash or space) and `Token`. Ready-made templates and full build steps live in [shortcuts/README.md](../shortcuts/README.md).

### 9.1 Send to mailcat
- Share Sheet action accepting Images, Media, Files, PDFs.
- For each item in Shortcut Input: `POST [Host]/upload` (Form body, File field `file`, `Authorization: Bearer [Token]`). If response text doesn't contain `saved`, show alert and stop.
- Notify `"Sent N to mailcat"`.

### 9.2 Get from mailcat
- `GET [Host]/outbox` with auth header; if empty, notify `"Nothing waiting"` and stop.
- For each item (`id`, `name`): `GET [Host]/outbox/<id>`.
  - Media (`\.(jpe?g|png|heic|heif|gif|mov|mp4|avif)$`, case-insensitive): pass directly to **Save to Photo Album**.
  - Everything else: **Set Name** to `name` (without double-appending extension), then **Save File** to `Files/mailcat` (no overwrite).
  - `POST [Host]/outbox/<id>/ack` only after saving succeeds.
- Notify `"Got N from mailcat"`.

---

## 10. Deployment and security

### 10.1 Network modes

| Mode | `listen` | `Host` in Shortcuts | Transport security |
|---|---|---|---|
| Tailscale *(recommended)* | `["127.0.0.1:8766"]` + `tailscale serve --bg 8766` | `https://<host>.<tailnet>.ts.net` | WireGuard + TLS |
| LAN / hotspot | specific interface IPs (e.g. `192.168.1.20:8766`) | `http://<host>.local:8766` | Wi-Fi link encryption only |

### 10.2 Threat model

- The bearer token is the sole credential. In LAN mode it travels over plaintext HTTP inside Wi-Fi; Tailscale mode encrypts it end-to-end (WireGuard + TLS) and leaves no externally bound socket.
- Path traversal is blocked by filename sanitisation ([4.3](#43-filename-sanitisation)) and strict outbox ID validation ([5.3](#53-get-outboxid-and-post-outboxidack)).
- Memory and disk abuse are bounded by `max_upload_bytes`, streaming I/O, `GOMEMLIMIT`, `MemoryMax`, and the bounded conversion pool.
- Out of scope: a compromised local Linux user account or unlocked iPhone.

### 10.3 `systemd` user unit

Shipped in [dist/mailcat.service](../dist/mailcat.service):

```ini
[Unit]
Description=mailcat file transfer
After=graphical-session.target

[Service]
ExecStart=%h/.local/bin/mailcat serve
Restart=on-failure
Nice=10
IOSchedulingClass=idle
MemoryMax=256M
Environment=GOMEMLIMIT=64MiB
NoNewPrivileges=yes
PrivateTmp=yes
ProtectSystem=strict
ReadWritePaths=%h/Downloads/mailcat %h/.local/state/mailcat
RestrictAddressFamilies=AF_INET AF_INET6 AF_UNIX
RestrictRealtime=yes
RestrictSUIDSGID=yes
LockPersonality=yes
SystemCallArchitectures=native
UMask=0027

[Install]
WantedBy=graphical-session.target
```

Ensure `DBUS_SESSION_BUS_ADDRESS` and `WAYLAND_DISPLAY` (or `DISPLAY`) are present in `systemctl --user show-environment` so notifications and `xdg-open` work from the unit.

---

## 11. Future work

- `mailcat doctor` / `mailcat pair` (QR code) / `mailcat token --rotate` for easier setup and rotation.
- Optional Tailscale identity auth (`Tailscale-User-Login`) when bound strictly to loopback.
- Per-device acknowledgement (`X-Device` header).
- Push notification to the phone on `mailcat send` (self-hosted `ntfy`).
- Clipboard sync (`POST /clip`, `GET /clip`) via `wl-copy`/`wl-paste`.
- Socket activation (`mailcat.socket`, idle exit) and progress notifications via `replaces_id`.
