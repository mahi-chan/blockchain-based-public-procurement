#!/usr/bin/env bash
# ProcureChain-BD showcase kit: the whole network + portal on this PC, reachable through a cloudflared quick tunnel.
#   showcase.sh start | stop | status | link | reset [--yes] | reset-passwords | selftest
# State: ${PCBD_SHOWCASE_HOME:-~/.procurechain-showcase} (0700); custodial state in its state/ (0700, files 0600).
# CD (.cd/deploy.sh) reads showcase.env from here and runs the same deploy/showcase-compose.yaml; this script reuses
# that compose file and history.json, it does not duplicate the deploy logic. Nothing here downloads anything:
# cloudflared must be installed by the owner (https://developers.cloudflare.com/cloudflare-one/connections/connect-networks/downloads/).
# Test hooks: PCBD_NETWORK_DIR (network checkout), CLOUDFLARED (binary name), TUNNEL_WAIT_S, PCBD_BIN (pcbd CLI).
# Markers in the home dir: network.built (channel+enroll+chaincode done), .registered (parties registered).
set -euo pipefail

ROOT=$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)
HOME_DIR=${PCBD_SHOWCASE_HOME:-$HOME/.procurechain-showcase}
STATE="$HOME_DIR/state"
NET=${PCBD_NETWORK_DIR:-$ROOT/network}
COMPOSE="$ROOT/deploy/showcase-compose.yaml"
CLOUDFLARED=${CLOUDFLARED:-cloudflared}
APP=http://127.0.0.1:8090
TUNNEL_WAIT_S=${TUNNEL_WAIT_S:-30}
USAGE="usage: showcase.sh start|stop|status|link|reset [--yes]|reset-passwords|selftest"

die() { echo "ERROR: $*" >&2; exit 1; }

# tunnel_url: first quick-tunnel URL in the cloudflared output on stdin (its own API host is not a tunnel).
tunnel_url() { { grep -Eo 'https://[a-z0-9-]+\.trycloudflare\.com' || true; } | { grep -v '^https://api\.' || true; } | head -1; }

cloudflared_missing() {
  command -v "$CLOUDFLARED" >/dev/null 2>&1 && return 1
  cat >&2 <<MSG
cloudflared is not installed, so the showcase link cannot be created.
Install it yourself (this script never downloads it; verify the published checksum):
  https://developers.cloudflare.com/cloudflare-one/connections/connect-networks/downloads/
Then run 'showcase.sh start' again. For local use only, see docs/DEMO_GUIDE.md (plan B).
MSG
}

ensure_home() {
  mkdir -p "$HOME_DIR" "$STATE"
  chmod 700 "$HOME_DIR" "$STATE"
}

write_env() {
  local tmp
  tmp=$(umask 077 && mktemp "$HOME_DIR/showcase.env.XXXXXX")
  printf 'NETWORK_DIR=%s\nSTATE_DIR=%s\nCOMPOSE_FILE=%s\nSHOWCASE_UID=%s\nSHOWCASE_GID=%s\n' \
    "$NET" "$STATE" "$COMPOSE" "$(id -u)" "$(id -g)" >"$tmp"
  mv "$tmp" "$HOME_DIR/showcase.env"
  chmod 600 "$HOME_DIR/showcase.env"
}

net_containers() { docker ps -aq --filter name=pcbd.bd --filter name=procurechain-ccaas --filter name=couchdb.bppa; }

# compose <args>: the showcase compose project with the images CD last deployed (or the local builds).
compose() {
  local hist="$STATE/deploy/history.json" p="" o=""
  if [ -s "$hist" ]; then p=$(jq -r '.[0].Images.portal // ""' "$hist"); o=$(jq -r '.[0].Images.oracle // ""' "$hist"); fi
  PORTAL_IMAGE=${p:-procurechain-portal:local} ORACLE_IMAGE=${o:-procurechain-oracle:local} NETWORK_DIR=$NET STATE_DIR=$STATE \
    SHOWCASE_UID=$(id -u) SHOWCASE_GID=$(id -g) docker compose -f "$COMPOSE" "$@"
}

oracle_client_cert() { # throw-away client CA; its key is deleted at once (as scripts/demo.sh does)
  local d="$STATE/oracle-client"
  [ -f "$d/portal.key" ] && return 0
  mkdir -p "$d" "$STATE/oracle"
  (
    umask 077
    cd "$d"
    openssl req -x509 -newkey ec -pkeyopt ec_paramgen_curve:prime256v1 -nodes -keyout ca.key -out ca.crt -days 3650 \
      -subj "/CN=pcbd-showcase-client-ca" -addext "basicConstraints=critical,CA:TRUE" -addext "keyUsage=critical,keyCertSign" 2>/dev/null
    openssl req -newkey ec -pkeyopt ec_paramgen_curve:prime256v1 -nodes -keyout portal.key -out portal.csr -subj "/CN=pcbd-portal" 2>/dev/null
    printf 'basicConstraints=CA:FALSE\nkeyUsage=digitalSignature\nextendedKeyUsage=clientAuth\n' >ext.cnf
    openssl x509 -req -in portal.csr -CA ca.crt -CAkey ca.key -CAcreateserial -out portal.crt -days 3650 -extfile ext.cnf 2>/dev/null
    rm -f ca.key portal.csr ext.cnf ca.srl
  )
  chmod 700 "$d" "$STATE/oracle"
}

bring_up_network() {
  local ids
  ids=$(net_containers)
  if [ -f "$HOME_DIR/network.built" ] && [ -n "$ids" ]; then
    # shellcheck disable=SC2086
    docker start $ids >/dev/null
    return
  fi
  # never completed here (or removed outside this script): rebuild from scratch, and register the parties again
  rm -f "$HOME_DIR/network.built" "$HOME_DIR/.registered"
  "$NET/network.sh" down
  "$NET/network.sh" up
  "$NET/network.sh" channel
  "$NET/network.sh" enroll
  "$NET/network.sh" deploy showcase
  touch "$HOME_DIR/network.built"
}

# register_party <args for pcbd invoke>: "already registered" counts as done, so a failed start can be resumed.
register_party() {
  local out
  if out=$("$PCBD_BIN" --as bppa/registrar1 invoke "$@" 2>&1); then return 0; fi
  case "$out" in *"already registered"*) return 0 ;; esac
  printf '%s\n' "$out" >&2
  return 1
}

register_parties() { # once per ledger: the PE allow-list entry and the five bidders (as scripts/demo.sh)
  [ -f "$HOME_DIR/.registered" ] && return 0
  (cd "$ROOT/app" && go build -o bin/pcbd ./cmd/pcbd)
  PCBD_BIN=${PCBD_BIN:-$ROOT/app/bin/pcbd}
  local n id cert fp
  export PCBD_NETWORK="$NET" PCBD_SECRETS="$HOME_DIR/cli-secrets"
  register_party RegisterProcuringEntity LGEDMSP
  for n in 1 2 3 4 5; do
    id="B00$n"
    cert=""
    for cert in "$NET/organizations/peerOrganizations/bppa.pcbd.bd/users/bidder$n@bppa.pcbd.bd/msp/signcerts/"*.pem; do break; done
    [ -f "$cert" ] || die "no certificate for bppa/bidder$n (did 'network.sh enroll' run?)"
    fp=$(openssl x509 -in "$cert" -outform DER | sha256sum | cut -c1-64)
    register_party RegisterBidder "$id" "$(printf 'REG-%s' "$id" | sha256sum | cut -c1-64)" "$fp"
  done
  touch "$HOME_DIR/.registered"
}

wait_health() {
  local _
  for _ in $(seq 1 60); do
    curl -fsS --max-time 5 "$APP/healthz" >/dev/null 2>&1 && return 0
    sleep 2
  done
  die "the portal did not become healthy within 120 s (docker compose -f $COMPOSE logs portal)"
}

# tunnel_running: the pid file names a live cloudflared (not a stale pid that the OS gave to another process).
tunnel_running() {
  local pid comm
  [ -s "$STATE/tunnel.pid" ] || return 1
  pid=$(cat "$STATE/tunnel.pid")
  comm=$(cat "/proc/$pid/comm" 2>/dev/null) || return 1
  [ "$comm" = "$(basename "$CLOUDFLARED")" ]
}

cmd_link() {
  ensure_home
  cloudflared_missing && return 1
  if ! tunnel_running; then
    : >"$STATE/tunnel.log"
    chmod 600 "$STATE/tunnel.log"
    nohup "$CLOUDFLARED" tunnel --no-autoupdate --url "$APP" >>"$STATE/tunnel.log" 2>&1 &
    echo $! >"$STATE/tunnel.pid"
    chmod 600 "$STATE/tunnel.pid"
  fi
  local url="" i
  for ((i = 0; i < TUNNEL_WAIT_S * 2; i++)); do
    url=$(tunnel_url <"$STATE/tunnel.log" || true)
    [ -z "$url" ] || break
    sleep 0.5
  done
  [ -n "$url" ] || die "no tunnel URL after ${TUNNEL_WAIT_S} s (see $STATE/tunnel.log)"
  echo "$url"
  echo "(the quick-tunnel URL changes every time the tunnel starts; run 'showcase.sh link' for the current one)" >&2
}

cmd_start() {
  cloudflared_missing && return 1
  local t
  for t in docker jq openssl curl peer go sha256sum; do command -v "$t" >/dev/null 2>&1 || die "'$t' not found in PATH (see docs/IMPLEMENTATION_PLAN.md, Phase 0)"; done
  ensure_home
  write_env
  docker info >/dev/null 2>&1 || die "cannot talk to the Docker daemon"
  bring_up_network
  register_parties
  oracle_client_cert
  if [ ! -f "$STATE/accounts.json" ]; then
    (cd "$ROOT/app" && go run ./cmd/pcbd-api accounts init --state "$STATE")
  fi
  if [ ! -s "$STATE/deploy/history.json" ]; then # before the first CD deploy: local images (deploy.sh handles a missing history)
    docker image inspect procurechain-portal:local >/dev/null 2>&1 || docker build -q -t procurechain-portal:local -f "$ROOT/app/portal.Dockerfile" "$ROOT/app" >/dev/null
    docker image inspect procurechain-oracle:local >/dev/null 2>&1 || docker build -q -t procurechain-oracle:local -f "$ROOT/app/oracle.Dockerfile" "$ROOT/app" >/dev/null
  fi
  compose up -d
  wait_health
  echo "portal: $APP (local)"
  cmd_link
}

cmd_status() {
  local names o p
  names=$(docker ps --format '{{.Names}}')
  o=$(grep -c '^orderer\.' <<<"$names" || true)
  p=$(grep -c '^peer0\.' <<<"$names" || true)
  echo "orderers up: $o of 7, peers up: $p of 6"
  for p in portal bank ibas; do
    if grep -q "pcbd-showcase-$p" <<<"$names"; then echo "$p: up"; else echo "$p: not running"; fi
  done
  echo "healthz: $(curl -sS --max-time 5 "$APP/healthz" 2>/dev/null || echo unreachable)"
  if tunnel_running; then echo "tunnel: $(tunnel_url <"$STATE/tunnel.log" || echo starting)"; else echo "tunnel: no tunnel"; fi
  echo "deployed: $(jq -r '.[0].SHA // "none"' "$STATE/deploy/history.json" 2>/dev/null || echo none)"
}

cmd_stop() {
  if tunnel_running; then kill "$(cat "$STATE/tunnel.pid")" 2>/dev/null || true; fi
  rm -f "$STATE/tunnel.pid"
  compose stop || echo "warning: compose stop failed; continuing" >&2
  local ids
  ids=$(net_containers)
  # shellcheck disable=SC2086
  [ -z "$ids" ] || docker stop $ids >/dev/null
  echo "stopped (ledger and state kept)"
}

cmd_reset() {
  local yes=0 answer=""
  case "$STATE" in /?*/state) ;; *) die "refusing to reset: unsafe state path $STATE" ;; esac
  [ "${1:-}" != --yes ] || yes=1
  if [ "$yes" != 1 ]; then
    echo "This DELETES the showcase ledger, every account, session, bid salt and share in $HOME_DIR."
    read -r -p "Type RESET to continue: " answer || true
    [ "$answer" = RESET ] || die "not confirmed; nothing was changed"
  fi
  cmd_stop
  "$NET/network.sh" down
  rm -rf "$STATE" "$HOME_DIR/cli-secrets" "$HOME_DIR/account-sheet.txt" "$HOME_DIR/.registered" "$HOME_DIR/network.built"
  echo "reset done; run 'showcase.sh start' again"
}

cmd_reset_passwords() {
  [ -f "$STATE/accounts.json" ] || die "no accounts yet; run 'showcase.sh start' first"
  (cd "$ROOT/app" && go run ./cmd/pcbd-api accounts reset-passwords --state "$STATE")
}

cmd_selftest() {
  [ "$(printf '%s\n' 'INF |  https://quiet-fox-1234.trycloudflare.com  |' | tunnel_url)" = https://quiet-fox-1234.trycloudflare.com ] || die "tunnel_url: sample 1"
  [ "$(printf '%s\n' 'x Post "https://api.trycloudflare.com/tunnel"' 'y https://a-b-c.trycloudflare.com' | tunnel_url)" = https://a-b-c.trycloudflare.com ] || die "tunnel_url: sample 2"
  echo "selftest: ok"
}

case "${1:-}" in
  start) cmd_start ;;
  stop) cmd_stop ;;
  status) cmd_status ;;
  link) cmd_link ;;
  reset) cmd_reset "${2:-}" ;;
  reset-passwords) cmd_reset_passwords ;;
  selftest) cmd_selftest ;;
  *) echo "$USAGE" >&2; exit 2 ;;
esac
