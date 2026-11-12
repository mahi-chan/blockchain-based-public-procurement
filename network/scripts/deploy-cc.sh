#!/usr/bin/env bash
# Build, package, install, approve and commit the procurechain chaincode (CCaaS, mutual TLS).
#   usage: deploy-cc.sh [demo|showcase|real]     demo = -tags demotime (1 day = 5 s); showcase = -tags showcasetime (1 day = 20 s); default real
# Idempotent: TLS material and the package are created once (untracked, under organizations/ and
# channel-artifacts/); installs, approvals and the commit are skipped when already done; the CCaaS container is
# (re)started with the current package IDs every time.
set -euo pipefail
SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
# shellcheck source=lib.sh
. "$SCRIPT_DIR/lib.sh"

MODE="${1:-real}"
case "$MODE" in demo | showcase | real) ;; *) die "usage: deploy-cc.sh [demo|showcase|real]" ;; esac
check_docker
need_tools
check_fabric_bins peer
[ -s "$ARTIFACTS_DIR/$CHANNEL.block" ] || die "$ARTIFACTS_DIR/$CHANNEL.block missing. Run './network.sh up' and './network.sh channel' first."
load_env_local

CC_VERSION=1.0
POLICY="AND('BPPAMSP.peer','BCCMSP.peer')"
# Lifecycle endorsement (configtx.yaml) needs BPPA, CAG, ACC and 2 of BCC/LGED; the chaincode policy needs BCC.
# The Civil observer installs and approves (a peer only runs chaincode its org approved) but is not needed to commit.
APPROVERS=(bppa cag acc bcc lged)
CC_SRC="$NETWORK_DIR/../chaincode"
TLS_ROOT="$ORG_DIR/ccaas-tls"
ORDERER_ARGS=(-o localhost:"${ORDERER_PORT[bppa]}" --ordererTLSHostnameOverride "$(ordHost bppa)" --tls --cafile "$ORDERER_CA")
cert_expiry_check

# ---- 1. image -------------------------------------------------------------------------------------------------
# Docker image IDs are not reproducible (a rebuild of identical source gets a new ID), so the image is built once per
# source hash and re-used: redeploying unchanged code keeps the package ID and the sequence, changed code gets a new image.
if [ -n "${CC_IMAGE_REF:-}" ]; then
  # CD: a prebuilt image, pulled by digest; nothing is built here.
  [[ "$CC_IMAGE_REF" =~ ^ghcr\.io/[a-z0-9._/-]+@sha256:[0-9a-f]{64}$ ]] || die "CC_IMAGE_REF must be ghcr.io/<path>@sha256:<64 hex>: $CC_IMAGE_REF"
  info "pulling $CC_IMAGE_REF"
  docker pull "$CC_IMAGE_REF" >/dev/null
  docker tag "$CC_IMAGE_REF" "procurechain-ccaas:$MODE"
  IMG_ID=$(docker image inspect --format '{{.Id}}' "procurechain-ccaas:$MODE")
else
  SRC_HASH=$(cd "$CC_SRC" && { cat Dockerfile go.mod go.sum; find . -maxdepth 1 -name '*.go' ! -name '*_test.go' | LC_ALL=C sort | xargs cat; } | sha256sum | cut -c1-12)
  IMG_TAG="procurechain-ccaas:$MODE-$SRC_HASH"
  if ! docker image inspect "$IMG_TAG" >/dev/null 2>&1; then
    info "building image $IMG_TAG"
    build_args=()
    [ "$MODE" = demo ] && build_args=(--build-arg GO_TAGS=demotime)
    [ "$MODE" = showcase ] && build_args=(--target showcase)
    docker build ${build_args[@]+"${build_args[@]}"} -t "$IMG_TAG" "$CC_SRC" >/dev/null
  fi
  docker tag "$IMG_TAG" "procurechain-ccaas:$MODE"
  IMG_ID=$(docker image inspect --format '{{.Id}}' "$IMG_TAG")
  # The label carries the build mode and the image ID, so the package ID (label + package hash) changes whenever the
  # code changes and the deploy below bumps the sequence; the mode in the label is what refuses demo-over-real.
fi
IMG_ID="${IMG_ID#sha256:}"
CC_LABEL="${CC_NAME}_${CC_VERSION}_${MODE}_${IMG_ID:0:12}"
info "chaincode label: $CC_LABEL"

# ---- 2. TLS material: one private CA per peer org (server cert for that org's container, client cert for that org's
# peer). The peer trusts only its own CA through root_cert in connection.json, not the Fabric TLS CAs. ---------------
declare -A PKG PKG_ID
gen_org_tls() {
  local k=$1 dir="$TLS_ROOT/$1" kind cn
  [ -s "$dir/server.crt" ] && [ -s "$dir/client.crt" ] && return 0
  info "generating CCaaS TLS material for $k (CA, server cert for procurechain-ccaas-$k, peer client cert)"
  rm -rf "$dir" "$ARTIFACTS_DIR/$CC_NAME-$k-"*.tar.gz
  mkdir -p "$dir"
  (
    umask 077
    cd "$dir"
    openssl ecparam -name prime256v1 -genkey -noout | openssl pkcs8 -topk8 -nocrypt -out ca.key
    openssl req -x509 -new -key ca.key -sha256 -days 1095 -subj "/CN=procurechain-ccaas-$k-ca/O=$(orgDomain "$k")" \
      -addext "basicConstraints=critical,CA:TRUE,pathlen:0" -addext "keyUsage=critical,keyCertSign,cRLSign" -out ca.crt
    printf 'basicConstraints=CA:FALSE\nkeyUsage=digitalSignature\nextendedKeyUsage=serverAuth\nsubjectAltName=DNS:procurechain-ccaas-%s\n' "$k" >server.ext
    printf 'basicConstraints=CA:FALSE\nkeyUsage=digitalSignature\nextendedKeyUsage=clientAuth\n' >client.ext
    for kind in server client; do
      openssl ecparam -name prime256v1 -genkey -noout | openssl pkcs8 -topk8 -nocrypt -out "$kind.key"
      cn=procurechain-ccaas-$k
      [ "$kind" = client ] && cn="$(peerHost "$k")-chaincode-client"
      openssl req -new -key "$kind.key" -subj "/CN=$cn/O=$(orgDomain "$k")" -out "$kind.csr"
      openssl x509 -req -in "$kind.csr" -CA ca.crt -CAkey ca.key -set_serial "0x$(openssl rand -hex 16)" -days 1095 \
        -sha256 -extfile "$kind.ext" -out "$kind.crt" 2>/dev/null
    done
    rm -f ./*.csr ./*.ext ca.key # the CA key is only needed to sign the two leaf certs above
  )
  openssl verify -CAfile "$dir/ca.crt" "$dir/server.crt" "$dir/client.crt" >/dev/null || die "CCaaS TLS certificates for $k do not verify"
}

# ---- 3. one package per org (deterministic tar, so the package ID is stable for one TLS set and one image) ----------
tar_det() { tar --sort=name --mtime='UTC 2020-01-01' --owner=0 --group=0 --numeric-owner -C "$1" -cf - "${@:2}" | gzip -n; }
make_pkg() {
  local k=$1 tmp
  gen_org_tls "$k"
  PKG[$k]="$ARTIFACTS_DIR/$CC_NAME-$k-${IMG_ID:0:12}.tar.gz"
  if [ ! -s "${PKG[$k]}" ]; then
    info "packaging $CC_LABEL for $k (type ccaas, tls_required, client_auth_required)"
    tmp=$(mktemp -d)
    chmod 700 "$tmp"
    jq --arg addr "procurechain-ccaas-$k:9999" --rawfile root "$TLS_ROOT/$k/ca.crt" --rawfile cert "$TLS_ROOT/$k/client.crt" --rawfile key "$TLS_ROOT/$k/client.key" \
      '.address=$addr | .tls_required=true | .client_auth_required=true | .root_cert=$root | .client_cert=$cert | .client_key=$key' \
      "$CC_SRC/ccaas/connection.json" >"$tmp/connection.json"
    jq --arg label "$CC_LABEL" '.type="ccaas" | .label=$label' "$CC_SRC/ccaas/metadata.json" >"$tmp/metadata.json"
    tar_det "$tmp" connection.json >"$tmp/code.tar.gz"
    mkdir -p "$ARTIFACTS_DIR"
    (umask 077 && tar_det "$tmp" metadata.json code.tar.gz >"${PKG[$k]}")
    rm -rf "$tmp"
  fi
  PKG_ID[$k]="$CC_LABEL:$(sha256sum "${PKG[$k]}" | cut -d' ' -f1)"
}
for k in "${PEER_ORGS[@]}"; do make_pkg "$k"; done
info "package id (bppa): ${PKG_ID[bppa]}"

# Prints the committed definition as JSON, or nothing when the chaincode is not committed on the channel. Any other
# failure (peer down, TLS, permission) aborts: guessing "not committed" there would re-use sequence 1 and hide an outage.
committed() {
  local out
  setPeerEnv bppa
  if out=$(peer lifecycle chaincode querycommitted -C "$CHANNEL" -n "$CC_NAME" --output json 2>&1); then
    printf '%s\n' "$out"
  elif printf '%s' "$out" | grep -qiE "namespace $CC_NAME is not defined|chaincode definition for '?$CC_NAME'? .*not found|no chaincode definition"; then
    return 0
  else
    die "querycommitted failed (peer unreachable or query error, NOT 'not committed'): $out"
  fi
}
# Sequence: 1 on a fresh channel; the committed one when version and package ID (as approved by BPPA) are what we deploy;
# otherwise committed+1 (a new definition). The signature policy is a constant of this script: changing it needs a
# version bump or an explicit sequence change by hand.
COMMITTED_JSON=$(committed)
COMMITTED_SEQ=""
CC_SEQUENCE=1
if [ -n "$COMMITTED_JSON" ]; then
  COMMITTED_SEQ=$(jq -r '.sequence // empty' <<<"$COMMITTED_JSON")
  [ -n "$COMMITTED_SEQ" ] || die "querycommitted returned no sequence: $COMMITTED_JSON"
  c_ver=$(jq -r .version <<<"$COMMITTED_JSON")
  # What each approving org approved (package ID, whose label carries the build mode). Fails closed: a committed
  # definition whose approval cannot be read, or has no package, is an error, never "not real".
  declare -A C_PKG
  for k in "${PEER_ORGS[@]}"; do
    setPeerEnv "$k"
    out=$(peer lifecycle chaincode queryapproved -C "$CHANNEL" -n "$CC_NAME" --sequence "$COMMITTED_SEQ" --output json 2>&1) ||
      die "queryapproved failed for ${ORG_MSP[$k]} at committed sequence $COMMITTED_SEQ: $out"
    C_PKG[$k]=$(jq -r '.source.Type.LocalPackage.package_id // empty' <<<"$out")
    [ -n "${C_PKG[$k]}" ] || die "${ORG_MSP[$k]} has no approved package for committed sequence $COMMITTED_SEQ; cannot tell demo from real: $out"
    # a demo or showcase (accelerated time) image must never replace a real one on a live channel
    if [ "$MODE" != real ] && [[ "${C_PKG[$k]}" == "${CC_NAME}_"*_real_* ]]; then
      die "refusing to deploy a ${MODE^^} image: ${ORG_MSP[$k]} approved a REAL build at sequence $COMMITTED_SEQ (${C_PKG[$k]}). Deploy 'real', or run './network.sh down' to start a demo network."
    fi
  done
  c_pkg="${C_PKG[bppa]}"
  if [ "$c_ver" = "$CC_VERSION" ] && [ "$c_pkg" = "${PKG_ID[bppa]}" ]; then CC_SEQUENCE=$COMMITTED_SEQ; else CC_SEQUENCE=$((COMMITTED_SEQ + 1)); fi
  info "committed sequence $COMMITTED_SEQ (version $c_ver, package ${c_pkg:-unknown}); deploying sequence $CC_SEQUENCE"
fi

# ---- 4. install on all 6 peers (each org its own package) -------------------------------------------------------------
for k in "${PEER_ORGS[@]}"; do
  setPeerEnv "$k"
  if peer lifecycle chaincode queryinstalled --output json 2>/dev/null | jq -e --arg id "${PKG_ID[$k]}" '.installed_chaincodes[]? | select(.package_id==$id)' >/dev/null; then
    info "already installed on $(peerHost "$k")"
  else
    info "installing on $(peerHost "$k")"
    out=$(peer lifecycle chaincode install "${PKG[$k]}" 2>&1) || die "install failed on $(peerHost "$k"): $out"
  fi
done

# ---- 5. CCaaS containers (one per peer org), recreated only when their package ID or image changed ---------------------------
info "starting 6 procurechain-ccaas containers ($MODE image)"
for k in "${PEER_ORGS[@]}"; do
  var="CHAINCODE_ID_$(printf '%s' "$k" | tr '[:lower:]' '[:upper:]')"
  export "$var=${PKG_ID[$k]}"
done
allow_demotime=""
[ "$MODE" = demo ] && allow_demotime=1
allow_showcasetime=""
[ "$MODE" = showcase ] && allow_showcasetime=1
CC_IMAGE="procurechain-ccaas:$MODE" PCBD_ALLOW_DEMOTIME="$allow_demotime" PCBD_ALLOW_SHOWCASETIME="$allow_showcasetime" CC_USER="$(id -u):$(id -g)" compose compose-cc.yaml up -d >/dev/null # compose recreates only containers whose package ID (env) or image changed

# ---- 6. approve and commit ----------------------------------------------------------------------------------------
# Every peer org that serves queries or endorses must approve the definition (a peer refuses to run a chaincode its org
# has not approved), so the Civil observer approves too; it is just not needed for the commit.
approve() {
  local k=$1 out
  setPeerEnv "$k"
  if peer lifecycle chaincode queryapproved -C "$CHANNEL" -n "$CC_NAME" --sequence "$CC_SEQUENCE" --output json 2>/dev/null |
    jq -e --arg id "${PKG_ID[$k]}" '.source.Type.LocalPackage.package_id==$id' >/dev/null; then
    info "${ORG_MSP[$k]} already approved"
    return 0
  fi
  info "approveformyorg: ${ORG_MSP[$k]}"
  out=$(peer lifecycle chaincode approveformyorg "${ORDERER_ARGS[@]}" --channelID "$CHANNEL" --name "$CC_NAME" \
    --version "$CC_VERSION" --package-id "${PKG_ID[$k]}" --sequence "$CC_SEQUENCE" --signature-policy "$POLICY" --waitForEvent 2>&1) ||
    die "approve failed for ${ORG_MSP[$k]}: $out"
}
for k in "${PEER_ORGS[@]}"; do approve "$k"; done
if [ "$COMMITTED_SEQ" = "$CC_SEQUENCE" ]; then
  info "$CC_NAME already committed at sequence $CC_SEQUENCE"
else
  # Each approval waited only for its own org's peer; the commit is endorsed by every approver's peer, so wait (bounded)
  # until each of them has all approvals in its ledger before committing.
  for p in "${APPROVERS[@]}"; do
    setPeerEnv "$p"
    for try in $(seq 1 60); do
      ready=$(peer lifecycle chaincode checkcommitreadiness --channelID "$CHANNEL" --name "$CC_NAME" --version "$CC_VERSION" \
        --sequence "$CC_SEQUENCE" --signature-policy "$POLICY" --output json)
      missing=""
      for k in "${APPROVERS[@]}"; do
        jq -e --arg m "${ORG_MSP[$k]}" '.approvals[$m]==true' <<<"$ready" >/dev/null || missing="$missing ${ORG_MSP[$k]}"
      done
      [ -z "$missing" ] && break
      [ "$try" -lt 60 ] || die "peer of ${ORG_MSP[$p]} still lacks approvals from:$missing after 60 s: $ready"
      sleep 1
    done
  done
  setPeerEnv bppa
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
