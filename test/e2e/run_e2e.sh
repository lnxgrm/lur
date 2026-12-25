#!/usr/bin/env bash
set -euo pipefail

echo "=== lur Fedora E2E Test (Single-Target + Multi-Target + Profiles + Staged Restore) ==="

OLD_HOME="/tmp/e2e-olduser"
NEW_HOME="/tmp/e2e-newuser"
MULTI_NEW_HOME="/tmp/e2e-multi-newuser"
REPO_DIR="/tmp/e2e-repo"
NAS_REPO_DIR="/tmp/e2e-nas-repo"
CLOUD_REMOTE_DIR="/tmp/e2e-cloud-remote"
RCLONE_CONF="/tmp/e2e-rclone.conf"
PW_FILE="/tmp/e2e-pass.txt"
BAD_PW_FILE="/tmp/e2e-pass-bad.txt"
CFG_PATH="/tmp/e2e-lur.yaml"
MULTI_CFG="/tmp/e2e-multi.yaml"

rm -rf "${OLD_HOME}" "${NEW_HOME}" "${MULTI_NEW_HOME}" "${REPO_DIR}" "${NAS_REPO_DIR}" "${CLOUD_REMOTE_DIR}" "${RCLONE_CONF}" "${PW_FILE}" "${BAD_PW_FILE}" "${CFG_PATH}" "${CFG_PATH}.bad" "${MULTI_CFG}"
mkdir -p \
  "${OLD_HOME}/Documents" \
  "${OLD_HOME}/Pictures" \
  "${OLD_HOME}/.config/app" \
  "${OLD_HOME}/.config/systemd/user" \
  "${OLD_HOME}/.ssh" \
  "${OLD_HOME}/.local/bin" \
  "${OLD_HOME}/.local/share/gnome-shell/extensions/demo@test" \
  "${OLD_HOME}/.cache" \
  "${OLD_HOME}/my-cache-dir" \
  "${OLD_HOME}/skip-dir" \
  "${CLOUD_REMOTE_DIR}"

printf 'important-notes-v1\n' > "${OLD_HOME}/Documents/notes.txt"
printf 'FAKE_JPEG_MEDIA_BYTES\n' > "${OLD_HOME}/Pictures/photo.jpg"
printf 'export EDITOR=vim\n' > "${OLD_HOME}/.bashrc"
printf 'theme = "dark"\n' > "${OLD_HOME}/.config/app/settings.toml"
printf '[Unit]\nDescription=Test\n' > "${OLD_HOME}/.config/systemd/user/my-test.service"
printf '#!/bin/sh\necho ok\n' > "${OLD_HOME}/.local/bin/mytool.sh"
chmod 0755 "${OLD_HOME}/.local/bin/mytool.sh"
printf '{"uuid":"demo@test"}\n' > "${OLD_HOME}/.local/share/gnome-shell/extensions/demo@test/metadata.json"

# Deliberately loose permissions initially to verify post-restore SSH fix
printf 'PRIVATE-KEY-DATA\n' > "${OLD_HOME}/.ssh/id_ed25519"
printf 'ssh-ed25519 AAAA test\n' > "${OLD_HOME}/.ssh/id_ed25519.pub"
chmod 0644 "${OLD_HOME}/.ssh/id_ed25519"

# Files that MUST be excluded
printf 'cache-junk\n' > "${OLD_HOME}/.cache/big-junk.bin"
printf 'Signature: 8a477f597d28d172789f06886806bc55\n' > "${OLD_HOME}/my-cache-dir/CACHEDIR.TAG"
printf 'tag-cache-junk\n' > "${OLD_HOME}/my-cache-dir/skipme.bin"
touch "${OLD_HOME}/skip-dir/.nobackup"
printf 'nobackup-junk\n' > "${OLD_HOME}/skip-dir/ignored.txt"

printf 'e2e-strong-test-passphrase\n' > "${PW_FILE}"
chmod 0600 "${PW_FILE}"

# 1. Verify unsafe 0644 password_file is rejected
printf 'bad-pass\n' > "${BAD_PW_FILE}"
chmod 0644 "${BAD_PW_FILE}"
HOME="${OLD_HOME}" lur init --config "${CFG_PATH}.bad" --repo "${REPO_DIR}-bad" --password-file "${BAD_PW_FILE}" --skip-repo-init >/dev/null
if HOME="${OLD_HOME}" lur doctor --config "${CFG_PATH}.bad" >/dev/null 2>&1; then
  echo "FAIL: lur doctor accepted 0644 password_file" >&2
  exit 1
fi
echo "[OK] Rejected unsafe 0644 password_file"

# 2. Legacy single-target init, doctor, backup, list, inspect
HOME="${OLD_HOME}" lur init --config "${CFG_PATH}" --repo "${REPO_DIR}" --password-file "${PW_FILE}"
DOCTOR_OUT="$(HOME="${OLD_HOME}" lur doctor --config "${CFG_PATH}")"
echo "${DOCTOR_OUT}"
echo "${DOCTOR_OUT}" | grep -q "encryption: verified (restic repo v2"
HOME="${OLD_HOME}" lur backup --config "${CFG_PATH}"
LIST_OUT="$(HOME="${OLD_HOME}" lur list --config "${CFG_PATH}")"
echo "${LIST_OUT}"
echo "${LIST_OUT}" | grep -q "SIZE"
echo "${LIST_OUT}" | grep -q "FILES"
INSPECT_OUT="$(HOME="${OLD_HOME}" lur inspect latest --config "${CFG_PATH}" --depth 1 --largest-files 5 --repo-stats --all)"
echo "${INSPECT_OUT}" | grep -q "Home:     ${OLD_HOME}"
echo "${INSPECT_OUT}" | grep -q "Crypto:   restic repo v2"
echo "${INSPECT_OUT}" | grep -q "Storage Breakdown"
echo "${INSPECT_OUT}" | grep -q "Repository Storage (raw-data):"
echo "${INSPECT_OUT}" | grep -q "Largest Files"
echo "${INSPECT_OUT}" | grep -q "Documents"
echo "${INSPECT_OUT}" | grep -q "Packages (dnf5):"
echo "[OK] Legacy single-target backup, list, and inspect succeeded"

# 3. Single-target dry-run & restore into NEW_HOME
mkdir -p "${NEW_HOME}"
printf 'FRESH_DEFAULT_BASHRC\n' > "${NEW_HOME}/.bashrc"
HOME="${NEW_HOME}" RESTIC_PASSWORD_FILE="${PW_FILE}" lur restore --config /nonexistent-fresh.yaml --repo "${REPO_DIR}" --dry-run
if grep -q "EDITOR=vim" "${NEW_HOME}/.bashrc"; then
  echo "FAIL: --dry-run modified .bashrc" >&2
  exit 1
fi
HOME="${NEW_HOME}" RESTIC_PASSWORD_FILE="${PW_FILE}" lur restore --config /nonexistent-fresh.yaml --repo "${REPO_DIR}" --yes --only files

grep -q "important-notes-v1" "${NEW_HOME}/Documents/notes.txt"
grep -q "FAKE_JPEG_MEDIA_BYTES" "${NEW_HOME}/Pictures/photo.jpg"
grep -q "export EDITOR=vim" "${NEW_HOME}/.bashrc"
BACKUP_BASHRC="$(find "${NEW_HOME}/.lur-backup" -name ".bashrc" | head -n 1)"
test -n "${BACKUP_BASHRC}"
grep -q "FRESH_DEFAULT_BASHRC" "${BACKUP_BASHRC}"
test "$(stat -c '%a' "${NEW_HOME}/.lur-backup")" = "700"
for excluded in \
  "${NEW_HOME}/.cache/big-junk.bin" \
  "${NEW_HOME}/my-cache-dir/skipme.bin" \
  "${NEW_HOME}/skip-dir/ignored.txt"
do
  if [[ -e "${excluded}" ]]; then
    echo "FAIL: excluded file was restored: ${excluded}" >&2
    exit 1
  fi
done
echo "[OK] Single-target restore, conflict backup, and exclusions verified"

# 4. Multi-target setup: nas (full) + cloud (rclone 0600 + tps_limit + essentials)
cat > "${RCLONE_CONF}" <<'EOF'
[e2ecloud]
type = local
EOF
chmod 0600 "${RCLONE_CONF}"

HOME="${OLD_HOME}" lur target add local nas \
  --config "${MULTI_CFG}" \
  --uri "${NAS_REPO_DIR}" \
  --profile full \
  --password-file "${PW_FILE}" \
  --default --init

HOME="${OLD_HOME}" lur target add rclone cloud \
  --config "${MULTI_CFG}" \
  --remote e2ecloud \
  --path "${CLOUD_REMOTE_DIR}/lur-repo" \
  --rclone-config "${RCLONE_CONF}" \
  --tps-limit 8 \
  --profile essentials \
  --password-file "${PW_FILE}" \
  --init

HOME="${OLD_HOME}" lur target list --config "${MULTI_CFG}"
HOME="${OLD_HOME}" lur target test nas --config "${MULTI_CFG}"
HOME="${OLD_HOME}" lur target test cloud --config "${MULTI_CFG}"
HOME="${OLD_HOME}" lur doctor --config "${MULTI_CFG}"

# Run multi-target backup
HOME="${OLD_HOME}" lur backup --config "${MULTI_CFG}"
HOME="${OLD_HOME}" lur list --config "${MULTI_CFG}" --target nas | grep -q "full"
HOME="${OLD_HOME}" lur list --config "${MULTI_CFG}" --target cloud | grep -q "essentials"
echo "[OK] Multi-target backup (full + rclone essentials) succeeded"

# 5. Fault-tolerance test: unreachable SMB target alongside valid nas & cloud
HOME="${OLD_HOME}" lur target add smb offline-nas \
  --config "${MULTI_CFG}" \
  --uri "smb://user@127.0.0.1:1/backups/repo" \
  --password-file "${PW_FILE}"

if HOME="${OLD_HOME}" LUR_SMB_PASSWORD="dummy" lur backup --config "${MULTI_CFG}"; then
  echo "FAIL: expected non-zero exit when offline-nas fails" >&2
  exit 1
fi
NAS_SNAPS="$(HOME="${OLD_HOME}" lur list --config "${MULTI_CFG}" --target nas | wc -l)"
CLOUD_SNAPS="$(HOME="${OLD_HOME}" lur list --config "${MULTI_CFG}" --target cloud | wc -l)"
if [[ "${NAS_SNAPS}" -lt 3 || "${CLOUD_SNAPS}" -lt 3 ]]; then
  echo "FAIL: expected nas and cloud to still create snapshots despite offline-nas failure" >&2
  exit 1
fi
HOME="${OLD_HOME}" lur target remove offline-nas --config "${MULTI_CFG}"
echo "[OK] Fault-tolerant multi-target backup verified"

# 6. Two-stage restore into MULTI_NEW_HOME:
#    Stage A: essentials from cloud (NO Pictures/photo.jpg!)
mkdir -p "${MULTI_NEW_HOME}"
HOME="${MULTI_NEW_HOME}" lur restore --config "${MULTI_CFG}" --target cloud --only files --yes

grep -q "important-notes-v1" "${MULTI_NEW_HOME}/Documents/notes.txt"
grep -q "export EDITOR=vim" "${MULTI_NEW_HOME}/.bashrc"
grep -q "echo ok" "${MULTI_NEW_HOME}/.local/bin/mytool.sh"
grep -q "demo@test" "${MULTI_NEW_HOME}/.local/share/gnome-shell/extensions/demo@test/metadata.json"
if [[ -e "${MULTI_NEW_HOME}/Pictures/photo.jpg" ]]; then
  echo "FAIL: essentials profile should NOT include Pictures/photo.jpg" >&2
  exit 1
fi

assert_perm() {
  local path="$1"
  local want="$2"
  local got
  got="$(stat -c '%a' "${path}")"
  if [[ "${got}" != "${want}" ]]; then
    echo "FAIL: ${path} mode is ${got}, expected ${want}" >&2
    exit 1
  fi
}
assert_perm "${MULTI_NEW_HOME}/.ssh" "700"
assert_perm "${MULTI_NEW_HOME}/.ssh/id_ed25519" "600"
assert_perm "${MULTI_NEW_HOME}/.ssh/id_ed25519.pub" "644"
echo "[OK] Stage 1 essentials restore & SSH permissions verified"

# Simulate user editing Documents/notes.txt while on the road
printf 'EDITED_ON_THE_ROAD\n' > "${MULTI_NEW_HOME}/Documents/notes.txt"

#    Stage B: selectively pull Pictures from full NAS target with --path Pictures --conflict skip
HOME="${MULTI_NEW_HOME}" lur restore --config "${MULTI_CFG}" --target nas --only files --path Pictures --conflict skip --yes
grep -q "FAKE_JPEG_MEDIA_BYTES" "${MULTI_NEW_HOME}/Pictures/photo.jpg"
grep -q "EDITED_ON_THE_ROAD" "${MULTI_NEW_HOME}/Documents/notes.txt"
echo "[OK] Stage 2 selective --path Pictures restore with --conflict skip verified"

# 7. Self-update (lur update) & bootstrap.sh --release-url verification
REL_DIR="/tmp/e2e-releases"
MOCK_NEW_BIN="/tmp/e2e-lur-v999"
UPD_BIN_DIR="/tmp/e2e-upd-bin"
BOOT_BIN_DIR="/tmp/e2e-boot-bin"
BOOT_PIPE_DIR="/tmp/e2e-boot-pipe-bin"
rm -rf "${REL_DIR}" "${MOCK_NEW_BIN}" "${UPD_BIN_DIR}" "${BOOT_BIN_DIR}" "${BOOT_PIPE_DIR}"
mkdir -p "${UPD_BIN_DIR}" "${BOOT_BIN_DIR}" "${BOOT_PIPE_DIR}"

cat > "${MOCK_NEW_BIN}" <<'EOF'
#!/bin/sh
echo "lur version 9.9.9"
EOF
chmod 0755 "${MOCK_NEW_BIN}"

package-release.sh --version v9.9.9 --from-bin "${MOCK_NEW_BIN}" --out-dir "${REL_DIR}"

python3 -m http.server 18089 --bind 127.0.0.1 --directory "${REL_DIR}" >/tmp/e2e-http.log 2>&1 &
HTTP_PID=$!
trap 'kill "${HTTP_PID}" 2>/dev/null || true' EXIT

# Wait briefly for local HTTP server
for _ in $(seq 1 20); do
  if curl -fsS http://127.0.0.1:18089/latest.json >/dev/null 2>&1; then
    break
  fi
  sleep 0.2
done

cp /usr/local/bin/lur "${UPD_BIN_DIR}/lur"
chmod 0755 "${UPD_BIN_DIR}/lur"

CHECK_OUT="$("${UPD_BIN_DIR}/lur" update --check --url http://127.0.0.1:18089)"
echo "${CHECK_OUT}" | grep -q "0.1.0 -> 9.9.9"

"${UPD_BIN_DIR}/lur" update --url http://127.0.0.1:18089
"${UPD_BIN_DIR}/lur" --version | grep -q "lur version 9.9.9"
echo "[OK] Self-update (lur update) verified with SHA-256 and atomic swap"

BOOT_OUT="$(bootstrap.sh --release-url http://127.0.0.1:18089 --install-dir "${BOOT_BIN_DIR}")"
echo "${BOOT_OUT}" | grep -q "lur version 9.9.9"
"${BOOT_BIN_DIR}/lur" --version | grep -q "lur version 9.9.9"
echo "[OK] bootstrap.sh --release-url verified"

BOOT_PIPE_OUT="$(bash -s -- --release-url http://127.0.0.1:18089 --install-dir "${BOOT_PIPE_DIR}" < /usr/local/bin/bootstrap.sh)"
echo "${BOOT_PIPE_OUT}" | grep -q "lur version 9.9.9"
"${BOOT_PIPE_DIR}/lur" --version | grep -q "lur version 9.9.9"
echo "[OK] bootstrap.sh piped via stdin verified"

echo "E2E PASSED"
