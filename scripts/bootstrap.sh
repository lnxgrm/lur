#!/usr/bin/env bash
set -euo pipefail

# lur (Linux Userdata Recovery) - Fresh-install bootstrap script for Fedora

REPO_URI=""
SMB_URI=""
GDRIVE_PATH=""
BINARY_URL=""
DEFAULT_RELEASE_URL="https://github.com/lnxgrm/lur/releases/latest/download"
RELEASE_URL="${LUR_RELEASE_URL:-}"
INSTALL_DIR="${HOME}/.local/bin"

usage() {
  cat <<'EOF'
Usage: bootstrap.sh [--repo <restic-uri> | --smb <smb-uri> | --gdrive <folder>] [--release-url <base-url> | --url <lur-binary-url>] [--install-dir <dir>]

Prepares a fresh Fedora installation for lur (Linux Userdata Recovery):
  1. Ensures 'restic' and 'rclone' are installed (via sudo dnf5 install -y restic rclone).
  2. Installs the static 'lur' binary to ~/.local/bin/lur:
     - from local ./lur or ../bin/lur if present, OR
     - from --release-url (reads latest.json, downloads platform binary, verifies SHA-256), OR
     - from direct --url.
  3. Optionally launches 'lur restore' directly if --repo, --smb, or --gdrive is provided.
EOF
}

while [[ $# -gt 0 ]]; do
  case "$1" in
    --repo)
      REPO_URI="${2:-}"
      shift 2
      ;;
    --smb)
      SMB_URI="${2:-}"
      shift 2
      ;;
    --gdrive)
      GDRIVE_PATH="${2:-}"
      shift 2
      ;;
    --release-url)
      RELEASE_URL="${2:-}"
      shift 2
      ;;
    --url)
      BINARY_URL="${2:-}"
      shift 2
      ;;
    --install-dir)
      INSTALL_DIR="${2:-}"
      shift 2
      ;;
    -h|--help)
      usage
      exit 0
      ;;
    *)
      echo "Unknown argument: $1" >&2
      usage >&2
      exit 1
      ;;
  esac
done

run_interactive() {
  if [[ ! -t 0 ]] && (: </dev/tty) 2>/dev/null; then
    "$@" </dev/tty
  else
    "$@"
  fi
}

exec_interactive() {
  if [[ ! -t 0 ]] && (: </dev/tty) 2>/dev/null; then
    exec "$@" </dev/tty
  else
    exec "$@"
  fi
}

install_pkg() {
  local pkg="$1"
  if command -v dnf5 >/dev/null 2>&1; then
    run_interactive sudo dnf5 install -y "${pkg}"
  elif command -v dnf >/dev/null 2>&1; then
    run_interactive sudo dnf install -y "${pkg}"
  else
    echo "ERROR: ${pkg} not found and neither dnf5 nor dnf is available." >&2
    exit 1
  fi
}

map_goarch() {
  case "$(uname -m)" in
    x86_64|amd64) echo "amd64" ;;
    aarch64|arm64) echo "arm64" ;;
    *)
      echo "ERROR: Unsupported CPU architecture: $(uname -m)" >&2
      exit 1
      ;;
  esac
}

download_from_release_manifest() {
  local base_url="${1%/}"
  local dest="$2"
  local arch
  arch="$(map_goarch)"
  local platform="linux/${arch}"

  local manifest_url="${base_url}/latest.json"
  if [[ "${base_url}" == *.json ]]; then
    manifest_url="${base_url}"
  fi

  local tmp_json tmp_bin
  tmp_json="$(mktemp)"
  tmp_bin="$(mktemp "${dest}.tmp.XXXXXX")"
  trap 'rm -f "${tmp_json}" "${tmp_bin}"' RETURN

  if ! curl -fsSL "${manifest_url}" -o "${tmp_json}"; then
    echo "ERROR: Failed to fetch release manifest from ${manifest_url}." >&2
    if [[ "${base_url}" == "${DEFAULT_RELEASE_URL}" ]]; then
      echo "Hint: If no stable release exists yet, pass --release-url https://github.com/lnxgrm/lur/releases/download/<tag>" >&2
    fi
    exit 1
  fi

  local asset_info
  if command -v python3 >/dev/null 2>&1; then
    asset_info="$(python3 - "${tmp_json}" "${manifest_url}" "${platform}" <<'PY'
import json, sys, urllib.parse
with open(sys.argv[1], "r", encoding="utf-8") as f:
    data = json.load(f)
assets = data.get("assets", {})
asset = assets.get(sys.argv[3])
if not asset:
    sys.stderr.write(f"No asset for {sys.argv[3]} in manifest\n")
    sys.exit(1)
ref = asset.get("url") or asset.get("filename") or ""
dl = urllib.parse.urljoin(sys.argv[2], ref)
sha = asset.get("sha256", "").strip().lower()
print(f"{dl}|{sha}")
PY
)"
  else
    # Fallback without python3: assumes standard filename convention in same directory
    local asset_name="lur-linux-${arch}"
    local dl_url="${manifest_url%/*}/${asset_name}"
    local sha
    sha="$(curl -fsSL "${dl_url}.sha256" | awk '{print $1}')"
    asset_info="${dl_url}|${sha}"
  fi

  local dl_url expected_sha actual_sha
  dl_url="${asset_info%%|*}"
  expected_sha="${asset_info##*|}"
  if [[ -z "${dl_url}" || ${#expected_sha} -ne 64 ]]; then
    echo "ERROR: Invalid release metadata in ${manifest_url}" >&2
    exit 1
  fi

  echo "Downloading ${dl_url}..."
  curl -fsSL "${dl_url}" -o "${tmp_bin}"
  actual_sha="$(sha256sum "${tmp_bin}" | awk '{print $1}')"
  if [[ "${actual_sha}" != "${expected_sha}" ]]; then
    echo "ERROR: SHA-256 mismatch! Expected ${expected_sha}, got ${actual_sha}" >&2
    exit 1
  fi
  chmod 0755 "${tmp_bin}"
  mv -f "${tmp_bin}" "${dest}"
}

echo "==> Checking restic & rclone..."
if ! command -v restic >/dev/null 2>&1; then
  echo "Installing restic..."
  install_pkg restic
fi
restic version

if ! command -v rclone >/dev/null 2>&1; then
  echo "Installing rclone..."
  install_pkg rclone
fi
rclone version | sed -n '1p'

echo "==> Installing lur binary to ${INSTALL_DIR}..."
mkdir -p "${INSTALL_DIR}"
SCRIPT_DIR=""
if [[ -n "${BASH_SOURCE[0]:-}" ]]; then
  SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
fi

if [[ -n "${RELEASE_URL}" ]]; then
  download_from_release_manifest "${RELEASE_URL}" "${INSTALL_DIR}/lur"
elif [[ -n "${BINARY_URL}" ]]; then
  curl -fsSL "${BINARY_URL}" -o "${INSTALL_DIR}/lur"
  chmod 0755 "${INSTALL_DIR}/lur"
elif [[ -n "${SCRIPT_DIR}" && -x "${SCRIPT_DIR}/lur" ]]; then
  cp "${SCRIPT_DIR}/lur" "${INSTALL_DIR}/lur"
  chmod 0755 "${INSTALL_DIR}/lur"
elif [[ -n "${SCRIPT_DIR}" && -x "${SCRIPT_DIR}/../bin/lur" ]]; then
  cp "${SCRIPT_DIR}/../bin/lur" "${INSTALL_DIR}/lur"
  chmod 0755 "${INSTALL_DIR}/lur"
else
  download_from_release_manifest "${DEFAULT_RELEASE_URL}" "${INSTALL_DIR}/lur"
fi

if [[ ":${PATH}:" != *":${INSTALL_DIR}:"* ]]; then
  export PATH="${INSTALL_DIR}:${PATH}"
  echo "Note: Added ${INSTALL_DIR} to PATH for this session. Add it to ~/.bashrc for persistence."
fi

"${INSTALL_DIR}/lur" --version

if [[ -n "${SMB_URI}" ]]; then
  echo "==> Starting interactive SMB restore from ${SMB_URI}..."
  exec_interactive "${INSTALL_DIR}/lur" restore --smb "${SMB_URI}"
elif [[ -n "${GDRIVE_PATH}" ]]; then
  echo "==> Starting interactive Google Drive restore from ${GDRIVE_PATH}..."
  exec_interactive "${INSTALL_DIR}/lur" restore --gdrive "${GDRIVE_PATH}"
elif [[ -n "${REPO_URI}" ]]; then
  echo "==> Starting interactive restore from ${REPO_URI}..."
  exec_interactive "${INSTALL_DIR}/lur" restore --repo "${REPO_URI}"
fi

echo
echo "Ready! Run one of:"
echo "  lur restore --smb smb://user@nas.local/backups/lur"
echo "  lur restore --gdrive Backups/lur"
echo "  lur restore --repo <your-restic-repo-uri>"
