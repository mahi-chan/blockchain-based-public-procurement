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
  mkdir -p "$tmp/new"
  cp -r "$tmp/home/msp" "$tmp/new/msp"
  mv "$msp" "$tmp/old-msp" && mv "$tmp/new/msp" "$msp"
  rm -rf "$tmp"
  info "$org/$user renewed: $(openssl x509 -in "$msp/signcerts/cert.pem" -noout -enddate)"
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
