# lur — Linux Userdata Recovery

[![CI & Release](https://github.com/lnxgrm/lur/actions/workflows/release.yml/badge.svg)](https://github.com/lnxgrm/lur/actions/workflows/release.yml)
[![License: MIT](https://img.shields.io/badge/License-MIT-green.svg)](LICENSE)
![AI-Assisted](https://img.shields.io/badge/development-AI--assisted-blue)

> **AI-Assisted Project:** `lur` was designed, implemented, tested, and documented with AI assistance alongside human review and verification.

`lur` is a lightweight Linux (Fedora-first) backup and bare-metal recovery CLI built on top of [`restic`](https://restic.net/) and [`rclone`](https://rclone.org/). It combines encrypted file backups with a declarative system manifest (`manifest.yaml`) so you can restore packages, Flatpaks, desktop settings, user systemd units, and `$HOME` data onto a fresh OS installation in two steps.

## Key Features

- **Dual-Layer Snapshots:** Backs up `$HOME` files together with an exported `manifest.yaml` (user-installed `dnf5` packages & repos, Flatpak apps/remotes, GNOME `dconf` / KDE configs, and `systemd --user` units).
- **Multi-Target Split Backups:** Route a `full` Smart-Home backup to fast local storage or a rootless SMB NAS while sending an `essentials` subset (configs, dotfiles, SSH/GPG keys, `Documents`, `manifest.yaml`) to Google Drive.
- **Rootless Transports:** Connects to SMB shares and Google Drive directly via `rclone` without kernel CIFS mounts or `root` privileges.
- **Safe Restores:** Supports cross-username `$HOME` mapping, `--dry-run`, selective module filters (`--only`, `--skip`, `--path`), conflict backups (`~/.lur-backup/<timestamp>/`), SSH/GPG permission repair, and SELinux `restorecon`.
- **Self-Updating & Automated:** Built-in `systemd --user` backup/update timers and SHA-256-verified binary self-updates (`lur update`) from GitHub Releases.

## Quick Start

### 1. Install `lur`

```bash
curl -fsSL https://raw.githubusercontent.com/lnxgrm/lur/main/scripts/bootstrap.sh | bash
```

Requires `restic` (and `rclone` for SMB/Google Drive targets). See [Getting Started](docs/getting-started.md) for prerequisites, GNOME Keyring secret setup, and manual builds.

### 2. Configure a Backup Target

```bash
# Rootless SMB NAS (full profile by default)
lur target add smb nas \
  --uri "smb://backup@nas.example.local/backups/lur" \
  --smb-password-command "secret-tool lookup service lur-smb target nas" \
  --password-command "secret-tool lookup service lur target nas" \
  --default --init

# Google Drive (essentials profile by default)
lur target add gdrive cloud \
  --path "Backups/lur" \
  --client-id "YOUR_CLIENT_ID" \
  --client-secret "YOUR_CLIENT_SECRET" \
  --password-command "secret-tool lookup service lur target cloud" \
  --init
```

### 3. Back Up & Automate

```bash
lur doctor          # Verify dependencies, permissions, and targets
lur backup          # Back up to all enabled targets (or --target nas)
lur list            # List snapshots
lur schedule enable --auto-update
```

### 4. Restore on a Fresh System

```bash
curl -fsSL https://raw.githubusercontent.com/lnxgrm/lur/main/scripts/bootstrap.sh | \
  bash -s -- --smb "smb://backup@nas.example.local/backups/lur"
```

## Documentation

- [Getting Started & Configuration](docs/getting-started.md) — installation, credential setup, SMB/Google Drive targets, `lur.yaml` reference, scheduling, and fresh-system recovery.
- [Architecture & Internals](docs/architecture.md) — dual-layer backup design, `manifest.yaml` schema, profiles & Smart-Home excludes, provider modules, rootless transports, and security model.
- [CI, Releases & Self-Updates](docs/ci-and-updates.md) — GitHub Actions release pipeline, SHA-256 asset verification, `lur update`, automated timers, and `bootstrap.sh`.

## Development

Unit, integration, and Fedora end-to-end tests run isolated inside Podman containers:

```bash
make test       # go vet, go test -race across all packages
make e2e        # Full Fedora backup/restore E2E test in Podman
make build-bin  # Build local binary into bin/lur
```

## License

Released under the [MIT License](LICENSE).
