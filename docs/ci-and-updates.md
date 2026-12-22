# Automatisierte Releases, GitHub Actions & Selbst-Updates (`lur update`)

Diese Anleitung beschreibt den **Zero-Touch-Rollout- und Update-Workflow** für **`lur` (Linux Userdata Recovery)** über **GitHub Actions** und **GitHub Releases**:

- **Serverseitig (GitHub):** Ein Tag-Push (`git tag -a v0.2.0 -m "Release v0.2.0" && git push origin v0.2.0`) auf `github.com/lnxgrm/lur` startet GitHub Actions, testet den Code, baut statische Multi-Arch-Binaries (`linux/amd64`, `linux/arm64`) inkl. `.sha256` + `latest.json` und veröffentlicht alles automatisch als **GitHub Release**.
- **Clientseitig (Fedora-Rechner):** Bestehende Rechner aktualisieren sich ohne eigene Server-Konfiguration direkt über `lur update` (oder vollautomatisch per `lur-update.timer`); frische Installationen laden das aktuelle Release automatisch via `scripts/bootstrap.sh`.

```mermaid
flowchart LR
    DEV["Entwickler:<br/>git tag -a v0.2.0 ... &&<br/>git push origin v0.2.0"] --> GH["GitHub<br/>(github.com/lnxgrm/lur)"]
    GH -->|Tag Push| GHA["GitHub Actions<br/>(.github/workflows/release.yml)"]
    GHA -->|"1. test: go vet + go test -race<br/>2. package-release.sh (amd64 + arm64)<br/>3. gh release create"| REL["GitHub Releases CDN<br/>releases/latest/download/<br/>latest.json + Binaries + .sha256"]
    REL -->|HTTPS| UPD["Installierte Rechner:<br/>lur update / lur-update.timer<br/>(SHA-256 + --version + atomic rename)"]
    REL -->|HTTPS| BOOT["Frische Installation:<br/>bootstrap.sh"]
```

---

## 1. Release-Pipeline (`.github/workflows/release.yml`)

Der Workflow in [.github/workflows/release.yml](../.github/workflows/release.yml) benötigt **keine manuell hinterlegten Secrets**: Er nutzt das automatische `GITHUB_TOKEN` (mit `permissions: contents: write`) und das vorinstallierte `gh`-CLI.

### Ablauf

1. **`test`** *(bei jedem Push auf `main`, Pull Request auf `main` und Tag `v*`)*:
   - Nutzt `ubuntu-latest` mit Go 1.24 (`actions/setup-go@v5`).
   - Installiert `restic` und `rclone` via `apt-get`.
   - Führt `go vet ./...` und `go test -race -v ./...` inkl. aller echten `restic`-/`rclone`-Integrationstests aus.
2. **`release`** *(nur bei Tags `refs/tags/v*`, nach erfolgreichem `test`)*:
   - Führt [scripts/package-release.sh](../scripts/package-release.sh) aus:
     - Kompiliert statische Linux-Binaries (`CGO_ENABLED=0`) für **`linux/amd64`** und **`linux/arm64`**.
     - Injiziert die Release-Version (ohne führendes `v`) direkt via `-ldflags` in `lur --version`.
     - Berechnet `<binary>.sha256` und schreibt `dist/latest.json`.
   - Erstellt das GitHub Release inkl. automatisch generierten Release Notes via `gh release create`.

### Ein neues Release veröffentlichen

```bash
# 1. Sicherstellen, dass alles sauber auf main committed ist
git status

# 2. Annotiertes SemVer-Tag setzen und nach GitHub pushen
git tag -a v0.2.0 -m "Release v0.2.0"
git push origin v0.2.0
```

Sobald der Workflow im GitHub-Tab **Actions** grün ist, steht das Release unter `https://github.com/lnxgrm/lur/releases/latest/download/latest.json` bereit:

```bash
curl -fsSL https://github.com/lnxgrm/lur/releases/latest/download/latest.json
```

> [!TIP]
> **Lokaler Fallback ohne CI:** Mit `make package-release VERSION=0.2.0` lassen sich dieselben Artefakte jederzeit lokal über Rootless Podman nach `./dist/` bauen.

---

## 2. Clients für `lur update` & automatische Updates

### 2.1 Eingebauter Standard vs. eigene Release-URL

`lur` nutzt standardmäßig `https://github.com/lnxgrm/lur/releases/latest/download` als Release-Quelle. Ein einfaches `lur update` oder `lur update --check` funktioniert damit sofort ohne weitere Konfiguration.

Optional kannst du in `~/.config/lur/lur.yaml` abweichende Update-Einstellungen hinterlegen (oder per `LUR_RELEASE_URL` / `--url` überschreiben):

```yaml
update:
  release_url: ""        # Leer = eingebauter GitHub-Releases-Default
  auto: true             # Optional: Auto-Update-Timer bei 'lur schedule enable' mit aktivieren
  on_calendar: "weekly"  # systemd OnCalendar-Ausdruck (z.B. daily, weekly)
  randomized_delay: "1h"
```

### 2.2 Sicherheitsablauf von `lur update`

Bei jedem Aufruf prüft [internal/update/updater.go](../internal/update/updater.go):
1. Lädt `latest.json` (und verfolgt GitHubs `302`-Redirect auf das konkrete Tag-Release, sodass Manifest und Binary garantiert aus demselben Tag stammen).
2. Vergleicht per SemVer (`0.1.0` → `0.2.0`).
3. Lädt das passende Asset für `GOOS/GOARCH` in eine Temp-Datei im selben Verzeichnis wie das aktive Binary (`~/.local/bin/.lur-update-*`).
4. Verifiziert den **SHA-256-Hash** während des Downloads (harter Abbruch bei Abweichung).
5. Setzt `0755` und führt einen **Smoke-Test** (`<tmp-binary> --version`) aus.
6. Tauscht das Binary per **`os.Rename` atomar** aus (laufende Backup-Prozesse werden dadurch nicht beschädigt).

### 2.3 Manuelle Updates & `systemd --user` Auto-Update-Timer

```bash
lur update --check                    # Prüft auf neue Version
lur update --dry-run                  # Vorschau ohne Änderung
lur update                            # Aktualisiert Binary atomar
lur update --force                    # Erzwingt Neuinstallation derselben Version
lur doctor                            # Zeigt ebenfalls an, ob ein Update vorliegt

# Entkoppelter Auto-Update-Timer (lur-update.timer):
lur schedule enable --auto-update
lur schedule status --auto-update
journalctl --user -u lur-update.service -n 30
lur schedule disable --auto-update
```

*(Wenn `update.auto: true` in `lur.yaml` gesetzt ist, aktiviert `lur schedule enable` den `lur-update.timer` automatisch mit.)*

---

## 3. Frische Neuinstallation (`bootstrap.sh`)

Auf einem frisch installierten Fedora lädt [scripts/bootstrap.sh](../scripts/bootstrap.sh) automatisch das aktuelle GitHub Release (sofern kein lokales `lur`-Binary daneben liegt), prüft `sha256sum`, installiert `restic` + `rclone` via `dnf5` und startet direkt den Restore:

```bash
curl -fsSL https://raw.githubusercontent.com/lnxgrm/lur/main/scripts/bootstrap.sh | bash -s -- --gdrive Backups/fedora-lur
```

Für ein eigenes Release-Mirror-Verzeichnis lässt sich jederzeit `--release-url <url>` (oder `LUR_RELEASE_URL`) mitgeben.

---

## 4. Troubleshooting

| Symptom | Ursache | Lösung |
| :--- | :--- | :--- |
| `lur update` scheitert mit `permission denied` | `lur` liegt unter `/usr/local/bin/lur` (root-owned) statt `~/.local/bin/lur` | Binary nach `~/.local/bin/lur` verschieben (rootless Self-Update ohne `sudo`) |
| `lur update` meldet `HTTP 404` auf `latest.json` | Es wurde noch kein GitHub Release via `v*`-Tag erstellt | Einmalig `git tag -a v0.1.0 -m "Initial release" && git push origin v0.1.0` ausführen |
| `lur update` meldet `sha256 mismatch` | Download abgebrochen oder veralteter Proxy-Cache | Erneut ausführen; bei eigenem Webserver `Cache-Control: no-cache` für `latest.json` setzen |
