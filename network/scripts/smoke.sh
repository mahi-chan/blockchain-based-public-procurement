#!/usr/bin/env bash
# Peer-CLI smoke test (19 PASS lines) of the deployed chaincode with real user identities (Task 3.4). Prints PASS <name> /
# FAIL <name> and exits non-zero on any FAIL. Needs a network deployed with './network.sh deploy demo' (1 day = 5 s;
# override with SMOKE_DAY if the image was built with another time scale).
# It checks, on real peers, that key-level endorsement policies are enforced:
#   TENDER key: an amendment needs the PE's AND BPPA's AND CAG's peers (sbe-reject / sbe-reject-no-bppa / sbe-accept)
#   AWARD key:  an evaluation needs PE AND BPPA AND (CAG OR ACC) (award-reject / award-accept)
# Every run uses fresh IDs (SMOKE-<epoch>, BS<epoch>), so it can be repeated.
set -euo pipefail
SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
# shellcheck source=lib.sh
. "$SCRIPT_DIR/lib.sh"

check_fabric_bins peer
need_tools
cert_expiry_check # warn < 30 days, fail on an expired certificate
D="${SMOKE_DAY:-5}"
GRACE="${SMOKE_GRACE:-2}" # clock-skew grace of the demotime chaincode (SkewGrace); state-advancing calls wait this long past a deadline
RUN=$(date +%s)
T="SMOKE-$RUN"
BIDDER="BS$RUN"
ORDERER_ARGS=(-o localhost:"${ORDERER_PORT[bppa]}" --ordererTLSHostnameOverride "$(ordHost bppa)" --tls --cafile "$ORDERER_CA")
FAILS=0

sha() { printf '%s' "$1" | sha256sum | cut -c1-64; }
ctor() { jq -cn --arg f "$1" '{function:$f,Args:$ARGS.positional}' --args "${@:2}"; }

# invoke <org> <user> <endorser orgs, comma separated> <function> <args...>; prints the CLI output, never fails
invoke() {
  local org=$1 user=$2 ends=$3 e
  shift 3
  setPeerEnv "$org" "$user"
  local peers=()
  for e in ${ends//,/ }; do
    peers+=(--peerAddresses "localhost:${PEER_PORT[$e]}" --tlsRootCertFiles "$ORG_DIR/peerOrganizations/$(orgDomain "$e")/peers/$(peerHost "$e")/tls/ca.crt")
  done
  # "committed with status (...)" is an INFO log line.
  # BPPA's plain clients (registrar, bidders) cannot read blocks (D2: event/FilteredBlock is on Readers), so the CLI
  # cannot wait for their commit event: submit without waiting, then poll the BPPA admin's view until the height grows.
  if [ "$org" = bppa ] && [ -n "$user" ]; then
    local h0 out i
    h0=$(chain_height)
    out=$(FABRIC_LOGGING_SPEC=info peer chaincode invoke "${ORDERER_ARGS[@]}" -C "$CHANNEL" -n "$CC_NAME" "${peers[@]}" \
      -c "$(ctor "$@")" 2>&1 || true)
    if printf '%s' "$out" | grep -q 'Chaincode invoke successful'; then
      for ((i = 0; i < 60; i++)); do [ "$(chain_height)" -gt "$h0" ] && break; sleep 1; done
    fi
    printf '%s\n' "$out"
    return 0
  fi
  FABRIC_LOGGING_SPEC=info peer chaincode invoke "${ORDERER_ARGS[@]}" -C "$CHANNEL" -n "$CC_NAME" "${peers[@]}" --waitForEvent --waitForEventTimeout 90s \
    -c "$(ctor "$@")" 2>&1 || true
}
# block height as seen by the BPPA admin (0 when unreadable)
chain_height() {
  (setPeerEnv bppa && peer channel getinfo -c "$CHANNEL" 2>/dev/null | grep -o '"height":[0-9]*' | head -n1 | cut -d: -f2) || echo 0
}
query() { # query <org> <user> <function> <args...>
  local org=$1 user=$2
  shift 2
  setPeerEnv "$org" "$user"
  peer chaincode query -C "$CHANNEL" -n "$CC_NAME" -c "$(ctor "$@")" 2>&1 || true
}
pass() { echo "PASS $1"; }
fail() { echo "FAIL $1: $(printf '%s' "$2" | grep -vF '[grpc]' | tail -c 500)"; FAILS=$((FAILS + 1)); }
# expect <name> <output> <fixed string that must appear>
expect() { if printf '%s' "$2" | grep -qF -- "$3"; then pass "$1"; else fail "$1" "expected '$3' in: $2"; fi; }
# Bounded poll (60 s) until the four endorsing peers report the same block height, so the next endorsement sees the
# committed state of the previous transaction. Replaces fixed sleeps.
wait_sync() {
  local i k h
  local -a hs=()
  for ((i = 0; i < 60; i++)); do
    hs=()
    for k in bppa bcc lged cag; do
      h=$(setPeerEnv "$k" && peer channel getinfo -c "$CHANNEL" 2>/dev/null | grep -o '"height":[0-9]*' | head -n1) || h=""
      hs+=("$h")
    done
    if [ -n "${hs[0]}" ] && [ "$(printf '%s\n' "${hs[@]}" | sort -u | wc -l)" = 1 ]; then return 0; fi
    sleep 1
  done
  fail peers-in-sync "block heights still differ after 60 s: ${hs[*]}"
}
# BPPA-client invokes are not waited on by the CLI (see invoke), so "invoke successful" is their endorsement proof; a
# later step that depends on the transaction fails if it was invalidated at commit.
valid() {
  if ! printf '%s' "$2" | grep -qF "committed with status" && printf '%s' "$2" | grep -qF "Chaincode invoke successful"; then pass "$1"; else expect "$1" "$2" "committed with status (VALID)"; fi
  wait_sync
}

cert=$(userMSP bppa bidder1)/signcerts/cert.pem
fp=$(openssl x509 -in "$cert" -outform DER | sha256sum | cut -c1-64)
now=$(date +%s)
closing=$((now + 8 * D + 5))
opening=$((now + 9 * D + 5))
salt=$(sha "smoke-salt-$RUN")
est=$(printf 'PCBD-EST-v1|%s|%s|%s' "$T" 1000000 "$salt" | sha256sum | cut -c1-64)

# 1
valid register "$(invoke bppa registrar1 bppa,bcc RegisterBidder "$BIDDER" "$(sha "REG-$BIDDER")" "$fp")"
# 2 (a BIDDER may not register bidders)
expect wrong-role "$(invoke bppa bidder1 bppa,bcc RegisterBidder B999 "$(sha REG-B999)" "$fp")" "is not allowed, role"
# bppa/bidder1 (bidderId B001) bids below; register B001 once (an "already registered" error on a re-run is fine)
invoke bppa registrar1 bppa,bcc RegisterBidder B001 "$(sha REG-B001)" "$fp" >/dev/null
wait_sync
# the PE must be on the BPPA allow-list (idempotent; endorsed by BPPA+CAG+BCC so it also works on a re-run)
invoke bppa registrar1 bppa,cag,bcc RegisterProcuringEntity LGEDMSP >/dev/null
wait_sync
# 3 (new keys: chaincode-level policy BPPA AND BCC)
valid publish "$(invoke lged pe1 bppa,bcc PublishTender "$T" "Smoke road" RFQ "$(sha "doc-$T")" "$est" 10000 1 "$closing" "$opening")"
# 4
q=$(query civil public GetTender "$T")
if [ "$(jq -r .status <<<"$q" 2>/dev/null)" = PUBLISHED ] && [ "$(jq -r .peMSP <<<"$q" 2>/dev/null)" = LGEDMSP ]; then pass query; else fail query "$q"; fi
bidsalt=$(sha "bid-salt-$RUN")
bidcommit=$(printf 'PCBD-BID-v1|%s|%s|%s|%s' "$T" B001 900000 "$bidsalt" | sha256sum | cut -c1-64)
valid register-opening-key "$(invoke bppa registrar1 bppa,bcc RegisterOpeningKey "$T" "$(sha "key-$T")")"
valid submit-bid "$(invoke bppa bidder1 bppa,bcc SubmitBid "$T" "$bidcommit" "ipfs://smoke/$T")"
# 5 (TENDER key policy: PE AND BPPA AND CAG; BPPA+BCC alone must be rejected by the real peers at commit time)
newclose=$((closing + 2 * D))
expect sbe-reject "$(invoke lged pe1 bppa,bcc AmendTender "$T" "$(sha "doc2-$T")" "$newclose" "$(sha "reason-$T")")" "ENDORSEMENT_POLICY_FAILURE"
wait_sync
expect sbe-reject-no-bppa "$(invoke lged pe1 lged,bcc AmendTender "$T" "$(sha "doc2-$T")" "$newclose" "$(sha "reason-$T")")" "ENDORSEMENT_POLICY_FAILURE"
wait_sync
# 6
valid sbe-accept "$(invoke lged pe1 lged,bppa,cag,bcc AmendTender "$T" "$(sha "doc2-$T")" "$newclose" "$(sha "reason-$T")")"
q=$(query civil public GetTender "$T")
if [ "$(jq -r .version <<<"$q" 2>/dev/null)" = 2 ]; then pass sbe-version-2; else fail sbe-version-2 "$q"; fi

# AWARD key: run the tender to the evaluation. The one bid has no verified bid security, so FinalizeEvaluation finds no
# responsive bid, fails the tender and writes AWARD plus a FLAG (PE AND BPPA AND (CAG OR ACC), and BCC for the flag).
wait_past() { while [ "$(date +%s)" -le "$1" ]; do sleep 1; done; }
wait_past "$newclose"
wait_past "$((newclose + GRACE))"
valid close "$(invoke civil public lged,bppa,cag,bcc CloseTender "$T")"
wait_past "$((newclose + D + GRACE))"
# opening quorum: three distinct MSPs (LGED = the PE, BPPA, CAG)
for m in lged:toc1 bppa:toc-bppa cag:toc-cag; do
  valid "approve-opening-${m#*:}" "$(invoke "${m%%:*}" "${m#*:}" lged,bppa,cag ApproveOpening "$T")"
done
q=$(query civil public GetTender "$T")
if [ "$(jq -r .status <<<"$q" 2>/dev/null)" = OPENED ]; then pass opened; else fail opened "$q"; fi
valid reveal-bid "$(invoke bppa bidder1 bppa,bcc RevealBid "$T" B001 900000 "$bidsalt")"
expect award-reject "$(invoke lged tec1 lged,bppa,bcc FinalizeEvaluation "$T" 1000000 "$salt" '[]' '[900000]')" "ENDORSEMENT_POLICY_FAILURE"
wait_sync
valid award-accept-cag "$(invoke lged tec1 lged,bppa,cag,bcc FinalizeEvaluation "$T" 1000000 "$salt" '[]' '[900000]')"
q=$(query civil public GetTender "$T")
if [ "$(jq -r .status <<<"$q" 2>/dev/null)" = FAILED ] && [ "$(jq -r .winnerBidderID <<<"$q")" = "" ]; then pass award-written; else fail award-written "$q"; fi

# D2: a bidder (plain BPPAMSP client) must not read blocks, neither from the peer (qscc) nor from the orderer (deliver);
# the BPPA admin still can.
setPeerEnv bppa bidder1
out=$(peer channel getinfo -c "$CHANNEL" 2>&1 || true)
if printf '%s' "$out" | grep -qiE 'access denied|not authorized|forbidden|permission'; then pass acl-bidder-no-qscc; else fail acl-bidder-no-qscc "$out"; fi
out=$(peer channel fetch newest "${TMPDIR:-/tmp}/smoke-$RUN.block" -c "$CHANNEL" "${ORDERER_ARGS[@]}" 2>&1 || true)
rm -f "${TMPDIR:-/tmp}/smoke-$RUN.block"
if printf '%s' "$out" | grep -qiE 'FORBIDDEN|access denied|not authorized'; then pass acl-bidder-no-deliver; else fail acl-bidder-no-deliver "$out"; fi
setPeerEnv bppa
out=$(peer channel getinfo -c "$CHANNEL" 2>&1 || true)
if printf '%s' "$out" | grep -q '"height"'; then pass acl-admin-qscc; else fail acl-admin-qscc "$out"; fi

if [ "$FAILS" -ne 0 ]; then echo "smoke: $FAILS check(s) FAILED" >&2; exit 1; fi
echo "smoke: all checks passed"
