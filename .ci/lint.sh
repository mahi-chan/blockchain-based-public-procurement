#!/usr/bin/env bash
# Project-specific static checks (called by the CI template at the end of Init, ubuntu-latest, no Fabric
# binaries preinstalled). Also runnable locally from anywhere: bash .ci/lint.sh
#   1. network/tests/static_check.py (offline checks of the compose files, scripts and configs)
#   2. network/configtx.yaml validated with the official Fabric 3.1.5 configtxgen: bootstrap every org with
#      scripts/org-bootstrap.sh (openssl) and build the ProcurementChannel genesis block.
set -euo pipefail

ROOT=$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)
cd "$ROOT" || exit 1

FABRIC_VERSION=3.1.5
FABRIC_TGZ="hyperledger-fabric-linux-amd64-${FABRIC_VERSION}.tar.gz"
FABRIC_URL="https://github.com/hyperledger/fabric/releases/download/v${FABRIC_VERSION}/${FABRIC_TGZ}"
FABRIC_SHA256=b9c31fd490991e76f8acb1835dee09fc19fee5428cb13e190ee6e0bdd2c37858

echo "==> static_check.py"
python3 -c 'import yaml' 2>/dev/null || python3 -m pip install --quiet --user 'PyYAML==6.0.3'
python3 network/tests/static_check.py

echo "==> configtx.yaml with Fabric ${FABRIC_VERSION} configtxgen"
WORK=$(mktemp -d)
trap 'rm -rf "$WORK"' EXIT
curl -fsSL --retry 5 --retry-all-errors --retry-delay 3 -o "$WORK/$FABRIC_TGZ" "$FABRIC_URL"
echo "$FABRIC_SHA256  $WORK/$FABRIC_TGZ" | sha256sum -c -
mkdir "$WORK/fabric"
tar -xzf "$WORK/$FABRIC_TGZ" -C "$WORK/fabric" bin/configtxgen

# configtx.yaml resolves its MSP and TLS paths relative to its own directory: stage a copy next to the
# generated material so the working tree stays untouched.
CFG="$WORK/cfg"
mkdir "$CFG"
cp network/configtx.yaml "$CFG/"
for o in bppa bcc cag acc civil bb finance lged; do
  ORG_DIR="$WORK/organizations" EXCHANGE_DIR="$CFG/exchange" bash network/scripts/org-bootstrap.sh "$o" >/dev/null
done
FABRIC_CFG_PATH="$CFG" "$WORK/fabric/bin/configtxgen" -profile ProcurementChannel \
  -outputBlock "$WORK/procurement.block" -channelID procurement
[ -s "$WORK/procurement.block" ] || { echo "ERROR: genesis block is empty" >&2; exit 1; }
FABRIC_CFG_PATH="$CFG" "$WORK/fabric/bin/configtxgen" -inspectBlock "$WORK/procurement.block" >/dev/null
echo "configtx.yaml OK: ProcurementChannel genesis block generated and inspected"
