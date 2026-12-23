#!/usr/bin/env bash
# run.sh — start Agent Task Editor from prebuilt GHCR images (no local build).
#
# This is the counterpart to dev.sh: same env-var injection (repo mount, GitHub
# token, Claude auth, SSL bypass/CA cert), but it pulls published images via
# docker-compose.release.yml instead of building from source.
#
#   ./run.sh                       # pull + start :latest
#   ATE_VERSION=v1.2.3 ./run.sh    # pin a specific release
#   ./run.sh --repo-dir ~/code start
#   ./run.sh --all-cli             # run the backend image with Codex/Qwen/Opencode CLIs preinstalled
#   ./run.sh --with-remote-mcp     # opt in to the remote MCP connector (needs TRAEFIK_HOST + MCP_* in .env)

# Exit on error/unset var/failed pipeline.
set -euo pipefail

# Load .env if present (without overriding existing shell vars)
if [[ -f "$(dirname "$0")/.env" ]]; then
  set -o allexport
  source "$(dirname "$0")/.env"
  set +o allexport
fi

# Image tag to run. Override with ATE_VERSION=v1.2.3 (or a bare "1.2.3").
export ATE_VERSION=${ATE_VERSION:-latest}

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
    *) break ;;
  esac
done

# --all-cli selects the backend image variant with the Codex, Qwen and
# Opencode CLIs preinstalled (see backend/Dockerfile's INSTALL_*_CLI build
# args) instead of the default image, which only ships the Claude CLI.
if [[ "$ALL_CLI" == "true" ]]; then
  export ATE_CLI_SUFFIX="-all-cli"
else
  export ATE_CLI_SUFFIX=""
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

# Passed to the backend container, which remaps its runtime user to these so
# files agents write to bind-mounted repos are owned by the host user rather
# than root (see backend/entrypoint.sh).
export PUID=$(id -u) PGID=$(id -g)

# Compute SSL-bypass env vars here rather than in the compose file, because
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

COMPOSE="docker compose -f docker-compose.release.yml"
if [[ -n "${TRAEFIK_HOST:-}" ]]; then
  COMPOSE="$COMPOSE -f docker-compose.traefik.yml"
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
# up with ~/.claude.json as a directory (breaking `./run.sh login` and
# host-side `claude`). Pre-create it as an empty file.
mkdir -p "$HOME/.claude"
[ -e "$HOME/.claude.json" ] || : > "$HOME/.claude.json"

# Make sure the API is not left open. With no API_TOKEN/API_TOKENS the backend
# accepts unauthenticated requests from anything that can reach port 8080 (other
# containers on shared Docker networks, LAN peers if ATE_BIND_ADDR is widened),
# and that API can register repos and run shell-executing agents. On first run
# generate a random API_TOKEN into .env. Never touches an existing value. The UI
# shows a one-field "enter API token" screen on its first 401; paste the printed
# token there once (it is kept in the browser's localStorage).
ensure_api_token() {
  if [[ -n "${API_TOKEN:-}" || -n "${API_TOKENS:-}" ]]; then
    return 0
  fi
  local envfile token
  envfile="$(dirname "$0")/.env"
  if command -v openssl &>/dev/null; then
    token=$(openssl rand -hex 32)
  else
    token=$(head -c 32 /dev/urandom | od -An -tx1 | tr -d ' \n')
  fi
  if [[ -z "$token" ]]; then
    echo "WARNING: API_TOKEN is not set and a token could not be generated automatically."
    echo "         The API is unauthenticated. Generate one with:"
    echo "           echo \"API_TOKEN=\$(openssl rand -hex 32)\" >> .env"
    return 0
  fi
  # Keep the file private and make sure we start on a fresh line.
  if [[ -s "$envfile" && -n "$(tail -c1 "$envfile")" ]]; then echo >> "$envfile"; fi
  ( umask 077; printf 'API_TOKEN=%s\n' "$token" >> "$envfile" )
  export API_TOKEN="$token"
  echo ""
  echo "  No API_TOKEN was set, so one was generated and saved to $envfile:"
  echo ""
  echo "    API_TOKEN=$token"
  echo ""
  echo "  The board will ask for this token the first time you open it; paste it in once."
  echo "  API clients must send:  Authorization: Bearer <token>"
  echo "  To use your own value, edit API_TOKEN in .env (or set API_TOKENS for named tokens)."
  echo ""
}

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

CMD=${1:-start}

case "$CMD" in
  start)
    ensure_api_token
    migrate_legacy_container_files || exit 1
    $COMPOSE up -d --pull always
    echo ""
    echo "  Running images:"
    echo "    ghcr.io/myinisjap/agent-task-editor-backend:${ATE_VERSION}${ATE_CLI_SUFFIX}"
    echo "    ghcr.io/myinisjap/agent-task-editor-frontend:${ATE_VERSION}"
    echo "  Board:   http://localhost:5173"
    echo "  API:     http://localhost:8080"
    echo ""
    ;;
  pull)
    $COMPOSE pull
    ;;
  stop)
    migrate_legacy_container_files || exit 1
    $COMPOSE down
    ;;
  restart)
    ensure_api_token
    migrate_legacy_container_files || exit 1
    $COMPOSE down
    $COMPOSE up -d --pull always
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
  shell)
    $COMPOSE exec --user node backend sh
    ;;
  *)
    echo "Usage: $0 [--repo-dir <path>] [--all-cli] [--with-remote-mcp] [--mcp-profile readonly|full|admin] [start|pull|stop|restart|logs|login|shell]"
    exit 1
    ;;
esac
