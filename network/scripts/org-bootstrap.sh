#!/usr/bin/env bash
# Per-org key bootstrap: run by ONE organisation on ITS OWN host. Usage: org-bootstrap.sh <org>   (bppa bcc ... lged)
# Generates with openssl (ECDSA P-256, SHA-256) the org's signing root CA and TLS root CA (peer org, plus the
# orderer org ord-<org> when the org runs an orderer), the node identities, Admin and the Fabric CA server TLS
# cert, in the cryptogen directory layout under $ORG_DIR (default network/organizations/). Private keys stay there
# (mode 600). Only public material (CA certs, TLS CA certs, MSP config.yaml, orderer consenter certs) is copied to
# $EXCHANGE_DIR/<org>/ (default network/exchange/<org>/) for whoever runs configtxgen.
# Idempotent: a completed org output (marker .complete) is kept; a partial one is refused, never silently reused.
set -euo pipefail
SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
# shellcheck source=lib.sh
. "$SCRIPT_DIR/lib.sh"
need_cmd openssl "Install openssl."

org="${1:?usage: org-bootstrap.sh <org>}"
[ -n "${ORG_MSP[$org]:-}" ] || die "unknown org '$org' (one of: ${ORGS[*]})"
EXCHANGE_DIR="${EXCHANGE_DIR:-$NETWORK_DIR/exchange}"
DAYS=3650
SUBJ_BASE="/C=US/ST=California/L=San Francisco"
umask 077

# newkey <file>: ECDSA P-256 private key, PKCS#8 PEM
newkey() { openssl genpkey -algorithm EC -pkeyopt ec_paramgen_curve:P-256 -out "$1"; }

# mkca <dir> <name> <domain> <file-prefix>: self-signed root CA -> <dir>/<prefix>.<domain>-cert.pem + <dir>/priv_sk
mkca() {
  local dir="$1" cn="$2" d="$3"
  mkdir -p "$dir"
  newkey "$dir/priv_sk"
  openssl req -new -x509 -key "$dir/priv_sk" -sha256 -days "$DAYS" -subj "$SUBJ_BASE/O=$d/CN=$cn.$d" \
    -addext "basicConstraints=critical,CA:TRUE" \
    -addext "keyUsage=critical,digitalSignature,keyEncipherment,keyCertSign,cRLSign" \
    -addext "extendedKeyUsage=clientAuth,serverAuth" \
    -out "$dir/$cn.$d-cert.pem"
}

# issue <ca-cert> <ca-key> <key-out> <cert-out> <subject-suffix> <ext-lines>
issue() {
  local cacert="$1" cakey="$2" key="$3" cert="$4" subj="$5" ext="$6" tmp
  tmp=$(mktemp -d)
  # shellcheck disable=SC2064 # expand $tmp now: the trap runs after the locals are gone
  trap "rm -rf '$tmp'" RETURN
  newkey "$key"
  openssl req -new -key "$key" -subj "$SUBJ_BASE$subj" -out "$tmp/r.csr"
  printf '%b\n' "$ext" >"$tmp/e.cnf"
  openssl x509 -req -in "$tmp/r.csr" -CA "$cacert" -CAkey "$cakey" -set_serial "0x$(openssl rand -hex 16)" \
    -days "$DAYS" -sha256 -extfile "$tmp/e.cnf" -out "$cert" 2>"$tmp/err" || die "issuing $cert failed: $(cat "$tmp/err")"
  openssl verify -CAfile "$cacert" "$cert" >/dev/null || die "issued cert $cert does not verify"
}

SIGN_EXT='basicConstraints=critical,CA:FALSE\nkeyUsage=critical,digitalSignature'
TLS_EXT='basicConstraints=critical,CA:FALSE\nkeyUsage=critical,digitalSignature,keyEncipherment\nextendedKeyUsage=serverAuth,clientAuth'

# msp_files <msp-dir> <domain> <root>: cacerts, tlscacerts, config.yaml (NodeOUs), empty admincerts
msp_files() {
  local m="$1" d="$2" root="$3"
  mkdir -p "$m/cacerts" "$m/tlscacerts" "$m/admincerts"
  cp "$root/ca/ca.$d-cert.pem" "$m/cacerts/"
  cp "$root/tlsca/tlsca.$d-cert.pem" "$m/tlscacerts/"
  cat >"$m/config.yaml" <<YAML
NodeOUs:
    Enable: true
    ClientOUIdentifier:
        Certificate: cacerts/ca.$d-cert.pem
        OrganizationalUnitIdentifier: client
    PeerOUIdentifier:
        Certificate: cacerts/ca.$d-cert.pem
        OrganizationalUnitIdentifier: peer
    AdminOUIdentifier:
        Certificate: cacerts/ca.$d-cert.pem
        OrganizationalUnitIdentifier: admin
    OrdererOUIdentifier:
        Certificate: cacerts/ca.$d-cert.pem
        OrganizationalUnitIdentifier: orderer
YAML
}

# identity <root> <domain> <msp-dir> <tls-dir> <name> <ou> <tls-file-prefix> <tls-san-ext>
# Issues the MSP signing identity (OU = peer|orderer|admin) and the TLS identity under <tls-dir>.
identity() {
  local root="$1" d="$2" m="$3" t="$4" name="$5" ou="$6" tlsname="$7" san="$8" cacert key
  cacert="$root/ca/ca.$d-cert.pem"
  key="$root/ca/priv_sk"
  mkdir -p "$m/keystore" "$m/signcerts" "$t"
  msp_files "$m" "$d" "$root"
  issue "$cacert" "$key" "$m/keystore/priv_sk" "$m/signcerts/$name-cert.pem" "/OU=$ou/CN=$name" "$SIGN_EXT"
  cp "$root/tlsca/tlsca.$d-cert.pem" "$t/ca.crt"
  issue "$root/tlsca/tlsca.$d-cert.pem" "$root/tlsca/priv_sk" "$t/$tlsname.key" "$t/$tlsname.crt" "/CN=$name" "$TLS_EXT$san"
}

# bootstrap_org <root> <domain> <kind>: kind = peer | orderer
bootstrap_org() {
  local root="$1" d="$2" kind="$3" node
  [ -f "$root/.complete" ] && return 0
  # a partial run (failed or interrupted) must not pass as complete; keys are never deleted automatically
  [ ! -e "$root" ] || die "$root exists but its bootstrap did not complete; remove it and run again"
  mkdir -p "$root"
  mkca "$root/ca" ca "$d"
  mkca "$root/tlsca" tlsca "$d"
  msp_files "$root/msp" "$d" "$root"
  identity "$root" "$d" "$root/users/Admin@$d/msp" "$root/users/Admin@$d/tls" "Admin@$d" admin client ""
  if [ "$kind" = orderer ]; then
    node="orderer.$d"
    identity "$root" "$d" "$root/orderers/$node/msp" "$root/orderers/$node/tls" "$node" orderer server \
      "\nsubjectAltName=DNS:$node,DNS:orderer,DNS:localhost,IP:127.0.0.1"
  elif [ -n "${PEER_PORT[$org]:-}" ]; then
    node="peer0.$d"
    identity "$root" "$d" "$root/peers/$node/msp" "$root/peers/$node/tls" "$node" peer server \
      "\nsubjectAltName=DNS:$node,DNS:peer0,DNS:localhost,IP:127.0.0.1"
  fi
  # Fabric CA server TLS certificate (issued by this org's TLS CA)
  if [ "$kind" = peer ]; then
    mkdir -p "$root/ca-tls"
    issue "$root/tlsca/tlsca.$d-cert.pem" "$root/tlsca/priv_sk" "$root/ca-tls/server.key" "$root/ca-tls/server.crt" \
      "/CN=ca.$d" "$TLS_EXT\nsubjectAltName=DNS:ca.$d,DNS:localhost,IP:127.0.0.1"
  fi
  touch "$root/.complete"
}

# export_public <root> <domain> <exchange-root>: public MSP + consenter certs only
export_public() {
  local root="$1" d="$2" x="$3" n
  mkdir -p "$x/msp"
  cp -r "$root/msp/." "$x/msp/"
  mkdir -p "$x/ca" "$x/tlsca"
  cp "$root/ca/ca.$d-cert.pem" "$x/ca/"
  cp "$root/tlsca/tlsca.$d-cert.pem" "$x/tlsca/"
  for n in "$root"/orderers/*; do
    [ -d "$n" ] || continue
    mkdir -p "$x/orderers/${n##*/}/msp/signcerts" "$x/orderers/${n##*/}/tls"
    cp "$n"/msp/signcerts/*.pem "$x/orderers/${n##*/}/msp/signcerts/"
    cp "$n/tls/server.crt" "$x/orderers/${n##*/}/tls/"
  done
}

pd=$(orgDomain "$org")
info "org-bootstrap $org: generating keys under organizations/ (private) and public MSP under exchange/$org/"
bootstrap_org "$ORG_DIR/peerOrganizations/$pd" "$pd" peer
rm -rf "${EXCHANGE_DIR:?}/$org"
export_public "$ORG_DIR/peerOrganizations/$pd" "$pd" "$EXCHANGE_DIR/$org/peerOrganizations/$pd"
if [ -n "${ORDERER_MSP[$org]:-}" ]; then
  od=$(ordDomain "$org")
  bootstrap_org "$ORG_DIR/ordererOrganizations/$od" "$od" orderer
  export_public "$ORG_DIR/ordererOrganizations/$od" "$od" "$EXCHANGE_DIR/$org/ordererOrganizations/$od"
fi

# self-check: no private key leaves the org, and every exported cert chains to the exported root
if grep -rlE -e '-----BEGIN ([A-Z]+ )?PRIVATE KEY-----' "$EXCHANGE_DIR/$org" >/dev/null 2>&1 ||
  [ -n "$(find "$EXCHANGE_DIR/$org" \( -name '*.key' -o -name priv_sk \) -print -quit)" ]; then
  die "private key found under $EXCHANGE_DIR/$org (bootstrap bug)"
fi
for ca in "$EXCHANGE_DIR/$org"/*/*/ca/ca.*-cert.pem; do
  x="${ca%/ca/*}"
  openssl verify -CAfile "$ca" "$ca" >/dev/null || die "root CA $ca is not self-signed"
  while IFS= read -r c; do
    openssl verify -CAfile "$ca" "$c" >/dev/null || die "$c does not chain to $ca"
  done < <(find "$x/orderers" -path '*/msp/signcerts/*.pem' 2>/dev/null)
  while IFS= read -r c; do
    openssl verify -CAfile "$x/tlsca/"tlsca.*-cert.pem "$c" >/dev/null || die "$c does not chain to the TLS CA"
  done < <(find "$x/orderers" -name server.crt 2>/dev/null)
done
chmod -R go+rX "$EXCHANGE_DIR/$org" # public material: readable by whoever runs configtxgen (umask 077 above)
info "org-bootstrap $org: done (exchange/$org has public material only)"
