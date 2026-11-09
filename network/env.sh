#!/usr/bin/env bash
# Source this file: `source network/env.sh`. Defines the org tables and helper functions used by
# every script and by later phases. It only sets variables and functions (no `set -e`, no side effects
# on your shell options), so it is safe to source from an interactive shell.
#
#   setPeerEnv <org> [user]   peer CLI environment for an org key (bppa bcc cag acc civil bb finance lged);
#                             default identity is the org's cryptogen Admin, `setPeerEnv lged pe1` picks a
#                             Fabric CA user. Orgs without a peer (bb, finance) talk to the BPPA peer.
#   userMSP <org> <user>      path of an enrolled user's MSP folder
#   osnList <orderer-org>     `osnadmin channel list` for one orderer (mutual TLS with its Admin TLS cert)
#   osnJoin <orderer-org>     join one orderer to the channel from channel-artifacts/procurement.block

# shellcheck disable=SC2034 # library file: the org tables below are consumed by the scripts that source it
NETWORK_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
export NETWORK_DIR

# pinned versions (FABRIC_VERSION, CA_VERSION, ...)
set -a
# shellcheck disable=SC1091
. "$NETWORK_DIR/versions.env"
set +a

FABRIC_SAMPLES="${FABRIC_SAMPLES:-$HOME/fabric/fabric-samples}"
export FABRIC_SAMPLES
if [ -d "$FABRIC_SAMPLES/bin" ]; then
  case ":$PATH:" in
    *":$FABRIC_SAMPLES/bin:"*) ;;
    *) export PATH="$FABRIC_SAMPLES/bin:$PATH" ;;
  esac
fi

export CHANNEL=procurement
export CC_NAME=procurechain
export DOMAIN_SUFFIX=pcbd.bd
export ORG_DIR="${ORG_DIR:-$NETWORK_DIR/organizations}"
export ARTIFACTS_DIR="$NETWORK_DIR/channel-artifacts"
export EXCHANGE_DIR="${EXCHANGE_DIR:-$NETWORK_DIR/exchange}"
export ENV_LOCAL="$NETWORK_DIR/.env.local"

# org keys (order = plan tables)
ORGS=(bppa bcc cag acc civil bb finance lged)
PEER_ORGS=(bppa bcc cag acc civil lged)
ORDERER_ORGS=(bppa bcc cag acc civil bb finance)

declare -A ORG_MSP=([bppa]=BPPAMSP [bcc]=BCCMSP [cag]=CAGMSP [acc]=ACCMSP [civil]=CivilMSP
  [bb]=BankOracleMSP [finance]=FinanceMSP [lged]=LGEDMSP)
declare -A ORDERER_MSP=([bppa]=BPPAOrdererMSP [bcc]=BCCOrdererMSP [cag]=CAGOrdererMSP [acc]=ACCOrdererMSP
  [civil]=CivilOrdererMSP [bb]=BBOrdererMSP [finance]=FinanceOrdererMSP)
# host ports (all bound to 127.0.0.1)
declare -A PEER_PORT=([bppa]=7051 [bcc]=8051 [cag]=9051 [acc]=10051 [civil]=11051 [lged]=14051)
declare -A CA_PORT=([bppa]=7054 [bcc]=8054 [cag]=9054 [acc]=10054 [civil]=11054 [bb]=12054 [finance]=13054 [lged]=14054)
declare -A ORDERER_PORT=([bppa]=7050 [bcc]=8050 [cag]=9050 [acc]=10050 [civil]=11050 [bb]=12050 [finance]=13050)
declare -A ORDERER_ADMIN_PORT=([bppa]=7053 [bcc]=8053 [cag]=9053 [acc]=10053 [civil]=11053 [bb]=12053 [finance]=13053)

orgDomain() { echo "$1.$DOMAIN_SUFFIX"; }
ordDomain() { echo "ord-$1.$DOMAIN_SUFFIX"; }
peerHost() { echo "peer0.$(orgDomain "$1")"; }
ordHost() { echo "orderer.$(ordDomain "$1")"; }
orgCaFile() { local d; d=$(orgDomain "$1"); echo "$ORG_DIR/peerOrganizations/$d/ca/ca.$d-cert.pem"; }
orgTlsCaFile() { local d; d=$(orgDomain "$1"); echo "$ORG_DIR/peerOrganizations/$d/tlsca/tlsca.$d-cert.pem"; }

userMSP() {
  local d
  d=$(orgDomain "$1")
  echo "$ORG_DIR/peerOrganizations/$d/users/$2@$d/msp"
}

# BPPA orderer TLS CA, used as --cafile for `peer ... -o localhost:7050 --tls`
export ORDERER_CA="$ORG_DIR/ordererOrganizations/ord-bppa.$DOMAIN_SUFFIX/tlsca/tlsca.ord-bppa.$DOMAIN_SUFFIX-cert.pem"

setPeerEnv() {
  local org="${1:?usage: setPeerEnv <org> [user]}" user="${2:-}" via="$1" d
  [ -n "${ORG_MSP[$org]:-}" ] || { echo "setPeerEnv: unknown org '$org'" >&2; return 1; }
  [ -n "${PEER_PORT[$org]:-}" ] || via=bppa # client-only orgs go through the BPPA peer
  d=$(orgDomain "$org")
  export FABRIC_CFG_PATH="$FABRIC_SAMPLES/config"
  export FABRIC_LOGGING_SPEC="${FABRIC_LOGGING_SPEC:-error}" # the CLI logs every gRPC event at INFO otherwise
  export CORE_PEER_LOCALMSPID="${ORG_MSP[$org]}"
  export CORE_PEER_ADDRESS="localhost:${PEER_PORT[$via]}"
  export CORE_PEER_TLS_ENABLED=true
  local via_domain via_host
  via_domain=$(orgDomain "$via")
  via_host=$(peerHost "$via")
  export CORE_PEER_TLS_ROOTCERT_FILE="$ORG_DIR/peerOrganizations/$via_domain/peers/$via_host/tls/ca.crt"
  if [ -n "$user" ]; then
    export CORE_PEER_MSPCONFIGPATH
    CORE_PEER_MSPCONFIGPATH="$(userMSP "$org" "$user")"
  else
    export CORE_PEER_MSPCONFIGPATH="$ORG_DIR/peerOrganizations/$d/users/Admin@$d/msp"
  fi
}

# osnadmin flags for one orderer organisation: mutual TLS, Admin user's TLS client certificate
_osnFlags() {
  local k="$1" d
  d=$(ordDomain "$k")
  echo "-o localhost:${ORDERER_ADMIN_PORT[$k]}" \
    "--ca-file $ORG_DIR/ordererOrganizations/$d/tlsca/tlsca.$d-cert.pem" \
    "--client-cert $ORG_DIR/ordererOrganizations/$d/users/Admin@$d/tls/client.crt" \
    "--client-key $ORG_DIR/ordererOrganizations/$d/users/Admin@$d/tls/client.key"
}

# osnadmin exits 0 on HTTP errors and prints "Status: <code>" followed by the JSON body, so success is
# decided from the status line, never from the exit code.
# Return codes: 0 ok, 1 HTTP/semantic failure (body on stderr, do not retry), 2 transport failure (retry).
osnList() {
  local flags out body
  flags=$(_osnFlags "${1:?usage: osnList <orderer-org>}")
  # shellcheck disable=SC2086 # flags are space-separated paths without spaces
  out=$(osnadmin channel list --channelID "$CHANNEL" $flags 2>&1) || { echo "$out" >&2; return 2; }
  if ! printf '%s\n' "$out" | grep -q '^Status: 200'; then
    echo "$out" >&2
    # Status: 5xx (orderer still starting) and Status: 404 (channel not visible yet right after a join) are retryable
    printf '%s\n' "$out" | grep -qE '^Status: (5[0-9][0-9]|404)' && return 2
    return 1
  fi
  body=$(printf '%s\n' "$out" | sed -n '/^{/,$p')
  printf '%s\n' "$body" | jq -e .consensusRelation >/dev/null 2>&1 || { echo "$out" >&2; return 1; }
  printf '%s\n' "$body"
}

# 201 = joined, 405 = channel already exists on this orderer (both fine)
osnJoin() {
  local flags out
  flags=$(_osnFlags "${1:?usage: osnJoin <orderer-org>}")
  # shellcheck disable=SC2086
  out=$(osnadmin channel join --channelID "$CHANNEL" --config-block "$ARTIFACTS_DIR/$CHANNEL.block" $flags 2>&1) ||
    { echo "$out" >&2; return 2; }
  if printf '%s\n' "$out" | grep -q '^Status: 201' || printf '%s\n' "$out" | grep -q '^Status: 405'; then
    return 0
  fi
  echo "$out" >&2
  printf '%s\n' "$out" | grep -qE '^Status: 5[0-9][0-9]' && return 2
  return 1
}
