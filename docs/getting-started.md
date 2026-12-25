# Getting Started & Configuration

This guide walks through installing `lur`, managing repository credentials securely, configuring Local, SMB, and Google Drive targets, scheduling automated runs, and restoring onto a newly installed Linux system.

---

## 1. Prerequisites

| Dependency | Required For | Fedora Install |
| --- | --- | --- |
| `restic` | All backup and restore operations | `sudo dnf install restic` |
| `rclone` | `smb`, `gdrive`, and `rclone` targets | `sudo dnf install rclone` |
| `curl`, `tar`, `sha256sum` | `bootstrap.sh` installation | Pre-installed on Fedora |
| `libsecret` (`secret-tool`) | Optional GNOME Keyring password lookup | `sudo dnf install libsecret` |
| `dnf5`, `flatpak`, `dconf`, `systemctl` | System state export/restore (auto-detected) | Pre-installed on Fedora Workstation |

Verify the installed environment at any time with:

```bash
lur doctor
```

---

## 2. Installation

### Option A: Release Bootstrap Script (Recommended)

`scripts/bootstrap.sh` detects your architecture (`amd64` / `arm64`), fetches `latest.json` from GitHub Releases, downloads the static platform binary (`lur-linux-<arch>`), verifies its SHA-256 digest, and installs `lur` to `~/.local/bin/lur` (or a custom `--install-dir`):

```bash
curl -fsSL https://raw.githubusercontent.com/lnxgrm/lur/main/scripts/bootstrap.sh | bash
```

Useful flags:

- `--install-dir <dir>` — override the destination directory.
- `--release-url <url>` (or `--url <url>`) — download from a custom mirror instead of GitHub Releases.

### Option B: Build from Source

Requires Go 1.24+ (or Podman via `make`):

```bash
git clone https://github.com/lnxgrm/lur.git
cd lur
make build-bin
install -m 0755 bin/lur ~/.local/bin/lur
```

---

## 3. Secrets & Credentials

`lur` never writes repository or SMB passwords into `lur.yaml` and never passes secrets as command-line arguments. You can supply passwords via:

1. **Password command (`password_command` / `smb.password_command`)** — recommended; integrates cleanly with GNOME Keyring (`secret-tool`), `pass`, or `bw`.
2. **Password file (`password_file` / `smb.password_file`)** — must have strict permissions (`0600` or `0400`); `lur` refuses to read world- or group-readable secret files.
3. **Environment variables** — e.g. `RESTIC_PASSWORD`, `RESTIC_PASSWORD_FILE`, `RESTIC_PASSWORD_COMMAND`, `LUR_SMB_PASSWORD`, `LUR_SMB_PASSWORD_FILE` (see [`.env.example`](../.env.example)), or an `env_file` (`0600`/`0400`) referenced per target.
4. **Interactive terminal prompt** — when running interactively without a configured secret source.

### Storing Secrets in GNOME Keyring

```bash
secret-tool store --label="lur repo password (nas)" service lur target nas
secret-tool store --label="lur smb password (nas)" service lur-smb target nas
```

> [!TIP]
> Ensure the keyring unlocks automatically at login (standard on Fedora Workstation) so `systemd --user` timers can retrieve passwords unattended. If your workflow relies on an unlocked session or headless server, use a `0600` password file instead.

---

## 4. Configuring Backup Targets

`lur` stores its configuration at `$XDG_CONFIG_HOME/lur/lur.yaml` (default `~/.config/lur/lur.yaml`, mode `0600`). You can define multiple named targets and assign different backup profiles to each.

### SMB / NAS Target (`full` Profile)

`lur` accesses SMB shares **rootlessly** through `rclone` (`rclone:lursmb:...`). No `/etc/fstab` entry or `mount.cifs` privilege is needed.

```bash
lur target add smb nas \
  --uri "smb://backup@nas.example.local/backups/lur" \
  --smb-password-command "secret-tool lookup service lur-smb target nas" \
  --password-command "secret-tool lookup service lur target nas" \
  --default \
  --init
```

URI syntax: `smb://[domain;]user@host[:port]/share[/subpath]`.

### Google Drive Target (`essentials` Profile)

By default, `gdrive` targets use the `essentials` profile—backing up `manifest.yaml`, top-level dotfiles, `~/.config`, `~/.ssh`, `~/.gnupg`, keyrings, Flatpak configs, GNOME extensions, `~/.local/bin`, `~/.local/share/applications`, and `~/Documents`, while skipping large media or game directories so off-site backups and emergency travel restores stay fast.

1. **Create a Desktop OAuth Client ID in Google Cloud Console** (recommended so you avoid shared rate limits):
   - Open Google Cloud Console → **APIs & Services** → **Enabled APIs** and enable the **Google Drive API**.
   - Configure the **OAuth consent screen** (External, add your Google account under **Test users**).
   - Under **Credentials** → **Create Credentials** → **OAuth client ID**, choose **Desktop app**.
2. **Add and authorize the target:**

```bash
lur target add gdrive cloud \
  --path "Backups/lur" \
  --client-id "YOUR_CLIENT_ID" \
  --client-secret "YOUR_CLIENT_SECRET" \
  --password-command "secret-tool lookup service lur target cloud" \
  --init
```

`lur` runs `rclone authorize "drive"` and writes an isolated `0600` config to `~/.config/lur/rclone.conf`.

Already have an existing `rclone` Google Drive remote configured? Reuse it with `--system-rclone-remote <remote-name>`.

### Local Disk / External USB Target

```bash
lur target add local usb \
  --uri "/run/media/$USER/BackupDrive/lur" \
  --password-file ~/.config/lur/usb.pass \
  --init
```

### Generic `rclone` Target (SFTP, WebDAV, OneDrive, etc.)

```bash
lur target add rclone sftpbox \
  --remote my-sftp-remote \
  --path "backups/lur" \
  --password-command "secret-tool lookup service lur target sftpbox" \
  --init
```

### Managing Targets

```bash
lur target list             # Show configured targets, profiles, and status
lur target test nas         # Verify connectivity and Restic repo access
lur target remove sftpbox   # Remove a target from lur.yaml (remote data untouched)
```

---

## 5. `lur.yaml` Reference

Example multi-target configuration (`~/.config/lur/lur.yaml`):

```yaml
version: 1
default_target: nas

targets:
  nas:
    type: smb
    profile: full
    enabled: true
    password_command: "secret-tool lookup service lur target nas"
    smb:
      host: nas.example.local
      port: 445
      share: backups
      path: lur
      user: backup
      domain: ""
      password_command: "secret-tool lookup service lur-smb target nas"

  cloud:
    type: gdrive
    profile: essentials
    enabled: true
    password_command: "secret-tool lookup service lur target cloud"
    gdrive:
      remote_name: lur-gdrive
      path: Backups/lur
      tps_limit: 8
      use_system_rclone_config: false

backup:
  mode: smart-home          # smart-home | allowlist
  exclude_dev_artifacts: true
  exclude_caches: true
  include: []
  exclude: []
  modules:
    packages: true
    flatpak: true
    desktop: true
    systemd_user: true
    files: true

retention:
  enabled: true
  keep_daily: 7
  keep_weekly: 4
  keep_monthly: 6
  prune: true

restore:
  conflict_strategy: backup # backup | overwrite | skip

schedule:
  on_calendar: daily
  randomized_delay: 30m
  notify_on_failure: true

update:
  release_url: ""           # Defaults to GitHub Releases latest/download
  auto: false
  on_calendar: weekly
  randomized_delay: 1h

# Optional global (or per-target) Restic/Rclone tuning overrides:
# performance:
#   compression: auto       # auto | fastest | better | max | off (default: max for gdrive, auto otherwise)
#   read_concurrency: 4     # concurrent file reads during backup
#   pack_size_mib: 32       # target pack size in MiB (default: 32 remote, 16 local)
#   connections: 12         # concurrent rclone connections (default: 12 smb, 8 gdrive/rclone)
```

> [!TIP]
> Run `lur doctor` at any time to verify repository connectivity as well as active client-side encryption (`restic repo v2`, `AES-256-CTR + Poly1305-AES`, `scrypt` KDF, and active key count).

---

## 6. Daily Usage

### Running Backups

```bash
# Back up to all enabled targets (e.g. nas + cloud)
lur backup

# Back up to a single target and skip retention pruning
lur backup --target nas --no-prune

# Preview without modifying repository data
lur --dry-run backup --target cloud

# Disable live progress bars/spinners (useful in custom scripts)
lur --no-progress backup
```

Interactive terminals display numbered phases with a live single-line progress bar and spinner on `stderr`; non-interactive runs (`systemd --user`, pipes) automatically fall back to throttled plain status lines.

### Inspecting Snapshots

```bash
# List snapshots with logical size and file count
lur list
lur list --target cloud

# Inspect manifest summary + directory storage breakdown
lur inspect
lur inspect a1b2c3d4 --target nas

# Drill down deeper into a subdirectory and find the largest individual files
lur inspect --depth 2 --path .var/app --largest-files 10

# Include physical deduplicated/compressed repository stats (restic stats --mode raw-data)
lur inspect --repo-stats

# List exact captured packages, Flatpak apps, GNOME extensions, and user systemd units
lur inspect --packages --flatpak --extensions --systemd
```

---

## 7. Automated Backups & Updates

`lur` generates user-level systemd units (`~/.config/systemd/user/lur-backup.{service,timer}` and optionally `lur-update.{service,timer}`):

```bash
# Enable daily backup timer (default target unless --target is specified) + weekly self-updates
lur schedule enable --auto-update

# Check timer state and next scheduled triggers
lur schedule status

# Disable all lur timers
lur schedule disable
```

> [!NOTE]
> `lur schedule enable` enables `--now` on the user timers. On multi-user or headless machines where timers should fire while logged out, enable lingering once via `loginctl enable-linger "$USER"`.

---

## 8. Fresh-System Recovery

On a newly installed Fedora/Linux system, you do not need an existing `lur.yaml` to restore.

### Guided Bootstrap Recovery

Pass your backup target directly to `bootstrap.sh`:

```bash
# Restore from SMB NAS
curl -fsSL https://raw.githubusercontent.com/lnxgrm/lur/main/scripts/bootstrap.sh | \
  bash -s -- --smb "smb://backup@nas.example.local/backups/lur"

# Restore from Google Drive (emergency / travel restore)
curl -fsSL https://raw.githubusercontent.com/lnxgrm/lur/main/scripts/bootstrap.sh | \
  bash -s -- --gdrive "Backups/lur" --gdrive-client-id "YOUR_CLIENT_ID"

# Restore from an existing local/restic URI
curl -fsSL https://raw.githubusercontent.com/lnxgrm/lur/main/scripts/bootstrap.sh | \
  bash -s -- --repo "/run/media/$USER/BackupDrive/lur"
```

### Two-Stage Restore Workflow

When running `lur restore` manually or via `bootstrap.sh`:

1. **Inspection & Plan:** `lur` reads the snapshot's `manifest.yaml`, detects `$HOME` differences if your username changed on the new machine, and prints what will be restored.
2. **Confirmation & Execution:**
   - Restores repositories and system packages (`dnf5`), Flatpak remotes & applications (`flatpak`).
   - Restores `$HOME` files via `restic restore` (backing up any existing conflicting files to `~/.lur-backup/<YYYYMMDD-HHMMSS>/` when `--conflict backup` is active).
   - Imports desktop settings (`dconf load /`, KDE configs) and re-enables `systemd --user` units.
   - Runs post-restore hooks: enforces `0700`/`0600`/`0644` permissions on `~/.ssh` and `~/.gnupg` and runs `restorecon -R "$HOME"` when SELinux is enforcing.

### Selective Restore Flags

```bash
# Preview everything without writing files or installing packages
lur --dry-run restore --target nas

# Restore only packages and Flatpaks
lur restore --only packages,flatpak -y

# Restore everything except desktop settings
lur restore --skip desktop

# Restore only specific subpaths inside $HOME
lur restore --path Documents --path .config/nvim

# Handle file conflicts explicitly (backup | overwrite | skip)
lur restore --conflict backup
```
