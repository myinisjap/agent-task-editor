#!/usr/bin/env bash
# Tests `backup` / `restore` in run.sh and dev.sh (stub `docker`, stub `server`)
# and chown_db_files in backend/entrypoint.sh. No Docker needed.
# The real SQLite logic (stale -wal, integrity, rollback) is tested in Go:
# backend/internal/storage/dbtool_test.go. Usage: scripts/test-db-backup-restore.sh
set -euo pipefail

ROOT=$(cd "$(dirname "$0")/.." && pwd)
bash -n "$ROOT/run.sh"
bash -n "$ROOT/dev.sh"
sh -n "$ROOT/backend/entrypoint.sh"

WORK=$(mktemp -d)
trap 'rm -rf "$WORK"' EXIT
mkdir -p "$WORK/bin" "$WORK/home" "$WORK/own"

# Stub docker: logs argv, runs exec/run scripts locally against a fake /app.
cat > "$WORK/bin/docker" <<'STUB'
#!/usr/bin/env bash
if [ "$1" = inspect ]; then
  echo "INSPECT" >> "$LOG"; echo "running ${STUB_HEALTH:-healthy}"; exit 0
fi
[ "$1" = compose ] || exit 0
shift
while [ $# -gt 0 ]; do
  case "$1" in -f) shift 2 ;; *) break ;; esac
done
echo "COMPOSE $*" | head -n1 >> "$LOG"
sub=$1
case "$sub" in
  ps)
    case " $* " in
      *" --status "*) [ -z "${STUB_RUNNING_CID:-}" ] || echo "$STUB_RUNNING_CID" ;;
      *) [ -z "${STUB_CID:-}" ] || echo "$STUB_CID" ;;
    esac ;;
  stop|start|up|logs)
    [ "${STUB_START_FAIL:-0}" = 0 ] || [ "$sub" = stop ] || [ "$sub" = logs ] || exit 1 ;;
  exec|run)
    echo "${sub^^}" >> "$LOG"
    script=$(printf '%s' "${@: -1}" | sed "s#/app/#$FAKEAPP/#g")
    DB_PATH="$VOL/agent-task-editor.db" sh -c "$script"; exit $? ;;
esac
exit 0
STUB
cat > "$WORK/server" <<'STUB'
#!/bin/sh
echo "SERVER $*" >> "$LOG"
[ "$1" = db ] || exit 9
case "$2" in
  snapshot) [ "${STUB_SNAPSHOT_FAIL:-0}" = 0 ] || { echo "snapshot boom" >&2; exit 1; }
            printf 'SQLite format 3\0stub' > "$3" ;;
  check) [ "${STUB_CHECK_FAIL:-0}" = 0 ] || { echo "error: integrity_check failed" >&2; exit 1; }
         printf 'schema_version=5\nbinary_version=5\ntasks=7\nok\n' ;;
  restore) echo "safety_dir=$VOL/restore-safety-x"
           case "${STUB_RESTORE_FAIL:-0}" in
             0) echo ok ;;
             2) echo "error: ROLLBACK ALSO FAILED" >&2; exit 1 ;;
             *) echo "error: boom (previous database put back)" >&2; exit 1 ;;
           esac ;;
  rollback) [ "${STUB_ROLLBACK_FAIL:-0}" = 0 ] || { echo "rollback boom" >&2; exit 1; } ;;
esac
STUB
chmod +x "$WORK/bin/docker" "$WORK/server"

fail=0
check() {
  if [ "$2" = 0 ]; then echo "ok   $1"; else
    echo "FAIL $1"; fail=1
    [ -z "${LOG:-}" ] || { echo "--- docker log:"; sed "s/^/    /" "$LOG"; echo "--- output:"; sed "s/^/    /" "$WORK/case/out" 2>/dev/null; } >&2
  fi
}
logged() { grep -Eq -- "$1" "$LOG"; }
line() { grep -n -- "$1" "$LOG" | head -1 | cut -d: -f1; }

setup_case() {
  rm -rf "$WORK/case"; mkdir -p "$WORK/case/repo" "$WORK/case/vol" "$WORK/case/app/.features"
  cp "$ROOT"/run.sh "$ROOT"/dev.sh "$ROOT"/docker-compose*.yml "$WORK/case/repo/"
  cp "$WORK/server" "$WORK/case/app/server"; touch "$WORK/case/app/.features/dbtool"
  export LOG="$WORK/case/log" VOL="$WORK/case/vol" FAKEAPP="$WORK/case/app"
  : > "$LOG"
  unset STUB_CID STUB_RUNNING_CID STUB_HEALTH STUB_SNAPSHOT_FAIL STUB_CHECK_FAIL \
        STUB_RESTORE_FAIL STUB_ROLLBACK_FAIL STUB_START_FAIL ATE_ASSUME_YES || true
  export ATE_RESTORE_HEALTH_TIMEOUT=2 ATE_RESTORE_POLL_INTERVAL=1
  printf 'SQLite format 3\0real' > "$WORK/case/good.db"
  echo "just text" > "$WORK/case/bad.db"
}
run_script() { # script cmd... -> RC, out in $WORK/case/out
  local s=$1; shift
  RC=0
  ( cd "$WORK/case/repo" && HOME="$WORK/home" API_TOKEN=x PATH="$WORK/bin:$PATH" ./"$s" "$@" ) \
    >"$WORK/case/out" 2>&1 </dev/null || RC=$?
}
outhas() { grep -q -- "$1" "$WORK/case/out"; }

# Drift guard: the shared block must be identical in both scripts.
blk() { sed -n '/^# >>> db-backup-restore/,/^# <<< db-backup-restore/p' "$ROOT/$1"; }
check "db-backup-restore block identical in run.sh and dev.sh" \
  $([ -n "$(blk run.sh)" ] && [ "$(blk run.sh)" = "$(blk dev.sh)" ]; echo $?)

for s in run.sh dev.sh; do
  # ---- backup
  setup_case; export STUB_RUNNING_CID=abc
  run_script $s backup "$WORK/case/b.db"
  check "$s backup (running): uses exec, writes SQLite file" \
    $([ $RC = 0 ] && logged '^EXEC' && ! logged '^RUN' && [ "$(head -c 15 "$WORK/case/b.db")" = "SQLite format 3" ] && [ ! -e "$WORK/case/b.db.partial" ]; echo $?)

  setup_case
  run_script $s backup "$WORK/case/b.db"
  check "$s backup (stopped): uses run" $([ $RC = 0 ] && logged '^RUN' && ! logged '^EXEC' && [ -s "$WORK/case/b.db" ]; echo $?)

  setup_case; echo precious > "$WORK/case/b.db"
  run_script $s backup "$WORK/case/b.db"
  check "$s backup: existing target refused, untouched" $([ $RC != 0 ] && [ "$(cat "$WORK/case/b.db")" = precious ] && ! logged '^SERVER'; echo $?)

  setup_case; export STUB_SNAPSHOT_FAIL=1
  run_script $s backup "$WORK/case/b.db"
  check "$s backup: snapshot failure -> non-zero, no file or .partial" $([ $RC != 0 ] && [ ! -e "$WORK/case/b.db" ] && [ ! -e "$WORK/case/b.db.partial" ]; echo $?)

  setup_case; rm "$FAKEAPP/.features/dbtool"
  run_script $s backup "$WORK/case/b.db"
  check "$s backup: old image refused, server never called" $([ $RC != 0 ] && ! logged '^SERVER' && outhas "does not support" && [ ! -e "$WORK/case/b.db" ]; echo $?)

  # ---- restore refusals
  setup_case
  run_script $s restore --yes "$WORK/case/missing.db"
  check "$s restore: missing file refused, no docker calls" $([ $RC != 0 ] && [ ! -s "$LOG" ]; echo $?)

  setup_case
  run_script $s restore --yes "$WORK/case/bad.db"
  check "$s restore: non-SQLite file refused, no docker calls" $([ $RC != 0 ] && [ ! -s "$LOG" ]; echo $?)

  setup_case; export STUB_CHECK_FAIL=1
  run_script $s restore --yes "$WORK/case/good.db"
  check "$s restore: failed check -> nothing stopped/restored/started" \
    $([ $RC != 0 ] && ! logged ' stop ' && ! logged 'SERVER db restore' && ! logged ' start ' && ! logged ' up '; echo $?)

  setup_case
  run_script $s restore "$WORK/case/good.db"
  check "$s restore: no --yes without a TTY refused before stop" $([ $RC != 0 ] && ! logged ' stop ' && outhas -- "--yes"; echo $?)

  # ---- restore happy path / order
  setup_case; export STUB_CID=abc
  run_script $s restore --yes "$WORK/case/good.db"
  c=$(line 'SERVER db check'); st=$(line ' stop backend'); r=$(line 'SERVER db restore'); sa=$(line ' start backend'); i=$(line '^INSPECT')
  check "$s restore: order check < stop < restore < start < health" \
    $([ $RC = 0 ] && [ -n "$c" ] && [ -n "$i" ] && [ "$c" -lt "$st" ] && [ "$st" -lt "$r" ] && [ "$r" -lt "$sa" ] && [ "$sa" -lt "$i" ]; echo $?)
  check "$s restore: reports safety dir" $(outhas "restore-safety-x"; echo $?)
  check "$s restore: no rollback on success" $(! logged 'db rollback'; echo $?)

  setup_case; export STUB_CID=abc ATE_ASSUME_YES=1
  run_script $s restore "$WORK/case/good.db"
  check "$s restore: ATE_ASSUME_YES=1 skips the prompt" $([ $RC = 0 ]; echo $?)

  # ---- failures
  setup_case; export STUB_CID=abc STUB_RESTORE_FAIL=1
  run_script $s restore --yes "$WORK/case/good.db"
  check "$s restore: swap failure -> non-zero, old db restarted, no rollback call" \
    $([ $RC = 1 ] && logged ' start backend' && ! logged 'db rollback'; echo $?)

  setup_case; export STUB_CID=abc STUB_HEALTH=unhealthy
  run_script $s restore --yes "$WORK/case/good.db"
  st2=$(grep -n ' stop backend' "$LOG" | sed -n 2p | cut -d: -f1)
  rb=$(line 'db rollback --safety-dir')
  check "$s restore: unhealthy -> stop, rollback, start; exit 1" \
    $([ $RC = 1 ] && [ -n "$st2" ] && [ -n "$rb" ] && [ "$st2" -lt "$rb" ] && grep -q "restore-safety-x" "$LOG" && [ "$(grep -c ' start backend' "$LOG")" -ge 2 ]; echo $?)

  setup_case; export STUB_CID=abc STUB_HEALTH=unhealthy STUB_ROLLBACK_FAIL=1
  run_script $s restore --yes "$WORK/case/good.db"
  check "$s restore: rollback failure -> exit 2 with manual commands" \
    $([ $RC = 2 ] && outhas 'cp -a .*restore-safety-x' && outhas ' stop backend'; echo $?)

  setup_case; export STUB_CID=abc STUB_RESTORE_FAIL=2
  run_script $s restore --yes "$WORK/case/good.db"
  check "$s restore: swap+rollback failure -> exit 2 with manual commands" \
    $([ $RC = 2 ] && outhas 'cp -a .*restore-safety-x'; echo $?)
done

# ---- entrypoint ownership function
mkdir -p "$WORK/ep/bin" "$WORK/ep/data"
cat > "$WORK/ep/bin/stat" <<'S'
#!/bin/sh
f=$(basename "$3")
[ -f "$OWN/$f" ] || exit 1
cat "$OWN/$f"
S
cat > "$WORK/ep/bin/chown" <<'S'
#!/bin/sh
echo "$*" >> "$LOG"
S
chmod +x "$WORK/ep/bin/stat" "$WORK/ep/bin/chown"
sed -n '/# >>> chown_db_files/,/# <<< chown_db_files/p' "$ROOT/backend/entrypoint.sh" > "$WORK/ep/fn.sh"
[ -s "$WORK/ep/fn.sh" ] || { echo "FAIL could not extract chown_db_files"; exit 1; }
run_chown() { # DB_PATH
  : > "$WORK/ep/log"
  LOG="$WORK/ep/log" OWN="$WORK/own" PUID=1000 PGID=1000 DB_PATH="$1" PATH="$WORK/ep/bin:$PATH" \
    sh -c '. "$0"; chown_db_files' "$WORK/ep/fn.sh"
}
rm -f "$WORK"/own/* "$WORK"/ep/data/*
touch "$WORK/ep/data/ate.db" "$WORK/ep/data/ate.db-wal"
echo 1000:1000 > "$WORK/own/data"; echo 0:0 > "$WORK/own/ate.db"; echo 0:0 > "$WORK/own/ate.db-wal"
run_chown "$WORK/ep/data/ate.db"
check "entrypoint: root-owned db and -wal chowned though dir matches" \
  $(grep -q "node:node $WORK/ep/data/ate.db$" "$WORK/ep/log" && grep -q "ate.db-wal" "$WORK/ep/log" && ! grep -q "ep/data$" "$WORK/ep/log"; echo $?)
check "entrypoint: missing -shm skipped" $(! grep -q "ate.db-shm" "$WORK/ep/log"; echo $?)
echo 1000:1000 > "$WORK/own/ate.db"; echo 1000:1000 > "$WORK/own/ate.db-wal"
run_chown "$WORK/ep/data/ate.db"
check "entrypoint: correctly owned files not chowned" $([ ! -s "$WORK/ep/log" ]; echo $?)
echo 0:0 > "$WORK/own/data"
run_chown "$WORK/ep/data/ate.db"
check "entrypoint: wrong-owner db dir is chowned (non-recursive)" $(grep -q "^node:node $WORK/ep/data$" "$WORK/ep/log"; echo $?)
echo 0:0 > "$WORK/own/ate.db"
run_chown "file:/x/ate.db?mode=ro"
check "entrypoint: file: URI DB_PATH is a no-op" $([ ! -s "$WORK/ep/log" ]; echo $?)

[ "$fail" = 0 ] && echo "all backup/restore tests passed" || { echo "backup/restore tests FAILED"; exit 1; }
