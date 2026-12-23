#!/usr/bin/env bash
# Self-test for check-compose-env.sh.
set -euo pipefail
ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
CHECK="$ROOT/scripts/check-compose-env.sh"
TMP="$(mktemp -d)"; trap 'rm -rf "$TMP"' EXIT

"$CHECK" >/dev/null || { echo "FAIL: real compose files should pass"; exit 1; }

for f in docker-compose.yml docker-compose.release.yml; do
  sed '/MAX_DAILY_COST_USD=/d' "$ROOT/$f" > "$TMP/removed.yml"
  if out="$("$CHECK" "$TMP/removed.yml" 2>&1)"; then echo "FAIL: removal from $f not detected"; exit 1; fi
  grep -q MAX_DAILY_COST_USD <<<"$out" || { echo "FAIL: $f output lacks var name"; exit 1; }

  sed -E 's/^( *)- (MAX_DAILY_COST_USD=)/\1# - \2/' "$ROOT/$f" > "$TMP/commented.yml"
  if "$CHECK" "$TMP/commented.yml" >/dev/null 2>&1; then echo "FAIL: commented-out line in $f counted as passed"; exit 1; fi
done
echo "test-check-compose-env: ok"
