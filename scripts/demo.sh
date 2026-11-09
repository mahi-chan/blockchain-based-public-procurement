#!/usr/bin/env bash
# ProcureChain-BD demo (v1 + Phase 5): from an empty machine state to a PAID milestone.
#
# Brings the Fabric network up (network/network.sh), deploys the chaincode built
# with the demo time scale (1 day = 5 s), then drives two tenders through the
# life cycle with the pcbd CLI:
#   DEMO-A  5 sealed bids (encrypted packages in IPFS, tender opening key split 3-of-5), opening,
#           B004 revealed by the opening committee from 3 partial decryptions, B005 reveals a wrong price,
#           evaluation, award, contract, payment
#   DEMO-B  a single bid (red flags)
# Safe to re-run: it starts with `network.sh down` and wipes ./.pcbd and ./opening-shares/DEMO-A.
# That DESTROYS an existing network (ledgers, CA state). The script refuses unless PCBD_ALLOW_WIPE=1, CI=true, or
# no peer/chaincode container or ledger volume exists.
# The Kubo (IPFS) container is started by `network.sh up` and listens on 127.0.0.1:5001.
# Every outcome is asserted; the script exits non-zero (and never prints
# DEMO COMPLETE) if one differs from the plan.
#
# The deployed chaincode is the `demotime` build, in which one "day" is 5 seconds;
# D below mirrors that constant (SecondsPerDay in chaincode/timescale_demo.go).
#
# Environment (optional):
#   DEMO_SLACK        extra seconds between publishing and bid closing (default 45)
#   PCBD_ALLOW_WIPE   1 to allow wiping an existing network (CI=true implies it)
set -euo pipefail

ROOT=$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)
cd "$ROOT"

NET="$ROOT/network"
PCBD="$ROOT/app/bin/pcbd"
D=5 # seconds per demo day, fixed by the demotime chaincode build
GRACE=2 # SkewGrace of the demotime build: state-advancing calls wait this long past a deadline
SLACK=${DEMO_SLACK:-45}
case "$SLACK" in
  '' | *[!0-9]*) echo "ERROR: DEMO_SLACK must be a non-negative integer (seconds), got '$SLACK'" >&2; exit 1 ;;
esac
export PCBD_NETWORK="$NET"
export PCBD_SECRETS="$ROOT/.pcbd"
SHARES="$ROOT/opening-shares/DEMO-A" # opening-key shares of DEMO-A (gitignored, 0600 in a 0700 directory)
PUB_A="$SHARES/public.json"

step=0
say() { step=$((step + 1)); printf '\n[%02d] %s\n' "$step" "$*"; }
die() { echo "ERROR: $*" >&2; exit 1; }
TMPD=""
on_exit() {
  local rc=$?
  if [ -n "$TMPD" ]; then rm -rf "$TMPD"; fi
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
for tool in docker jq openssl sha256sum go peer curl; do
  command -v "$tool" >/dev/null 2>&1 || die "'$tool' not found in PATH (see docs/IMPLEMENTATION_PLAN.md, Phase 0)"
done
docker info >/dev/null 2>&1 || die "cannot talk to the Docker daemon (is it running, and is your user in the docker group?)"
peer version >/dev/null 2>&1 || die "'peer version' failed; install the Fabric binaries (Phase 0)"
[ -x "$NET/network.sh" ] || die "$NET/network.sh is missing or not executable (Phases 1-3 not applied?)"
# Wipe guard, before anything is deleted: a leftover peer/chaincode container or ledger volume means there may be a
# real network (and real bid secrets) here.
if [ "${PCBD_ALLOW_WIPE:-}" != 1 ] && [ "${CI:-}" != true ]; then
  found=$(docker ps -a --format '{{.Names}}'; docker volume ls -q) # captured: grep -q on a pipe can SIGPIPE docker
  if grep -Eq 'peer0|^procurechain-ccaas' <<<"$found"; then
    die "an existing Fabric network (peer/chaincode containers or ledger volumes) was found and this script would destroy it and the bid secrets in $PCBD_SECRETS; set PCBD_ALLOW_WIPE=1 to confirm"
  fi
fi
(cd app && go build -o bin/pcbd ./cmd/pcbd)
rm -rf "$PCBD_SECRETS" "$SHARES" "$ROOT/opening-shares/DEMO-B"
TMPD=$(mktemp -d)
echo "    pcbd built, old bid secrets and opening shares cleared"

say "Starting from a clean slate: network down, up, channel, enroll, deploy chaincode (demo time scale)"
"$NET/network.sh" down
"$NET/network.sh" up
IPFS_API=${PCBD_IPFS_API:-http://127.0.0.1:5001}
curl -sf --max-time 10 -X POST "$IPFS_API/api/v0/version" >/dev/null || die "the IPFS (Kubo) API at $IPFS_API does not answer after 'network.sh up'"
echo "    IPFS node reachable at $IPFS_API"
"$NET/network.sh" channel
"$NET/network.sh" enroll
"$NET/network.sh" deploy demo

say "BPPA registrar puts LGED on the procuring-entity allow-list (only listed orgs may publish tenders)"
inv bppa/registrar1 RegisterProcuringEntity LGEDMSP >/dev/null
echo "    LGEDMSP registered as a procuring entity"

say "BPPA registrar registers bidders B001-B005"
for n in 1 2 3 4 5; do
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
# publish <tender> <estimate> [docHash]: PE commits to the estimate and publishes an RFQ (min 3 bidders).
publish() {
  local t=$1 est=$2 dochash=${3:-} commit closing
  if [ -z "$dochash" ]; then dochash=$(sha "tender-doc-$t"); fi
  commit=$(printf '%s\n' "$est" | pc lged/pe1 commit-estimate --tender "$t" --estimate-file -)
  closing=$(($(date +%s) + 8 * D + SLACK))
  inv lged/pe1 PublishTender "$t" "Demo road $t" RFQ "$dochash" "$commit" 10000 3 "$closing" "$((closing + D))" >/dev/null
  LAST_CLOSING=$closing
  echo "    published $t (closing in $((closing - $(date +%s)))s)"
}
# bid <tender> <bidder user> <price>: commit locally, submit only the commitment.
bid() {
  local t=$1 who=$2 price=$3 commit
  commit=$(printf '%s\n' "$price" | pc "$who" commit-bid --tender "$t" --price-file -)
  inv "$who" SubmitBid "$t" "$commit" "ipfs://demo/$t/${who#*/}" >/dev/null
  LAST_COMMIT=$commit
  echo "    $who submitted a sealed bid"
}

# sealed_bid <tender> <bidder user> <price>: encrypt the bid to the tender opening key, store the package in IPFS,
# submit only the commitment and the package CID.
sealed_bid() {
  local t=$1 who=$2 price=$3 out
  out=$(printf '%s\n' "$price" | pc "$who" bid seal --tender "$t" --price-file - --pub "$PUB_A" --doc-cid "$DOC_CID_A")
  LAST_COMMIT=$(sed -n 's/^commitment=//p' <<<"$out")
  [ -n "$LAST_COMMIT" ] || die "bid seal printed no commitment: $out"
  pc "$who" bid submit --tender "$t" >/dev/null
  echo "    $who submitted a sealed, encrypted bid (package $(sed -n 's/^cid=//p' <<<"$out"))"
}

say "A neutral dealer (BPPA registrar, not the procuring entity) splits the DEMO-A opening key 3-of-5 (1 LGED, BPPA, CAG, ACC, BCC TOC members: the PE plus any one ally has 2 shares, short of 3) and LGED puts it in the tender document"
# keygen_to <tender> <dir>: dealer split as the neutral BPPA registrar; prints keygen's output, dies with it on failure.
keygen_to() {
  local out
  out=$(pc bppa/registrar1 opening keygen --tender "$1" --out "$2" 2>&1) || die "opening keygen for $1 failed: $out"
  printf '%s\n' "$out"
}
keygen_out=$(keygen_to DEMO-A "$SHARES")
echo "$keygen_out"
KEY_HASH_A=$(sed -n 's/^public.json sha256=//p' <<<"$keygen_out")
expect "$KEY_HASH_A" "$(sha256sum "$PUB_A" | cut -c1-64)" "keygen's printed hash equals sha256 of public.json"
[ "$(stat -c %a "$SHARES")" = "700" ] || die "opening share directory is not 0700"
doc_out=$(pc lged/pe1 tender doc --tender DEMO-A --title "Demo road DEMO-A" --method RFQ --opening-pub "$PUB_A")
DOC_HASH_A=$(sed -n 's/^docHash=//p' <<<"$doc_out")
DOC_CID_A=$(sed -n 's/^cid=//p' <<<"$doc_out")
case "$DOC_HASH_A" in
  *[!0-9a-f]* | '') die "tender doc printed no valid docHash: $doc_out" ;;
esac
[ "${#DOC_HASH_A}" -eq 64 ] || die "docHash is not 64 hex characters: $DOC_HASH_A"
echo "    tender document in IPFS: $(sed -n 's/^cid=//p' <<<"$doc_out"), docHash $DOC_HASH_A"

say "LGED publishes tender DEMO-A (RFQ, estimate committed, bid security 10000, min 3 bidders, docHash binds the opening key)"
publish DEMO-A 1000000 "$DOC_HASH_A"
CLOSE_A=$LAST_CLOSING
say "BPPA registrar anchors the SHA-256 of the DEMO-A opening key on chain (the PE cannot change or swap it)"
reg_out=$(pc bppa/registrar1 opening register --tender DEMO-A --pub "$PUB_A")
echo "    $reg_out"
expect "$reg_out" "registered opening key sha256=$KEY_HASH_A" "register printed the keygen hash"
expect "$(pc civil/public query GetOpeningKey DEMO-A | jq -r .sha256)" "$KEY_HASH_A" "opening key hash on chain equals the dealer's hash"
say "Five bidders submit sealed bids to DEMO-A (encrypted packages in IPFS, only commitments and CIDs on chain)"
sealed_bid DEMO-A bppa/bidder1 950000
COMMIT_B001=$LAST_COMMIT
sealed_bid DEMO-A bppa/bidder2 1200000
sealed_bid DEMO-A bppa/bidder3 700000
sealed_bid DEMO-A bppa/bidder4 900000
sealed_bid DEMO-A bppa/bidder5 1100000
say "A public.json that is not the registered key is refused by bid seal (a PE-made key cannot receive bids)"
rogue_out=$(pc bppa/registrar1 opening keygen --tender DEMO-A --out "$TMPD/rogue" 2>&1) || die "rogue keygen failed: $rogue_out"
# separate secret store: bidder5 already sealed a real bid above and bid seal would refuse for that reason first
if rogue=$(echo 1 | pc bppa/bidder5 --secrets "$TMPD/rogue-secrets" bid seal --tender DEMO-A --price-file - --pub "$TMPD/rogue/public.json" --doc-cid "$DOC_CID_A" 2>&1); then die "bid seal accepted an unregistered key"; fi
case "$rogue" in
  *"differs from the opening key registered on chain"*) echo "    ok: $rogue" ;;
  *) die "unexpected message for an unregistered key: $rogue" ;;
esac
say "A bidder who re-runs 'bid seal' for the same tender is refused (the salt of the bid on chain must not be lost)"
if again=$(echo 1 | pc bppa/bidder1 bid seal --tender DEMO-A --price-file - --pub "$PUB_A" --doc-cid "$DOC_CID_A" 2>&1); then die "second bid seal was accepted"; fi
case "$again" in
  *"secret already exists"*) echo "    ok: second bid seal refused: $again" ;;
  *) die "unexpected message from the second bid seal: $again" ;;
esac
say "Bangladesh Bank records bid security for B001-B003 (B004 and B005 have none)"
for id in B001 B002 B003; do
  inv bb/bank1 RecordBidSecurity DEMO-A "$id" "BG-$id" 10000 "$((CLOSE_A + 121 * D))" >/dev/null
  echo "    bid security recorded for $id"
done

say "LGED publishes tender DEMO-B; only B001 bids"
publish DEMO-B 500000
CLOSE_B=$LAST_CLOSING
say "SubmitBid on DEMO-B is refused while no opening key is registered for it"
nokey_commit=$(sha "no-key-probe") # throwaway commitment: no local secret is created
if nokey=$(pc bppa/bidder1 invoke SubmitBid DEMO-B "$nokey_commit" "ipfs://demo/DEMO-B/bidder1" 2>&1); then die "SubmitBid without an opening key was accepted"; fi
case "$nokey" in
  *"no opening key is registered"*) echo "    ok: $nokey" ;;
  *) die "unexpected message for SubmitBid without a key: $nokey" ;;
esac
keygen_to DEMO-B "$ROOT/opening-shares/DEMO-B" >/dev/null
pc bppa/registrar1 opening register --tender DEMO-B --pub "$ROOT/opening-shares/DEMO-B/public.json" >/dev/null
bid DEMO-B bppa/bidder1 480000

say "Waiting for the bid deadline, then closing both tenders (anyone may close)"
last=$CLOSE_A
if [ "$CLOSE_B" -gt "$last" ]; then last=$CLOSE_B; fi
wait_until "$((last + GRACE))" "the bid deadline plus the clock-skew grace"
inv civil/public CloseTender DEMO-A >/dev/null
inv civil/public CloseTender DEMO-B >/dev/null
seal_json=$(pc civil/public query GetSeal DEMO-A)
seal_root=$(jq -r .root <<<"$seal_json")
echo "    DEMO-A seal root: $seal_root"
included=$(pc civil/public verify-bid --tender DEMO-A --commitment "$COMMIT_B001")
expect "$included" "included: true" "B001 bid on the public seal"

say "An opening-key holder tries a partial decryption before the tender is OPENED and is refused"
early=$(pc lged/toc1 opening partial --tender DEMO-A --bidder B004 --share "$SHARES/lged-toc1.share.json" 2>&1 || true)
expect "$early" "ERROR: tender DEMO-A is CLOSED, opening needs OPENED" "opening partial before OPENED"
echo "    opening partial before OPENED refused: $early"

say "Tender opening committee approves opening of DEMO-A (3 distinct orgs: LGED as the PE, BPPA, CAG)"
wait_until "$((CLOSE_A + D + GRACE))" "the opening time plus the clock-skew grace"
inv lged/toc1 ApproveOpening DEMO-A >/dev/null
inv bppa/toc-bppa ApproveOpening DEMO-A >/dev/null
inv cag/toc-cag ApproveOpening DEMO-A >/dev/null
tender_a=$(pc civil/public query GetTender DEMO-A)
status=$(jq -r .status <<<"$tender_a")
expect "$status" "OPENED" "DEMO-A status after 3 approvals"

# toc_partials <bidder> <holder>...: partial decryptions of the bidder's package by the given holders (3 of 5 needed)
# (partials are group elements, not secrets); prints the comma separated file list.
toc_partials() {
  local bidder=$1 list="" holder f
  shift
  for holder in "$@"; do
    f="$TMPD/$bidder-${holder//\//-}.partial.json"
    pc "$holder" opening partial --tender DEMO-A --bidder "$bidder" --share "$SHARES/${holder//\//-}.share.json" >"$f"
    list="$list${list:+,}$f"
  done
  printf '%s' "$list"
}
# chain_price <bidder>: price recorded on chain by the reveal.
chain_price() { pc civil/public query GetBid DEMO-A "$1" | jq -r .price; }

say "Bidders B001-B003 reveal; the opening committee's decrypted price must equal each revealed price"
planned_price() { case "$1" in B001) echo 950000 ;; B002) echo 1200000 ;; B003) echo 700000 ;; B004) echo 900000 ;; esac; }
for n in 1 2 3; do
  b="B00$n"
  want=$(planned_price "$b")
  dec=$(pc lged/toc1 opening reveal --tender DEMO-A --bidder "$b" --pub "$PUB_A" --doc-cid "$DOC_CID_A" --partials "$(toc_partials "$b" bppa/toc-bppa acc/toc-acc bcc/toc-bcc)" --dry-run)
  expect "$dec" "decrypted price=$want" "$b package decrypted with 3 of 5 partials"
  r=$(pc "bppa/bidder$n" reveal --tender DEMO-A)
  expect "$r" "REVEALED" "$b reveal"
  expect "$(chain_price "$b")" "$want" "$b price on chain equals the decrypted price"
done

say "B004 does not reveal: the opening committee reveals it from 3 partial decryptions (lged/toc1, acc/toc-acc, bcc/toc-bcc: three different orgs)"
toc_out=$(pc lged/toc1 opening reveal --tender DEMO-A --bidder B004 --pub "$PUB_A" --doc-cid "$DOC_CID_A" --partials "$(toc_partials B004 lged/toc1 acc/toc-acc bcc/toc-bcc)")
expect "$toc_out" "status=REVEALED price=900000" "B004 TOC reveal"
expect "$(chain_price B004)" "900000" "B004 price on chain equals the decrypted price"
echo "    TOC revealed B004 price=$(chain_price B004)"

say "The procuring entity plus one ally (2 partials, short of the threshold 3) cannot open a package (B005 is still sealed)"
two=$(pc lged/toc1 opening reveal --tender DEMO-A --bidder B005 --pub "$PUB_A" --doc-cid "$DOC_CID_A" \
  --partials "$(toc_partials B005 lged/toc1 bppa/toc-bppa)" --dry-run 2>&1 || true)
case "$two" in
  *"need 3 distinct partials, got 2"*) echo "    ok: $two" ;;
  *) die "two partials were not refused as expected: $two" ;;
esac

say "B005 reveals a wrong price itself and is marked INVALID"
# Deliberate negative case with a dummy salt, so nothing secret goes through argv.
dummy_salt=$(printf 'ab%.0s' $(seq 1 32))
r=$(inv bppa/bidder5 RevealBid DEMO-A B005 1100001 "$dummy_salt")
expect "$r" "INVALID" "B005 reveal with wrong price"

# Award-stage transactions (FinalizeEvaluation, ApproveAward, FinalizeAward,
# RecordPerformanceSecurity) write the award key-level policy. The gateway should
# discover the endorsers; if a run fails with ENDORSEMENT_POLICY_FAILURE, add the
# fallback "--endorsers lged,bppa,cag" (finalize-evaluation, invoke) to these four calls.
# Identities used here fit the role rules: TOC members lged/toc1 (the
# tender's PE org) and cag/toc-cag; bidders bppa/bidderN (BPPAMSP).
say "TEC chair opens the estimate commitment (read from the local secret store) and finalises the evaluation"
# the payment schedule is fixed here: one milestone for the whole winning price (B003, 700000)
pc lged/tec1 finalize-evaluation --tender DEMO-A --milestones 700000 >/dev/null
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
wait_until "$((standstill_end + GRACE))" "the standstill period plus the clock-skew grace"
inv civil/public FinalizeAward DEMO-A >/dev/null
inv bb/bank1 RecordPerformanceSecurity DEMO-A PS-1 70000 >/dev/null
tender_a=$(pc civil/public query GetTender DEMO-A)
status=$(jq -r .status <<<"$tender_a")
expect "$status" "CONTRACTED" "DEMO-A status after performance security"

say "Milestone 1: engineer and civil-society monitor approve, IBAS records the payment"
ev=$(sha "milestone-1-evidence-DEMO-A")
inv lged/eng1 ApproveMilestone DEMO-A 1 "$ev" >/dev/null
inv civil/monitor1 ApproveMilestone DEMO-A 1 "$ev" >/dev/null # MONITOR must come from CivilMSP, ENGINEER from the PE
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
expect "$flags_a" "ABNORMALLY_LOW B003 | COMMITMENT_MISMATCH B005" "DEMO-A flags"
expect "$status_b" "CLOSED" "DEMO-B status"
expect "$flags_b" "BELOW_MIN_BIDDERS DEMO-B | SINGLE_BID DEMO-B" "DEMO-B flags"
echo "DEMO COMPLETE"
