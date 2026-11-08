#!/usr/bin/env bash
# Build, package, install, approve and commit the procurechain chaincode (CCaaS, mutual TLS).
#   usage: deploy-cc.sh [demo|real]     demo = image built with -tags demotime (1 day = 5 s); default real
# Idempotent: TLS material and the package are created once (untracked, under organizations/ and
# channel-artifacts/); installs, approvals and the commit are skipped when already done; the CCaaS container is
# (re)started with the current package ID every time.
set -euo pipefail
SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
# shellcheck source=lib.sh
. "$SCRIPT_DIR/lib.sh"

MODE="${1:-real}"
case "$MODE" in demo | real) ;; *) die "usage: deploy-cc.sh [demo|real]" ;; esac
check_docker
need_tools
check_fabric_bins peer
[ -s "$ARTIFACTS_DIR/$CHANNEL.block" ] || die "$ARTIFACTS_DIR/$CHANNEL.block missing. Run './network.sh up' and './network.sh channel' first."
load_env_local

CC_VERSION=1.0
CC_LABEL="${CC_NAME}_${CC_VERSION}"
CC_ADDRESS="procurechain-ccaas:9999"
POLICY="AND('BPPAMSP.peer','BCCMSP.peer')"
# Lifecycle endorsement (configtx.yaml) needs BPPA, CAG, ACC and 2 of BCC/LGED; the chaincode policy needs BCC.
# The Civil observer installs and approves (a peer only runs chaincode its org approved) but is not needed to commit.
APPROVERS=(bppa cag acc bcc lged)
CC_SRC="$NETWORK_DIR/../chaincode"
TLS_DIR="$ORG_DIR/ccaas-tls"
PKG="$ARTIFACTS_DIR/$CC_NAME.tar.gz"
ORDERER_ARGS=(-o localhost:"${ORDERER_PORT[bppa]}" --ordererTLSHostnameOverride "$(ordHost bppa)" --tls --cafile "$ORDERER_CA")

# ---- 1. image -------------------------------------------------------------------------------------------------
info "building image procurechain-ccaas:$MODE"
build_args=()
[ "$MODE" = demo ] && build_args=(--build-arg GO_TAGS=demotime)
docker build ${build_args[@]+"${build_args[@]}"} -t "procurechain-ccaas:$MODE" "$CC_SRC" >/dev/null

# ---- 2. TLS material: a private CA for the chaincode channel (server cert for the container, client cert for the
# peers). The peers trust it through root_cert in connection.json, not through the Fabric TLS CAs. ----------------
if [ ! -s "$TLS_DIR/server.crt" ] || [ ! -s "$TLS_DIR/client.crt" ]; then
  info "generating CCaaS TLS material (CA, server cert for $CC_ADDRESS, peer client cert)"
  rm -rf "$TLS_DIR" "$PKG"
  mkdir -p "$TLS_DIR"
  (
    umask 077
    cd "$TLS_DIR"
    openssl ecparam -name prime256v1 -genkey -noout | openssl pkcs8 -topk8 -nocrypt -out ca.key
    openssl req -x509 -new -key ca.key -sha256 -days 1095 -subj "/CN=procurechain-ccaas-ca/O=pcbd.bd" \
      -addext "basicConstraints=critical,CA:TRUE,pathlen:0" -addext "keyUsage=critical,keyCertSign,cRLSign" -out ca.crt
    for kind in server client; do
      openssl ecparam -name prime256v1 -genkey -noout | openssl pkcs8 -topk8 -nocrypt -out "$kind.key"
    done
    printf 'basicConstraints=CA:FALSE\nkeyUsage=digitalSignature\nextendedKeyUsage=serverAuth\nsubjectAltName=DNS:procurechain-ccaas\n' >server.ext
    printf 'basicConstraints=CA:FALSE\nkeyUsage=digitalSignature\nextendedKeyUsage=clientAuth\n' >client.ext
    for kind in server client; do
      cn=procurechain-ccaas
      [ "$kind" = client ] && cn=pcbd-peers-chaincode-client
      openssl req -new -key "$kind.key" -subj "/CN=$cn/O=pcbd.bd" -out "$kind.csr"
      openssl x509 -req -in "$kind.csr" -CA ca.crt -CAkey ca.key -set_serial "0x$(openssl rand -hex 16)" -days 1095 \
        -sha256 -extfile "$kind.ext" -out "$kind.crt" 2>/dev/null
    done
    rm -f ./*.csr ./*.ext ca.key # the CA key is only needed to sign the two leaf certs above
  )
  openssl verify -CAfile "$TLS_DIR/ca.crt" "$TLS_DIR/server.crt" "$TLS_DIR/client.crt" >/dev/null || die "CCaaS TLS certificates do not verify"
fi

# ---- 3. package (deterministic tar, so the package ID is stable for one TLS set) ---------------------------------
if [ ! -s "$PKG" ]; then
  info "packaging $CC_LABEL (type ccaas, tls_required, client_auth_required)"
  tmp=$(mktemp -d)
  trap 'rm -rf "$tmp"' EXIT
  chmod 700 "$tmp"
  jq --arg addr "$CC_ADDRESS" --rawfile root "$TLS_DIR/ca.crt" --rawfile cert "$TLS_DIR/client.crt" --rawfile key "$TLS_DIR/client.key" \
    '.address=$addr | .tls_required=true | .client_auth_required=true | .root_cert=$root | .client_cert=$cert | .client_key=$key' \
    "$CC_SRC/ccaas/connection.json" >"$tmp/connection.json"
  jq --arg label "$CC_LABEL" '.type="ccaas" | .label=$label' "$CC_SRC/ccaas/metadata.json" >"$tmp/metadata.json"
  tar_det() { tar --sort=name --mtime='UTC 2020-01-01' --owner=0 --group=0 --numeric-owner -C "$tmp" -cf - "$@" | gzip -n; }
  tar_det connection.json >"$tmp/code.tar.gz"
  mkdir -p "$ARTIFACTS_DIR"
  (umask 077 && tar_det metadata.json code.tar.gz >"$PKG")
fi
PKG_ID="$CC_LABEL:$(sha256sum "$PKG" | cut -d' ' -f1)"
info "package id: $PKG_ID"

committed() { # prints the committed sequence, empty if none
  setPeerEnv bppa
  peer lifecycle chaincode querycommitted -C "$CHANNEL" -n "$CC_NAME" --output json 2>/dev/null | jq -r '.sequence // empty' || true
}
# Sequence: 1 on a fresh channel; the committed one when version and package ID (as approved by BPPA) are what we deploy;
# otherwise committed+1 (a new definition). The signature policy is a constant of this script: changing it needs a
# version bump or an explicit sequence change by hand.
COMMITTED_SEQ=$(committed)
CC_SEQUENCE=1
if [ -n "$COMMITTED_SEQ" ]; then
  setPeerEnv bppa
  c_ver=$(peer lifecycle chaincode querycommitted -C "$CHANNEL" -n "$CC_NAME" --output json | jq -r .version)
  c_pkg=$(peer lifecycle chaincode queryapproved -C "$CHANNEL" -n "$CC_NAME" --sequence "$COMMITTED_SEQ" --output json 2>/dev/null |
    jq -r '.source.Type.LocalPackage.package_id // empty')
  if [ "$c_ver" = "$CC_VERSION" ] && [ "$c_pkg" = "$PKG_ID" ]; then CC_SEQUENCE=$COMMITTED_SEQ; else CC_SEQUENCE=$((COMMITTED_SEQ + 1)); fi
  info "committed sequence $COMMITTED_SEQ (version $c_ver, package ${c_pkg:-unknown}); deploying sequence $CC_SEQUENCE"
fi

# ---- 4. install on all 6 peers ----------------------------------------------------------------------------------
for k in "${PEER_ORGS[@]}"; do
  setPeerEnv "$k"
  if peer lifecycle chaincode queryinstalled --output json 2>/dev/null | jq -e --arg id "$PKG_ID" '.installed_chaincodes[]? | select(.package_id==$id)' >/dev/null; then
    info "already installed on $(peerHost "$k")"
  else
    info "installing on $(peerHost "$k")"
    out=$(peer lifecycle chaincode install "$PKG" 2>&1) || die "install failed on $(peerHost "$k"): $out"
  fi
done

# ---- 5. CCaaS container, always recreated with the current package ID --------------------------------------------
info "starting procurechain-ccaas ($MODE image)"
CHAINCODE_ID="$PKG_ID" CC_MODE="$MODE" CC_USER="$(id -u):$(id -g)" compose compose-cc.yaml up -d --force-recreate >/dev/null

# ---- 6. approve and commit ----------------------------------------------------------------------------------------
# Every peer org that serves queries or endorses must approve the definition (a peer refuses to run a chaincode its org
# has not approved), so the Civil observer approves too; it is just not needed for the commit.
approve() {
  local k=$1 out
  setPeerEnv "$k"
  if peer lifecycle chaincode queryapproved -C "$CHANNEL" -n "$CC_NAME" --sequence "$CC_SEQUENCE" --output json 2>/dev/null |
    jq -e --arg id "$PKG_ID" '.source.Type.LocalPackage.package_id==$id' >/dev/null; then
    info "${ORG_MSP[$k]} already approved"
    return 0
  fi
  info "approveformyorg: ${ORG_MSP[$k]}"
  out=$(peer lifecycle chaincode approveformyorg "${ORDERER_ARGS[@]}" --channelID "$CHANNEL" --name "$CC_NAME" \
    --version "$CC_VERSION" --package-id "$PKG_ID" --sequence "$CC_SEQUENCE" --signature-policy "$POLICY" --waitForEvent 2>&1) ||
    die "approve failed for ${ORG_MSP[$k]}: $out"
}
for k in "${PEER_ORGS[@]}"; do approve "$k"; done
if [ "$COMMITTED_SEQ" = "$CC_SEQUENCE" ]; then
  info "$CC_NAME already committed at sequence $CC_SEQUENCE"
else
  setPeerEnv bppa
  ready=$(peer lifecycle chaincode checkcommitreadiness --channelID "$CHANNEL" --name "$CC_NAME" --version "$CC_VERSION" \
    --sequence "$CC_SEQUENCE" --signature-policy "$POLICY" --output json)
  for k in "${APPROVERS[@]}"; do
    jq -e --arg m "${ORG_MSP[$k]}" '.approvals[$m]==true' <<<"$ready" >/dev/null || die "${ORG_MSP[$k]} has not approved: $ready"
  done
  peers=()
  for k in "${APPROVERS[@]}"; do
    peers+=(--peerAddresses "localhost:${PEER_PORT[$k]}" --tlsRootCertFiles "$ORG_DIR/peerOrganizations/$(orgDomain "$k")/peers/$(peerHost "$k")/tls/ca.crt")
  done
  info "commit $CC_NAME $CC_VERSION sequence $CC_SEQUENCE with policy $POLICY"
  out=$(peer lifecycle chaincode commit "${ORDERER_ARGS[@]}" --channelID "$CHANNEL" --name "$CC_NAME" --version "$CC_VERSION" \
    --sequence "$CC_SEQUENCE" --signature-policy "$POLICY" "${peers[@]}" --waitForEvent 2>&1) || die "commit failed: $out"
fi

# querycommitted on every peer that should serve queries; the committing peers learn the definition via gossip/orderer
for k in "${PEER_ORGS[@]}"; do
  setPeerEnv "$k"
  ok=0
  for _ in $(seq 1 20); do
    if peer lifecycle chaincode querycommitted -C "$CHANNEL" -n "$CC_NAME" >/dev/null 2>&1; then ok=1; break; fi
    sleep 1
  done
  [ "$ok" = 1 ] || die "chaincode definition not visible on $(peerHost "$k")"
done
setPeerEnv civil
peer lifecycle chaincode querycommitted -C "$CHANNEL" -n "$CC_NAME"
info "deploy complete ($MODE)"
