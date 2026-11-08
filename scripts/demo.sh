#!/usr/bin/env bash
# ProcureChain-BD demo v1: from an empty machine state to a PAID milestone.
#
# Brings the Fabric network up (network/network.sh), deploys the chaincode built
# with the demo time scale (1 day = 5 s), then drives two tenders through the
# life cycle with the pcbd CLI:
#   DEMO-A  4 bids, opening, one wrong reveal, evaluation, award, contract, payment
#   DEMO-B  a single bid (red flags)
# Safe to re-run: it starts with `network.sh down` and wipes ./.pcbd.
# Every outcome is asserted; the script exits non-zero (and never prints
# DEMO COMPLETE) if one differs from the plan.
#
# The deployed chaincode is the `demotime` build, in which one "day" is 5 seconds;
# D below mirrors that constant (SecondsPerDay in chaincode/timescale_demo.go).
#
# Environment (optional):
#   DEMO_SLACK  extra seconds between publishing and bid closing (default 45)
set -euo pipefail

ROOT=$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)
cd "$ROOT"

NET="$ROOT/network"
PCBD="$ROOT/app/bin/pcbd"
D=5 # seconds per demo day, fixed by the demotime chaincode build
SLACK=${DEMO_SLACK:-45}
case "$SLACK" in
  '' | *[!0-9]*) echo "ERROR: DEMO_SLACK must be a non-negative integer (seconds), got '$SLACK'" >&2; exit 1 ;;
esac
export PCBD_NETWORK="$NET"
export PCBD_SECRETS="$ROOT/.pcbd"

step=0
say() { step=$((step + 1)); printf '\n[%02d] %s\n' "$step" "$*"; }
die() { echo "ERROR: $*" >&2; exit 1; }
on_exit() {
  local rc=$?
  if [ "$rc" -ne 0 ]; then echo "DEMO FAILED at step $step (exit $rc)" >&2; fi
}
trap on_exit EXIT

pc() { local who=$1; shift; "$PCBD" --as "$who" "$@"; }
inv() { local who=$1; shift; pc "$who" invoke "$@"; }
sha() { printf '%s' "$1" | sha256sum | cut -c1-64; }

# expect <actual> <expected> <label>: abort the demo if an outcome differs from the plan.
expect() {
  if [ "$1" != "$2" ]; then die "$3: expected '$2' but got '$1'"; fi
  echo "    ok: $3 = $2"
}

# wait_until <unix time> <what>: sleep until the clock is strictly past the deadline.
wait_until() {
  local ts=$1 what=$2 left
  left=$((ts + 1 - $(date +%s)))
  if [ "$left" -gt 0 ]; then echo "    waiting ~${left}s for $what"; fi
  while [ "$(date +%s)" -le "$ts" ]; do sleep 1; done
}

say "Checking prerequisites and building the pcbd CLI"
export PATH="$HOME/.local/go/bin:$HOME/fabric/bin:$PATH"
if [ -f "$NET/env.sh" ]; then
  set +u
  # shellcheck source=/dev/null
  . "$NET/env.sh"
  set -u
fi
for tool in docker jq openssl sha256sum go peer; do
  command -v "$tool" >/dev/null 2>&1 || die "'$tool' not found in PATH (see docs/IMPLEMENTATION_PLAN.md, Phase 0)"
done
docker info >/dev/null 2>&1 || die "cannot talk to the Docker daemon (is it running, and is your user in the docker group?)"
peer version >/dev/null 2>&1 || die "'peer version' failed; install the Fabric binaries (Phase 0)"
[ -x "$NET/network.sh" ] || die "$NET/network.sh is missing or not executable (Phases 1-3 not applied?)"
(cd app && go build -o bin/pcbd ./cmd/pcbd)
rm -rf "$PCBD_SECRETS"
echo "    pcbd built, old bid secrets cleared"

say "Starting from a clean slate: network down, up, channel, enroll, deploy chaincode (demo time scale)"
"$NET/network.sh" down
"$NET/network.sh" up
"$NET/network.sh" channel
"$NET/network.sh" enroll
"$NET/network.sh" deploy demo

say "BPPA registrar registers bidders B001-B004"
for n in 1 2 3 4; do
  id="B00$n"
  cert=""
  for f in "$NET/organizations/peerOrganizations/bppa.pcbd.bd/users/bidder$n@bppa.pcbd.bd/msp/signcerts/"*.pem; do
    cert=$f
    break
  done
  [ -f "$cert" ] || die "no certificate found for bppa/bidder$n (was 'network.sh enroll' run?)"
  fp=$(openssl x509 -in "$cert" -outform DER | sha256sum | cut -c1-64)
  inv bppa/registrar1 RegisterBidder "$id" "$(sha "REG-$id")" "$fp" >/dev/null
  echo "    registered $id"
done

LAST_CLOSING=0
LAST_COMMIT=""
# publish <tender> <estimate>: PE commits to the estimate and publishes an RFQ (min 3 bidders).
publish() {
  local t=$1 est=$2 commit closing
  commit=$(pc lged/pe1 commit-estimate --tender "$t" --estimate "$est")
  closing=$(($(date +%s) + 8 * D + SLACK))
  inv lged/pe1 PublishTender "$t" "Demo road $t" RFQ "$(sha "tender-doc-$t")" "$commit" 10000 3 "$closing" "$((closing + D))" >/dev/null
  LAST_CLOSING=$closing
  echo "    published $t (closing in $((closing - $(date +%s)))s)"
}
# bid <tender> <bidder user> <price>: commit locally, submit only the commitment.
bid() {
  local t=$1 who=$2 price=$3 commit
  commit=$(pc "$who" commit-bid --tender "$t" --price "$price")
  inv "$who" SubmitBid "$t" "$commit" "ipfs://demo/$t/${who#*/}" >/dev/null
  LAST_COMMIT=$commit
  echo "    $who submitted a sealed bid"
}

say "LGED publishes tender DEMO-A (RFQ, estimate committed, bid security 10000, min 3 bidders)"
publish DEMO-A 1000000
CLOSE_A=$LAST_CLOSING
say "Four bidders submit sealed bids to DEMO-A (only commitments go on chain)"
bid DEMO-A bppa/bidder1 950000
COMMIT_B001=$LAST_COMMIT
bid DEMO-A bppa/bidder2 1200000
bid DEMO-A bppa/bidder3 700000
bid DEMO-A bppa/bidder4 900000
say "Bangladesh Bank records bid security for B001-B003 (B004 has none)"
for id in B001 B002 B003; do
  inv bb/bank1 RecordBidSecurity DEMO-A "$id" "BG-$id" 10000 "$((CLOSE_A + 121 * D))" >/dev/null
  echo "    bid security recorded for $id"
done

say "LGED publishes tender DEMO-B; only B001 bids"
publish DEMO-B 500000
CLOSE_B=$LAST_CLOSING
bid DEMO-B bppa/bidder1 480000

say "Waiting for the bid deadline, then closing both tenders (anyone may close)"
last=$CLOSE_A
if [ "$CLOSE_B" -gt "$last" ]; then last=$CLOSE_B; fi
wait_until "$last" "the bid deadline"
inv civil/public CloseTender DEMO-A >/dev/null
inv civil/public CloseTender DEMO-B >/dev/null
seal_json=$(pc civil/public query GetSeal DEMO-A)
seal_root=$(jq -r .root <<<"$seal_json")
echo "    DEMO-A seal root: $seal_root"
included=$(pc civil/public verify-bid --tender DEMO-A --commitment "$COMMIT_B001")
expect "$included" "included: true" "B001 bid on the public seal"

say "Tender opening committee approves opening of DEMO-A (3 members from LGED and CAG)"
wait_until "$((CLOSE_A + D))" "the opening time"
inv lged/toc1 ApproveOpening DEMO-A >/dev/null
inv lged/toc2 ApproveOpening DEMO-A >/dev/null
inv cag/toc-cag ApproveOpening DEMO-A >/dev/null
tender_a=$(pc civil/public query GetTender DEMO-A)
status=$(jq -r .status <<<"$tender_a")
expect "$status" "OPENED" "DEMO-A status after 3 approvals"

say "Bidders reveal; B004 reveals a wrong price and is marked INVALID"
for n in 1 2 3; do
  r=$(pc "bppa/bidder$n" reveal --tender DEMO-A)
  expect "$r" "REVEALED" "B00$n reveal"
done
# Deliberate negative case with a dummy salt, so nothing secret goes through argv.
dummy_salt=$(printf 'ab%.0s' $(seq 1 32))
r=$(inv bppa/bidder4 RevealBid DEMO-A B004 900001 "$dummy_salt")
expect "$r" "INVALID" "B004 reveal with wrong price"

# Award-stage transactions (FinalizeEvaluation, ApproveAward, FinalizeAward,
# RecordPerformanceSecurity) write the award key-level policy. The gateway should
# discover the endorsers; if a run fails with ENDORSEMENT_POLICY_FAILURE, add the
# fallback "--endorsers lged,bppa,cag" (finalize-evaluation, invoke) to these four calls.
# Identities used here fit the role rules: TOC members lged/toc1, lged/toc2 (the
# tender's PE org) and cag/toc-cag; bidders bppa/bidderN (BPPAMSP).
say "TEC chair opens the estimate commitment (read from the local secret store) and finalises the evaluation"
pc lged/tec1 finalize-evaluation --tender DEMO-A >/dev/null
tender_a=$(pc civil/public query GetTender DEMO-A)
winner=$(jq -r .winnerBidderID <<<"$tender_a")
wprice=$(jq -r .winningPrice <<<"$tender_a")
expect "$winner" "B003" "DEMO-A winner"
expect "$wprice" "700000" "DEMO-A winning price"

say "HOPE approves the award; standstill period runs; award is finalised; bank records performance security"
inv lged/hope1 ApproveAward DEMO-A >/dev/null
tender_a=$(pc civil/public query GetTender DEMO-A)
standstill_end=$(jq -r .standstillEndsAt <<<"$tender_a")
case "$standstill_end" in
  '' | *[!0-9]*) die "standstillEndsAt is not numeric: '$standstill_end'" ;;
esac
[ "$standstill_end" -gt 0 ] || die "standstillEndsAt is not set after ApproveAward"
wait_until "$standstill_end" "the standstill period"
inv civil/public FinalizeAward DEMO-A >/dev/null
inv bb/bank1 RecordPerformanceSecurity DEMO-A PS-1 70000 >/dev/null
tender_a=$(pc civil/public query GetTender DEMO-A)
status=$(jq -r .status <<<"$tender_a")
expect "$status" "CONTRACTED" "DEMO-A status after performance security"

say "Milestone 1: engineer and civil-society monitor approve, IBAS records the payment"
ev=$(sha "milestone-1-evidence-DEMO-A")
inv lged/eng1 ApproveMilestone DEMO-A 1 "$ev" >/dev/null
inv civil/monitor1 ApproveMilestone DEMO-A 1 "$ev" >/dev/null
ms_json=$(pc civil/public query GetMilestone DEMO-A 1)
ms=$(jq -r .status <<<"$ms_json")
expect "$ms" "APPROVED" "milestone 1 after two approvals"
inv finance/ibas1 RecordPayment DEMO-A 1 IBAS-1 >/dev/null

say "Summary and checks"
flag_line() {
  local raw
  raw=$(pc civil/public flags "$1")
  awk '{print $1 " " $2}' <<<"$raw" | sort | paste -sd'|' | sed 's/|/ | /g'
}
tender_a=$(pc civil/public query GetTender DEMO-A)
tender_b=$(pc civil/public query GetTender DEMO-B)
status_a=$(jq -r .status <<<"$tender_a")
winner=$(jq -r .winnerBidderID <<<"$tender_a")
wprice=$(jq -r .winningPrice <<<"$tender_a")
status_b=$(jq -r .status <<<"$tender_b")
ms_json=$(pc civil/public query GetMilestone DEMO-A 1)
ms=$(jq -r .status <<<"$ms_json")
flags_a=$(flag_line DEMO-A)
flags_b=$(flag_line DEMO-B)

printf 'DEMO-A  status=%s  winner=%s price=%s  milestone1=%s\n' "$status_a" "$winner" "$wprice" "$ms"
echo "  flags: $flags_a"
printf 'DEMO-B  status=%s\n' "$status_b"
echo "  flags: $flags_b"

expect "$status_a" "CONTRACTED" "DEMO-A status"
expect "$winner" "B003" "DEMO-A winner"
expect "$wprice" "700000" "DEMO-A price"
expect "$ms" "PAID" "DEMO-A milestone 1"
expect "$flags_a" "ABNORMALLY_LOW B003 | COMMITMENT_MISMATCH B004" "DEMO-A flags"
expect "$status_b" "CLOSED" "DEMO-B status"
expect "$flags_b" "BELOW_MIN_BIDDERS DEMO-B | SINGLE_BID DEMO-B" "DEMO-B flags"
echo "DEMO COMPLETE"
