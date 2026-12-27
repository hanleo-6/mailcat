# Security Policy

## Reporting a Vulnerability

If you find a security issue in `mailcat` (path traversal, auth bypass, symlink/race bugs, etc.), please **do not** open a public GitHub issue.

Report it privately via **GitHub Security Advisories** (**Security → Advisories → Report a vulnerability** on this repository).

## Running `mailcat` Safely

- Definitely prefer Tailscale HTTPS mode, so your bearer token isn't sent over plaintext HTTP and socket isn't exposed on your Wi-Fi interface.
- Keep in mind your Shortcuts on your iOS device have your token filled in.

## Threat Model

- **In scope:** unauthenticated access, path traversal on uploads or outbox IDs, overwriting existing inbox files, and memory exhaustion from large uploads.
- **Out of scope:** compromised local Linux user account or unlocked iPhone.
- Full details in [docs/SPEC.md](docs/SPEC.md#102-threat-model).
