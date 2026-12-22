#!/usr/bin/env bash
set -euo pipefail

# Packages static Linux binaries for lur, computes SHA-256 digests, and writes latest.json.

VERSION=""
OUT_DIR="dist"
ARCHES="amd64"
FROM_BIN=""

usage() {
  cat <<'EOF'
Usage: package-release.sh --version <ver> [--out-dir dist] [--arches "amd64 arm64"] [--from-bin <path>]
EOF
}

while [[ $# -gt 0 ]]; do
  case "$1" in
    --version)
      VERSION="${2:-}"
      shift 2
      ;;
    --out-dir)
      OUT_DIR="${2:-}"
      shift 2
      ;;
    --arches)
      ARCHES="${2:-}"
      shift 2
      ;;
    --from-bin)
      FROM_BIN="${2:-}"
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
VERSION="${VERSION#v}"
VERSION="${VERSION#V}"

mkdir -p "${OUT_DIR}"

detect_arch() {
  case "$(uname -m)" in
    x86_64|amd64) echo "amd64" ;;
    aarch64|arm64) echo "arm64" ;;
    *) uname -m ;;
  esac
}

if [[ -n "${FROM_BIN}" ]]; then
  ARCHES="$(detect_arch)"
fi

ASSETS_JSON=""
for arch in ${ARCHES}; do
  asset_name="lur-linux-${arch}"
  asset_path="${OUT_DIR}/${asset_name}"

  if [[ -n "${FROM_BIN}" ]]; then
    cp "${FROM_BIN}" "${asset_path}"
  else
    echo "==> Building static binary for linux/${arch} (version ${VERSION})..."
    CGO_ENABLED=0 GOOS=linux GOARCH="${arch}" go build -trimpath \
      -ldflags="-s -w -X github.com/lnxgrm/lur/internal/cli.Version=${VERSION}" \
      -o "${asset_path}" ./cmd/lur
  fi
  chmod 0755 "${asset_path}"

  sha="$(sha256sum "${asset_path}" | awk '{print $1}')"
  printf '%s  %s\n' "${sha}" "${asset_name}" > "${asset_path}.sha256"

  entry=$(printf '"linux/%s":{"filename":"%s","url":"%s","sha256":"%s"}' \
    "${arch}" "${asset_name}" "${asset_name}" "${sha}")
  if [[ -z "${ASSETS_JSON}" ]]; then
    ASSETS_JSON="${entry}"
  else
    ASSETS_JSON="${ASSETS_JSON},${entry}"
  fi
done

PUBLISHED_AT="$(date -u +%Y-%m-%dT%H:%M:%SZ)"
cat > "${OUT_DIR}/latest.json" <<EOF
{
  "version": "${VERSION}",
  "published_at": "${PUBLISHED_AT}",
  "assets": {
    ${ASSETS_JSON}
  }
}
EOF

echo "==> Packaged release ${VERSION} into ${OUT_DIR}:"
ls -lh "${OUT_DIR}"
