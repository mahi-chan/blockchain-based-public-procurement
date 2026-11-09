#!/usr/bin/env bash
# Prepare an ubuntu-latest runner for the `//go:build integration` tests (app/e2e): Fabric 3.1.5 and
# Fabric CA 1.5.22 binaries + config from the official release tarballs (pinned sha256), and the container
# images pinned in network/versions.env. Run from the repo root.
# Installs into $FABRIC_SAMPLES (default ~/fabric/fabric-samples, which network/env.sh also defaults to).
set -euo pipefail

ROOT=$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)
cd "$ROOT" || exit 1

# versions come from network/versions.env; the sha256 values pin the release assets of exactly those versions
# shellcheck source=../network/versions.env
. network/versions.env
if [ "$FABRIC_VERSION" != 3.1.5 ] || [ "$CA_VERSION" != 1.5.22 ]; then
  echo "ERROR: network/versions.env changed; update the pinned sha256 values in $0" >&2
  exit 1
fi
FABRIC_SHA256=b9c31fd490991e76f8acb1835dee09fc19fee5428cb13e190ee6e0bdd2c37858
CA_SHA256=7f52ab98481ac0e4bfcf5b5aabfb403fa692ee100ae3b2ca3bf3f2152851573d

DEST="${FABRIC_SAMPLES:-$HOME/fabric/fabric-samples}"
WORK=$(mktemp -d)
trap 'rm -rf "$WORK"' EXIT
mkdir -p "$DEST"

fetch() { # <url> <sha256> <file>
  curl -fsSL --retry 5 --retry-all-errors --retry-delay 3 -o "$WORK/$3" "$1"
  echo "$2  $WORK/$3" | sha256sum -c -
  tar -xzf "$WORK/$3" -C "$DEST"
}
fetch "https://github.com/hyperledger/fabric/releases/download/v${FABRIC_VERSION}/hyperledger-fabric-linux-amd64-${FABRIC_VERSION}.tar.gz" \
  "$FABRIC_SHA256" fabric.tgz
fetch "https://github.com/hyperledger/fabric-ca/releases/download/v${CA_VERSION}/hyperledger-fabric-ca-linux-amd64-${CA_VERSION}.tar.gz" \
  "$CA_SHA256" ca.tgz

"$DEST/bin/peer" version | sed -n 1,2p
"$DEST/bin/fabric-ca-client" version | sed -n 1,2p
if [ -n "${GITHUB_PATH:-}" ]; then echo "$DEST/bin" >>"$GITHUB_PATH"; fi

# pulled by digest (tag@sha256), exactly what the compose files reference
for image in "hyperledger/fabric-peer:${FABRIC_VERSION}@${FABRIC_PEER_DIGEST}" "hyperledger/fabric-orderer:${FABRIC_VERSION}@${FABRIC_ORDERER_DIGEST}" \
  "hyperledger/fabric-ca:${CA_VERSION}@${FABRIC_CA_DIGEST}" "couchdb:${COUCHDB_VERSION}@${COUCHDB_DIGEST}" "ipfs/kubo:${KUBO_VERSION}@${KUBO_DIGEST}"; do
  docker pull --quiet "$image"
done

mkdir -p .ci/artifacts
docker info 2>/dev/null | grep -E 'Total Memory|CPUs' || true
free -m | sed -n 1,2p
