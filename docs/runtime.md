# Per-Repo Agent Toolchains (mise)

By default, every agent task runs inside the backend container with whatever
language toolchain the image ships — Go (matching the server's own build)
and Node.js out of the box, plus Claude Code CLI (and optionally Codex/Qwen/Opencode/Antigravity).
That's fine for repos that happen to match the image, but a repo pinned to
Go 1.21, or Python 3.11, or a Rust `nightly-2024-06-01` toolchain, would
silently run against whatever the image ships instead — which may not even
compile the repo.

Per-repo runtime configuration fixes that: a repo can pin exact language
versions, and agent runs on that repo use `mise` (and, for Python, `uv`) to
install and switch to those versions before invoking the provider CLI.

## Supported languages

Fixed allowlist: `go`, `node`, `python`, `rust`, `ruby`, `java`, `godot`. Version
strings are validated against `^[A-Za-z0-9][A-Za-z0-9._-]{0,31}$` (letters,
digits, `.`, `_`, `-`; no `@`, no spaces, no leading `-`) both client- and
server-side, since they end up as `mise install`/`mise x` argv elements.

### Godot

`godot` installs the official Godot engine release binary, the same one
used for the editor, so an agent can run `godot --headless` to import a
project, run a GDScript test suite (e.g. GUT or gdUnit4), or do a headless
export. Versions are Godot's release tags: `4.3-stable`, `4.4.1-stable`,
and so on. The binary only needs glibc, so it runs in the backend image
without extra system packages. Export templates aren't installed; a task
that exports a build needs them added separately.

## Configuring pins

Open a repo's edit form (Repos page) and scroll to the **Agent runtime**
section:

- Add a row per language: pick the language from the dropdown, type the
  version (e.g. `1.21`, `22`, `3.12`).
- **Detect from repo** scans the repo's root directory plus its immediate
  subdirectories (one level deep, so monorepos like `backend/go.mod` work;
  never worktrees, dot-dirs, `node_modules`, or `vendor`) for well-known
  manifest files and pre-fills suggested rows — a root manifest wins over a
  subdirectory one for the same language:
  - `go.mod` → `go` (from the `go` directive)
  - `.nvmrc` / `.node-version` → `node`
  - `.python-version` → `python`
  - `rust-toolchain` / `rust-toolchain.toml` (`channel = "..."`) → `rust`
  - `.ruby-version` → `ruby`
  - `.java-version` → `java`
  - `project.godot` → `godot` (Godot 4's engine version from
    `config/features`, suggested as the release tag, e.g. `4.3-stable`;
    Godot 3 projects don't record one, so type the version in manually)

  Detection only *suggests* — it never saves anything on its own. Review
  the pre-filled rows and click Save yourself. Symlinked manifest files are
  skipped (a repo can't point `.nvmrc` somewhere outside itself to smuggle
  in an unintended suggestion).

  The list above is exhaustive: detection only reads files whose entire
  purpose is to pin a version. It does **not** infer a language from
  `package.json` (including `engines.node`), `pyproject.toml`, `Gemfile`,
  `pom.xml`, or Dockerfiles — those either don't name a concrete version or
  name a range (`>=20`) that can't be turned into a pin without guessing.
  So a node project with no `.nvmrc`/`.node-version` detects nothing for
  node: add one of those files to the repo, or just type the version in
  manually.
- Leave the section empty and nothing changes: a repo with no pins spawns
  agent runs exactly as before this feature existed — the dispatcher only
  touches `mise`/`uv` when the repo has at least one saved pin.
- Saving a repo with non-empty pins kicks off a background `mise install`
  immediately, so the *next* task on that repo doesn't pay the cold-install
  cost — see [Cold vs. warm installs](#cold-vs-warm-installs) below.

### CI version check

A pin that differs from CI means agents verify on a different toolchain than
your pipeline does. ATE checks this deterministically (no model calls, no
network) and warns when they disagree.

- **What is compared:** `node` pins by major version, `go` pins by
  major.minor. Other languages are ignored.
- **Where CI versions come from:** `.github/workflows/*.yml|yaml` on the
  repo's default branch, read from the local checkout's git objects. Every
  `actions/setup-node` / `actions/setup-go` step (any tag or SHA ref) is
  read: `node-version` / `go-version`, or the version file named by
  `node-version-file` / `go-version-file`. Supported version files:
  `.nvmrc`, `.node-version`, other one-line files, `.tool-versions`, `.go-version`,
  and `go.mod` / `go.work` (a `toolchain` directive wins over `go`, as in
  setup-go). `package.json` is not supported.
- **Couldn't determine:** expressions and matrices (`${{ ... }}`), aliases
  and ranges (`lts/*`, `stable`, `>=22`), a missing version file, or an
  unparseable workflow are reported as "couldn't determine" instead of
  guessed. This shows as an info row, not a warning.
- **Several CI versions** for one language (several jobs): the pin matches
  if it equals any of them; otherwise it is a mismatch.
- **Not followed:** composite actions and reusable workflows
  (`jobs.<id>.uses`).
- **Where it shows:** a warning row (`Runtime pins vs CI (<repo>)`) on the
  Health page, and a warning under the pin rows in the repo's edit form
  with the fix ("Change the node pin to 22 or update CI to 26."). The edit
  form compares the *saved* pins. The result is computed on each read
  (`GET /api/v1/repos/{id}/runtime/ci-check`). Repos with no node/go pins or
  no workflows show nothing.

## What happens on a task run

For a repo with pins configured, before the provider CLI is invoked:

1. Runs `mise install <id>@<version> ...` for every non-Python pin (10-minute
   timeout).
2. If a `python` pin is present, resolves the installed interpreter's path
   via `mise where python@<version>` and creates a per-task-worktree
   virtualenv with `uv venv --python <path> <worktree>/.venv` — reused as-is
   on a later run against the same worktree *unless* the venv's recorded
   interpreter version (`pyvenv.cfg`) no longer matches the repo's current
   python pin, in which case the stale venv is removed and recreated from
   the new pin (so bumping the pin can never silently leave a re-run on the
   old interpreter). `.venv` is excluded from `git status`/`git add -A` for
   that worktree, so it never leaks into the task's branch even for a repo
   that doesn't already gitignore it. Python is handled outside `mise x`
   deliberately — `mise x`'s `PATH` prepend would shadow the venv, so
   instead the spawn prepends `<worktree>/.venv/bin` to the child process's
   `PATH`, and `python`/`pip` resolve to the venv's own pinned interpreter.
3. Spawns the provider CLI wrapped as `mise x go@1.21 node@22 -- <binary>
   <args...>` (non-Python pins only — Python is excluded from the `mise x`
   argument list per the previous step).

A `node` pin gets one more adjustment before that spawn: `mise x`'s `PATH`
prepend puts the pinned node ahead of the image's own node for the whole
child process — but the claude and qwen CLIs are themselves node scripts
(`#!/usr/bin/env node`), so without this they'd run (and likely crash) on
the pinned node instead of the version they were built against. The CLI's
binary is checked (its actual shebang, not assumed from the provider) and,
if it's a node script, the spawn becomes `mise x ... -- <system node>
<CLI's absolute path> <args...>` — the CLI process itself always runs on the
app's bundled node, while `node`/`npm`/`npx` invoked by the agent's own Bash
tool still resolve through `mise x`'s `PATH` to the pinned version. codex
(Rust) and opencode (Go) are native binaries, unaffected either way. If the
system node or the CLI's own path can't be resolved, the run fails closed
(escalates like any other spawn failure) rather than ever launching on the
wrong interpreter.

This prep step runs in the run's own background goroutine, not on the
dispatcher's sweep loop or an HTTP request — a cold install can take minutes,
and running it synchronously there would freeze dispatch for every other task
(or get killed by an HTTP request timeout). The dispatcher only *validates*
a repo's pins synchronously (cheap — no `mise`/`uv` involved); the actual
install/venv work always happens after the run has already been handed to a
worker.

### Fail-closed behavior

If `mise install` (or, for Python, `uv venv`) fails or times out, the task
**escalates straight to Waiting for human** — it never silently falls back
to spawning against the container's default toolchain. The run's error
includes the tail of `mise`'s stderr, so the actual failure (bad version,
network issue, disk full, etc.) is visible on the run without digging into
container logs. Fix the pin (or the underlying issue) and move the task
back to an agent-triggerable state to retry.

## Chat sessions

Interactive chat sessions (the Chat page) apply the same repo pins as task
runs, so a chat session and a task run against the same repo see the same
toolchain: non-Python pins wrap the session's CLI with `mise x`, and a
Python pin gets a venv on `PATH`. Two differences from a task run:

- The Python venv is **not** created inside the chat session's worktree —
  that worktree persists across reconnects and is a live checkout a human
  is actively looking at, so dropping a build artifact there (even one
  excluded from git) is a worse experience than for a short-lived task
  worktree. Instead it lives outside any repo checkout, keyed by repo id, and
  is reused across every chat session against that repo (recreated on a pin
  version change, same as a task worktree's venv).
- A `node` pin gets the same explicit-interpreter treatment as a task run:
  the chat CLI's own binary runs on the app's bundled node, never the pinned
  one, so it can't crash from running on a version it wasn't built against —
  while node/npm/npx inside the agent's Bash tool resolve to the pin.
- Prep (mise install / venv resolve) runs once per session start, not on
  every reconnect — reattaching to an already-running session never re-runs
  it.

## Cache volumes

Both compose files (`docker-compose.yml`, `docker-compose.release.yml`) mount
two named volumes on the backend service:

| Volume | Container path | Purpose |
|---|---|---|
| `mise-data` | `/home/node/.local/share/mise` | Installed language runtimes (`mise install` output) |
| `uv-cache` | `/home/node/.cache/uv` | uv's package/wheel cache |

Both are content/version-addressed, so sharing them across every repo and
every task is safe — installing `go@1.21` once for repo A also benefits
repo B if it later pins the same version. They persist across container
restarts and image upgrades the same way `db_data` does. The entrypoint's
PUID/PGID remap (see [getting-started.md](getting-started.md)) chowns both
paths at startup, so a non-default host UID still gets a writable cache.

## Cold vs. warm installs

- **Cold** (first install of a given language/version, nothing cached yet):
  proportional to a normal `mise install`/`pip install` for that
  toolchain — typically tens of seconds for a Go or Node version, more for
  larger toolchains (Java, or a Python project with a heavy
  `requirements.txt`).
- **Warm** (version already in `mise-data`, packages already in
  `uv-cache`): near-instant — `mise install` is a no-op once the version is
  present, and `uv`'s cache means repeat `pip install`-equivalent runs
  mostly skip network/build work.

Saving a repo's runtime config pre-warms the cache in the background (see
above), so in practice most tasks hit the warm path; only the very first
task after a new pin (or a version bump) pays the cold cost.

## Container image

The backend image's runtime stage moved from `node:26-alpine` to
`node:26-bookworm-slim` to support this feature — mise's prebuilt
python/ruby/java toolchains require glibc, which alpine's musl libc
doesn't provide. If you build the image yourself, expect a larger image
than before (Debian's base is bigger than Alpine's) and rebuild any
downstream derivative images that assumed an Alpine base (e.g. anything
using `apk` in a multi-stage build on top of this image).

## Preview screenshots

The review brief can show screenshots of changed UI routes (see [workflows.md](workflows.md#preview-screenshots)). Capturing needs headless Chromium, driven by `backend/preview/capture.mjs` through `playwright-core`.

- **Docker image.** Installed by default at `/opt/preview-capture` (browsers in `/opt/ms-playwright`, `PLAYWRIGHT_BROWSERS_PATH`). This adds roughly 300-400 MB; build with `INSTALL_PREVIEW_BROWSER=false docker compose build` to opt out. Without it a configured repo reports "preview failed: preview browser not installed". `PLAYWRIGHT_VERSION` should track `@playwright/test` in `frontend/package.json`.
- **Outside Docker.** `npm i playwright-core && npx playwright-core install chromium`, copy or point to the script, and set `PREVIEW_CAPTURE_SCRIPT` (default `/opt/preview-capture/capture.mjs`) to its path. `playwright-core` must be resolvable from the script's directory.
- **The preview command** runs as the agent user in the task's worktree with a free `$PORT` and the same allow-listed environment as agent CLIs (no server secrets). Bind to `127.0.0.1` (Vite does by default). Chromium launches with `--no-sandbox` because containers usually lack the needed user namespaces; it only visits `http://127.0.0.1:$PORT`.
- Cleanup kills the command's process group. A command that daemonizes (`setsid`, `docker compose up -d`) is not cleaned up.
- **Design thumbnails** use the same browser and script (with `--block-network`), but no repo preview command; see [designs.md](designs.md#mockup-thumbnails).
