#!/usr/bin/env bash
# CD deploy routine (dotclaude template). Runs ON the deploy server, sent over SSH by .github/workflows/deploy.yml:
#   ssh host 'bash -s -- deploy <app> <env> <image|previous> <host_port> <app_port> <health_path> <health_timeout_s>' < .cd/remote.sh
#   ... rollback <app> <env> <host_port> <app_port> <health_path> <health_timeout_s>    (= deploy previous)
#   ... status   <app> <env>
# Needs only Docker and curl on the server. State per app+environment in ~/.dotclaude-deploy/<app>-<env>/:
#   current, previous   image references (registry/name@sha256:digest) of the running and the one before it
#   env                 runtime environment file (mode 600), written by deploy.yml from RUNTIME_SECRETS
# One container per app+environment, named <app>-<env>, listening on 127.0.0.1:<host_port> (put your reverse proxy
# in front of it). A failed health check puts the old container back, so a bad version never stays live.
set -euo pipefail

die() { echo "remote.sh: $*" >&2; exit 2; }
cmd=${1:-}; app=${2:-}; envname=${3:-}
[[ $app =~ ^[a-z0-9][a-z0-9_.-]{0,62}$ ]] || die "invalid app name"
[[ $envname =~ ^[a-z0-9][a-z0-9_-]{0,30}$ ]] || die "invalid environment name"
state="$HOME/.dotclaude-deploy/$app-$envname"
name="$app-$envname"
mkdir -p "$state"; chmod 700 "$state"

case "$cmd" in
  status)
    echo "current:  $(cat "$state/current" 2>/dev/null || echo none)"
    echo "previous: $(cat "$state/previous" 2>/dev/null || echo none)"
    docker ps -a --filter "name=^/$name\$" --format 'container: {{.Names}} {{.Status}}'
    exit 0 ;;
  rollback)
    set -- deploy "$app" "$envname" previous "${@:4}" ;;
  deploy) ;;
  *) die "usage: remote.sh deploy|rollback|status <app> <env> ..." ;;
esac

image=${4:-}; host_port=${5:-}; app_port=${6:-}; health_path=${7:-/healthz}; timeout_s=${8:-60}
if [ "$image" = previous ]; then
  image=$(cat "$state/previous" 2>/dev/null) || die "no previous version recorded for $name"
fi
[[ $image =~ ^[a-z0-9.-]+(:[0-9]+)?/[a-z0-9._/-]+(:[A-Za-z0-9._-]+)?@sha256:[0-9a-f]{64}$ ]] \
  || die "image must be pinned by digest (name@sha256:...), got: $image"
[[ $host_port =~ ^[0-9]{2,5}$ && $app_port =~ ^[0-9]{2,5}$ ]] || die "invalid ports"
[[ $health_path =~ ^/[A-Za-z0-9._~/-]*$ ]] || die "invalid health path"
[[ $timeout_s =~ ^[0-9]{1,4}$ ]] || die "invalid health timeout"

old=$(cat "$state/current" 2>/dev/null || true)
echo "Deploying $image to $name (was: ${old:-nothing})"
docker pull -q "$image" >/dev/null

env_args=()
if [ -f "$state/env" ]; then env_args=(--env-file "$state/env"); fi
run_new() {
  docker run -d --name "$name" --restart unless-stopped \
    --label dotclaude.app="$app" --label dotclaude.env="$envname" \
    -p "127.0.0.1:$host_port:$app_port" -e PORT="$app_port" "${env_args[@]}" "$1" >/dev/null
}
healthy() {
  local url="http://127.0.0.1:$host_port$health_path" end=$((SECONDS + timeout_s))
  while [ $SECONDS -lt $end ]; do
    if [ "$(docker inspect -f '{{.State.Running}}' "$name" 2>/dev/null)" != true ]; then return 1; fi
    if curl -fsS -o /dev/null --max-time 5 "$url"; then return 0; fi
    sleep 2
  done
  return 1
}

# Keep the old container (stopped) until the new one is healthy.
if docker inspect "$name" >/dev/null 2>&1; then
  docker rm -f "$name-old" >/dev/null 2>&1 || true
  docker stop -t 20 "$name" >/dev/null
  docker rename "$name" "$name-old"
fi

if run_new "$image" && healthy; then
  docker rm -f "$name-old" >/dev/null 2>&1 || true
  if [ -n "$old" ] && [ "$old" != "$image" ]; then printf '%s\n' "$old" > "$state/previous"; fi
  printf '%s\n' "$image" > "$state/current"
  # Keep only the images of the current and previous version of this app.
  repo=${image%@*}; repo=${repo%:*}
  keep="$image $(cat "$state/previous" 2>/dev/null || true)"
  docker images --digests --format '{{.Repository}}@{{.Digest}} {{.ID}}' "$repo" | while read -r ref id; do
    case " $keep " in *" $ref "*) ;; *) docker rmi "$id" >/dev/null 2>&1 || true ;; esac
  done
  echo "HEALTHY: $name runs $image"
  exit 0
fi

echo "UNHEALTHY: $name failed the health check on $health_path within ${timeout_s}s. Last container log lines:" >&2
docker logs --tail 30 "$name" 2>&1 | sed 's/^/  | /' >&2 || true
docker rm -f "$name" >/dev/null 2>&1 || true
if docker inspect "$name-old" >/dev/null 2>&1; then
  docker rename "$name-old" "$name"
  docker start "$name" >/dev/null
  echo "ROLLED BACK: $name runs ${old:-the previous container} again" >&2
fi
exit 1
