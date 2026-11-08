#!/usr/bin/env bash
# Copy container and script logs into .ci/artifacts/. Used by integration-teardown.sh and by the e2e test
# (which takes the network down itself, so it collects first when it fails). Never fails. Run from anywhere.
set -uo pipefail

ROOT=$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)
cd "$ROOT" || exit 1
OUT="$ROOT/.ci/artifacts"
mkdir -p "$OUT"

if docker info >/dev/null 2>&1; then
  docker ps -a --format 'table {{.Names}}\t{{.Status}}' >"$OUT/docker-ps.txt" 2>&1
  docker stats --no-stream --format 'table {{.Name}}\t{{.MemUsage}}' >"$OUT/docker-stats.txt" 2>&1
  # the compose files interpolate credentials from network/.env.local when it exists
  envl=network/.env.local
  [ -f "$envl" ] || envl=network/env.local.example
  for f in network/compose/compose-*.yaml; do
    [ -e "$f" ] || continue
    docker compose --env-file network/versions.env --env-file "$envl" -f "$f" logs --no-color --timestamps \
      >"$OUT/$(basename "$f" .yaml).log" 2>&1
  done
  docker logs procurechain-ccaas >"$OUT/procurechain-ccaas.log" 2>&1
fi
for f in network/*.log; do
  [ -e "$f" ] && cp "$f" "$OUT/"
done

exit 0
