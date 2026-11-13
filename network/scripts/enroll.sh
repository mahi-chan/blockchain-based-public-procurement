#!/usr/bin/env bash
# Register and enroll every user of network/users.csv at its organisation's Fabric CA (TLS), with the
# `role` / `bidderId` attributes embedded in the enrollment certificate (":ecert").
#   usage: enroll.sh [--bench N]    N extra BIDDER users bench0..bench<N-1> in bppa (ids B100...), for the load benchmark (perf/)
# Secrets: the CA generates a random enrollment secret per user at registration time; it is kept in
# network/organizations/fabric-ca-secrets/users.csv (mode 600, gitignored) so a re-run can re-enroll.
# CA admin passwords come from network/.env.local. Idempotent: users whose cert already exists are skipped.
set -euo pipefail
SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
# shellcheck source=lib.sh
. "$SCRIPT_DIR/lib.sh"

BENCH=0
while [ $# -gt 0 ]; do
  case "$1" in
    --bench)
      BENCH="${2:?--bench needs a number}"
      shift 2
      ;;
    *) die "unknown argument '$1' (usage: enroll.sh [--bench N])" ;;
  esac
done
[[ "$BENCH" =~ ^[0-9]+$ ]] || die "--bench expects a non-negative integer"

check_ca_bins
need_tools
load_env_local
[ -d "$ORG_DIR/peerOrganizations" ] || die "no crypto material. Run './network.sh up' first."

SECRETS_DIR="$ORG_DIR/fabric-ca-secrets"
SECRETS="$SECRETS_DIR/users.csv"
ADMINS_DIR="$ORG_DIR/fabric-ca-admins"
# fabric-ca-client may persist the enrollment URL (with credentials) in fabric-ca-client-config.yaml
trap 'rm -f "$ADMINS_DIR"/*/fabric-ca-client-config.yaml; rm -rf "$ORG_DIR"/.enroll-*' EXIT
mkdir -p "$SECRETS_DIR" "$ADMINS_DIR"
chmod 700 "$SECRETS_DIR" "$ADMINS_DIR"
touch "$SECRETS"
chmod 600 "$SECRETS"

ca_url_host() { echo "localhost:${CA_PORT[$1]}"; }

enroll_admin() {
  local org="$1" d home pass var
  d=$(orgDomain "$org")
  home="$ADMINS_DIR/$org"
  [ -f "$home/msp/signcerts/cert.pem" ] && return 0
  var="CA_ADMIN_PASS_$(printf '%s' "$org" | tr '[:lower:]' '[:upper:]')"
  pass="${!var:?$var missing in $ENV_LOCAL}"
  info "enrolling CA admin of $org"
  mkdir -p "$home"
  # URL (with the password) goes through the environment, not argv
  FABRIC_CA_CLIENT_HOME="$home" FABRIC_CA_CLIENT_URL="https://$CA_ADMIN_USER:$pass@$(ca_url_host "$org")" \
    fabric-ca-client enroll --caname "ca.$d" --tls.certfiles "$(orgTlsCaFile "$org")" >/dev/null 2>"$home/enroll.log" ||
    die "CA admin enrollment failed for $org: $(tail -n 3 "$home/enroll.log"). Is the CA up? (docker logs ca.$d)"
}

stored_secret() { grep -m1 "^$1,$2," "$SECRETS" | cut -d, -f3 || true; }

enroll_user() {
  local org="$1" user="$2" role="$3" bid="$4" d msp home attrs out secret
  d=$(orgDomain "$org")
  msp=$(userMSP "$org" "$user")
  [ -f "$msp/signcerts/cert.pem" ] && return 0
  home="$ADMINS_DIR/$org"

  local -a al=()
  [ -n "$role" ] && al+=("role=$role:ecert")
  [ -n "$bid" ] && al+=("bidderId=$bid:ecert")
  attrs=$(IFS=,; echo "${al[*]:-}")

  secret=$(stored_secret "$org" "$user")
  if [ -z "$secret" ]; then
    local args=(register --caname "ca.$d" --tls.certfiles "$(orgTlsCaFile "$org")" -u "https://$(ca_url_host "$org")"
      --id.name "$user" --id.type client)
    [ -n "$attrs" ] && args+=(--id.attrs "$attrs")
    # no --id.secret: the CA generates a random one and prints "Password: <secret>"
    out=$(FABRIC_CA_CLIENT_HOME="$home" fabric-ca-client "${args[@]}" 2>&1) ||
      die "register $org/$user failed: $(printf '%s' "$out" | tail -n 2). If the identity already exists from an earlier run, reset with './network.sh down'."
    secret=$(printf '%s\n' "$out" | sed -n 's/.*Password: //p' | head -n1)
    [ -n "$secret" ] || die "register $org/$user returned no secret"
    echo "$org,$user,$secret" >>"$SECRETS"
  fi

  info "enrolling $org/$user${role:+ (role=$role${bid:+, bidderId=$bid})}"
  # Users have maxenrollments 1, so a crash after the CA enrolled but before the MSP is complete would burn the
  # secret. Build the whole MSP in a temp dir and move it into place only when it is finished.
  local tmp
  tmp=$(mktemp -d "$ORG_DIR/.enroll-$user.XXXXXX")
  FABRIC_CA_CLIENT_HOME="$home" FABRIC_CA_CLIENT_URL="https://$user:$secret@$(ca_url_host "$org")" \
    fabric-ca-client enroll --caname "ca.$d" --tls.certfiles "$(orgTlsCaFile "$org")" -M "$tmp/msp" >/dev/null 2>"$tmp/enroll.log" ||
    die "enroll $org/$user failed: $(tail -n 3 "$tmp/enroll.log")
If the CA reports the enrollment limit was reached, a previous run was interrupted after the CA issued the certificate.
Reset only this identity (the bootstrap registrar may modify client identities), then re-run enroll:
  FABRIC_CA_CLIENT_HOME=$home fabric-ca-client identity modify $user --maxenrollments 2 -u https://$(ca_url_host "$org") --caname ca.$d --tls.certfiles $(orgTlsCaFile "$org")
If the CA refuses that, run './network.sh down' and './network.sh up' to start clean."
  # NodeOU classification (client/peer/admin/orderer OUs) comes from the org MSP
  cp "$ORG_DIR/peerOrganizations/$d/msp/config.yaml" "$tmp/msp/config.yaml"
  # config.yaml's NodeOU entries point at cacerts/ca.<domain>-cert.pem; the CA client names its copy differently
  mkdir -p "$tmp/msp/cacerts"
  cp "$ORG_DIR/peerOrganizations/$d/msp/cacerts/ca.$d-cert.pem" "$tmp/msp/cacerts/ca.$d-cert.pem"
  mkdir -p "$(dirname "$msp")"
  rm -rf "$msp"
  mv "$tmp/msp" "$msp"
  rm -rf "$tmp"
}

for o in "${ORGS[@]}"; do enroll_admin "$o"; done

while IFS=, read -r org user role bid || [ -n "${org:-}" ]; do
  [ -z "${org:-}" ] && continue
  enroll_user "$org" "$user" "$role" "$bid"
done <"$NETWORK_DIR/users.csv"

for ((i = 0; i < BENCH; i++)); do
  enroll_user bppa "bench$i" BIDDER "$(printf 'B1%02d' "$i")"
done

info "enrollment complete ($(wc -l <"$SECRETS") identities registered; secrets in $SECRETS)"
