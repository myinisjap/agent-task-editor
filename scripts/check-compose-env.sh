#!/usr/bin/env bash
# Fails if the server reads an env var that a compose file's backend
# `environment:` doesn't pass through (so setting it in .env would silently do
# nothing in Docker). Needs no docker.
#
# Usage: scripts/check-compose-env.sh [compose-file...]
#   default: docker-compose.yml docker-compose.release.yml
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"

# Server-read vars that deliberately are NOT in compose, with the reason.
EXCEPTIONS=(
  # Image-internal path; the Go default is correct inside the image.
  PREVIEW_CAPTURE_SCRIPT
)

# Server-read vars the grep can't see.
EXTRA=(
  # Read via the storage.SkipPreMigrateSnapshotEnv constant.
  SKIP_PREMIGRATE_SNAPSHOT
  # Read by the Go runtime (time.Local).
  TZ
)

if [ "$#" -gt 0 ]; then FILES=("$@"); else FILES=("$ROOT/docker-compose.yml" "$ROOT/docker-compose.release.yml"); fi

# Only config + cmd/server: other packages read child-process/test vars.
mapfile -t SERVER_VARS < <(
  {
    find "$ROOT/backend/internal/config" "$ROOT/backend/cmd/server" -maxdepth 1 -name '*.go' ! -name '*_test.go' -print0 |
      xargs -0 grep -ohE '(Getenv|LookupEnv)\("[A-Z0-9_]+"\)' | sed -E 's/.*\("([A-Z0-9_]+)"\)/\1/'
    printf '%s\n' "${EXTRA[@]}"
  } | sort -u
)
[ "${#SERVER_VARS[@]}" -gt 20 ] || { echo "check-compose-env: found only ${#SERVER_VARS[@]} server vars; grep broken?" >&2; exit 1; }

in_list() { local n="$1"; shift; local x; for x in "$@"; do [ "$x" = "$n" ] && return 0; done; return 1; }

fail=0
for e in "${EXCEPTIONS[@]}"; do
  if ! in_list "$e" "${SERVER_VARS[@]}"; then
    echo "check-compose-env: exception $e is no longer read by the server; remove it from EXCEPTIONS" >&2
    fail=1
  fi
done

for f in "${FILES[@]}"; do
  mapfile -t PASSED < <(grep -oE '^[[:space:]]*-[[:space:]]+[A-Z0-9_]+=' "$f" | sed -E 's/^[[:space:]]*-[[:space:]]+//; s/=$//' | sort -u)
  for v in "${SERVER_VARS[@]}"; do
    in_list "$v" "${EXCEPTIONS[@]}" && continue
    if ! in_list "$v" "${PASSED[@]}"; then
      echo "$f: missing $v (add it to the backend environment, or to EXCEPTIONS in scripts/check-compose-env.sh with a reason)" >&2
      fail=1
    fi
  done
done
[ "$fail" -eq 0 ] && echo "check-compose-env: ok (${#SERVER_VARS[@]} server vars, ${#FILES[@]} files)"
exit "$fail"
