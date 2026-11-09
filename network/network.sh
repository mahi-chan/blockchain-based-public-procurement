#!/usr/bin/env bash
# Single entry point for the ProcureChain-BD Fabric network (Phases 1-2).
set -euo pipefail
SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
# shellcheck source=scripts/lib.sh
. "$SCRIPT_DIR/scripts/lib.sh"

usage() {
  cat >&2 <<EOF
Usage: ./network.sh <command>

  up        crypto material + genesis block, then start 8 Fabric CAs, 7 orderers, 6 peers, CouchDB, Kubo (IPFS)
  channel   join 7 orderers (osnadmin) and 6 peers to channel '$CHANNEL', verify discovery
  enroll    register and enroll the users of users.csv at the org CAs   [--bench N]
  deploy    build the CCaaS image, package, install, approve and commit the chaincode   [demo|showcase|real]
  smoke     peer-CLI smoke test: 19 checks incl. key-level endorsement enforcement
  reenroll  renew enrollment certificates at the org CA   [org/user]   (all users of users.csv when omitted)
  backup    archive crypto material, secrets and volumes   <dir>   (nodes must be stopped; PCBD_BACKUP_HOT=1 to override)
  down      remove containers, volumes, generated material and secrets (idempotent)

Prerequisites: Docker access for this user, Fabric ${FABRIC_VERSION} binaries (in \$FABRIC_SAMPLES/bin, default
~/fabric/fabric-samples/bin, or on PATH), Fabric CA ${CA_VERSION} client, jq, openssl.
EOF
}

cmd_up() {
  check_docker
  need_tools
  check_fabric_bins configtxgen
  ensure_env_local
  ensure_docker_network
  "$SCRIPT_DIR/scripts/crypto.sh" # CAs must start after crypto: they sign with the org-bootstrap CA keys
  info "starting Fabric CA servers"
  compose compose-ca.yaml up -d --wait --wait-timeout 180
  info "starting orderers, peers, CouchDB"
  compose compose-net.yaml up -d --wait --wait-timeout 300
  info "starting Kubo (IPFS API on 127.0.0.1:5001)"
  compose compose-ipfs.yaml up -d --wait --wait-timeout 120
  info "network is up. Next: ./network.sh channel && ./network.sh enroll"
}

cmd_channel() {
  check_docker
  "$SCRIPT_DIR/scripts/channel.sh"
}

cmd_enroll() {
  check_docker
  "$SCRIPT_DIR/scripts/enroll.sh" "$@"
}

cmd_deploy() {
  check_docker
  "$SCRIPT_DIR/scripts/deploy-cc.sh" "$@"
}

cmd_smoke() {
  check_docker
  "$SCRIPT_DIR/scripts/smoke.sh" "$@"
}

cmd_reenroll() {
  check_docker
  "$SCRIPT_DIR/scripts/reenroll.sh" "$@"
}

cmd_backup() {
  check_docker
  "$SCRIPT_DIR/scripts/backup.sh" "$@"
}

cmd_down() {
  local f
  if (check_docker); then
    for f in "$NETWORK_DIR"/compose/compose-*.yaml; do
      [ -e "$f" ] || continue
      info "docker compose down: $(basename "$f")"
      # CC_IMAGE has no default in compose-cc.yaml; any value will do for `down`
      CC_IMAGE=unused compose "$(basename "$f")" down -v --remove-orphans
    done
    # chaincode runtime leftovers (Phase 3): the per-org CCaaS containers (compose-cc.yaml down covers them; this
    # also removes containers of an older single-container deploy) and peer-built dev images
    docker rm -f procurechain-ccaas >/dev/null 2>&1 || true
    docker images -q 'dev-peer*' | sort -u | xargs -r docker rmi -f >/dev/null 2>&1 || true
    if docker network inspect pcbd >/dev/null 2>&1; then
      docker network rm pcbd >/dev/null 2>&1 || warn "docker network pcbd still has attached containers; remove them and re-run down"
    fi
  else
    # keep organizations/ and .env.local: existing volumes (CA databases, ledgers, CouchDB credentials) only
    # match that material, so deleting it now would leave an unusable half-cleaned network
    warn "Docker unreachable (see error above): containers and volumes NOT removed, generated material and secrets KEPT. Fix Docker access and re-run './network.sh down'."
    return 0
  fi
  info "removing generated material"
  rm -rf "$ORG_DIR" "$EXCHANGE_DIR" "$ARTIFACTS_DIR" "$ENV_LOCAL"
  info "down complete"
}

case "${1:-}" in
  up) shift; cmd_up "$@" ;;
  channel) shift; cmd_channel "$@" ;;
  enroll) shift; cmd_enroll "$@" ;;
  deploy) shift; cmd_deploy "$@" ;;
  smoke) shift; cmd_smoke "$@" ;;
  reenroll) shift; cmd_reenroll "$@" ;;
  backup) shift; cmd_backup "$@" ;;
  down) shift; cmd_down "$@" ;;
  -h | --help | help) usage ;;
  *) usage; exit 1 ;;
esac
