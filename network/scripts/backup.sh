#!/usr/bin/env bash
# Archive everything that cannot be re-created: crypto material and CA/enrollment secrets (organizations/, .env.local,
# channel-artifacts/) and the named volumes (ledgers, orderer WALs, CA databases, CouchDB, IPFS).
#   usage: backup.sh <dir>     writes <dir>/pcbd-backup-<timestamp>/ (mode 700); the archives contain private keys,
#                              so keep the directory on encrypted storage
# For a consistent ledger copy the nodes must be stopped: `docker stop $(docker ps -q --filter network=pcbd)`.
# The script refuses while containers run unless PCBD_BACKUP_HOT=1 (a hot copy may be torn; fine for a rehearsal).
# Restore: README, 'Backup and restore'. Opening-key shares (the app's opening-shares/ directory) are held by the
# individual TOC members and are NOT in this backup.
set -euo pipefail
SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
# shellcheck source=lib.sh
. "$SCRIPT_DIR/lib.sh"

check_docker
dest="${1:?usage: backup.sh <dir>}"
[ -d "$ORG_DIR" ] || die "nothing to back up: $ORG_DIR missing"
running=0
for proj in pcbd-net pcbd-ca pcbd-ipfs pcbd-cc; do # ipfs and the CA/chaincode stacks are separate compose projects
  running=$((running + $(docker ps -q --filter "label=com.docker.compose.project=$proj" | wc -l)))
done
if [ "$running" -gt 0 ] && [ "${PCBD_BACKUP_HOT:-}" != 1 ]; then
  die "$running containers are running. Stop them first (docker stop \$(docker ps -q --filter label=com.docker.compose.project)) or set PCBD_BACKUP_HOT=1 for a hot copy."
fi
out="$dest/pcbd-backup-$(date +%Y%m%d-%H%M%S)"
(umask 077 && mkdir -p "$out")
info "files -> $out/files.tar.gz"
files=(organizations .env.local)
[ -d "$ARTIFACTS_DIR" ] && files+=(channel-artifacts) # absent before 'up' finished; any other tar error is fatal
tar -C "$NETWORK_DIR" -czf "$out/files.tar.gz" "${files[@]}"
chmod 600 "$out/files.tar.gz"
# any image with tar works; the pinned CouchDB image is already pulled
img="couchdb:${COUCHDB_VERSION}@${COUCHDB_DIGEST}"
for v in $(docker volume ls -q | grep -E '^pcbd-(net|ca|ipfs)_' || true); do
  info "volume $v"
  # runs as root to read every file of the volume; the archive is handed back to the calling user, mode 600
  docker run --rm --entrypoint sh -v "$v:/v:ro" -v "$(cd "$out" && pwd):/out" "$img" -c \
    'tar -C /v -czf "/out/vol-$0.tar.gz" . && chown "$1" "/out/vol-$0.tar.gz" && chmod 600 "/out/vol-$0.tar.gz"' "$v" "$(id -u):$(id -g)" ||
    die "backup of volume $v failed"
done
info "backup complete: $out"
