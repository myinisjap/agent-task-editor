# Optional provider CLIs (Codex, Qwen, Opencode, Antigravity/agy) are NOT in
# the default image. Their pinned versions live here as global ARGs (re-declared
# bare in the `backend` and `all-cli` stages, which BuildKit requires to bring
# a global ARG into a stage's scope).
# Pinned for the same reproducibility reason as CLAUDE_CLI_VERSION below.
ARG CODEX_CLI_VERSION=0.163.0
ARG QWEN_CLI_VERSION=0.25.2
# opencode-ai's npm package has no platform-specific install step of its own:
# its optionalDependencies (opencode-linux-x64/arm64, darwin/windows variants,
# ...) are resolved by npm itself against the builder's os/cpu at install time,
# so `npm install -g` lands the right binary for TARGETARCH with no extra
# plumbing needed.
ARG OPENCODE_CLI_VERSION=1.19.1
# agy: the official install.sh ignores version env vars and always installs the
# latest build from its manifest, so it is NOT used: install-optional-clis.sh
# pins the tarball URL and sha512 per arch (checked with sha512sum) and
# verifies `agy --version`.
# To bump: fetch
#   https://antigravity-cli-auto-updater-974169037036.us-central1.run.app/manifests/linux_amd64.json
#   .../manifests/linux_arm64.json
# and copy version, url and sha512 from each into the ARGs below. Builds need
# storage.googleapis.com (plus the run.app manifest host only when bumping).
# agy auto-updater is disabled at runtime via AGY_CLI_DISABLE_AUTO_UPDATE=true
# (see docs/providers/antigravity.md).
ARG AGY_CLI_VERSION=1.5.22
ARG AGY_CLI_URL_AMD64=https://storage.googleapis.com/antigravity-public/antigravity-cli/1.5.22-5241614164164608/linux-x64/cli_linux_x64.tar.gz
ARG AGY_CLI_SHA512_AMD64=eeaee801572073a8fa8c1b9faaac62fd2d7e9b76e8b9bd27d5f14707cfa5c64ee8661e08e57ebba8a25efe0714c5fe9d029a29e0412c352eb6714c9699d1fb35
ARG AGY_CLI_URL_ARM64=https://storage.googleapis.com/antigravity-public/antigravity-cli/1.5.22-5241614164164608/linux-arm/cli_linux_arm64.tar.gz
ARG AGY_CLI_SHA512_ARM64=c42f8dbf045f4041634155bcc42ad8297cbe34bf6c3e08da87cb31d9b857556496dc6bb06c57ada81e6010457c750008bacd7a4d6d599b3c951870681a857f2b

# bookworm (glibc), not alpine (musl): the runtime stage below is now
# node:26-bookworm-slim (glibc, needed for mise's prebuilt python/ruby/java
# toolchains). A CGO binary built here links against musl-libc's dynamic
# loader (mattn/go-sqlite3 pulls in CGO) and will NOT execute on a glibc
# host — confirmed by building on alpine and running the resulting binary
# under debian:bookworm-slim: "exec: no such file or directory" (the ELF
# interpreter path musl wrote into the binary doesn't exist on glibc). The
# builder's libc must match the runtime's libc.
FROM golang:1.27.5-bookworm AS builder
# gcc + libc6-dev (needed for mattn/go-sqlite3's CGO) already ship in the
# golang:*-bookworm image, unlike golang:*-alpine — no apk-style install step
# needed here.

WORKDIR /app
# Corporate TLS-inspecting proxy: trust SSL_CA_CERT_PATH, passed by compose as
# the optional custom_ca build secret (empty or absent = no-op).
RUN --mount=type=secret,id=custom_ca,required=false \
    if [ -s /run/secrets/custom_ca ]; then \
      cp /run/secrets/custom_ca /usr/local/share/ca-certificates/custom-ca.crt && update-ca-certificates; \
    fi
COPY go.mod go.sum ./
RUN go mod download

COPY . .
# VERSION is stamped into cmd/server's `main.Version` via -ldflags, so
# GET /healthz and the Health page's "Version" row report the running
# release tag instead of the default "dev" (see .github/workflows/release.yml,
# which passes VERSION=<git tag> as a build-arg). Left as "dev" for local
# `docker compose build` invocations that don't set it.
ARG VERSION=dev
# Build all binaries — mcp-server is the signal_complete/request_human sidecar;
# mcp-board is the standing board MCP server wired into chat sessions (and
# usable standalone from a chat client). See docs/board-mcp.md.
RUN go build -ldflags "-X main.Version=${VERSION}" -o bin/server ./cmd/server && \
    go build -o bin/mcp-server ./cmd/mcp-server && \
    go build -o bin/mcp-board ./cmd/mcp-board

# node:26-bookworm-slim (glibc), not node:26-alpine (musl): mise's prebuilt
# python/ruby/java toolchains are glibc-only, so alpine can't host per-repo
# runtimes (see docs/runtime.md). Debian's default repos already ship
# usermod/groupmod (the `passwd` package, present by default) and bash, so
# neither needs a separate install like alpine's `shadow` package did.
FROM node:26-bookworm-slim AS runtime
# Set by buildx to the target platform's arch (amd64/arm64) — used below to
# pick the right gh/mise release asset for the image being built (e.g. `docker
# buildx build --platform linux/arm64`, or the native arch on an arm64 host
# such as Apple Silicon under dev.sh). Must be declared with ARG in every
# stage that references it; a plain `docker build` (no buildx) still sets it
# correctly to the host arch.
ARG TARGETARCH
# Set to "true" to disable SSL verification for git/npm/Node.js (corporate TLS proxies).
# Pass via: INSECURE_SKIP_SSL_VERIFY=true docker compose build
ARG INSECURE_SKIP_SSL_VERIFY=false
# gosu (Debian's actively-maintained equivalent of alpine's su-exec) drops
# privileges in the entrypoint. build-essential covers cgo/node-gyp builds.
# ripgrep (rg) for agent code search.
RUN apt-get update && apt-get install -y --no-install-recommends \
      ca-certificates git bash build-essential gosu ripgrep curl util-linux \
    && rm -rf /var/lib/apt/lists/*
# Same optional corporate CA as the builder stage, so the curl/git/npm
# downloads below verify through a TLS-inspecting proxy.
RUN --mount=type=secret,id=custom_ca,required=false \
    if [ -s /run/secrets/custom_ca ]; then \
      cp /run/secrets/custom_ca /usr/local/share/ca-certificates/custom-ca.crt && update-ca-certificates; \
    fi
# An ARG (not ENV) so build-time npm/node downloads use the system store
# above without changing Node's trust store in the shipped image.
ARG NODE_EXTRA_CA_CERTS=/etc/ssl/certs/ca-certificates.crt
RUN if [ "$INSECURE_SKIP_SSL_VERIFY" = "true" ]; then npm config set strict-ssl false; fi

# gh CLI: installed from a pinned GitHub release binary rather than Debian's
# packaged `gh` (whose version tracks the Debian release, not a version we
# choose) or GitHub's official apt repo (an extra signing-key/repo-add step
# for one binary) — same reproducibility rationale as CLAUDE_CLI_VERSION
# below: two builds of the same tag must produce the same agent runtime.
# gh's release asset names TARGETARCH verbatim (linux_amd64 / linux_arm64).
# Integrity: the tarball is verified against a sha256 pinned HERE (not one
# fetched from the same release, which a compromised release could swap along
# with the tarball). A version bump that forgets the hashes fails the build.
# To bump: set GH_CLI_VERSION, then copy the linux_amd64 / linux_arm64 lines
# from https://github.com/cli/cli/releases/download/v<ver>/gh_<ver>_checksums.txt
# into the two ARGs below.
ARG GH_CLI_VERSION=2.63.2
ARG GH_CLI_SHA256_AMD64=912fdb1ca29cb005fb746fc5d2b787a289078923a29d0f9ec19a0b00272ded00
ARG GH_CLI_SHA256_ARM64=0f31e2a8549c64b5c1679f0b99ce5e0dac7c91da9e86f6246adb8805b0f0b4bb
RUN case "$TARGETARCH" in \
      amd64) GH_SHA256="$GH_CLI_SHA256_AMD64" ;; \
      arm64) GH_SHA256="$GH_CLI_SHA256_ARM64" ;; \
      *) echo "unsupported TARGETARCH for gh: $TARGETARCH" >&2; exit 1 ;; \
    esac && \
    GH_TARBALL="gh_${GH_CLI_VERSION}_linux_${TARGETARCH}.tar.gz" && \
    curl -fsSL -o "/tmp/$GH_TARBALL" "https://github.com/cli/cli/releases/download/v${GH_CLI_VERSION}/$GH_TARBALL" && \
    echo "$GH_SHA256  /tmp/$GH_TARBALL" | sha256sum -c - && \
    tar -xzf "/tmp/$GH_TARBALL" -C /usr/local --strip-components=1 "gh_${GH_CLI_VERSION}_linux_${TARGETARCH}/bin/gh" && \
    rm -f "/tmp/$GH_TARBALL"

# mise (per-repo language runtime manager): pinned release tarball, same
# reproducibility reason as gh above. Uses the musl-static build rather than
# ghcr.io/jdx/mise's glibc binary — that image is rebuilt against whatever
# glibc its CI runner ships (2.38/2.39), newer than bookworm's 2.36, and
# fails with "GLIBC_2.38 not found" at runtime (confirmed by testing);
# musl-static has no libc dependency, so it runs unchanged on any base. mise's
# release assets name amd64 "x64" (not "amd64") but arm64 "arm64" verbatim —
# an asymmetric mapping unlike gh's, so TARGETARCH needs translating first.
# Integrity: verified against sha256 pinned here, same rationale as gh above.
# To bump: set MISE_VERSION, then copy the linux-x64-musl / linux-arm64-musl
# lines from https://github.com/jdx/mise/releases/download/v<ver>/SHASUMS256.txt
# into the two ARGs below.
ARG MISE_VERSION=2026.8.14
ARG MISE_SHA256_AMD64=3832f39c325e343f81fe3d92b2447c5d1a5eea1bc85092bb7b6c25806222647e
ARG MISE_SHA256_ARM64=06186cfbfe947049b21d58575fb0ea800cc26ed1375f20f4b678cb3a9d679437
RUN case "$TARGETARCH" in \
      amd64) MISE_ARCH=x64; MISE_SHA256="$MISE_SHA256_AMD64" ;; \
      arm64) MISE_ARCH=arm64; MISE_SHA256="$MISE_SHA256_ARM64" ;; \
      *) echo "unsupported TARGETARCH for mise: $TARGETARCH" >&2; exit 1 ;; \
    esac && \
    MISE_TARBALL="mise-v${MISE_VERSION}-linux-${MISE_ARCH}-musl.tar.gz" && \
    curl -fsSL -o "/tmp/$MISE_TARBALL" "https://github.com/jdx/mise/releases/download/v${MISE_VERSION}/$MISE_TARBALL" && \
    echo "$MISE_SHA256  /tmp/$MISE_TARBALL" | sha256sum -c - && \
    tar -xzf "/tmp/$MISE_TARBALL" -C /tmp && mv /tmp/mise/bin/mise /usr/local/bin/mise && \
    rm -rf /tmp/mise "/tmp/$MISE_TARBALL"

# uv (Python venv/package manager, used for the python pin — see
# docs/runtime.md): copied as a prebuilt binary from its own pinned image,
# same reproducibility reason as gh/mise above. uv's image binaries are
# static (no libc dependency), so no musl/glibc mismatch here.
COPY --from=ghcr.io/astral-sh/uv:0.9.9 /uv /usr/local/bin/uv
ENV MISE_DATA_DIR=/home/node/.local/share/mise
ENV UV_CACHE_DIR=/home/node/.cache/uv
# Skip mise's interactive "trust this config" prompts (agent runs are
# non-interactive) and its own self-update/telemetry checks.
ENV MISE_YES=1
# Install Claude Code CLI globally so 'claude' is on PATH
#
# Pinned so two builds of the same git tag produce the same agent runtime and
# a breaking CLI release can't turn a green docker-build into a broken
# published image. Bump deliberately (Dependabot's docker ecosystem only
# tracks FROM lines).
# 2.1.223's auto-permission-mode classifier requests a model alias
# (claude-sonnet-5[1m]) that stopped resolving server-side, so EVERY Bash
# command needing classification is denied with "Classifier unavailable" —
# verified empirically in-container (2.1.223: 100% denials; 2.1.238: none,
# same account/network/env).
ARG CLAUDE_CLI_VERSION=2.1.325
RUN npm install -g @anthropic-ai/claude-code@${CLAUDE_CLI_VERSION}

ENV SHELL=/bin/sh

# Preview screenshots (docs/runtime.md#preview-screenshots): headless Chromium
# via playwright-core, driven by preview/capture.mjs, so the review brief can
# show UI screenshots. This adds roughly 300-400 MB to the image; opt out with
#   INSTALL_PREVIEW_BROWSER=false docker compose build
# (the feature then reports "preview failed: preview browser not installed").
# Keep PLAYWRIGHT_VERSION in step with frontend/package.json's @playwright/test.
ARG INSTALL_PREVIEW_BROWSER=true
ARG PLAYWRIGHT_VERSION=1.64.1
ENV PLAYWRIGHT_BROWSERS_PATH=/opt/ms-playwright
COPY preview/capture.mjs /opt/preview-capture/capture.mjs
RUN if [ "$INSTALL_PREVIEW_BROWSER" = "true" ]; then \
      cd /opt/preview-capture && npm init -y >/dev/null && \
      npm install --no-audit --no-fund playwright-core@${PLAYWRIGHT_VERSION} && \
      npx playwright-core install --with-deps chromium && \
      rm -rf /var/lib/apt/lists/*; \
    fi && chmod -R a+rX /opt/preview-capture && { [ ! -d /opt/ms-playwright ] || chmod -R a+rX /opt/ms-playwright; }

# Bring in the same Go toolchain used to build this image's own server binary
# (golang:1.27-bookworm builder stage above) so agents can build/test/vet Go
# repos they're assigned to work on. Copying from the builder stage (rather
# than an apt install) guarantees the agent-visible Go version matches exactly
# what compiled bin/server and bin/mcp-server.
COPY --from=builder /usr/local/go /usr/local/go
ENV PATH="/usr/local/go/bin:/home/node/go/bin:${PATH}"
ENV GOPATH=/home/node/go
ENV GOCACHE=/home/node/.cache/go-build
ENV GOMODCACHE=/home/node/go/pkg/mod

# Node.js/npm/npx are already on PATH via the node:26-bookworm-slim base image,
# which covers Vite/React/TS projects out of the box (npm ci, npm run
# build/test, vitest, etc.). build-essential above covers cgo builds (this
# project's own backend uses mattn/go-sqlite3) and native npm modules that
# require node-gyp compilation.

# The 'node' user ships at 1000:1000; entrypoint.sh remaps it to PUID/PGID at
# runtime (see below). Create the writable state dirs owned by node up front so
# a default (1000:1000) run needs no chown, and pre-seed node's git config.
# mise/uv's cache dirs are included here (and in entrypoint.sh's runtime
# chown) so per-repo toolchain installs work at both default and remapped
# PUID/PGID — see docs/runtime.md.
RUN mkdir -p /data /home/node/go /home/node/.cache/go-build "$MISE_DATA_DIR" "$UV_CACHE_DIR" && \
    chown -R node: /data /home/node/go /home/node/.cache /home/node/.local && \
    # bind-mounted repos are owned by the host UID, not node — allow git to read them
    HOME=/home/node git config --global safe.directory '*' && \
    if [ "$INSECURE_SKIP_SSL_VERIFY" = "true" ]; then HOME=/home/node git config --global http.sslVerify false; fi && \
    chown node: /home/node/.gitconfig

# Unprivileged 'agent' account that provider CLIs run as (see entrypoint.sh and
# docs/getting-started.md#agent-user-isolation). Primary group is node's, so
# repos and the shared caches work through group permissions; its HOME is its
# own, so it cannot touch the server user's home (git config, gh credentials).
# entrypoint.sh remaps its uid to AGENT_UID and its gid follows PGID.
RUN useradd --uid 10001 --gid node --home-dir /home/agent --create-home --shell /bin/bash agent && \
    HOME=/home/agent git config --global safe.directory '*' && \
    HOME=/home/agent git config --global credential.https://github.com.helper '!gh auth git-credential' && \
    if [ "$INSECURE_SKIP_SSL_VERIFY" = "true" ]; then HOME=/home/agent git config --global http.sslVerify false; fi && \
    chown -R agent:node /home/agent

WORKDIR /app
# entrypoint rarely changes, so copy it before the binaries (which change every
# code edit) to keep this chmod layer cached across rebuilds.
COPY entrypoint.sh /usr/local/bin/entrypoint.sh
RUN chmod +x /usr/local/bin/entrypoint.sh
COPY --from=builder /app/bin/server .
COPY --from=builder /app/bin/mcp-server .
COPY --from=builder /app/bin/mcp-board .
# Marker run.sh/dev.sh backup|restore probe for: older images would treat
# `./server db ...` as "start the server" (and migrate the live database).
RUN mkdir -p /app/.features && touch /app/.features/dbtool
RUN chown -R node: /app

# Stays root so the entrypoint can remap the node user (PUID/PGID) and chown the
# state dirs; it then drops to node (via setpriv, keeping the capabilities needed
# to launch agents as the 'agent' user, or gosu as a fallback) to run the server.
EXPOSE 8080
ENTRYPOINT ["/usr/local/bin/entrypoint.sh"]
CMD ["./server"]

# Release "-all-cli" image: the runtime image plus every optional provider CLI.
# Build with: docker build --target all-cli ./backend
FROM runtime AS all-cli
ARG TARGETARCH
ARG NODE_EXTRA_CA_CERTS=/etc/ssl/certs/ca-certificates.crt
ARG INSTALL_CODEX_CLI=true
ARG INSTALL_QWEN_CLI=true
ARG INSTALL_OPENCODE_CLI=true
ARG INSTALL_AGY_CLI=true
ARG CODEX_CLI_VERSION
ARG QWEN_CLI_VERSION
ARG OPENCODE_CLI_VERSION
ARG AGY_CLI_VERSION
ARG AGY_CLI_URL_AMD64
ARG AGY_CLI_SHA512_AMD64
ARG AGY_CLI_URL_ARM64
ARG AGY_CLI_SHA512_ARM64
# Bind-mounted (needs BuildKit: default for docker compose build, docker build
# on Docker 23+, and buildx) so the script never lands in an image layer.
RUN --mount=type=bind,source=install-optional-clis.sh,target=/tmp/install-optional-clis.sh \
    sh /tmp/install-optional-clis.sh

# Default image (MUST stay the LAST stage so a plain `docker build` /
# `docker compose build` produces it). The optional CLIs are opt-in via build
# args, e.g.:
#   INSTALL_CODEX_CLI=true docker compose build
#   INSTALL_QWEN_CLI=true docker compose build
#   INSTALL_OPENCODE_CLI=true docker compose build
#   INSTALL_AGY_CLI=true docker compose build
# or all at once with `docker build --target all-cli ./backend`. Trade-off:
# these installs run after the binary COPY, so opt-in local builds re-run them
# on every code change; the default (all false) costs nothing.
FROM runtime AS backend
ARG TARGETARCH
ARG NODE_EXTRA_CA_CERTS=/etc/ssl/certs/ca-certificates.crt
ARG INSTALL_CODEX_CLI=false
ARG INSTALL_QWEN_CLI=false
ARG INSTALL_OPENCODE_CLI=false
ARG INSTALL_AGY_CLI=false
ARG CODEX_CLI_VERSION
ARG QWEN_CLI_VERSION
ARG OPENCODE_CLI_VERSION
ARG AGY_CLI_VERSION
ARG AGY_CLI_URL_AMD64
ARG AGY_CLI_SHA512_AMD64
ARG AGY_CLI_URL_ARM64
ARG AGY_CLI_SHA512_ARM64
# Bind-mounted (needs BuildKit: default for docker compose build, docker build
# on Docker 23+, and buildx) so the script never lands in an image layer.
RUN --mount=type=bind,source=install-optional-clis.sh,target=/tmp/install-optional-clis.sh \
    sh /tmp/install-optional-clis.sh
