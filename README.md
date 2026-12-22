# `lur` — Linux Userdata Recovery

`lur` ist ein statisches Go-CLI-Tool zur effizienten, clientseitig verschlüsselten Sicherung und unkomplizierten Wiederherstellung eines Linux-Desktop-Systems (Fokus: **Fedora mit `dnf5`**) auf einer frischen Neuinstallation.

## Architektur & Tiered-Backup-Strategie

- **Hybrider Orchestrator:** Deklarative Erfassung von Systempaketen (`dnf5`, COPR, RPM Fusion, `.repo`), Flatpaks, GNOME/KDE-Settings und `systemd --user` Units kombiniert mit **`restic`** (und **`rclone`** für Google Drive & rootless SMB).
- **Einheitliches Backup-Repository (Single Source of Truth):** Manifest (`~/.local/share/lur/manifest/manifest.yaml`) und Userdaten liegen gemeinsam in jedem Snapshot.
- **Multi-Target & Daten-Profile (3-2-1-Backup):**
  - **`full`** (Default für `local` & `smb`): Komplettes `$HOME` inkl. Medien (`Pictures`, `Videos`, `Music`) minus Smart-Excludes (`~/.cache`, `CACHEDIR.TAG`, `.nobackup`, Container-/VM-Storage, Steam-Binaries, Browser-/IDE-Caches).
  - **`essentials`** (Default für `gdrive`): Schlankes Unterwegs-Recovery mit Manifest, Top-Level-Dotfiles, `~/.config`, Secrets (`~/.ssh`, `~/.gnupg`, `~/.local/share/keyrings`), Flatpak-Overrides & App-Daten (`~/.var/app`), `~/.local/share/gnome-shell/extensions`, `~/.local/bin`, `~/.local/share/applications` und `~/Documents` — **ohne** große Medien/Downloads/Spiele.
  - **`custom`**: Frei definierbare `include:`/`exclude:`-Regeln pro Ziel.

## Voraussetzungen

- **Ziel-/Quellsystem:** `restic` + `rclone` (auf Fedora: `sudo dnf5 install -y restic rclone`), optional `dnf5`, `flatpak`, `dconf`, `restorecon`.
- **Entwicklung / Build:** Rootless `podman` (oder Go 1.24+).

## Build & Tests (Rootless Podman)

```bash
make test       # Unit- & Restic/Rclone-Integrationstests (mit -race)
make e2e        # Realistischer Fedora-Multi-Target- & Zweistufen-Restore-E2E-Test
make build-bin  # Statisches Linux-Binary nach ./bin/lur bauen
```

## Einrichtung: Lokales SMB-NAS + Google Drive

### 1. Passwörter sicher im GNOME Keyring ablegen
```bash
secret-tool store --label="lur SMB NAS" service lur-smb-nas
secret-tool store --label="lur Repo NAS" service lur-repo-nas
secret-tool store --label="lur Repo Google Drive" service lur-repo-gdrive
```

### 2. Ziele konfigurieren
```bash
# Lokales SMB-NAS (100% rootless via rclone, Default-Profil: full)
lur target add smb nas \
  --uri smb://user@nas.local/backups/fedora-lur \
  --smb-password-command "secret-tool lookup service lur-smb-nas" \
  --password-command "secret-tool lookup service lur-repo-nas" \
  --default --init

# Google Drive (OAuth2 in ~/.config/lur/rclone.conf [0600], Default-Profil: essentials)
lur target add gdrive gdrive \
  --path Backups/fedora-lur \
  --password-command "secret-tool lookup service lur-repo-gdrive" \
  --init

lur target list
lur doctor
```

> [!TIP]
> **Google Drive Rate-Limits vermeiden:** Standardmäßig begrenzt `lur` die API-Aufrufe mit `--tpslimit=8`. Für größere Cloud-Repos empfiehlt sich zusätzlich eine eigene kostenlose Google Cloud OAuth Client-ID (Drive API aktivieren → OAuth Consent Screen `External` + eigene Mail als `Test User` → Desktop App Client-ID) per `--client-id` / `--client-secret` oder `LUR_GDRIVE_CLIENT_ID` / `LUR_GDRIVE_CLIENT_SECRET`.

### 3. Sichern & Automatisieren
```bash
lur backup                  # Sichert fehlertolerant alle aktivierten Ziele (1x Manifest-Capture)
lur backup --target gdrive  # Sichert nur Google Drive
lur list --target nas       # Snapshots mit Ziel- & Profil-Tag anzeigen
lur inspect --target gdrive # Manifest inspizieren

lur schedule enable                 # Täglicher Timer für alle aktivierten Ziele
lur schedule enable --target gdrive # Optional getrennter Timer pro Ziel
```

## Zweistufiger Fresh-Install-Restore (Unterwegs Cloud → Zuhause NAS)

1. **Unterwegs auf frischem Fedora (nur `essentials` in Minuten über Google Drive):**
   ```bash
   curl -fsSL https://raw.githubusercontent.com/lnxgrm/lur/main/scripts/bootstrap.sh | bash -s -- --gdrive Backups/fedora-lur
   # oder mit installiertem Binary:
   lur restore --gdrive Backups/fedora-lur
   ```
   Stellt Pakete, Flatpaks, Desktop-Settings, Dotfiles, Secrets (`chmod 700/600` + `restorecon`) und `~/Documents` wieder her.

2. **Zuhause im schnellen LAN (nur fehlende große Ordner vom NAS nachladen):**
   ```bash
   lur restore --smb smb://user@nas.local/backups/fedora-lur \
     --only files --path Pictures,Videos,Music --conflict skip
   ```
   *(Oder nach Konfig-Restore einfach `lur restore --target nas --only files --path Pictures,Videos --conflict skip`.)*

---

## Automatisierte Releases & Updates (GitHub Actions + `lur update`)

> Eine ausführliche Erklärung des Release-Workflows, der SHA-256-Verifikation und des Auto-Update-Timers findest du in [docs/ci-and-updates.md](docs/ci-and-updates.md).

- **Neues Release auslösen:**
  ```bash
  git tag -a v0.2.0 -m "Release v0.2.0"
  git push origin v0.2.0
  ```
  [.github/workflows/release.yml](.github/workflows/release.yml) testet automatisch (`go vet` + `go test -race`), baut statische Binaries (`linux/amd64`, `linux/arm64`) inkl. `.sha256` und `latest.json` via [scripts/package-release.sh](scripts/package-release.sh) und veröffentlicht sie direkt als GitHub Release.
- **Auf bestehenden Rechnern aktualisieren:**
  `lur` kennt `https://github.com/lnxgrm/lur/releases/latest/download` bereits als Standard-Quelle:
  ```bash
  lur update --check                   # Prüft latest.json
  lur update                           # Lädt Binary, prüft SHA-256 + '--version' und tauscht atomar
  lur schedule enable --auto-update    # Optional: wöchentlicher systemd --user Auto-Update-Timer
  ```

## Lizenz

Veröffentlicht unter der [MIT-Lizenz](LICENSE).
