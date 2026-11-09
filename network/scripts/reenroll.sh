#!/usr/bin/env bash
# Renew enrollment certificates (fabric-ca-client reenroll): the user authenticates to its org CA with its CURRENT
# certificate and key, gets a fresh certificate (new key, same attributes), and the MSP folder is replaced atomically.
#   usage: reenroll.sh [org/user]     one identity, or every user of users.csv when omitted
# Needs no enrollment secret and no CA admin. Run it before the certificate expires (cert_expiry_check warns 30 days
# ahead); a user whose certificate has already expired must be re-registered (see README, 'Operations').
set -euo pipefail
SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
# shellcheck source=lib.sh
. "$SCRIPT_DIR/lib.sh"

check_ca_bins
need_tools
[ -d "$ORG_DIR/peerOrganizations" ] || die "no crypto material. Run './network.sh up' first."

# Fabric CA attribute extension (role, bidderId) of a certificate, empty when it has none
cert_attrs() { openssl x509 -in "$1" -noout -text | grep -A1 '1\.2\.3\.4\.5\.6\.7\.8\.1' | tail -n +2 | tr -d ' ' || true; }

# A bidder's certificate fingerprint is bound on chain (RegisterBidder), so a renewed bidder certificate must be
# registered with UpdateBidderCert by a BPPA registrar (endorsed by BPPA, CAG, BCC). Needs the chaincode deployed.
update_bidder_cert() {
  local bid="$1" cert="$2" fp reason out e
  local -a peers=()
  fp=$(openssl x509 -in "$cert" -outform DER | sha256sum | cut -c1-64)
  reason=$(printf 'reenroll-%s' "$fp" | sha256sum | cut -c1-64)
  setPeerEnv bppa registrar1
  for e in bppa cag bcc; do
    peers+=(--peerAddresses "localhost:${PEER_PORT[$e]}" --tlsRootCertFiles "$ORG_DIR/peerOrganizations/$(orgDomain "$e")/peers/$(peerHost "$e")/tls/ca.crt")
  done
  if out=$(peer chaincode invoke -o localhost:"${ORDERER_PORT[bppa]}" --ordererTLSHostnameOverride "$(ordHost bppa)" --tls --cafile "$ORDERER_CA" \
    -C "$CHANNEL" -n "$CC_NAME" "${peers[@]}" -c "$(jq -cn --arg b "$bid" --arg f "$fp" --arg r "$reason" '{function:"UpdateBidderCert",Args:[$b,$f,$r]}')" 2>&1); then
    info "UpdateBidderCert $bid recorded on chain"
  else
    warn "UpdateBidderCert for $bid FAILED: $(printf '%s' "$out" | tail -n 2). The bidder cannot act until a BPPA registrar calls UpdateBidderCert $bid $fp $reason (refused while the bidder has a committed bid on a PUBLISHED/CLOSED tender)."
  fi
}

reenroll_one() {
  local org="$1" user="$2" d msp tmp
  d=$(orgDomain "$org")
  msp=$(userMSP "$org" "$user")
  [ -f "$msp/signcerts/cert.pem" ] || die "$org/$user is not enrolled ($msp missing). Run './network.sh enroll' first."
  tmp=$(mktemp -d "$ORG_DIR/.reenroll-$user.XXXXXX")
  mkdir -p "$tmp/home"
  cp -r "$msp" "$tmp/home/msp"
  rm -rf "$tmp/home/msp/keystore/"* # the client signs the request with the key found here: keep exactly the current one
  cp "$msp/keystore/"* "$tmp/home/msp/keystore/"
  info "reenrolling $org/$user"
  FABRIC_CA_CLIENT_HOME="$tmp/home" fabric-ca-client reenroll -u "https://localhost:${CA_PORT[$org]}" --caname "ca.$d" \
    --tls.certfiles "$(orgTlsCaFile "$org")" >/dev/null 2>"$tmp/reenroll.log" ||
    { local rc=$?; tail -n 3 "$tmp/reenroll.log" >&2; rm -rf "$tmp"; die "reenroll $org/$user failed (rc=$rc)"; }
  # the CA client leaves the old key beside the new one: keep only the key matching the new certificate
  local want key
  want=$(openssl x509 -in "$tmp/home/msp/signcerts/cert.pem" -noout -pubkey | openssl sha256)
  for key in "$tmp/home/msp/keystore/"*; do
    [ "$(openssl pkey -in "$key" -pubout | openssl sha256)" = "$want" ] || rm -f "$key"
  done
  [ "$(find "$tmp/home/msp/keystore" -type f | wc -l)" -eq 1 ] || { rm -rf "$tmp"; die "reenroll $org/$user: could not identify the new private key"; }
  # the new certificate must keep the role/bidderId attributes, or the chaincode would reject the user
  if [ "$(cert_attrs "$msp/signcerts/cert.pem")" != "$(cert_attrs "$tmp/home/msp/signcerts/cert.pem")" ]; then
    rm -rf "$tmp"
    die "reenroll $org/$user: the new certificate lost or changed its attributes; the old MSP was left in place"
  fi
  mkdir -p "$tmp/new"
  cp -r "$tmp/home/msp" "$tmp/new/msp"
  mv "$msp" "$tmp/old-msp" && mv "$tmp/new/msp" "$msp"
  rm -rf "$tmp"
  info "$org/$user renewed: $(openssl x509 -in "$msp/signcerts/cert.pem" -noout -enddate)"
  local role="" bid=""
  IFS=, read -r _ _ role bid < <(grep -m1 "^$org,$user," "$NETWORK_DIR/users.csv" || true)
  if [ "$role" = BIDDER ] && [ -n "$bid" ]; then update_bidder_cert "$bid" "$msp/signcerts/cert.pem"; fi
}

if [ $# -gt 0 ]; then
  case "$1" in */*) ;; *) die "usage: reenroll.sh [org/user]" ;; esac
  [ $# -eq 1 ] || die "usage: reenroll.sh [org/user]"
  reenroll_one "${1%%/*}" "${1#*/}"
else
  while IFS=, read -r org user _ _ || [ -n "${org:-}" ]; do
    [ -z "${org:-}" ] && continue
    reenroll_one "$org" "$user"
  done <"$NETWORK_DIR/users.csv"
fi
