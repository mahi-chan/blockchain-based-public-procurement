#!/usr/bin/env bash
# Join the 7 orderers (osnadmin, mutual TLS) and the 6 peers to channel `procurement`, then check that
# service discovery sees all 6 peers. Idempotent: already-joined nodes are skipped.
set -euo pipefail
SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
# shellcheck source=lib.sh
. "$SCRIPT_DIR/lib.sh"

check_fabric_bins peer osnadmin discover
need_tools
[ -s "$ARTIFACTS_DIR/$CHANNEL.block" ] || die "$ARTIFACTS_DIR/$CHANNEL.block missing. Run './network.sh up' first."

retry() { # retry <attempts> <sleep-seconds> <cmd...>
  local n="$1" s="$2" i
  shift 2
  for ((i = 1; i <= n; i++)); do
    "$@" && return 0
    [ "$i" -lt "$n" ] && sleep "$s"
  done
  return 1
}

for k in "${ORDERER_ORGS[@]}"; do
  if osnList "$k" >/dev/null 2>&1; then
    info "orderer $k already on $CHANNEL"
  else
    info "osnadmin join: $(ordHost "$k")"
    retry 5 2 osnJoin "$k" >/dev/null || die "osnadmin channel join failed for orderer $k (see: docker logs $(ordHost "$k"))"
  fi
done

for k in "${ORDERER_ORGS[@]}"; do
  rel=$(retry 15 2 osnList "$k" | jq -r .consensusRelation) || rel=""
  [ "$rel" = "consenter" ] || die "orderer $k is not a consenter on $CHANNEL (relation: '${rel:-unknown}')"
done
info "7/7 orderers are consenters"

for k in "${PEER_ORGS[@]}"; do
  setPeerEnv "$k"
  if peer channel list 2>/dev/null | grep -qx "$CHANNEL"; then
    info "peer $(peerHost "$k") already joined"
  else
    info "peer channel join: $(peerHost "$k")"
    retry 5 2 peer channel join -b "$ARTIFACTS_DIR/$CHANNEL.block" >/dev/null 2>&1 ||
      die "peer channel join failed for $k (see: docker logs $(peerHost "$k"))"
  fi
done

setPeerEnv bppa
n=0
for _ in $(seq 1 15); do
  n=$(discover --peerTLSCA "$CORE_PEER_TLS_ROOTCERT_FILE" \
    --userKey "$CORE_PEER_MSPCONFIGPATH/keystore/priv_sk" \
    --userCert "$CORE_PEER_MSPCONFIGPATH/signcerts/Admin@bppa.pcbd.bd-cert.pem" \
    --MSP BPPAMSP peers --channel "$CHANNEL" --server "localhost:${PEER_PORT[bppa]}" 2>/dev/null | jq length 2>/dev/null) || n=0
  [ "$n" = "${#PEER_ORGS[@]}" ] && break
  sleep 2
done
[ "$n" = "${#PEER_ORGS[@]}" ] || die "service discovery sees $n peers, expected ${#PEER_ORGS[@]} (gossip may still be converging; re-run './network.sh channel')"
info "service discovery sees $n/${#PEER_ORGS[@]} peers; channel $CHANNEL ready"
