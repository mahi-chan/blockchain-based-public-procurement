#!/usr/bin/env bash
# Per-org key bootstrap (org-bootstrap.sh, openssl), Fabric CA configs and the channel genesis block.
# Idempotent: every step is skipped when its output already exists. Output (all gitignored):
#   network/organizations/   per-org MSPs, keys, TLS, CA server TLS (<org>/ca-tls), orderer TLS CA bundle
#   network/exchange/<org>/  public material only; configtxgen reads the org MSPs and consenter certs from here
#   network/channel-artifacts/procurement.block
set -euo pipefail
SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
# shellcheck source=lib.sh
. "$SCRIPT_DIR/lib.sh"

check_fabric_bins configtxgen
need_tools

cd "$NETWORK_DIR"

# Single-host mode: every org runs its own bootstrap here. In production each org runs
# scripts/org-bootstrap.sh <org> on its own host and sends only exchange/<org>/ to the configtxgen operator.
for o in "${ORGS[@]}"; do "$SCRIPT_DIR/org-bootstrap.sh" "$o"; done

# Per-CA fabric-ca-server-config.yaml (mode 600, mounted read-only): keeps the bootstrap password out of
# `command:`/`environment:` (docker inspect, ps) and restricts the bootstrap registrar. It may only register
# `client` identities carrying the `role`/`bidderId` attributes; peers, admins and orderers come from org-bootstrap.sh,
# so the CA never mints those types. No revoking, CRL generation, intermediate CAs or affiliation management.
ensure_env_local
load_env_local
gen_ca_config() {
  local org="$1" d dir var pass
  d=$(orgDomain "$org")
  dir="$ORG_DIR/peerOrganizations/$d/ca-server"
  [ -f "$dir/fabric-ca-server-config.yaml" ] && return 0
  var="CA_ADMIN_PASS_$(printf '%s' "$org" | tr '[:lower:]' '[:upper:]')"
  pass="${!var:?$var missing in $ENV_LOCAL}"
  mkdir -p "$dir"
  (
    umask 077
    cat >"$dir/fabric-ca-server-config.yaml" <<EOF
port: 7054
debug: false
crlsizelimit: 512000
tls:
  enabled: true
  certfile: /etc/hyperledger/ca-crypto/tls-cert.pem
  keyfile: /etc/hyperledger/ca-crypto/tls-key.pem
  clientauth:
    type: noclientcert
ca:
  name: ca.$d
  certfile: /etc/hyperledger/ca-crypto/ca-cert.pem
  keyfile: /etc/hyperledger/ca-crypto/ca-key.pem
crl:
  expiry: 24h
registry:
  maxenrollments: 1
  identities:
    - name: $CA_ADMIN_USER
      pass: $pass
      type: client
      affiliation: ""
      maxenrollments: 1
      attrs:
        hf.Registrar.Roles: client
        hf.Registrar.Attributes: "role,bidderId"
        hf.Revoker: false
        hf.IntermediateCA: false
        hf.GenCRL: false
        hf.AffiliationMgr: false
db:
  type: sqlite3
  datasource: fabric-ca-server.db
signing:
  default:
    usage:
      - digital signature
    expiry: 8760h
  profiles:
    ca:
      usage:
        - cert sign
        - crl sign
      expiry: 43800h
      caconstraint:
        isca: true
        maxpathlen: 0
    tls:
      usage:
        - signing
        - key encipherment
        - server auth
        - client auth
        - key agreement
      expiry: 8760h
csr:
  cn: ca.$d
  keyrequest:
    algo: ecdsa
    size: 256
  ca:
    expiry: 131400h
    pathlength: 0
idemix:
  rhpoolsize: 1000
  nonceexpiration: 15s
  noncesweepinterval: 15m
EOF
  )
}
for o in "${ORGS[@]}"; do gen_ca_config "$o"; done

# Bundle of the 7 orderer-org TLS CAs: trust roots for orderer cluster (mutual TLS) and admin listeners.
bundle="$ORG_DIR/ordererOrganizations/tlsca-bundle.pem"
if [ ! -s "$bundle" ]; then
  : >"$bundle"
  for k in "${ORDERER_ORGS[@]}"; do
    d=$(ordDomain "$k")
    cat "$EXCHANGE_DIR/$k/ordererOrganizations/$d/tlsca/tlsca.$d-cert.pem" >>"$bundle"
  done
fi

mkdir -p "$ARTIFACTS_DIR"
if [ -s "$ARTIFACTS_DIR/$CHANNEL.block" ]; then
  info "channel-artifacts/$CHANNEL.block exists, skipping configtxgen"
else
  info "configtxgen: genesis block for channel $CHANNEL (profile ProcurementChannel)"
  FABRIC_CFG_PATH="$NETWORK_DIR" configtxgen -profile ProcurementChannel \
    -outputBlock "$ARTIFACTS_DIR/$CHANNEL.block" -channelID "$CHANNEL" || {
    rm -f "$ARTIFACTS_DIR/$CHANNEL.block"
    die "configtxgen failed"
  }
fi
info "crypto material and genesis block ready"
