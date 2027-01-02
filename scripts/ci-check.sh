#!/usr/bin/env bash
# Runs the same Backend/Frontend checks as .github/workflows/ci.yml.
# CI calls this script (one check per step), so local runs and CI can't drift.
#
# Usage: scripts/ci-check.sh [--fast] [all|backend|frontend|<check-name>...]
#
# --fast skips ONLY: -race, coverage, coverage floors, govulncheck.
# Drift checks, build, lint and tests always run.
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$ROOT"
export CGO_ENABLED="${CGO_ENABLED:-1}"

# Single source of truth for pinned tool versions (keep the golangci-lint
# version in sync with the golangci-lint-action step in ci.yml).
SQLC_VERSION=v1.31.1
GOVULNCHECK_VERSION=v1.6.0
GOLANGCI_LINT_VERSION=v2.14.0

# Coverage floors: fail if total statement coverage drops below these so it
# can't silently erode PR-by-PR. Set a couple points below measured coverage
# to leave room for run-to-run jitter. Bump upward as coverage improves; don't
# lower to make a failing PR pass.
BACKEND_COVERAGE_FLOOR=76.0
FRONTEND_COVERAGE_FLOOR=44.0

BACKEND_CHECKS=(scripts-test compose-env-drift changelog-fragments backend-deps backend-lint backend-build backend-sqlc-drift backend-test backend-coverage backend-coverage-floor backend-govulncheck)
FRONTEND_CHECKS=(frontend-deps frontend-typecheck frontend-build frontend-lint frontend-api-drift frontend-capability-drift frontend-test frontend-coverage-floor)
FAST_SKIPPED=(backend-coverage backend-coverage-floor backend-govulncheck frontend-coverage-floor)

usage() {
  cat <<USAGE
Usage: scripts/ci-check.sh [--fast] [all|backend|frontend|<check-name>...]

  all (default)  backend then frontend
  --fast         skip only -race, coverage, coverage floors, govulncheck

Checks:
  ${BACKEND_CHECKS[*]}
  ${FRONTEND_CHECKS[*]}
USAGE
}

FAST=0
SUMMARY_FILE="${GITHUB_STEP_SUMMARY:-/dev/null}"
RESULTS=()
CURRENT=""
CURRENT_START=0
OVERALL=FAIL

# Drift check via snapshot comparison rather than a literal
# `git diff --exit-code`: agents run this BEFORE committing, and a git diff
# would fail on legitimately regenerated-but-uncommitted files. On a clean CI
# checkout the two are equivalent. Also catches added/deleted generated files.
# usage: drift_check <generator command...> -- <path>
drift_check() {
  local gen=() path
  while [ "$1" != "--" ]; do gen+=("$1"); shift; done
  path="$2"
  local snap; snap="$(mktemp -d)"
  if [ -e "$path" ]; then cp -a "$path" "$snap/orig"; else mkdir "$snap/orig"; fi
  "${gen[@]}"
  if ! diff -r "$snap/orig" "$path" >"$snap/diff" 2>&1; then
    cat "$snap/diff"
    rm -rf "$snap"
    echo "::error::$path is out of date with its source; regenerated output left in the working tree, review and commit it"
    return 1
  fi
  rm -rf "$snap"
}

# Prefer an installed tool; otherwise run the pinned version via `go run`.
run_tool() { # <binary> <module-path@version> args...
  local bin="$1" mod="$2"; shift 2
  if command -v "$bin" >/dev/null 2>&1; then "$bin" "$@"; else go run "$mod" "$@"; fi
}

backend-deps() { (cd backend && go mod download); }

backend-lint() {
  (cd backend && run_tool golangci-lint "github.com/golangci/golangci-lint/v2/cmd/golangci-lint@$GOLANGCI_LINT_VERSION" run ./...)
}

backend-build() { (cd backend && go build ./...); }

# Fails if internal/storage/gen/ (sqlc-generated code) doesn't match
# internal/storage/queries/*.sql + migrations/*.up.sql. Pinned to the exact
# sqlc version that produced the committed output, so this only trips on real
# drift. Do NOT hand-edit gen/ files.
backend-sqlc-drift() {
  (cd backend && drift_check run_tool sqlc "github.com/sqlc-dev/sqlc/cmd/sqlc@$SQLC_VERSION" generate -- internal/storage/gen)
}

backend-test() {
  cd backend
  if [ "$FAST" = 1 ]; then
    go test -p 2 ./...
    return
  fi
  if ! command -v jq >/dev/null 2>&1; then
    go test -race -coverprofile=coverage.out -covermode=atomic ./...
    return
  fi
  local status
  set +e
  go test -json -race -coverprofile=coverage.out -covermode=atomic ./... > test.json
  status=$?
  set -e
  jq -r 'select(.Action=="output") | .Output' test.json | tr -d '\r' | sed -e 's/\n$//' || true
  if [ "$status" -ne 0 ]; then
    {
      echo "### Failed Go packages/tests"
      jq -r 'select(.Action=="fail") | "- \(.Package) \(.Test // "(package)")"' test.json | sort -u
    } | tee -a "$SUMMARY_FILE"
    echo "=== Output of failed tests/packages ==="
    jq -rs '
      (map(select(.Action=="fail") | [.Package, (.Test // "")]) | unique) as $f
      | .[] | select(.Action=="output")
      | select(. as $e | any($f[]; .[0]==$e.Package and (.[1]=="" or .[1]==$e.Test)))
      | .Output' test.json | tail -n 400
  fi
  return "$status"
}

# Server env vars vs. compose files: every var the server reads must be passed
# through both compose files (or be on the exception list in the script).
compose-env-drift() { "$ROOT/scripts/check-compose-env.sh"; }

# changelog.d/*.md fragments must be well-formed (no fragment is required).
changelog-fragments() { "$ROOT/scripts/changelog-fragments.sh" --check; }

# Script self-tests (stub-docker run.sh/dev.sh tests, compose-env, changelog fragments).
scripts-test() {
  "$ROOT/scripts/test-changelog-fragments.sh"
  "$ROOT/scripts/test-run-sh-migration.sh"
  "$ROOT/scripts/test-db-backup-restore.sh"
  "$ROOT/scripts/test-check-compose-env.sh"
}

# Filtered out of the coverage profile before computing the total:
#   - internal/storage/gen/ is sqlc-generated, never hand-written or unit-tested.
#   - cmd/server is main()'s wiring/graceful-shutdown glue, not unit-testable.
backend-coverage() {
  cd backend
  [ -f coverage.out ] || { echo "no coverage.out"; return 0; }
  grep -vE '/internal/storage/gen/|/cmd/server/' coverage.out > coverage.filtered.out
  go tool cover -func=coverage.filtered.out | tail -1 | tee -a "$SUMMARY_FILE"
}

backend-coverage-floor() {
  cd backend
  [ -f coverage.filtered.out ] || backend-coverage
  local pct floor="$BACKEND_COVERAGE_FLOOR"
  pct=$(go tool cover -func=coverage.filtered.out | tail -1 | grep -oE '[0-9]+\.[0-9]+')
  echo "backend total coverage (excluding internal/storage/gen/): ${pct}% (floor: ${floor}%)"
  awk -v pct="$pct" -v floor="$floor" 'BEGIN { exit !(pct+0 >= floor+0) }' \
    || { echo "::error::backend coverage ${pct}% is below the ${floor}% floor"; return 1; }
}

# Pinned so a new govulncheck release can't fail unrelated PRs; bump
# deliberately (dependabot does not track these).
backend-govulncheck() {
  (cd backend && run_tool govulncheck "golang.org/x/vuln/cmd/govulncheck@$GOVULNCHECK_VERSION" ./...)
}

frontend-deps() { (cd frontend && npm ci --prefer-offline); }
frontend-typecheck() { (cd frontend && npx tsc -b); }
frontend-build() { (cd frontend && npm run build); }
frontend-lint() { (cd frontend && npm run lint); }

# Fails if src/api/types.ts (generated from the root openapi.yaml) is stale.
frontend-api-drift() {
  (cd frontend && drift_check npm run gen:api -- src/api/types.ts)
}

# Fails if docs/agents.md's Capability Matrix (generated from
# frontend/src/lib/providerCapabilities.ts) is stale.
frontend-capability-drift() {
  (cd frontend && drift_check npm run gen:capability-docs -- ../docs/agents.md)
}

frontend-test() {
  cd frontend
  if [ "$FAST" = 1 ]; then npx vitest run; else npm run test:coverage; fi
}

# vitest's 'json-summary' reporter emits coverage/coverage-summary.json.
frontend-coverage-floor() {
  cd frontend
  FLOOR="$FRONTEND_COVERAGE_FLOOR" node -e '
    const s = require("./coverage/coverage-summary.json").total.statements.pct;
    const floor = Number(process.env.FLOOR);
    console.log(`frontend statement coverage: ${s}% (floor: ${floor.toFixed(1)}%)`);
    if (s < floor) {
      console.error(`::error::frontend coverage ${s}% is below the ${floor.toFixed(1)}% floor`);
      process.exit(1);
    }
  '
}

print_summary() {
  local rc=$?
  if [ -n "$CURRENT" ]; then
    RESULTS+=("FAIL|$CURRENT|$(( SECONDS - CURRENT_START ))s")
  fi
  [ "$rc" -eq 0 ] && [ -z "$CURRENT" ] && OVERALL=PASS
  if [ "${#RESULTS[@]}" -gt 0 ]; then
    echo
    echo "==== ci-check summary ($([ "$FAST" = 1 ] && echo fast || echo full)) ===="
    local r
    for r in "${RESULTS[@]}"; do
      IFS='|' read -r st name dur <<<"$r"
      printf '%-12s %-28s %s\n' "$st" "$name" "$dur"
    done
    echo "Overall: $OVERALL"
  fi
}

is_check() {
  local c
  for c in "${BACKEND_CHECKS[@]}" "${FRONTEND_CHECKS[@]}"; do [ "$c" = "$1" ] && return 0; done
  return 1
}

run_check() {
  local c="$1" s
  if [ "$FAST" = 1 ]; then
    for s in "${FAST_SKIPPED[@]}"; do
      if [ "$s" = "$c" ]; then RESULTS+=("SKIP(fast)|$c|-"); return 0; fi
    done
  fi
  echo "==> $c"
  CURRENT="$c"; CURRENT_START=$SECONDS
  # Subshell with `set -e` active so the first failing command aborts the check.
  ( set -e; "$c" )
  RESULTS+=("PASS|$c|$(( SECONDS - CURRENT_START ))s")
  CURRENT=""
}

main() {
  local targets=() arg
  for arg in "$@"; do
    case "$arg" in
      --fast) FAST=1 ;;
      -h|--help) usage; exit 0 ;;
      all) targets+=("${BACKEND_CHECKS[@]}" "${FRONTEND_CHECKS[@]}") ;;
      backend) targets+=("${BACKEND_CHECKS[@]}") ;;
      frontend) targets+=("${FRONTEND_CHECKS[@]}") ;;
      *) if is_check "$arg"; then targets+=("$arg"); else echo "unknown check: $arg" >&2; usage >&2; exit 2; fi ;;
    esac
  done
  [ "${#targets[@]}" -gt 0 ] || targets=("${BACKEND_CHECKS[@]}" "${FRONTEND_CHECKS[@]}")
  trap print_summary EXIT
  local t
  for t in "${targets[@]}"; do run_check "$t"; done
}

main "$@"
