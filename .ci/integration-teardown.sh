#!/usr/bin/env bash
# Always runs after the integration tests: collect logs into .ci/artifacts/, then take the network down.
# Never fails the job by itself. Run from the repo root.
set -uo pipefail

ROOT=$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)
cd "$ROOT" || exit 1
.ci/collect-logs.sh

network/network.sh down || echo "WARNING: network.sh down failed" >&2
exit 0
