#!/usr/bin/env bash
set -euo pipefail

# Verifies packaged lur release artifacts (latest.json, SHA-256 digests, and host binary smoke test).

VERSION=""
DIR="dist"
ARCHES="amd64 arm64"

usage() {
  cat <<'EOF'
Usage: verify-release.sh --version <ver> [--dir dist] [--arches "amd64 arm64"]
EOF
}

while [[ $# -gt 0 ]]; do
  case "$1" in
    --version)
      VERSION="${2:-}"
      shift 2
      ;;
    --dir)
      DIR="${2:-}"
      shift 2
      ;;
    --arches)
      ARCHES="${2:-}"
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

if [[ -z "${VERSION}" ]]; then
  echo "ERROR: --version is required" >&2
  exit 1
fi

expected_version="${VERSION#v}"
expected_version="${expected_version#V}"

if [[ ! -d "${DIR}" ]]; then
  echo "ERROR: release directory does not exist: ${DIR}" >&2
  exit 1
fi

manifest="${DIR}/latest.json"
if [[ ! -f "${manifest}" ]]; then
  echo "ERROR: missing release manifest: ${manifest}" >&2
  exit 1
fi

python3 - "${manifest}" "${DIR}" "${expected_version}" "${ARCHES}" <<'PY'
import hashlib
import json
import os
import re
import sys

manifest_path, dist_dir, expected_version, arches_raw = sys.argv[1:5]
arches = [a for a in arches_raw.split() if a]

with open(manifest_path, "r", encoding="utf-8") as f:
    data = json.load(f)

if data.get("version") != expected_version:
    sys.exit(f"ERROR: latest.json version={data.get('version')!r}, expected {expected_version!r}")

if not str(data.get("published_at", "")).strip():
    sys.exit("ERROR: latest.json missing non-empty published_at")

assets = data.get("assets")
if not isinstance(assets, dict):
    sys.exit("ERROR: latest.json missing assets object")

for arch in arches:
    platform = f"linux/{arch}"
    expected_name = f"lur-linux-{arch}"
    asset = assets.get(platform)
    if not isinstance(asset, dict):
        sys.exit(f"ERROR: latest.json missing platform {platform!r}")
    if asset.get("filename") != expected_name:
        sys.exit(f"ERROR: {platform} filename={asset.get('filename')!r}, expected {expected_name!r}")
    if asset.get("url") != expected_name:
        sys.exit(f"ERROR: {platform} url={asset.get('url')!r}, expected {expected_name!r}")

    sha = str(asset.get("sha256", ""))
    if not re.fullmatch(r"[0-9a-f]{64}", sha):
        sys.exit(f"ERROR: {platform} invalid sha256={sha!r}")

    bin_path = os.path.join(dist_dir, expected_name)
    if not os.path.isfile(bin_path):
        sys.exit(f"ERROR: missing binary {bin_path}")

    h = hashlib.sha256()
    with open(bin_path, "rb") as bf:
        for chunk in iter(lambda: bf.read(65536), b""):
            h.update(chunk)
    actual_sha = h.hexdigest()
    if actual_sha != sha:
        sys.exit(f"ERROR: {expected_name} sha256 mismatch: latest.json={sha}, actual={actual_sha}")
PY

for arch in ${ARCHES}; do
  sha_file="lur-linux-${arch}.sha256"
  if [[ ! -f "${DIR}/${sha_file}" ]]; then
    echo "ERROR: missing checksum file: ${DIR}/${sha_file}" >&2
    exit 1
  fi
  (cd "${DIR}" && sha256sum -c "${sha_file}")
done

detect_host_arch() {
  case "$(uname -m)" in
    x86_64|amd64) echo "amd64" ;;
    aarch64|arm64) echo "arm64" ;;
    *) uname -m ;;
  esac
}

host_arch="$(detect_host_arch)"
for arch in ${ARCHES}; do
  if [[ "${arch}" == "${host_arch}" ]]; then
    host_bin="${DIR}/lur-linux-${host_arch}"
    chmod 0755 "${host_bin}"
    ver_out="$("${host_bin}" --version)"
    if [[ "${ver_out}" != *"lur version ${expected_version}"* ]]; then
      echo "ERROR: unexpected --version output from ${host_bin}: ${ver_out}" >&2
      exit 1
    fi
    "${host_bin}" --help >/dev/null
    echo "[OK] Smoke test passed: ${ver_out}"
  fi
done

echo "[OK] Release artifacts verified for version ${expected_version} (${ARCHES})"
