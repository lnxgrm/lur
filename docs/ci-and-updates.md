# CI, Releases & Self-Updates

This document explains how `lur` builds and publishes releases automatically via GitHub Actions, how the built-in `lur update` command verifies and installs updates, and how `scripts/bootstrap.sh` handles initial installation and bare-metal recovery.

---

## 1. Architecture Overview

```
git push origin vX.Y.Z
        │
        ▼
GitHub Actions (.github/workflows/release.yml)
  ├── Job 1: test    ──► go vet + go test -race ./...
  └── Job 2: release ──► Cross-compile linux/amd64 & linux/arm64
                         Generate SHA256SUMS & latest.json
                         Publish GitHub Release + release assets
                                │
                                ▼
             Client (lur update / lur-update.timer / bootstrap.sh)
             └── Fetches latest.json + archive + SHA256SUMS via HTTPS
                 Verifies SHA-256 checksum & runs --version smoke test
                 Atomically replaces the lur binary
```

---

## 2. GitHub Actions Release Pipeline

The workflow in [`.github/workflows/release.yml`](../.github/workflows/release.yml) triggers on pushes to `main` and version tags `v*`.

### `test` Job (Every Push & Tag)

- Runs `go vet ./...`
- Runs `go test -race ./...`

### `release` Job (Tags `v*` Only)

1. Runs [`scripts/package-release.sh`](../scripts/package-release.sh) with `VERSION=${GITHUB_REF_NAME}`.
2. Cross-compiles static Go binaries (`CGO_ENABLED=0`) for `linux/amd64` and `linux/arm64` with version metadata injected via `-ldflags "-s -w -X github.com/lnxgrm/lur/internal/cli.Version=..."`.
3. Packages and publishes the following release assets under GitHub Releases (`https://github.com/lnxgrm/lur/releases/latest/download/`):
   - `lur_<version>_linux_amd64.tar.gz`
   - `lur_<version>_linux_arm64.tar.gz`
   - `SHA256SUMS`
   - `latest.json`

Example `latest.json`:

```json
{
  "version": "v0.1.0",
  "assets": {
    "linux_amd64": "lur_v0.1.0_linux_amd64.tar.gz",
    "linux_arm64": "lur_v0.1.0_linux_arm64.tar.gz"
  },
  "checksums": "SHA256SUMS"
}
```

### Publishing a New Release

```bash
git tag -a v0.2.0 -m "Release v0.2.0"
git push origin v0.2.0
```

Within a few minutes, GitHub Actions validates tests, builds the multi-arch tarballs, and publishes the release. You can also build release archives locally at any time with:

```bash
make package-release VERSION=v0.2.0
```

---

## 3. Client Self-Update (`lur update`)

Instead of cloning the repo and running `go build` on every machine, installed `lur` binaries update directly from GitHub Releases (or a custom mirror).

### Check Without Installing

```bash
lur update --check
```

Compares the running `lur` SemVer against `latest.json`. If a newer version is available, `lur` reports the target version and exits cleanly without modifying disk state.

### Download & Apply Update

```bash
lur update
```

Step-by-step verification in `internal/update/updater.go`:

1. Requests `latest.json` from `--url`, `$LUR_RELEASE_URL`, `update.release_url` in `lur.yaml`, or the default `https://github.com/lnxgrm/lur/releases/latest/download`.
2. Resolves asset URLs relative to the **final URL after HTTP 302 redirects** (`resp.Request.URL`) so GitHub's `/releases/latest/download/...` redirects work seamlessly without pinning version paths.
3. Compares SemVer tags (`vX.Y.Z`); exits if already up to date (unless `--force` is passed).
4. Downloads `SHA256SUMS` and `lur_<version>_linux_<arch>.tar.gz`.
5. Verifies the downloaded archive's SHA-256 digest against `SHA256SUMS`.
6. Extracts the binary into a temporary file inside the **same directory** as the current executable (ensuring an atomic same-filesystem `os.Rename`).
7. Sets mode `0755` and runs a `<tmp> --version` smoke test.
8. Atomically replaces the active `lur` binary.

> [!NOTE]
> If `lur` is installed system-wide in `/usr/local/bin/lur`, run `sudo lur update` or install per-user in `~/.local/bin/lur` so unprivileged updates succeed.

---

## 4. Automated Weekly Updates

Enable automated weekly self-updates alongside daily backups:

```bash
lur schedule enable --auto-update
```

This creates `~/.config/systemd/user/lur-update.timer` and `lur-update.service`:

- Runs `lur update` automatically (default schedule: `weekly`, `RandomizedDelaySec=1h`, configurable under `update:` in `lur.yaml`).
- Inspect timer status with `lur schedule status`.
- Disable timers with `lur schedule disable`.

---

## 5. Bootstrap & Recovery (`scripts/bootstrap.sh`)

`scripts/bootstrap.sh` serves two purposes:

1. **Initial install:** downloads `lur` + `SHA256SUMS` from GitHub Releases, verifies checksums, and installs to `/usr/local/bin` or `~/.local/bin`.
2. **Fresh-system recovery:** when passed `--repo`, `--smb`, or `--gdrive`, it immediately runs `lur doctor` and `lur restore` after installing the binary.

Common options:

- `--repo <uri>` — restore directly from an existing Restic URI
- `--smb <smb://...>` — restore from an SMB NAS target
- `--gdrive <path>` — restore from Google Drive (`--gdrive-client-id` / `--gdrive-client-secret` supported)
- `--release-url <url>` / `--url <url>` — custom release mirror base URL
- `--install-dir <dir>` — override binary installation path

---

## 6. Troubleshooting

### Permission Denied Replacing `/usr/local/bin/lur`

Either move `lur` to `~/.local/bin/lur` (and ensure `~/.local/bin` is in `PATH`) for rootless `lur update` and `lur-update.timer`, or invoke `sudo lur update`.

### Custom Mirror or Air-Gapped Testing

Point `lur` to any HTTP(S) server hosting `latest.json`, `SHA256SUMS`, and the `.tar.gz` archives:

```bash
lur update --url https://artifacts.example.org/lur/latest
```

Or persist it in `~/.config/lur/lur.yaml`:

```yaml
update:
  release_url: "https://artifacts.example.org/lur/latest"
```

### Force Reinstall Current Version

```bash
lur update --force
```
