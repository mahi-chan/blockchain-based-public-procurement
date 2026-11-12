#!/usr/bin/env bash
# Smoke test of a running portal. Needs APP_URL; VERSION is optional (checked on /system when set).
set -euo pipefail
: "${APP_URL:?APP_URL is required}"
get() { curl -fsS --max-time 10 --retry 5 --retry-all-errors "$APP_URL$1"; }
body=$(get /login)
[[ "$body" == *"Sign in"* ]] || { echo "smoke: /login lacks 'Sign in'" >&2; exit 1; }
body=$(get /api/tenders)
[[ "$body" == "["* ]] || { echo "smoke: /api/tenders is not a JSON array" >&2; exit 1; }
if [ -n "${VERSION:-}" ]; then
  body=$(get /system)
  [[ "$body" == *"$VERSION"* ]] || { echo "smoke: /system does not show version $VERSION" >&2; exit 1; }
fi
echo "smoke: all checks passed"
