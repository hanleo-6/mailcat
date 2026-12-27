# AGENTS.md

Repo guidelines for coding agents working on `mailcat`.

## Architecture & source of truth
- Read [docs/SPEC.md](docs/SPEC.md) for the HTTP API, config schema, atomic publish protocols, and threat model. Keep `docs/SPEC.md` in sync when changing behaviour.
- Package boundaries:
  - `cmd/mailcat` — thin CLI dispatch (`flag` package, exit codes `0` ok / `1` runtime / `2` usage).
  - `internal/config` — XDG paths, `0600` permission enforcement, config validation.
  - `internal/store` — all inbox & outbox filesystem invariants (no HTTP imports).
  - `internal/convert` — bounded `vips` HEIC conversion worker pool.
  - `internal/notify` — session D-Bus notifications (`godbus/dbus/v5`) with no-op headless fallback.
  - `internal/server` — HTTP handlers, constant-time bearer auth, background outbox pruner.

## Non-negotiable invariants
- **Minimal dependencies:** Go 1.22+ stdlib plus `github.com/godbus/dbus/v5` only.
- **No wildcard binds:** reject `0.0.0.0`, `[::]`, and `:port` in `listen`.
- **Atomic filesystem operations:** inbox uses `.partial-*` + `fsync` + `link(2)` no-clobber; outbox uses `.tmp-<id>/` + `rename(2)` and temp-file + `rename(2)` for `meta.json`.
- **Input validation:** sanitise all uploaded filenames; validate outbox IDs (`^[0-9a-f]{24}$`) before touching disk.

## Verification
Run `make check` (`golangci-lint fmt`, `golangci-lint run`, `go test -race ./...`) before finishing any code change.
