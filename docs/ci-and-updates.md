# CI, Releases & Self-Updates

This document explains how `lur` versions releases with SemVer, verifies every release build via automated CI gates in GitHub Actions, delivers verified binaries through `lur update`, and supports initial installs via `scripts/bootstrap.sh`.

---

## 1. Architecture Overview

```
git push origin v0.1.0-rc.1  (or stable v0.1.0)
        │
        ▼
GitHub Actions (.github/workflows/release.yml)
  ├── Job 1: test        ──► go vet + go test -race ./...
  ├── Job 2: e2e-fedora  ──► Containerfile --target e2e-fedora (run_e2e.sh)
  └── Job 3: release     ──► Cross-compile static linux/amd64 & linux/arm64 binaries
                             Verify with scripts/verify-release.sh
                             Publish GitHub Release (--prerelease if tag contains '-')
                                │
                                ▼
             Client (lur update / lur-update.timer / bootstrap.sh)
             └── Fetches latest.json + lur-linux-<arch> via HTTPS
                 Verifies SHA-256 digest & runs --version smoke test
                 Atomically replaces the lur binary
```

---

## 2. Versioning Policy & CI Gates

`lur` uses **Semantic Versioning (`v0.MINOR.PATCH`)** with optional pre-release suffixes (`-rc.N`):

- **Pre-releases (`v0.MINOR.PATCH-rc.N`):** Any tag containing a hyphen (`-`) is automatically published with `gh release create ... --prerelease`. Pre-releases can be downloaded explicitly via `--release-url https://github.com/lnxgrm/lur/releases/download/<tag>`, without shifting GitHub's `/releases/latest/download` endpoint.
- **Stable releases (`v0.MINOR.PATCH`):** Only created after a pre-release passes automated CI gates and live Fedora verification. `lur update` considers a stable version strictly newer than any `-rc.N` pre-release of the same core version.

### Automated Verification Gates

The workflow in [`.github/workflows/release.yml`](../.github/workflows/release.yml) triggers on pushes to `main`, pull requests to `main`, and version tags `v*`:

1. **`test` Job:** Runs `go vet ./...` and `go test -race -v ./...` with `restic` and `rclone` installed.
2. **`e2e-fedora` Job:** Builds the Fedora container from [`Containerfile`](../Containerfile) (`--target e2e-fedora`) and executes [`test/e2e/run_e2e.sh`](../test/e2e/run_e2e.sh), covering `dnf5`, single-target & multi-target backups, `essentials` vs. `full` profiles, conflict backups, SSH permission repair, `lur update`, and `bootstrap.sh`.
3. **`release` Job (tags `v*`, requires both `test` and `e2e-fedora`):**
   - Runs [`scripts/package-release.sh`](../scripts/package-release.sh) to cross-compile static Go binaries (`CGO_ENABLED=0`) for `linux/amd64` and `linux/arm64` with version metadata injected via `-ldflags "-s -w -X github.com/lnxgrm/lur/internal/cli.Version=..."`.
   - Runs [`scripts/verify-release.sh`](../scripts/verify-release.sh) to validate `latest.json`, check `.sha256` files with `sha256sum -c`, and run `--version` / `--help` smoke tests against the compiled host binary.
   - Publishes the GitHub Release (automatically adding `--prerelease` if the tag contains `-`).

---

## 3. Release Assets

Every release publishes five assets:

- `lur-linux-amd64`
- `lur-linux-amd64.sha256`
- `lur-linux-arm64`
- `lur-linux-arm64.sha256`
- `latest.json`

Example `latest.json`:

```json
{
  "version": "0.1.0",
  "published_at": "2026-12-22T22:00:00Z",
  "assets": {
    "linux/amd64": {
      "filename": "lur-linux-amd64",
      "url": "lur-linux-amd64",
      "sha256": "<64-hex-sha256>"
    },
    "linux/arm64": {
      "filename": "lur-linux-arm64",
      "url": "lur-linux-arm64",
      "sha256": "<64-hex-sha256>"
    }
  }
}
```

---

## 4. Release Verification & Promotion Checklist

1. **Ensure local checks pass on `main`:**
   ```bash
   make test
   make e2e
   make package-release VERSION=v0.1.0-rc.1 && make clean
   ```
2. **Cut a release candidate tag:**
   ```bash
   git tag -a v0.1.0-rc.1 -m "Release candidate v0.1.0-rc.1"
   git push origin v0.1.0-rc.1
   ```
   Wait for all three GitHub Actions jobs (`test`, `e2e-fedora`, `release`) to turn green.
3. **Run live Fedora smoke tests against real targets (SMB NAS, Google Drive OAuth, GNOME Keyring/dconf):**
   ```bash
   curl -fsSL https://raw.githubusercontent.com/lnxgrm/lur/main/scripts/bootstrap.sh | \
     bash -s -- --release-url https://github.com/lnxgrm/lur/releases/download/v0.1.0-rc.1

   lur --version
   lur doctor
   lur target test <target>
   lur backup
   lur inspect
   lur --dry-run restore
   ```
4. **Promote to a stable release:**
   ```bash
   git tag -a v0.1.0 -m "Release v0.1.0"
   git push origin v0.1.0
   ```
   GitHub Actions builds the verified stable release and updates `https://github.com/lnxgrm/lur/releases/latest/download`.

---

## 5. Client Self-Update (`lur update`)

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
4. Downloads `lur-linux-<arch>` and validates its SHA-256 digest against the `sha256` field in `latest.json`.
5. Writes the downloaded binary into a temporary file inside the **same directory** as the current executable (ensuring an atomic same-filesystem `os.Rename`).
6. Sets mode `0755` and runs a `<tmp> --version` smoke test.
7. Atomically replaces the active `lur` binary.

> [!NOTE]
> If `lur` is installed system-wide in `/usr/local/bin/lur`, run `sudo lur update` or install per-user in `~/.local/bin/lur` so unprivileged updates succeed.

---

## 6. Automated Weekly Updates

Enable automated weekly self-updates alongside daily backups:

```bash
lur schedule enable --auto-update
```

This creates `~/.config/systemd/user/lur-update.timer` and `lur-update.service`:

- Runs `lur update` automatically (default schedule: `weekly`, `RandomizedDelaySec=1h`, configurable under `update:` in `lur.yaml`).
- Inspect timer status with `lur schedule status`.
- Disable timers with `lur schedule disable`.

---

## 7. Bootstrap & Recovery (`scripts/bootstrap.sh`)

[`scripts/bootstrap.sh`](../scripts/bootstrap.sh) serves two purposes:

1. **Initial install:** fetches `latest.json`, downloads `lur-linux-<arch>`, verifies its SHA-256 digest, and installs to `~/.local/bin/lur` (or `--install-dir`).
2. **Fresh-system recovery:** when passed `--repo`, `--smb`, or `--gdrive`, it immediately runs `lur doctor` and `lur restore` after installing the binary.

Common options:

- `--repo <uri>` — restore directly from an existing Restic URI
- `--smb <smb://...>` — restore from an SMB NAS target
- `--gdrive <path>` — restore from Google Drive (`--gdrive-client-id` / `--gdrive-client-secret` supported)
- `--release-url <url>` / `--url <url>` — custom release mirror base URL or pre-release download URL
- `--install-dir <dir>` — override binary installation path

---

## 8. Troubleshooting

### Permission Denied Replacing `/usr/local/bin/lur`

Either move `lur` to `~/.local/bin/lur` (and ensure `~/.local/bin` is in `PATH`) for rootless `lur update` and `lur-update.timer`, or invoke `sudo lur update`.

### Custom Mirror or Testing a Pre-Release

Point `lur` to any HTTP(S) server hosting `latest.json` and `lur-linux-<arch>`:

```bash
lur update --url https://github.com/lnxgrm/lur/releases/download/v0.1.0-rc.1
```

Or persist a custom mirror in `~/.config/lur/lur.yaml`:

```yaml
update:
  release_url: "https://artifacts.example.org/lur/latest"
```

### Force Reinstall Current Version

```bash
lur update --force
```
