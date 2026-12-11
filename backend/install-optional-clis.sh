#!/bin/sh
# Installs the optional provider CLIs selected by INSTALL_*_CLI=true. Run from
# the Dockerfile's `backend` and `all-cli` stages; reads build ARGs from the
# environment. Does nothing when everything is false.
set -eu

if [ "${INSTALL_CODEX_CLI:-false}" = "true" ]; then npm install -g "@openai/codex@${CODEX_CLI_VERSION}"; fi
if [ "${INSTALL_QWEN_CLI:-false}" = "true" ]; then npm install -g "@qwen-code/qwen-code@${QWEN_CLI_VERSION}"; fi
if [ "${INSTALL_OPENCODE_CLI:-false}" = "true" ]; then npm install -g "opencode-ai@${OPENCODE_CLI_VERSION}"; fi

if [ "${INSTALL_AGY_CLI:-false}" = "true" ]; then
  case "$TARGETARCH" in
    amd64) AGY_URL="$AGY_CLI_URL_AMD64"; AGY_SHA="$AGY_CLI_SHA512_AMD64" ;;
    arm64) AGY_URL="$AGY_CLI_URL_ARM64"; AGY_SHA="$AGY_CLI_SHA512_ARM64" ;;
    *) echo "unsupported TARGETARCH for agy: $TARGETARCH" >&2; exit 1 ;;
  esac
  curl -fsSL -o /tmp/agy.tar.gz "$AGY_URL"
  echo "$AGY_SHA  /tmp/agy.tar.gz" | sha512sum -c -
  mkdir -p /tmp/agy-x
  tar -xzf /tmp/agy.tar.gz -C /tmp/agy-x antigravity
  install -m 0755 /tmp/agy-x/antigravity /usr/local/bin/agy
  v="$(HOME=/tmp/agy-home timeout 30 agy --version | tr -d '[:space:]')"
  if [ "$v" != "$AGY_CLI_VERSION" ]; then
    echo "agy version mismatch: got $v want $AGY_CLI_VERSION" >&2
    exit 1
  fi
  rm -rf /tmp/agy.tar.gz /tmp/agy-x /tmp/agy-home
fi
