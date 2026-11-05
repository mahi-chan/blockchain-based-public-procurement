#!/usr/bin/env bash
# Generate crypto material, Fabric CA server TLS certificates and the channel genesis block.
# Idempotent: every step is skipped when its output already exists. Output (all gitignored):
#   network/organizations/   cryptogen MSPs + TLS, CA server TLS (<org>/ca-tls), orderer TLS CA bundle
#   network/channel-artifacts/procurement.block
set -euo pipefail
SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
# shellcheck source=lib.sh
. "$SCRIPT_DIR/lib.sh"

check_fabric_bins cryptogen configtxgen
need_tools

cd "$NETWORK_DIR"

if [ -d "$ORG_DIR" ]; then
  info "organizations/ exists, skipping cryptogen"
else
  info "cryptogen generate (7 orderer orgs, 8 peer orgs)"
  cryptogen generate --config=crypto-config.yaml --output="$ORG_DIR" || {
    rm -rf "$ORG_DIR"
    die "cryptogen failed (partial output removed)"
  }
fi

# CA server TLS certificate: issued by the same organisation's TLS CA, SANs for the container name and localhost.
gen_ca_tls() {
  local org="$1" d dir tlsca_cert tlsca_key
  d=$(orgDomain "$org")
  dir="$ORG_DIR/peerOrganizations/$d/ca-tls"
  tlsca_cert="$ORG_DIR/peerOrganizations/$d/tlsca/tlsca.$d-cert.pem"
  tlsca_key="$ORG_DIR/peerOrganizations/$d/tlsca/priv_sk"
  [ -f "$dir/server.crt" ] && return 0
  [ -f "$tlsca_cert" ] && [ -f "$tlsca_key" ] || die "TLS CA material for $d not found under $ORG_DIR"
  mkdir -p "$dir"
  (
    umask 077
    openssl ecparam -name prime256v1 -genkey -noout | openssl pkcs8 -topk8 -nocrypt -out "$dir/server.key"
    openssl req -new -key "$dir/server.key" -subj "/CN=ca.$d/O=$d" -out "$dir/server.csr"
    printf 'basicConstraints=CA:FALSE\nkeyUsage=digitalSignature\nextendedKeyUsage=serverAuth\nsubjectAltName=DNS:ca.%s,DNS:localhost,IP:127.0.0.1\n' "$d" >"$dir/ext.cnf"
    openssl x509 -req -in "$dir/server.csr" -CA "$tlsca_cert" -CAkey "$tlsca_key" -set_serial "0x$(openssl rand -hex 16)" \
      -days 1095 -sha256 -extfile "$dir/ext.cnf" -out "$dir/server.crt" 2>/dev/null
  )
  rm -f "$dir/server.csr" "$dir/ext.cnf"
  openssl verify -CAfile "$tlsca_cert" "$dir/server.crt" >/dev/null || die "CA TLS cert for $d does not verify"
}
for o in "${ORGS[@]}"; do gen_ca_tls "$o"; done

# Bundle of the 7 orderer-org TLS CAs: trust roots for orderer cluster (mutual TLS) and admin listeners.
bundle="$ORG_DIR/ordererOrganizations/tlsca-bundle.pem"
if [ ! -s "$bundle" ]; then
  : >"$bundle"
  for k in "${ORDERER_ORGS[@]}"; do
    d=$(ordDomain "$k")
    cat "$ORG_DIR/ordererOrganizations/$d/tlsca/tlsca.$d-cert.pem" >>"$bundle"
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
