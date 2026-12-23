#!/usr/bin/env bash
# Exit on error/unset var/failed pipeline so a failed build (e.g. `go build`
# in the `dev` branch below) can't silently fall through to launching a stale
# binary from a previous run.
set -euo pipefail

# Load .env files, lowest precedence first: the shared parent dir, then the
# traefik-proxy stack (shared proxy/DNS settings), then this project's own
# .env, which wins on any key the earlier files also set.
# ponytail: plain `source` means a later file overrides an earlier one, which
# is exactly the precedence we want; no merge logic needed.
for _envfile in \
  "$(dirname "$0")/../.env" \
  "$(dirname "$0")/../traefik-proxy/.env" \
  "$(dirname "$0")/.env"
do
  if [[ -f "$_envfile" ]]; then
    set -o allexport
    source "$_envfile"
    set +o allexport
  fi
done
unset _envfile

# Parse optional --repo-dir <path> / --all-cli flags before the command.
ALL_CLI=false
WITH_REMOTE_MCP=false
MCP_PROFILE_FLAG=
while [[ $# -gt 0 ]]; do
  case "$1" in
    --repo-dir) REPO_BASE_DIR="$2"; shift 2 ;;
    --all-cli) ALL_CLI=true; shift ;;
    --with-remote-mcp) WITH_REMOTE_MCP=true; shift ;;
    --mcp-profile) MCP_PROFILE_FLAG="$2"; shift 2 ;;
    --raw-log-dir) AGENT_RAW_LOG_DIR="$2"; shift 2 ;;
    *) break ;;
  esac
done

# --all-cli builds the backend image with the Codex, Qwen, Opencode and Antigravity CLIs
# installed alongside Claude (see backend/Dockerfile's INSTALL_*_CLI build
# args, wired through docker-compose.yml) instead of the default Claude-only
# image. Mirrors run.sh --all-cli, which selects the prebuilt `-all-cli` tag.
if [[ "$ALL_CLI" == "true" ]]; then
  export INSTALL_CODEX_CLI=true
  export INSTALL_QWEN_CLI=true
  export INSTALL_OPENCODE_CLI=true
  export INSTALL_AGY_CLI=true
fi

if [[ -z "${REPO_BASE_DIR:-}" ]]; then
  REPO_BASE_DIR="/tmp/repos"
  echo "Warning: REPO_BASE_DIR not set — defaulting to $REPO_BASE_DIR (pass --repo-dir <path> or export REPO_BASE_DIR to override)"
fi

# Reject paths that would shadow critical system directories inside the container.
_UNSAFE_PREFIXES=("/" "/app" "/bin" "/boot" "/data" "/dev" "/etc" "/home" "/lib" "/lib64" "/proc" "/root" "/run" "/sbin" "/sys" "/tmp" "/usr" "/var")
for _prefix in "${_UNSAFE_PREFIXES[@]}"; do
  if [[ "$REPO_BASE_DIR" == "$_prefix" ]]; then
    echo "Error: REPO_BASE_DIR='$REPO_BASE_DIR' is a system path and cannot be used as a repo base"
    exit 1
  fi
done
unset _prefix _UNSAFE_PREFIXES

export REPO_BASE_DIR
# Dev-only raw agent-log capture. --raw-log-dir sets AGENT_RAW_LOG_DIR; the
# `dev` (local) path uses it as-is, while `start`/`restart` (docker) ignore the
# host value and write to /data/raw-logs on the db_data volume — see
# docker-compose.yml. Export so compose can gate the env line on its presence.
export AGENT_RAW_LOG_DIR="${AGENT_RAW_LOG_DIR:-}"
# Passed to the backend container, which remaps its runtime user to these so
# files agents write to bind-mounted repos are owned by the host user rather
# than root (see backend/entrypoint.sh).
export PUID=$(id -u) PGID=$(id -g)

# Compute SSL-bypass env vars here rather than in docker-compose.yml, because
# compose's ${VAR:+word} expansion fires on any non-empty string (including
# "false"), which would silently disable SSL when a user sets
# INSECURE_SKIP_SSL_VERIFY=false in their shell or .env file.
if [[ "${INSECURE_SKIP_SSL_VERIFY:-}" == "true" ]]; then
  export GIT_SSL_NO_VERIFY=true
  export NPM_CONFIG_STRICT_SSL=false
  export NODE_TLS_REJECT_UNAUTHORIZED=0
else
  export GIT_SSL_NO_VERIFY=
  export NPM_CONFIG_STRICT_SSL=
  export NODE_TLS_REJECT_UNAUTHORIZED=
fi

# Alternative to the bypass above: trust a specific corporate CA instead of
# disabling verification entirely. Set SSL_CA_CERT_PATH to a host .pem file;
# it's bind-mounted into the container at a fixed path and wired into
# git/npm/Node via GIT_SSL_CAINFO/NODE_EXTRA_CA_CERTS/SSL_CERT_FILE.
if [[ -n "${SSL_CA_CERT_PATH:-}" ]]; then
  export SSL_CA_CERT_PATH="$(cd "$(dirname "$SSL_CA_CERT_PATH")" && pwd)/$(basename "$SSL_CA_CERT_PATH")"
fi

# Remote MCP (claude.ai connector) is strictly opt-in: only --with-remote-mcp
# turns it on. Force the value so a stray MCP_REMOTE_ENABLED=true in .env
# can't enable it without the flag. See docs/board-mcp.md#remote-connector.
if [[ "$WITH_REMOTE_MCP" == "true" ]]; then
  export MCP_REMOTE_ENABLED=true
else
  export MCP_REMOTE_ENABLED=false
fi

# Remote MCP tool set. Like --with-remote-mcp, widening it is an explicit
# per-invocation choice: `admin` adds workflow/repo/agent/template/schedule
# writes on top of `full`, reachable by anyone who clears the OAuth gate
# (MCP_ALLOWED_EMAILS), so it is never a default or a .env-ambient value here.
# Unset = leave whatever .env/compose provides (backend default: readonly).
if [[ -n "$MCP_PROFILE_FLAG" ]]; then
  case "$MCP_PROFILE_FLAG" in
    readonly|full|admin) ;;
    *) echo "Error: --mcp-profile must be readonly, full or admin (got '$MCP_PROFILE_FLAG')" >&2; exit 1 ;;
  esac
  if [[ "$WITH_REMOTE_MCP" != "true" ]]; then
    echo "Warning: --mcp-profile only affects the remote MCP endpoint, which needs --with-remote-mcp; ignoring"
  else
    export MCP_TOOL_PROFILE="$MCP_PROFILE_FLAG"
    if [[ "$MCP_PROFILE_FLAG" == "admin" ]]; then
      echo "Remote MCP tool profile: admin (workflow/repo/agent/template/schedule writes enabled)"
    fi
  fi
fi

COMPOSE="docker compose"
if [[ -n "${TRAEFIK_HOST:-}" ]]; then
  COMPOSE="docker compose -f docker-compose.yml -f docker-compose.traefik.yml"
fi
if [[ "$WITH_REMOTE_MCP" == "true" ]]; then
  if [[ -n "${TRAEFIK_HOST:-}" ]]; then
    COMPOSE="$COMPOSE -f docker-compose.mcp-remote.yml"
  else
    echo "Warning: --with-remote-mcp enables the backend feature, but the public route needs TRAEFIK_HOST (docker-compose.traefik.yml); no public route added"
  fi
fi

# Extract GH token from gh CLI (keyring or hosts.yml) if not already set.
if [[ -z "${GH_TOKEN:-}" ]] && command -v gh &>/dev/null; then
  if GH_TOKEN=$(gh auth token 2>/dev/null); then
    export GH_TOKEN
  fi
fi

# On macOS, Claude Code stores OAuth credentials in the Keychain rather than a
# file, so the container can't read them. Sync to ~/.claude/.credentials.json
# (which is inside the already-mounted ~/.claude volume) before starting.
# Written via a temp file + atomic move (rather than redirecting straight into
# the destination) so a missing/locked keychain entry doesn't truncate a
# previously-valid credentials file.
if [[ "$(uname)" == "Darwin" ]] && command -v security &>/dev/null; then
  mkdir -p "$HOME/.claude"
  _cred_tmp=$(mktemp)
  if security find-generic-password -s "Claude Code-credentials" -w > "$_cred_tmp" 2>/dev/null; then
    chmod 600 "$_cred_tmp"
    mv "$_cred_tmp" "$HOME/.claude/.credentials.json"
    echo "Claude credentials synced from macOS Keychain → ~/.claude/.credentials.json"
  else
    rm -f "$_cred_tmp"
    # Keychain entry missing/locked or the user denied access — leave any
    # existing ~/.claude/.credentials.json untouched rather than truncating it.
    echo "Note: could not read Claude credentials from the macOS Keychain; leaving ~/.claude/.credentials.json as-is"
  fi
  unset _cred_tmp
fi

# Docker creates a *directory* at the source path of a bind mount when it
# doesn't exist, so a user who has never run the Claude CLI locally would end
# up with ~/.claude.json as a directory (breaking `./dev.sh login` and
# host-side `claude`). Pre-create it as an empty file.
mkdir -p "$HOME/.claude"
[ -e "$HOME/.claude.json" ] || : > "$HOME/.claude.json"

# Copy task attachments/skills out of the existing backend container (they used
# to live in /app, which is not a volume) into the data volume before the
# container is removed/recreated. Never overwrites newer files; works on stopped
# containers; returns non-zero (so callers abort) if a copy fails.
migrate_legacy_container_files() {
  local cid tmp d err found=0
  cid=$($COMPOSE ps -a -q backend 2>/dev/null | head -n1) || true
  [ -n "$cid" ] || return 0
  tmp=$(mktemp -d)
  for d in uploads skills; do
    if ! err=$(docker cp "$cid:/app/$d" "$tmp/" 2>&1); then
      case "$err" in
        *"Could not find the file"*|*"No such container:path"*) continue ;;
      esac
      echo "ERROR: could not copy /app/$d out of the existing backend container ($cid): $err" >&2
      echo "Nothing was changed; the container was NOT removed. See docs/backup.md for manual docker cp steps." >&2
      rm -rf "$tmp"
      return 1
    fi
    if [ -n "$(find "$tmp/$d" -type f -print -quit 2>/dev/null)" ]; then
      found=1
    else
      rm -rf "${tmp:?}/$d"
    fi
  done
  if [ "$found" = 1 ]; then
    echo "Copying task attachments/skills from the old container into the data volume..."
    if ! tar -C "$tmp" -cf - . | $COMPOSE run --rm --no-deps -T --user root --entrypoint sh backend -c '
        set -e; s=$(mktemp -d); tar -xf - -C "$s"
        own=$(stat -c %u:%g /data)
        for d in uploads skills; do
          [ -d "$s/$d" ] || continue
          if [ "$d" = uploads ]; then dst="${UPLOAD_DIR:-/data/uploads}"; else dst="${SKILLS_DIR:-/data/skills}"; fi
          mkdir -p "$dst"; cp -a -u "$s/$d/." "$dst/"; chown -R "$own" "$dst"
        done; rm -rf "$s"'; then
      echo "ERROR: copying old attachments/skills into the data volume failed; stopping before the container is removed." >&2
      rm -rf "$tmp"
      return 1
    fi
  fi
  rm -rf "$tmp"
  return 0
}

# >>> db-backup-restore (keep identical in run.sh and dev.sh)
# `backup [file]` / `restore [--yes] <file>`: SQLite snapshot and restore of the
# compose stack's database. All volume access goes through `$COMPOSE exec|run`
# on the backend service, so Compose resolves the project-prefixed volume and
# the service's DB_PATH; no volume name appears here. The SQLite work is done by
# the image's `server db ...` subcommand (the image has no sqlite3 CLI).
# Needs an image with /app/.features/dbtool: an older image would treat
# `./server db ...` as "start the server" and migrate the live database.

_db_backend_running() {
  [[ -n "$($COMPOSE ps -q --status running backend 2>/dev/null)" ]]
}

# Run an sh script in the backend container, as node via exec if it is
# running, else as root in a one-off container (no deps, no entrypoint).
# stdin is passed through.
_db_in_backend() {
  if _db_backend_running; then
    $COMPOSE exec -T --user node backend sh -c "$1"
  else
    $COMPOSE run --rm --no-deps -T --user root --entrypoint sh backend -c "$1"
  fi
}

_db_require_tool() {
  local out
  if ! out=$(_db_in_backend 'test -f /app/.features/dbtool' </dev/null 2>&1); then
    echo "Error: this backend image (ATE_VERSION=${ATE_VERSION:-?}) does not support backup/restore (or the backend could not be started)." >&2
    [[ -z "$out" ]] || echo "$out" >&2
    echo "Upgrade the image, or follow the manual steps in docs/backup.md. Nothing was changed." >&2
    return 1
  fi
}

_db_has_sqlite_header() {
  [[ "$(head -c 15 "$1" 2>/dev/null)" == "SQLite format 3" ]]
}

_db_manual_rollback_help() {
  echo "To put the previous database back by hand:" >&2
  echo "  $COMPOSE stop backend" >&2
  echo "  $COMPOSE run --rm --no-deps --user root --entrypoint sh backend -c 'rm -f \"\$DB_PATH\" \"\$DB_PATH-wal\" \"\$DB_PATH-shm\"; cp -a $1/. \"\$(dirname \"\$DB_PATH\")/\"'" >&2
  echo "  $COMPOSE start backend" >&2
}

_db_wait_healthy() {
  local timeout=${ATE_RESTORE_HEALTH_TIMEOUT:-300} poll=${ATE_RESTORE_POLL_INTERVAL:-2}
  local waited=0 cid state health
  while :; do
    cid=$($COMPOSE ps -q backend 2>/dev/null | head -n1) || true
    if [[ -n "$cid" ]]; then
      read -r state health < <(docker inspect -f '{{.State.Status}} {{if .State.Health}}{{.State.Health.Status}}{{end}}' "$cid" 2>/dev/null || true) || true
      case "${state:-}" in exited|dead) return 1 ;; esac
      case "${health:-}" in
        healthy) return 0 ;;
        unhealthy) return 1 ;;
      esac
    fi
    if (( waited >= timeout )); then
      echo "Timed out after ${timeout}s waiting for the backend to become healthy." >&2
      return 1
    fi
    sleep "$poll"
    waited=$((waited + poll))
  done
}

_db_start_backend() {
  if [[ -n "$($COMPOSE ps -a -q backend 2>/dev/null)" ]]; then
    $COMPOSE start backend
  else
    $COMPOSE up -d --no-deps --pull never backend
  fi
}

db_backup() {
  local file=${1:-"./ate-backup-$(date -u +%Y%m%dT%H%M%SZ).db"} part script
  part="$file.partial"
  if [[ -e "$file" || -e "$part" ]]; then
    echo "Error: $file (or $part) already exists; refusing to overwrite. Pick another name." >&2
    return 1
  fi
  _db_require_tool || return 1
  script=$(cat <<'SCRIPT'
set -e; t=$(mktemp -d); trap 'rm -rf "$t"' EXIT
/app/server db snapshot "$t/s.db" >&2
cat "$t/s.db"
SCRIPT
)
  if ! ( set -o noclobber; _db_in_backend "$script" </dev/null > "$part" ); then
    rm -f "$part"
    echo "Error: backup failed; no file was written." >&2
    return 1
  fi
  if [[ ! -s "$part" ]] || ! _db_has_sqlite_header "$part"; then
    rm -f "$part"
    echo "Error: backup produced no valid SQLite file; no file was written." >&2
    return 1
  fi
  if ! mv -n "$part" "$file" || [[ -e "$part" ]]; then
    rm -f "$part"
    echo "Error: $file appeared while the backup ran; not overwriting it." >&2
    return 1
  fi
  echo "Backup written: $file ($(wc -c < "$file" | tr -d ' ') bytes)"
  echo "Note: uploads/skills are not included in the database snapshot; see docs/backup.md."
}

db_restore() {
  local yes=false file="" out rc=0 safety="" ans script
  while [[ $# -gt 0 ]]; do
    case "$1" in
      --yes|-y) yes=true; shift ;;
      -*) echo "Error: unknown option $1" >&2; return 1 ;;
      *) [[ -z "$file" ]] || { echo "Error: only one backup file may be given" >&2; return 1; }
         file=$1; shift ;;
    esac
  done
  [[ "${ATE_ASSUME_YES:-}" == 1 ]] && yes=true
  if [[ -z "$file" ]]; then
    echo "Usage: $0 restore [--yes] <backup-file>" >&2
    return 1
  fi
  if [[ ! -f "$file" || ! -r "$file" ]]; then
    echo "Error: $file is not a readable file. Nothing was changed." >&2
    return 1
  fi
  if ! _db_has_sqlite_header "$file"; then
    echo "Error: $file is not a SQLite database. Nothing was changed." >&2
    return 1
  fi
  _db_require_tool || return 1
  script=$(cat <<'SCRIPT'
set -e; t=$(mktemp -d); trap 'rm -rf "$t"' EXIT
cat > "$t/c.db"
/app/server db check "$t/c.db"
SCRIPT
)
  if ! out=$(_db_in_backend "$script" < "$file" 2>&1); then
    echo "Error: $file was rejected; nothing was changed:" >&2
    echo "$out" >&2
    return 1
  fi
  echo "Backup file OK: $file"
  echo "  schema version: $(sed -n 's/^schema_version=//p' <<<"$out"), tasks: $(sed -n 's/^tasks=//p' <<<"$out")"

  if [[ "$yes" != true ]]; then
    if [[ ! -t 0 ]]; then
      echo "Error: not running on a terminal; pass --yes (or ATE_ASSUME_YES=1) to confirm. Nothing was changed." >&2
      return 1
    fi
    echo "This will stop the backend, move the current database to a safety copy"
    echo "inside the data volume, and replace it with $file."
    read -r -p 'Type "yes" to restore: ' ans || ans=
    if [[ "$ans" != yes ]]; then
      echo "Aborted; nothing was changed." >&2
      return 1
    fi
  fi

  if ! $COMPOSE stop backend; then
    echo "Error: could not stop the backend; nothing was changed." >&2
    return 1
  fi

  script=$(cat <<'SCRIPT'
set -e; db=${DB_PATH:-/data/agent-task-editor.db}
s="$(dirname "$db")/.ate-restore-staged.$$"
trap 'rm -f "$s"' EXIT
cat > "$s"
/app/server db restore --staged "$s"
SCRIPT
)
  out=$($COMPOSE run --rm --no-deps -T --user root --entrypoint sh backend -c "$script" < "$file" 2>&1) || rc=$?
  safety=$(sed -n 's/^safety_dir=//p' <<<"$out" | head -n1)
  if [[ $rc -ne 0 ]]; then
    echo "Error: restore failed:" >&2
    echo "$out" >&2
    if grep -q 'ROLLBACK ALSO FAILED' <<<"$out" && [[ -n "$safety" ]]; then
      _db_manual_rollback_help "$safety"
      return 2
    fi
    echo "The previous database was left in place; starting the backend again." >&2
    _db_start_backend || echo "Warning: could not start the backend: run '$COMPOSE start backend'." >&2
    return 1
  fi
  echo "Safety copy of the previous database: $safety (inside the data volume)"

  if _db_start_backend && _db_wait_healthy; then
    echo "Restore complete; the backend is healthy."
    echo "Once you are happy, delete the safety copy with:"
    echo "  $COMPOSE run --rm --no-deps -T --user root --entrypoint sh backend -c 'rm -rf \"$safety\"'"
    return 0
  fi

  echo "Error: the backend did not become healthy on the restored database. Last log lines:" >&2
  $COMPOSE logs --tail 50 backend >&2 || true
  echo "Rolling back to the previous database..." >&2
  $COMPOSE stop backend >&2 || true
  if [[ "$safety" =~ ^/[A-Za-z0-9_./-]+$ ]] \
     && _db_in_backend "/app/server db rollback --safety-dir '$safety'" </dev/null >&2; then
    _db_start_backend >&2 || true
    if _db_wait_healthy; then
      echo "Restore failed; the previous database has been put back (safety copy kept at $safety)." >&2
    else
      echo "Restore failed; the previous database was put back but the backend is still not healthy. Check '$COMPOSE logs backend'." >&2
    fi
    return 1
  fi
  echo "Error: automatic rollback failed." >&2
  _db_manual_rollback_help "$safety"
  return 2
}
# <<< db-backup-restore

CMD=${1:-start}

case "$CMD" in
  start)
    migrate_legacy_container_files || exit 1
    $COMPOSE up -d --build
    echo ""
    echo "  Board:   http://localhost:5173"
    echo "  API:     http://localhost:8080"
    echo ""
    ;;
  stop)
    migrate_legacy_container_files || exit 1
    $COMPOSE down
    ;;
  restart)
    migrate_legacy_container_files || exit 1
    $COMPOSE down
    $COMPOSE up -d --build
    ;;
  logs)
    $COMPOSE logs -f backend
    ;;
  login)
    # Authenticate Claude CLI inside the running backend container. Run as the
    # node user (the container's PID 1 drops to node via gosu) so credentials
    # land in the mounted /home/node/.claude, not root's home.
    $COMPOSE exec --user node backend claude login
    ;;
  backup)
    db_backup "${@:2}" || exit $?
    ;;
  restore)
    db_restore "${@:2}" || exit $?
    ;;
  shell)
    $COMPOSE exec --user node backend sh
    ;;
  dev-stop)
    # Kill any orphaned dev processes by port.
    _dev_pids=$(lsof -ti :8080 :5173 :5174 :5175 2>/dev/null || true)
    if [[ -n "$_dev_pids" ]]; then
      kill $_dev_pids 2>/dev/null || true
    fi
    unset _dev_pids
    pkill -f 'agent-task-editor/backend/server' 2>/dev/null || true
    echo "dev processes stopped"
    ;;
  dev)
    # Start backend and frontend as local processes (no Docker).
    # Requires: Go, Node.js/npm installed locally.
    SCRIPT_DIR="$(cd "$(dirname "$0")" && pwd)"
    trap 'kill 0' INT TERM EXIT

    echo "Building MCP server..."
    (cd "$SCRIPT_DIR/backend" && go build -o mcp-server ./cmd/mcp-server)
    MCP_SERVER_PATH="$SCRIPT_DIR/backend/mcp-server"

    echo "Building board MCP server..."
    (cd "$SCRIPT_DIR/backend" && go build -o mcp-board ./cmd/mcp-board)
    MCP_BOARD_PATH="$SCRIPT_DIR/backend/mcp-board"

    echo "Building backend..."
    (cd "$SCRIPT_DIR/backend" && go build -o server ./cmd/server)

    echo "Starting backend on :8080..."
    (cd "$SCRIPT_DIR/backend" && MCP_SERVER_PATH="$MCP_SERVER_PATH" MCP_BOARD_PATH="$MCP_BOARD_PATH" LOG_LEVEL=DEBUG AGENT_RAW_LOG_DIR="$AGENT_RAW_LOG_DIR" GIT_SSL_CAINFO="${SSL_CA_CERT_PATH:-}" NODE_EXTRA_CA_CERTS="${SSL_CA_CERT_PATH:-}" SSL_CERT_FILE="${SSL_CA_CERT_PATH:-}" ./server) &
    BACKEND_PID=$!

    echo "Starting frontend on :5173..."
    (cd "$SCRIPT_DIR/frontend" && npm install --silent && VITE_API_BASE_URL=http://localhost:8080 VITE_WS_BASE_URL=ws://localhost:8080 npm run dev) &
    FRONTEND_PID=$!

    echo ""
    echo "  Board:   http://localhost:5173"
    echo "  API:     http://localhost:8080"
    echo ""
    echo "Press Ctrl+C to stop both."
    # `|| true`: a backgrounded process exiting (Ctrl+C, or one side dying)
    # makes `wait` return non-zero, which would otherwise trip `set -e` here
    # and turn a normal Ctrl+C into a spurious error path.
    wait "$BACKEND_PID" "$FRONTEND_PID" || true
    ;;
  *)
    echo "Usage: $0 [--repo-dir <path>] [--all-cli] [--with-remote-mcp] [--mcp-profile readonly|full|admin] [--raw-log-dir <path>] [start|stop|restart|logs|login|shell|backup [file]|restore [--yes] <file>|dev]"
    exit 1
    ;;
esac
