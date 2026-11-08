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

retry() { # retry <attempts> <sleep-seconds> <cmd...>  (any failure is retried: use for the peer CLI only)
  local n="$1" s="$2" i
  shift 2
  for ((i = 1; i <= n; i++)); do
    "$@" && return 0
    [ "$i" -lt "$n" ] && sleep "$s"
  done
  return 1
}

# osnJoin/osnList return 2 on transport errors (retry) and 1 on HTTP errors (fail now, body already printed)
for k in "${ORDERER_ORGS[@]}"; do
  info "osnadmin join: $(ordHost "$k")"
  joined=0
  for attempt in 1 2 3 4 5 6 7 8; do
    rc=0
    osnJoin "$k" || rc=$?
    [ "$rc" -eq 0 ] && { joined=1; break; }
    [ "$rc" -eq 1 ] && die "osnadmin channel join rejected for orderer $k (see output above and: docker logs $(ordHost "$k"))"
    sleep 2
  done
  [ "$joined" -eq 1 ] || die "orderer $k admin endpoint unreachable (docker logs $(ordHost "$k"))"
done

for k in "${ORDERER_ORGS[@]}"; do
  rel=""
  for attempt in $(seq 1 15); do
    rc=0
    body=$(osnList "$k") || rc=$?
    [ "$rc" -eq 1 ] && die "osnadmin channel list failed for orderer $k (see output above)"
    if [ "$rc" -eq 0 ]; then
      rel=$(printf '%s\n' "$body" | jq -r .consensusRelation)
      [ "$rel" = "consenter" ] && break
    fi
    sleep 2
  done
  [ "$rel" = "consenter" ] || die "orderer $k is not a consenter on $CHANNEL (relation: '${rel:-unknown}')"
done
info "${#ORDERER_ORGS[@]}/${#ORDERER_ORGS[@]} orderers are consenters"

for k in "${PEER_ORGS[@]}"; do
  setPeerEnv "$k"
  # capture first: grep -q closing the pipe early would SIGPIPE `peer` and fail under pipefail
  joined_list=$(peer channel list 2>/dev/null || true)
  if printf '%s\n' "$joined_list" | grep -qx "$CHANNEL"; then
    info "peer $(peerHost "$k") already joined"
  else
    info "peer channel join: $(peerHost "$k")"
    retry 5 2 peer channel join -b "$ARTIFACTS_DIR/$CHANNEL.block" >/dev/null 2>&1 ||
      die "peer channel join failed for $k (see: docker logs $(peerHost "$k"))"
  fi
done


setPeerEnv bppa
n=0
for _ in $(seq 1 30); do
  n=$(discover --peerTLSCA "$CORE_PEER_TLS_ROOTCERT_FILE" \
    --userKey "$CORE_PEER_MSPCONFIGPATH/keystore/priv_sk" \
    --userCert "$CORE_PEER_MSPCONFIGPATH/signcerts/Admin@bppa.pcbd.bd-cert.pem" \
    --MSP BPPAMSP peers --channel "$CHANNEL" --server "localhost:${PEER_PORT[bppa]}" 2>/dev/null | jq length 2>/dev/null) || n=0
  [ "$n" = "${#PEER_ORGS[@]}" ] && break
  sleep 2
done
[ "$n" = "${#PEER_ORGS[@]}" ] || die "service discovery sees $n peers, expected ${#PEER_ORGS[@]} (gossip may still be converging; re-run './network.sh channel')"
info "service discovery sees $n/${#PEER_ORGS[@]} peers; channel $CHANNEL ready"
