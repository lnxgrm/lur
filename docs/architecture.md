# Architecture & Internals

`lur` is designed around a **dual-layer recovery model**: files are encrypted, deduplicated, and stored by `restic`, while declarative system state is captured in a versioned `manifest.yaml` inside the same snapshot. Together with profile-based multi-target routing, this lets you keep full local/NAS backups alongside lightweight off-site cloud backups in a single tool.

---

## 1. High-Level Data Flow

```mermaid
flowchart LR
    subgraph Local["Source Linux System ($HOME + System State)"]
        Providers["Providers (dnf5, flatpak, gnome, kde, systemd-user)"]
        Staging["Staging Dir (~/.local/share/lur/manifest)"]
        Home["$HOME Files"]
    end

    subgraph Core["lur Backup Engine"]
        Profile["Profile Filter (full | essentials | custom)"]
        Engine["Restic CLI Wrapper + Exclude Rules"]
    end

    subgraph Targets["Backup Targets"]
        NAS["SMB / Local (full profile)"]
        GDrive["Google Drive / rclone (essentials profile)"]
    end

    Providers -->|"manifest.yaml, dconf.ini, repos/"| Staging
    Staging --> Profile
    Home --> Profile
    Profile --> Engine
    Engine -->|"rclone:lursmb:... (env-only auth)"| NAS
    Engine -->|"rclone:lur-gdrive:... (0600 rclone.conf)"| GDrive
```

---

## 2. Unified Restic Repository & `manifest.yaml`

Every `lur` snapshot is a standard `restic` snapshot containing:

1. **Staged declarative state** under `~/.local/share/lur/manifest/`:
   - `manifest.yaml` (`schema_version: 1`)
   - `dconf.ini` (exported GNOME `dconf` settings)
   - `repos/` (copied third-party `/etc/yum.repos.d/*.repo` definitions)
2. **Filtered `$HOME` filesystem tree** according to the target's active profile.

Keeping the manifest inside the same encrypted `restic` snapshot avoids out-of-band state drift: any historical snapshot (`lur inspect <id>`) contains the exact packages, Flatpaks, and config files from that point in time.

### `manifest.yaml` Schema (v1)

Key sections written by `internal/manifest/schema.go`:

- `schema_version` (`1`), `created_at`, `host`, `home_dir`, `distro` (`id`, `version`, `name`).
- `packages`: `manager` (`dnf5`), `user_installed` package list, `repo_files` paths.
- `flatpak`: `system_remotes`, `user_remotes`, `system_apps`, `user_apps`.
- `desktop`: `environment` (`gnome`, `kde`, `other`), `dconf_dump_file`, `gnome_extensions`, `kde_config_files`.
- `systemd_user`: `enabled_units`.

### Snapshot Tags

Each snapshot is tagged deterministically so backups remain queryable across machines and targets:

- `lur`
- `lur:schema=1`
- `lur:host=<hostname>`
- `lur:distro=<distro-id>`
- `lur:home=<home-dir>`
- `lur:target=<target-name>`
- `lur:profile=<full|essentials|custom>`

---

## 3. Target Profiles & Smart-Home Filtering

`lur` supports three backup profiles per target (`internal/config/config.go`):

| Profile | Default For | Included Scope |
| --- | --- | --- |
| `full` | `local`, `smb`, `rclone` | Full `$HOME` using Smart-Full-Home exclude rules (`--exclude-caches`, `.nobackup`, dev artifacts). |
| `essentials` | `gdrive` | High-value config/docs subset only: manifest staging dir, top-level dotfiles (excluding transient history/auth files), `.config`, `.ssh`, `.gnupg`, `.local/share/keyrings`, `.local/share/flatpak/overrides`, `.var/app`, `.local/share/gnome-shell/extensions`, `.local/bin`, `.local/share/applications`, `Documents`, plus any `target.include`. |
| `custom` | User-defined | Explicit `target.include` paths (always retaining the manifest staging dir) combined with global/target excludes. |

### Smart-Full-Home Excludes (`DefaultExcludes`)

To keep `full` snapshots compact without manual maintenance, `lur` always skips ephemeral caches, VM/container images, and game downloads:

- `.cache/**`, `.local/share/Trash/**`, `.cache/lur/**`, `.lur-backup/**`
- `.local/share/containers/**`, `.local/share/libvirt/**`, `.local/share/gnome-boxes/**`
- `.local/share/Steam/steamapps/**`
- Browser & app caches (`.var/app/*/cache/**`, `.var/app/*/config/*/Cache/**`, `.var/app/*/config/*/{Code Cache,GPUCache,CachedData,Service Worker,Crashpad}/**`, `.mozilla/firefox/*/storage/default/**`, `.mozilla/firefox/*/cache2/**`, `.config/*/Cache/**`, `.config/*/{Code Cache,GPUCache,Dawn*Cache,CachedData,CachedExtensionVSIXs,Service Worker,Crashpad}/**`, plus Chrome/Chromium/Code/VSCodium caches)
- Restic cache detection (`--exclude-caches` for `CACHEDIR.TAG` directories and `--exclude-if-present .nobackup`)
- Developer build artifacts (when `backup.exclude_dev_artifacts: true`): `**/node_modules`, `**/.venv`, `**/__pycache__`, `**/target/debug`, `**/target/release`

---

## 4. Provider Modules (`internal/provider/`)

Providers implement modular export/restore interfaces (`PackageProvider`, `FlatpakProvider`, `DesktopProvider`, `SystemdUserProvider`) registered in `internal/provider/registry.go`:

| Module | Export Behavior | Restore Behavior |
| --- | --- | --- |
| `dnf5` | Queries `dnf5 repoquery --userinstalled` and copies non-default `.repo` files from `/etc/yum.repos.d/`. | Restores repo files (via `sudo` when needed) and runs `sudo dnf5 install -y --skip-unavailable ...`. |
| `flatpak` | Captures user/system remotes and installed application IDs (`flatpak remotes`, `flatpak list --app`). | Re-adds remotes (`--if-not-exists`) and installs missing apps (`flatpak install -y --noninteractive`). |
| `gnome` | Runs `dconf dump /` into `dconf.ini` and lists enabled/installed extensions via `gnome-extensions`. | Runs `dconf load /` and prints/enables recorded extensions. |
| `kde` | Records existing KDE configuration files (`kdeglobals`, `kwinrc`, `plasmarc`, etc.). | Ensures restored KDE configs are preserved alongside `$HOME` files. |
| `systemd_user` | Lists enabled units via `systemctl --user list-unit-files --state=enabled`. | Re-enables recorded user units (`systemctl --user enable ...`), skipping missing unit files gracefully. |
| `postrestore` | — | Sets `0700` on `~/.ssh` & `~/.gnupg`, `0644` on `*.pub`/`known_hosts*`, `0600` on private keys/configs, and runs `restorecon -R "$HOME"` when SELinux is enforcing. |

---

## 5. Rootless Transports (`internal/target/`)

### SMB (`rclone:lursmb`)

Instead of requiring root privileges or kernel `cifs.ko` mounts:

1. `lur` parses `smb://[domain;]user@host[:port]/share[/subpath]` (or structured `smb:` config in `lur.yaml`).
2. The resolved SMB password is fed on **stdin** to `rclone obscure -` (never passed on CLI args).
3. `RCLONE_CONFIG_LURSMB_*` environment variables are injected solely into the child `restic` process (`restic -r rclone:lursmb:<share>/<path>`).

### Google Drive (`rclone:lur-gdrive`)

1. Uses an isolated `rclone.conf` at `$XDG_CONFIG_HOME/lur/rclone.conf` (enforced `0600`/`0400`) unless `use_system_rclone_config: true` is set.
2. Applies `RCLONE_TPSLIMIT` (default `8`) to prevent Google Drive API throttling errors during initial uploads or prunes.

---

## 6. Restore Semantics

During `lur restore`:

1. **Staging Extraction:** `lur` first restores `~/.local/share/lur/manifest` into a temporary staging workspace to read `manifest.yaml` before modifying the live system.
2. **Cross-Username `$HOME` Mapping:** If the snapshot's recorded `home_dir` differs from the current `$HOME` (e.g., `/home/alice` → `/home/bob`), `lur` extracts files into a temporary directory and relocates the snapshot's home subtree cleanly into the active `$HOME`.
3. **Conflict Handling (`--conflict`):**
   - `backup` (default): moves existing destination files to `~/.lur-backup/<YYYYMMDD-HHMMSS>/` before writing restored files.
   - `overwrite`: replaces existing files in place.
   - `skip`: keeps existing local files untouched.

---

## 7. Security Model

- **Client-side end-to-end encryption:** All snapshot data, file names, and `manifest.yaml` contents are encrypted locally by `restic` (Repo v2: `AES-256-CTR` + `Poly1305-AES` AEAD, `scrypt` KDF) before reaching SMB shares or Google Drive. `lur doctor` and `lur inspect` query `restic cat config` and `restic key list --json` to verify active encryption format and keys.
- **No plaintext secrets in config or CLI arguments:** Passwords live in external secret commands, `0600`/`0400` password files, or child-only environment variables (`rclone obscure -` via `stdin`). Interactive repository initialization enforces a minimum 12-character passphrase with confirmation.
- **Strict directory & file permissions:** `CheckStrictFilePerm` rejects secret files, `env_file`s, or `rclone.conf` readable by group or others (`mode & 0077 != 0`), and local staging (`~/.local/share/lur`) and conflict-backup directories (`~/.lur-backup`) enforce `0700` permissions.
- **Signed/Verified binary updates:** `lur update` validates SHA-256 digests and runs a `--version` smoke test before atomically replacing the binary.
- **Performance tuning with zero plaintext leak:** Global or per-target `performance:` settings tune `--read-concurrency` (default `4`), `--pack-size` (`32` MiB remote / `16` MiB local), `--compression` (`max` on GDrive / `auto` elsewhere), `rclone.connections` (`12` SMB / `8` GDrive), and GDrive `--drive-chunk-size=64M --fast-list` while keeping all encryption client-side.
