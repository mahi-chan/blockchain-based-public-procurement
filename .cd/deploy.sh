#!/usr/bin/env bash
# Staging deploy on the home PC (self-hosted runner). Inputs (from deploy.yml): ENVIRONMENT VERSION IMAGE_REF_PORTAL
# IMAGE_REF_ORACLE IMAGE_REF_CHAINCODE_SHOWCASE GH_TOKEN ACTOR GITHUB_SERVER_URL GITHUB_REPOSITORY GITHUB_RUN_ID HEALTH_TIMEOUT_S.
# Settings file (parsed, never sourced): ${PCBD_SHOWCASE_ENV:-~/.procurechain-showcase/showcase.env}.
# Never migrates or wipes ledger state. Test-only override: PCBD_DEPLOY_ALLOW_REGISTRY=host:port also accepts refs from that
# registry (local registry check); HEALTH_INTERVAL_S sets the poll interval.
set -euo pipefail

[ "${ENVIRONMENT:-}" != production ] || { echo "production host not provisioned; see docs/DEPLOYMENT.md" >&2; exit 1; }
: "${VERSION:?}" "${IMAGE_REF_PORTAL:?}" "${IMAGE_REF_ORACLE:?}" "${IMAGE_REF_CHAINCODE_SHOWCASE:?}" "${GH_TOKEN:?}"
ENVIRONMENT=${ENVIRONMENT:-staging}
HEALTH_TIMEOUT_S=${HEALTH_TIMEOUT_S:-120}
HEALTH_INTERVAL_S=${HEALTH_INTERVAL_S:-2}
HERE=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
APP=http://127.0.0.1:8090

ref_re='^ghcr\.io/[a-z0-9._/-]+@sha256:[0-9a-f]{64}$'
if [ -n "${PCBD_DEPLOY_ALLOW_REGISTRY:-}" ]; then ref_re="^(ghcr\\.io|${PCBD_DEPLOY_ALLOW_REGISTRY//./\\.})/[a-z0-9._/-]+@sha256:[0-9a-f]{64}\$"; fi
for r in "$IMAGE_REF_PORTAL" "$IMAGE_REF_ORACLE" "$IMAGE_REF_CHAINCODE_SHOWCASE"; do
  [[ "$r" =~ $ref_re ]] || { echo "refusing image ref (must be <registry>/<path>@sha256:<digest>): $r" >&2; exit 1; }
done

SETTINGS=${PCBD_SHOWCASE_ENV:-$HOME/.procurechain-showcase/showcase.env}
[ -r "$SETTINGS" ] || { echo "showcase settings not found: $SETTINGS (run showcase.sh start once)" >&2; exit 1; }
setting() { { grep -E "^$1=" "$SETTINGS" || true; } | tail -1 | sed -E "s/^$1=//; s/^[\"']//; s/[\"']\$//"; }
NETWORK_DIR=$(setting NETWORK_DIR) STATE_DIR=$(setting STATE_DIR) COMPOSE_FILE=$(setting COMPOSE_FILE)
SHOWCASE_UID=$(setting SHOWCASE_UID) SHOWCASE_GID=$(setting SHOWCASE_GID)
for v in NETWORK_DIR STATE_DIR COMPOSE_FILE SHOWCASE_UID SHOWCASE_GID; do [ -n "${!v}" ] || { echo "$v missing in $SETTINGS" >&2; exit 1; }; done
export NETWORK_DIR STATE_DIR SHOWCASE_UID SHOWCASE_GID

mkdir -p "$STATE_DIR/deploy" && chmod 700 "$STATE_DIR/deploy" # mounted read-only into the portal by the compose file
docker login ghcr.io -u "${ACTOR:-github-actions}" --password-stdin <<<"$GH_TOKEN" >/dev/null
TMPS=()
trap 'docker logout ghcr.io >/dev/null 2>&1 || true; rm -f ${TMPS[@]+"${TMPS[@]}"}' EXIT
for r in "$IMAGE_REF_PORTAL" "$IMAGE_REF_ORACLE" "$IMAGE_REF_CHAINCODE_SHOWCASE"; do docker pull "$r" >/dev/null; done

HIST="$STATE_DIR/deploy/history.json"
# The history dir is readable by the portal container (mounted read-only, but it is still input): never trust it blindly.
# Rollback baseline = newest entry that did not fail; refs that do not pass ref_re are ignored.
hist='[]'
if [ -s "$HIST" ] && jq -e 'type=="array"' "$HIST" >/dev/null 2>&1; then hist=$(cat "$HIST"); fi
prev=$(jq -c 'map(select(.Result != "failed")) | .[0] // {}' <<<"$hist")
last_failed=$(jq -r '.[0].Result // "" | select(. == "failed")' <<<"$hist")
pref() { local r; r=$(jq -r --arg k "$1" '.Images[$k] // "" | strings' <<<"$prev" 2>/dev/null) || r=""; if [[ "$r" =~ $ref_re ]]; then printf '%s' "$r"; elif [ -n "$r" ]; then echo "ignoring invalid $1 ref in history" >&2; fi; }
prev_portal=$(pref portal) prev_oracle=$(pref oracle) prev_cc=$(pref chaincode)
[ -n "$prev_portal" ] && [ -n "$prev_oracle" ] || { prev_portal="" prev_oracle=""; }
cc_changed=0 app_changed=0
[ "$IMAGE_REF_CHAINCODE_SHOWCASE" = "$prev_cc" ] || cc_changed=1
{ [ "$IMAGE_REF_PORTAL" = "$prev_portal" ] && [ "$IMAGE_REF_ORACLE" = "$prev_oracle" ]; } || app_changed=1
[ -z "$last_failed" ] || { cc_changed=1 app_changed=1; } # the last run failed half-way: redo everything (idempotent)
ccinfo=$(jq -c '.Chaincode // {}' <<<"$prev")

compose_up() { PORTAL_IMAGE=$1 ORACLE_IMAGE=$2 PCBD_VERSION=$VERSION docker compose -f "$COMPOSE_FILE" up -d >/dev/null; }
cc_deploy() { # prints deploy-cc.sh output and sets ccinfo from it
  local out label seq
  out=$(mktemp) && TMPS+=("$out")
  CC_IMAGE_REF=$1 "$NETWORK_DIR/scripts/deploy-cc.sh" showcase 2>&1 | tee "$out" || return 1
  label=$(sed -nE 's/.*chaincode label: ([^ ]+).*/\1/p' "$out" | tail -1)
  seq=$(sed -nE 's/.*(deploying sequence|already committed at sequence) ([0-9]+).*/\2/p' "$out" | tail -1)
  ccinfo=$(jq -nc --arg l "$label" --argjson s "${seq:-0}" '{Name:($l|split("_")[0]), Version:($l|split("_")[1]), Label:$l, Sequence:$s}')
}

# health: sets HEALTH to ok | ledger (portal up, ledger unavailable) | down (no usable answer)
check_health() {
  local end=$((SECONDS + HEALTH_TIMEOUT_S)) tmp code
  tmp=$(mktemp) && TMPS+=("$tmp")
  while :; do
    code=$(curl -sS --max-time 5 -o "$tmp" -w '%{http_code}' "$APP/healthz" 2>/dev/null) || code=000
    HEALTH=down
    if [ "$code" = 200 ] && [ "$(jq -c . "$tmp" 2>/dev/null)" = '{"status":"ok","ledger":"ok"}' ]; then HEALTH=ok; break; fi
    if [ "$code" = 503 ] && [ "$(jq -r .ledger "$tmp" 2>/dev/null)" = unavailable ]; then HEALTH=ledger; fi
    [ "$SECONDS" -lt "$end" ] || break
    sleep "$HEALTH_INTERVAL_S"
  done
  [ "$HEALTH" = ok ]
}
smoke() { APP_URL=$APP VERSION=$VERSION bash "$HERE/smoke.sh"; }

result=deployed rb_failed=0 rolled=() running_portal=$IMAGE_REF_PORTAL running_oracle=$IMAGE_REF_ORACLE running_cc=$IMAGE_REF_CHAINCODE_SHOWCASE
fail=""
if [ "$cc_changed" = 1 ]; then cc_deploy "$IMAGE_REF_CHAINCODE_SHOWCASE" || fail=chaincode; fi
if [ -z "$fail" ]; then compose_up "$IMAGE_REF_PORTAL" "$IMAGE_REF_ORACLE" || fail=app; fi
if [ -z "$fail" ]; then
  if check_health; then smoke || fail=smoke; else fail=$HEALTH; fi
fi

if [ -n "$fail" ]; then
  echo "DEPLOY FAILED ($fail)" >&2
  result=failed
  if [ -z "$prev_portal" ]; then
    echo "no previous deployment: nothing to roll back" >&2
  else
    # a chaincode-only change that fails any check is blamed on the chaincode
    if [ "$fail" = ledger ] || [ "$fail" = chaincode ] || [ "$app_changed" = 0 ]; then
      if [ "$cc_changed" = 1 ] && [ -n "$prev_cc" ]; then
        cc_deploy "$prev_cc" && { rolled+=(chaincode); running_cc=$prev_cc; result="rolled-back"; } || { echo "chaincode rollback FAILED" >&2; rb_failed=1; }
      fi
    fi
    if [ "$app_changed" = 1 ] && [ "$fail" != chaincode ]; then # on a chaincode failure the apps were never touched
      if compose_up "$prev_portal" "$prev_oracle"; then rolled+=(portal oracle); running_portal=$prev_portal running_oracle=$prev_oracle; result="rolled-back"; else echo "portal/oracle rollback FAILED" >&2; rb_failed=1; fi
    fi
    [ "$rb_failed" = 0 ] || result=failed # half-rolled-back: the next run redoes everything
    if [ "$result" = rolled-back ]; then
      if check_health; then echo "rolled back (${rolled[*]}): healthy again"; else echo "rolled back (${rolled[*]}): STILL UNHEALTHY, needs attention" >&2; fi
    fi
  fi
fi

[ -n "$prev_portal" ] || [ "$result" != failed ] || { running_portal="" running_oracle="" running_cc=""; ccinfo='{}'; } # next deploy starts from scratch
mkdir -p "$STATE_DIR/deploy"
chmod 700 "$STATE_DIR/deploy"
tmp=$(umask 077 && mktemp "$STATE_DIR/deploy/history.XXXXXX") && TMPS+=("$tmp")
old=$hist
base="${GITHUB_SERVER_URL:-https://github.com}/${GITHUB_REPOSITORY:-}"
jq -n --argjson old "$old" --argjson cc "$ccinfo" --arg sha "$VERSION" --arg env "$ENVIRONMENT" --arg res "$result" \
  --arg p "$running_portal" --arg o "$running_oracle" --arg c "$running_cc" --argjson at "$(date +%s)" \
  --arg run "$base/actions/runs/${GITHUB_RUN_ID:-}" --arg checks "$base/commit/$VERSION/checks" \
  --argjson rb "$(printf '%s\n' ${rolled[@]+"${rolled[@]}"} | jq -R . | jq -sc 'map(select(length>0))')" \
  '[{SHA:$sha, Environment:$env, Result:$res, Images:{portal:$p, oracle:$o, chaincode:$c}, Chaincode:$cc, DeployedAt:$at, CDRunURL:$run, ChecksURL:$checks, RolledBack:$rb}] + $old | .[:20]' >"$tmp"
mv "$tmp" "$HIST"
chmod 600 "$HIST"

if [ -n "$fail" ]; then exit 1; fi
echo "deployed $VERSION to $ENVIRONMENT"
