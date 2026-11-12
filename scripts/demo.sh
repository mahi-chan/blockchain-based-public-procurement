#!/usr/bin/env bash
# ProcureChain-BD demo (v1 + Phases 5 and 6): from an empty machine state to a PAID milestone.
#
# Brings the Fabric network up (network/network.sh), deploys the chaincode built
# with the demo time scale (1 day = 5 s), then drives two tenders through the
# life cycle with the pcbd CLI:
#   DEMO-A  5 sealed bids (encrypted packages in IPFS, tender opening key split 3-of-5), opening,
#           B004 revealed by the opening committee from 3 partial decryptions, B005 reveals a wrong price,
#           evaluation, award, contract, payment
#   DEMO-B  a single bid (red flags)
# Phase 6: the bank (bid and performance security, ES256 JWS attestations) and the IBAS payment
# oracle run as pcbd-oracle simulators on 127.0.0.1:8091 / 8092 (HTTPS, per-run certificate in
# ./.pcbd-oracle); a conflict-of-interest check over scripts/data prints a CONFLICT line.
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
ORA="$ROOT/.pcbd-oracle" # oracle state: ES256 key (0600), per-run TLS certificate, attestation log, simulator output (gitignored)
BANK_URL="https://127.0.0.1:8091"
ORACLE_PIDS=""

step=0
say() { step=$((step + 1)); printf '\n[%02d] %s\n' "$step" "$*"; }
die() { echo "ERROR: $*" >&2; exit 1; }
TMPD=""
on_exit() {
  local rc=$?
  if [ -n "$TMPD" ]; then rm -rf "$TMPD"; fi
  for pid in $ORACLE_PIDS; do kill "$pid" 2>/dev/null || true; done # SIGTERM: graceful shutdown
  for pid in $ORACLE_PIDS; do wait "$pid" 2>/dev/null || true; done
  if [ "$rc" -ne 0 ]; then echo "DEMO FAILED at step $step (exit $rc)" >&2; fi
}
trap on_exit EXIT

pc() { local who=$1; shift; "$PCBD" --as "$who" "$@"; }
inv() { local who=$1; shift; pc "$who" invoke "$@"; }
sha() { printf '%s' "$1" | sha256sum | cut -c1-64; }
# await_status <who> <status> <query fn> <args...>: wait until <who>'s gateway peer returns .status = <status>. Identities
# of orgs without a peer go through BPPA's peer, which may not yet have the block another peer just committed.
await_status() {
  local who=$1 want=$2 s="" _
  shift 2
  for _ in $(seq 1 60); do
    s=$(pc "$who" query "$@" | jq -r .status) && [ "$s" = "$want" ] && return 0
    sleep 0.5
  done
  die "$who still sees $* as '$s', expected $want after 30 s"
}

# expect <actual> <expected> <label>: abort the demo if an outcome differs from the plan.
expect() {
  if [ "$1" != "$2" ]; then die "$3: expected '$2' but got '$1'"; fi
  echo "    ok: $3 = $2"
}

# b64url_dec <string>: decode base64url without padding (JWS segments).
b64url_dec() {
  local s
  s=$(printf '%s' "$1" | tr '_-' '/+')
  while [ $((${#s} % 4)) -ne 0 ]; do s="$s="; done
  printf '%s' "$s" | base64 -d
}
# b64url_enc: encode stdin as base64url without padding.
b64url_enc() { base64 -w0 | tr '+/' '-_' | tr -d '='; }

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
(cd app && go build -o bin/pcbd ./cmd/pcbd && go build -o bin/pcbd-oracle ./cmd/pcbd-oracle)
ORACLE="$ROOT/app/bin/pcbd-oracle"
rm -rf "$PCBD_SECRETS" "$SHARES" "$ROOT/opening-shares/DEMO-B" "$ORA"
mkdir -m 700 "$ORA" # a new key and log for every run: the ledger below starts empty too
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

say "Starting the oracle simulators: bank (bb/bank1, 127.0.0.1:8091) and IBAS (finance/ibas1, 127.0.0.1:8092), HTTPS, loopback only"
# R14 writes the AWARD key, so the bank oracle names the endorsers explicitly: PE (lged) + BPPA + CAG.
# Mutual TLS: a throw-away client CA and one client certificate (CN pcbd-demo-client) per run; the CA key is
# deleted at once, the client key stays 0600 in the 0700 .pcbd-oracle directory.
CLIENT_CN=pcbd-demo-client
mkdir -m 700 "$ORA/client"
(
  umask 077
  cd "$ORA/client"
  openssl req -x509 -newkey ec -pkeyopt ec_paramgen_curve:prime256v1 -nodes -keyout ca.key -out ca.crt -days 1 \
    -subj "/CN=pcbd-demo-client-ca" -addext "basicConstraints=critical,CA:TRUE" -addext "keyUsage=critical,keyCertSign" 2>/dev/null
  openssl req -newkey ec -pkeyopt ec_paramgen_curve:prime256v1 -nodes -keyout client.key -out client.csr -subj "/CN=$CLIENT_CN" 2>/dev/null
  printf 'basicConstraints=CA:FALSE\nkeyUsage=digitalSignature\nextendedKeyUsage=clientAuth\n' >ext.cnf
  openssl x509 -req -in client.csr -CA ca.crt -CAkey ca.key -CAcreateserial -out client.crt -days 1 -extfile ext.cnf 2>/dev/null
  rm -f ca.key client.csr ext.cnf ca.srl
)
[ "$(stat -c %a "$ORA/client/client.key")" = "600" ] || die "the demo client key is not mode 0600"
# ocurl <bank|ibas> <curl args...>: HTTPS to an oracle, trusting its per-run certificate and presenting the client certificate.
ocurl() { local name=$1; shift; curl -sS --max-time 150 --cacert "$ORA/$name-tls.crt" --cert "$ORA/client/client.crt" --key "$ORA/client/client.key" "$@"; }
"$ORACLE" bank --listen 127.0.0.1:8091 --state-dir "$ORA" --client-ca "$ORA/client/ca.crt" --allow-client "$CLIENT_CN" \
  --perf-endorsers lged,bppa,cag >"$ORA/bank.out" 2>&1 &
ORACLE_PIDS="$ORACLE_PIDS $!"
"$ORACLE" ibas --listen 127.0.0.1:8092 --state-dir "$ORA" --client-ca "$ORA/client/ca.crt" --allow-client "$CLIENT_CN" \
  >"$ORA/ibas.out" 2>&1 &
ORACLE_PIDS="$ORACLE_PIDS $!"
for name in bank ibas; do
  port=8091
  if [ "$name" = ibas ]; then port=8092; fi
  ready=""
  for _ in $(seq 1 60); do
    if ocurl "$name" -f --max-time 3 "https://127.0.0.1:$port/healthz" >/dev/null 2>&1; then ready=1; break; fi
    sleep 1
  done
  [ -n "$ready" ] || die "the $name oracle did not come up on 127.0.0.1:$port: $(tail -n 5 "$ORA/$name.out" 2>/dev/null)"
  echo "    $name oracle answers on https://127.0.0.1:$port"
done
[ "$(stat -c %a "$ORA/bank-es256.key.pem")" = "600" ] && [ "$(stat -c %a "$ORA/ibas-es256.key.pem")" = "600" ] || die "an oracle signing key is not mode 0600"
# Without a client certificate (or with an unlisted one) the oracle must not answer.
if curl -sS --max-time 10 --cacert "$ORA/bank-tls.crt" "$BANK_URL/healthz" >/dev/null 2>&1; then die "the bank oracle answered a client without a certificate"; fi
echo "    ok: a request without a client certificate is refused"

# bank_post <path> <json body>: POST to the bank oracle; sets BANK_CODE and BANK_BODY.
BANK_CODE=""
BANK_BODY=""
bank_post() {
  local resp
  resp=$(ocurl bank -w '\n%{http_code}' -X POST -H 'Content-Type: application/json' -d "$2" "$BANK_URL$1") || die "bank oracle request $1 failed"
  BANK_CODE=${resp##*$'\n'}
  BANK_BODY=${resp%$'\n'*}
}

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
# LGED published on its own peer; retry until that block reaches the registrar's peer.
for _ in 1 2 3 4 5; do reg_out=$(pc bppa/registrar1 opening register --tender DEMO-A --pub "$PUB_A") && break; sleep 2; done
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

say "Before opening, a non-oversight identity cannot read a bid (bidder identities stay confidential)"
if peek=$(pc civil/public query GetBid DEMO-A B001 2>&1); then die "civil/public read a bid before opening: $peek"; fi
case "$peek" in
  *"confidential until it is opened"*) echo "    ok: $peek" ;;
  *) die "unexpected message reading a bid before opening: $peek" ;;
esac
say "Bangladesh Bank oracle attests bid security for B001-B003 (ES256 JWS, then RecordBidSecurity as bb/bank1); B004 and B005 have none"
for id in B001 B002 B003; do
  bank_post /guarantees "{\"tenderID\":\"DEMO-A\",\"bidderID\":\"$id\",\"amount\":10000,\"validUntil\":$((CLOSE_A + 121 * D))}"
  expect "$BANK_CODE" "200" "bank oracle HTTP status for $id"
  g_ref=$(jq -r .ref <<<"$BANK_BODY")
  g_status=$(jq -r .txStatus <<<"$BANK_BODY")
  g_jws=$(jq -r .jws <<<"$BANK_BODY")
  g_chain=$(jq -r .chainRef <<<"$BANK_BODY")
  echo "    bank oracle: $g_ref bid security for $id $g_status"
  expect "$g_status" "VALID" "bank oracle transaction status for $id"
  # Bids are confidential until OPENED: read as an oversight identity (CAG auditor).
  expect "$(jq -r .securityRef <<<"$(pc cag/auditor1 query GetBid DEMO-A "$id")")" "$g_chain" "$id security reference on chain equals the oracle's reference"
  expect "$g_chain" "$g_ref.$(sha "$g_jws")" "$id on-chain reference is the serial plus the SHA-256 of the JWS (no document on chain)"
  expect "$(b64url_dec "$(cut -d. -f1 <<<"$g_jws")")" '{"alg":"ES256","kid":"bank-es256-1"}' "$id attestation header"
  expect "$(b64url_dec "$(cut -d. -f2 <<<"$g_jws")" | jq -r '[.iss, .tenderID, .bidderID, (.exp - .iat | tostring)] | join(" ")')" "BankOracleMSP DEMO-A $id 600" "$id attestation claims"
  [ -f "$ORA/attestations/$g_ref.jws" ] && [ "$(stat -c %a "$ORA/attestations/$g_ref.jws")" = "600" ] || die "the bank oracle did not keep $g_ref.jws as a 0600 file"
  # Audit: the stored JWS verifies under the pinned bank key and matches the ledger (claims and hash reference).
  v_out=$(pc cag/auditor1 verify-attestation --kind guarantee --tender DEMO-A --bidder "$id" --jws "$ORA/attestations/$g_ref.jws" --pub "$ORA/bank-es256.pub.pem")
  expect "$v_out" "verified guarantee $g_ref ref=$g_chain" "$id attestation verifies against the pinned key and the ledger"
  if [ "$id" = B001 ]; then
    # Tampered copy: the amount in the payload is changed, the signature kept.
    tampered="$(cut -d. -f1 <<<"$g_jws").$(b64url_dec "$(cut -d. -f2 <<<"$g_jws")" | jq -c '.amount = 99999999' | tr -d '\n' | b64url_enc).$(cut -d. -f3 <<<"$g_jws")"
    printf '%s' "$tampered" >"$TMPD/tampered.jws"
    if t_out=$(pc cag/auditor1 verify-attestation --kind guarantee --tender DEMO-A --bidder "$id" --jws "$TMPD/tampered.jws" --pub "$ORA/bank-es256.pub.pem" 2>&1); then die "a tampered JWS was accepted: $t_out"; fi
    case "$t_out" in
      *"bad signature"*) echo "    ok: tampered attestation refused: $t_out" ;;
      *) die "unexpected message for a tampered JWS: $t_out" ;;
    esac
  fi
done
bank_post /guarantees "{\"tenderID\":\"DEMO-A\",\"bidderID\":\"B001\",\"amount\":10000,\"validUntil\":$((CLOSE_A + 121 * D))}"
expect "$BANK_CODE" "409" "a second guarantee for B001 is refused (replay protection)"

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

say "Conflict-of-interest check of the DEMO-A committee against the bidders (informational; the demo continues)"
coi_rc=0
coi_out=$(pc cag/auditor1 coi --tender DEMO-A --relations "$ROOT/scripts/data/coi-relations.json" --committee "$ROOT/scripts/data/committee-DEMO-A.json") || coi_rc=$?
echo "$coi_out"
expect "$coi_rc" "1" "coi exit status"
expect "$coi_out" "CONFLICT lged/tec1 spouse-owner B003" "coi finds the declared relation"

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
await_status bb/bank1 AWARDED GetTender DEMO-A
bank_post /performance-securities '{"tenderID":"DEMO-A","amount":70000}'
expect "$BANK_CODE" "200" "bank oracle HTTP status for the performance security"
echo "    bank oracle: $(jq -r .ref <<<"$BANK_BODY") performance security for DEMO-A $(jq -r .txStatus <<<"$BANK_BODY")"
expect "$(jq -r .txStatus <<<"$BANK_BODY")" "VALID" "performance security transaction status"
ps_ref=$(jq -r .ref <<<"$BANK_BODY")
v_out=$(pc civil/public verify-attestation --kind performance --tender DEMO-A --amount 70000 --jws "$ORA/attestations/$ps_ref.jws" --pub "$ORA/bank-es256.pub.pem")
expect "$v_out" "verified performance $ps_ref ref=$(jq -r .chainRef <<<"$BANK_BODY")" "performance security attestation verifies against the pinned key and the ledger"
tender_a=$(pc civil/public query GetTender DEMO-A)
status=$(jq -r .status <<<"$tender_a")
expect "$status" "CONTRACTED" "DEMO-A status after performance security"

say "Milestone 1: engineer and civil-society monitor approve; the IBAS oracle sees PaymentRequested and records the payment"
ev=$(sha "milestone-1-evidence-DEMO-A")
inv lged/eng1 ApproveMilestone DEMO-A 1 "$ev" >/dev/null
ms=$(jq -r .status <<<"$(pc civil/public query GetMilestone DEMO-A 1)")
expect "$ms" "PENDING" "milestone 1 after one approval"
inv civil/monitor1 ApproveMilestone DEMO-A 1 "$ev" >/dev/null # MONITOR must come from CivilMSP, ENGINEER from the PE
# The IBAS oracle may pay before this query runs, so APPROVED or PAID are both correct here.
ms=$(jq -r .status <<<"$(pc civil/public query GetMilestone DEMO-A 1)")
case "$ms" in
  APPROVED | PAID) echo "    ok: milestone 1 after two approvals = $ms" ;;
  *) die "milestone 1 after two approvals: expected 'APPROVED' or 'PAID' but got '$ms'" ;;
esac
paid=""
for _ in $(seq 1 60); do
  ms=$(jq -r .status <<<"$(pc civil/public query GetMilestone DEMO-A 1)")
  if [ "$ms" = PAID ]; then paid=1; break; fi
  sleep 1
done
[ -n "$paid" ] || die "the IBAS oracle did not pay milestone 1 within 60 s: $(tail -n 5 "$ORA/ibas.out")"
grep -E 'ibas: paid DEMO-A milestone 1 ref IBAS-DEMO-A-1\.[0-9a-f]{64}$' "$ORA/ibas.out" || die "no 'ibas: paid' line in the IBAS oracle output"
expect "$(grep -c 'ibas: paid DEMO-A milestone 1 ' "$ORA/ibas.out")" "1" "payments recorded for milestone 1 (exactly once)"
pref=$(jq -r .paymentRef <<<"$(pc civil/public query GetMilestone DEMO-A 1)")
case "$pref" in
  IBAS-DEMO-A-1.????????????????????????????????????????????????????????????????) echo "    ok: payment reference on chain is a hash reference: $pref" ;;
  *) die "unexpected payment reference on chain: $pref" ;;
esac
# The IBAS oracle signed the payment advice (ES256, its own key) and kept it; the reference is the hash of that JWS.
advice="$ORA/attestations/ibas-${pref##*.}.jws"
[ -f "$advice" ] && [ "$(stat -c %a "$advice")" = "600" ] || die "the IBAS oracle did not keep its payment advice as a 0600 file ($advice)"
v_out=$(pc civil/public verify-attestation --kind payment --tender DEMO-A --milestone 1 --jws "$advice" --pub "$ORA/ibas-es256.pub.pem")
expect "$v_out" "verified payment IBAS-DEMO-A-1 ref=$pref" "payment advice verifies against the pinned IBAS key and the ledger"
if v_out=$(pc civil/public verify-attestation --kind payment --tender DEMO-A --milestone 1 --jws "$advice" --pub "$ORA/bank-es256.pub.pem" 2>&1); then die "the payment advice verified under the bank key: $v_out"; fi
echo "    ok: the payment advice does not verify under the bank key"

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
echo "  conflict check: $coi_out"
echo "  oracle log: $(grep -c '^ibas: paid' "$ORA/ibas.out") payment(s) recorded by IBAS; attestations in $ORA/attestations.jsonl ($(wc -l <"$ORA/attestations.jsonl") lines)"

expect "$status_a" "CONTRACTED" "DEMO-A status"
expect "$winner" "B003" "DEMO-A winner"
expect "$wprice" "700000" "DEMO-A price"
expect "$ms" "PAID" "DEMO-A milestone 1"
expect "$flags_a" "ABNORMALLY_LOW B003 | COMMITMENT_MISMATCH B005" "DEMO-A flags"
expect "$status_b" "CLOSED" "DEMO-B status"
expect "$flags_b" "BELOW_MIN_BIDDERS DEMO-B | SINGLE_BID DEMO-B" "DEMO-B flags"
expect "$(wc -l <"$ORA/attestations.jsonl")" "4" "attestations logged by the bank oracle (3 bid securities and 1 performance security)"
echo "DEMO COMPLETE"
