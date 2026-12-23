#!/usr/bin/env bash
# Tests migrate_legacy_container_files in run.sh and dev.sh using a stub `docker`.
# No Docker needed. Usage: scripts/test-run-sh-migration.sh
set -euo pipefail

ROOT=$(cd "$(dirname "$0")/.." && pwd)
bash -n "$ROOT/run.sh"
bash -n "$ROOT/dev.sh"

WORK=$(mktemp -d)
trap 'rm -rf "$WORK"' EXIT
mkdir -p "$WORK/bin" "$WORK/shim" "$WORK/home"

# Stub docker: logs argv; behaviour driven by STUB_* env vars.
cat > "$WORK/bin/docker" <<'STUB'
#!/usr/bin/env bash
echo "$*" | head -n1 >> "$LOG"
if [ "$1" = cp ]; then
  src=${2#*:/app/}; dest=$3
  if [ "${STUB_CP_FAIL:-0}" = 1 ]; then echo "Error response from daemon: permission denied" >&2; exit 1; fi
  if [ -e "$STUB_SRC/$src" ]; then cp -a "$STUB_SRC/$src" "$dest"; exit 0; fi
  echo "Error response from daemon: Could not find the file /app/$src in container" >&2; exit 1
fi
[ "$1" = compose ] || exit 0
shift
while [ $# -gt 0 ]; do
  case "$1" in -f) shift 2 ;; *) break ;; esac
done
sub=$1
case "$sub" in
  ps) [ -z "${STUB_CID:-}" ] || echo "$STUB_CID" ;;
  run)
    echo "RUN" >> "$LOG"
    [ "${STUB_RUN_FAIL:-0}" = 0 ] || exit 1
    # last argument is the sh -c script
    script=${@: -1}
    UPLOAD_DIR="$VOL/uploads" SKILLS_DIR="$VOL/skills" PATH="$SHIM:$PATH" sh -c "$script"
    ;;
esac
exit 0
STUB
chmod +x "$WORK/bin/docker"
# shims so the in-container script can run unprivileged on the host
cat > "$WORK/shim/stat" <<'S'
#!/bin/sh
if [ "$3" = /data ]; then echo "$(id -u):$(id -g)"; else exec /usr/bin/stat "$@"; fi
S
printf '#!/bin/sh\nexit 0\n' > "$WORK/shim/chown"
chmod +x "$WORK/shim/stat" "$WORK/shim/chown"

fail=0
check() { # desc, condition-exit-code
  if [ "$2" = 0 ]; then echo "ok   $1"; else echo "FAIL $1"; fail=1; fi
}
logged() { grep -Eq -- "$1" "$LOG"; }
line() { grep -n -- "$1" "$LOG" | head -1 | cut -d: -f1; }

# setup_case: fresh SRC (container contents), VOL (volume), LOG, and script dir
setup_case() {
  rm -rf "$WORK/case"; mkdir -p "$WORK/case/src" "$WORK/case/vol" "$WORK/case/repo"
  cp "$ROOT"/run.sh "$ROOT"/dev.sh "$ROOT"/docker-compose*.yml "$WORK/case/repo/"
  export LOG="$WORK/case/log" STUB_SRC="$WORK/case/src" VOL="$WORK/case/vol" SHIM="$WORK/shim"
  : > "$LOG"
  unset STUB_CID STUB_CP_FAIL STUB_RUN_FAIL || true
}
run_script() { # script cmd...  -> sets RC
  local s=$1; shift
  RC=0
  ( cd "$WORK/case/repo" && HOME="$WORK/home" API_TOKEN=x PATH="$WORK/bin:$PATH" ./"$s" "$@" ) >"$WORK/case/out" 2>&1 || RC=$?
}

for s in run.sh dev.sh; do
  for cmd in stop restart; do
    p="$s $cmd"

    setup_case
    run_script $s $cmd
    check "$p: no container -> succeeds, down called, no cp/run" $([ $RC = 0 ] && logged " down$" && ! logged "^cp " && ! logged RUN; echo $?)

    setup_case; export STUB_CID=abc
    run_script $s $cmd
    check "$p: container without files -> no run, down called" $([ $RC = 0 ] && logged " down$" && ! logged RUN; echo $?)

    setup_case; export STUB_CID=abc
    mkdir -p "$STUB_SRC/uploads/t1" "$STUB_SRC/skills/foo"
    echo png > "$STUB_SRC/uploads/t1/a.png"; echo md > "$STUB_SRC/skills/foo/SKILL.md"
    run_script $s $cmd
    r=$(line RUN); d=$(line " down$")
    check "$p: files copied into volume before down" $([ $RC = 0 ] && [ "$(cat $VOL/uploads/t1/a.png)" = png ] && [ "$(cat $VOL/skills/foo/SKILL.md)" = md ] && [ -n "$r" ] && [ "$r" -lt "$d" ]; echo $?)

    setup_case; export STUB_CID=abc
    mkdir -p "$STUB_SRC/uploads/t1" "$VOL/uploads/t1"
    echo old > "$STUB_SRC/uploads/t1/a.png"; touch -d '2020-01-01' "$STUB_SRC/uploads/t1/a.png"
    echo newer > "$VOL/uploads/t1/a.png"
    run_script $s $cmd
    check "$p: newer file in volume is not overwritten" $([ $RC = 0 ] && [ "$(cat $VOL/uploads/t1/a.png)" = newer ]; echo $?)

    setup_case; export STUB_CID=abc STUB_CP_FAIL=1
    run_script $s $cmd
    check "$p: docker cp failure -> non-zero, down never called" $([ $RC != 0 ] && ! logged " down$" && ! logged " up -d" && grep -q "ERROR" "$WORK/case/out"; echo $?)

    setup_case; export STUB_CID=abc STUB_RUN_FAIL=1
    mkdir -p "$STUB_SRC/uploads"; echo x > "$STUB_SRC/uploads/a.png"
    run_script $s $cmd
    check "$p: volume copy failure -> non-zero, down/up never called" $([ $RC != 0 ] && ! logged " down$" && ! logged " up -d" && grep -q "ERROR" "$WORK/case/out"; echo $?)
  done
done

[ "$fail" = 0 ] && echo "all migration tests passed" || { echo "migration tests FAILED"; exit 1; }
