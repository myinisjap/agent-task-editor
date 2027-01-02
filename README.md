# Agent Task Editor

> A self-hosted Kanban board where AI agents automatically work through tasks as they move across workflow columns.

Agent Task Editor lets you define custom workflows, assign AI agents to specific columns, and have those agents automatically dispatch, run, and report back — all tracked against your code repositories. Think of it as a CI pipeline, but driven by LLMs instead of scripts, with a human-in-the-loop approval gate wherever you want one.

Each task moves through a directed state machine (the *workflow*). When a task lands on a label that an AI agent is configured to handle, the dispatcher picks it up within 5 seconds, creates a run record, streams live logs to the UI, and transitions the task to the next label when the agent signals it's done. Human-gated transitions require an explicit Approve or Reject click before the task moves on.

![Tour: Board, a finished run's logs and diff, Home control room, Design tab with a mockup, Pipeline autonomy gate, and the Health page's provider CLIs](docs/img/hero-demo.gif)

---

## Features at a Glance

- **Kanban board** with drag-and-drop between columns
- **Per-label WIP limits** — optional column cap shown as `count / limit`, with an over-limit visual flag; opt-in hard mode makes the dispatcher hold new work back from a full column instead of piling up silently
- **Live log streaming** — agent stdout, tool calls, and tool results streamed in real time
- **Log replay** — reconnecting clients receive all prior logs for the current run
- **Per-task git worktrees** — concurrent agents on the same repo don't conflict
- **One-click PR URL** — pre-filled GitHub compare URL with task description and agent notes
- **Workflow editor** — create/edit labels, transitions, and trigger types; import/export YAML
- **Workflow chosen per task** — pick a workflow when creating each task (defaults to the "Default" workflow; other workflows are offered alphabetically); a repo's own workflow setting is only used as a fallback for automated task sources (GitHub issue import, scheduled tasks)
- **Agent config UI** — manage multiple AI configs, each targeting different workflow stages, referencing a reusable **Provider Config** (provider/model/API keys) that can be shared across agent configs and ad-hoc chat sessions
- **Chat tab** — a live, xterm-backed terminal in the browser running your provider's interactive CLI (`/chat`), one session per repo + provider config, each in its own git worktree; sessions survive disconnects so a refresh reattaches, and when `MCP_BOARD_PATH` is set (automatic in the Docker images) the session gets board tools for listing repos/workflows and creating tasks, so you can brainstorm a plan in chat and have it file the tickets — see [docs/board-mcp.md](docs/board-mcp.md)
- **Git diff viewer** — per-task branch diff against the base ref
- **Steer a running agent** — type a correction into the Steer box on Task Detail (or the `steer_run` board MCP tool) and the running agent is interrupted and continues in the same session with your note
- **Session resume** — re-runs on the same task continue the agent's previous conversation (`claude --resume`) with full prior context instead of starting cold; per-agent-config opt-out for stages that want fresh eyes
- **Reply to a waiting agent** — when an agent asks for help (`request_human`), answer with text and it continues in the same session, without moving the task
- **Inline diff review comments** — leave file/line-anchored comments on the diff; open comments are injected into every agent run's prompt until the agent resolves them via the `resolve_comment` MCP tool
- **File upload attachments** — attach images to tasks; copied into the agent's worktree under `.task_attachments/` and listed in the prompt, and passed visually to `codex_cli` (`--image`), `opencode` (`--file`) and `qwen_code` (`@path`)
- **GitHub PR state sync** — auto-sync task git state with GitHub PR state; once a PR is detected as merged, the task's local branch and worktree are automatically cleaned up
- **GitHub Issues import** — per repo, opt-in: open issues (optionally filtered by a label) are periodically imported as tasks, and (opt-in, independently) status is written back to the source issue as the imported task progresses — a comment when its PR opens, an `agent-in-progress` label when it first leaves `not_ready`, and the issue closed with a comment when the PR merges — see [docs/task-sources.md](docs/task-sources.md)
- **Task dependencies** — link tasks so one is not dispatched until another finishes (same workflow, cycles rejected); blocked cards show what they wait on, and the board MCP has `list_dependencies` / `add_dependency` / `remove_dependency`
- **Design workflow** — for changes too big to start coding straight away: a Designer agent writes a spec, HTML mockups and a task breakdown (`tasks.yaml`), a Design critic checks it, and you review it in the Design tab (markdown viewer, sandboxed mockup viewer at desktop/tablet/phone widths with thumbnails, compare revisions, line comments). Approving opens a panel to pick and edit the proposed tasks, which are created in a build workflow with their dependencies, file scopes and repos; the design can be saved to the repo as a docs PR or with the first task's PR, approved designs are locked, follow-up designs reference earlier ones, and Overview tracks build progress — see [docs/designs.md](docs/designs.md)
- **Multi-repo change sets** — one task can span several repos ("Also touches"): a parent in the primary repo plus a child per other repo, each with its own branch, verify run and PR. PRs are cross-linked, merge in dependency order, and the parent shows a Change set panel with a cost roll-up — see [docs/multi-repo.md](docs/multi-repo.md)
- **Recurring task schedules** — turn a task template into a cron job: fire a pre-filled task against a repo on a schedule (hourly/daily/weekly presets or raw cron), skipping a firing while a prior unfinished task from the same schedule is still open; can target `not_ready` (human review) or a live agent label for fully unattended maintenance loops, pairing with cost budgets as a safety net — see [docs/task-templates.md](docs/task-templates.md)
- **Needs you / review queue** — the Home panel lists everything waiting on you in Decide (approvals with diff size, cost, verify result and risk flags), Answer (agent questions) and Fix setup (login, toolchain, budget, PR conflicts, failed side effects, paused providers). Clicking a row opens a review popup (`/?task=<id>`, a bottom sheet on phones) with the review brief, Approve / Request changes, reply, retry, apply/discard and resume; the count badge is on Home. Two informational sections follow the queue — **Auto-approving** (pending policy approvals with a countdown, Hold or Review now) and **Approved for you today** (Undo, Should have asked) — neither counting toward the badge. `/inbox` redirects to Home
- **Pipeline** — a graph of the workflow showing who works each stage (agent, human gate, or a warning when a stage is unstaffed), with click-to-assign agents and a no-YAML graph editor (YAML stays available as the Advanced view); gates show their autonomy dial and open a per-gate panel for mode, guardrails, backtest, ask rules and step-down history; see [docs/workflows.md](docs/workflows.md)
- **Autonomy dial** — per-gate control over when a human is actually asked: **Always ask**, **Ask on flags** (approve unless the review brief raises a flag you picked, e.g. `migration`, `auth_or_security`, `tests_removed`) or **Auto**. Hard stops always ask — failed verification, a per-task "Always ask" override, or cost above the gate's cap. An auto-approval waits out a **hold window** (10m default) during which it shows on Home with a countdown and a **Hold** button, and stays undoable afterwards. Decisions are deterministic (computed from the review brief, never a second LLM) and recorded with their reasons in the label history. **Backtest** any proposed setting against the last 30 days before saving it, **ask rules** force a human decision for tasks matching path globs / type / size, and **Should have asked** turns one bad approval into a rule, a lesson and a send-back. After N escaped approvals in a window the server steps the gate down a notch on its own and never steps it back up — see [docs/workflows.md#autonomy-per-gate](docs/workflows.md#autonomy-per-gate)
- **Suggested ask rules** — pick a provider config on a gate and a model reads the gate's last 30 days of escapes and rejections and proposes new ask rules; proposals stay inert until you accept one, and the dial itself never asks a model (see [ADR 0040](docs/adr/0040-llm-proposes-autonomy-rules-never-decides.md))
- **Repo verify command** — an independent check (`go test ./...`, `npm test`, …) run in the task's worktree before an agent's success is accepted, with a per-label override; a passing result is reused when nothing changed since; see [docs/workflows.md#verify-commands](docs/workflows.md#verify-commands)
- **PRs: auto-merge, CI feedback and review replies** — per repo, opt in to merging a task's PR once checks pass (`when_green`); failed checks (with the failing step and a log excerpt) and merge conflicts send the task back to a PR-fix label; when an agent resolves a PR review comment it can reply on (and resolve) the review thread
- **Review any PR** — opt-in per repo: PRs opened by people or other tools get one agent review task whose findings are posted back to the PR
- **Review fan-out** — on large diffs a reviewer agent can run four focused passes (correctness, security, tests, conventions) aggregated into one pass/fail — see [docs/agents.md#review-fan-out](docs/agents.md#review-fan-out)
- **Preview screenshots** — a repo can define a preview command and routes; when a successful run that touched UI files lands on a human gate, desktop and phone screenshots are attached to the review
- **Repo lessons** — short, curated per-repo (or global) lessons injected into matching agent prompts; "Remember for this repo" turns a review note into one, and a Lesson distiller proposes new lessons from rejections, human replies, rework and CI failures (inert until accepted) — see [docs/lessons.md](docs/lessons.md)
- **Repo map** — an opt-in, generated and periodically refreshed guide to each repo's layout, build/test commands, key flows and traps, shown in the UI and given to planning agents — see [docs/repo-map.md](docs/repo-map.md)
- **Skills library** — add Agent Skills (paste a SKILL.md or upload a zip) under Settings → Skills and attach them to agent configs; they are copied into each provider's skills directory in the worktree — see [docs/skills.md](docs/skills.md)
- **Per-repo toolchains** — pin language versions per repo with `mise`/`uv` (auto-detected from the repo), with a Health warning when a pin drifts from the Node/Go versions your GitHub Actions use — see [docs/runtime.md](docs/runtime.md)
- **Agent config history and A/B experiments** — every behaviour-relevant edit to an agent config is versioned; run a candidate config on a share of tasks and compare first-pass success, rework and cost per arm
- **Fallback providers and usage limits** — an agent config can list fallback providers; when one account hits a rate or usage limit every config on that account is skipped until it resets, without using up the task's retries
- **Intake** — a deterministic possible-duplicates check on new tasks (plus an optional model check), signed inbound webhooks that create tasks via intake rules, and one-click automation recipes (CI red on main, weekly dependency updates, flaky test sweep, docs drift check) — see [docs/task-sources.md](docs/task-sources.md)
- **Home and Insights** — Home is a control room at `/` (replacing the old Overview): scene band, Needs you, Running now (with free worker slots), Today (spend vs the global cap, Claude usage) and a dispatch status pill. It updates live — a pink pulse and tint when something new needs you, a ticker of the last three events, the current tool call per running agent, done-today and verify pass rate, and a screen wake lock while the page is visible. Insights is a collapsed sidebar group with a Cost & Usage page (Claude rate-limit usage plus cost/token tracking by provider, day, and task) and an Agent Performance page (per-agent-config success rate, duration, retries)
- **Task priority** — low/normal/high/urgent priority per task; the dispatcher's pickup queue is ordered priority-first, then oldest-first, with an "N in queue" hint on cards waiting for a free worker
- **Provider health page and in-app sign-in** — Settings → Health lists every provider CLI (Claude, Codex, opencode, Qwen Code, Antigravity) with its version and sign-in status, even before an agent uses it (unused CLIs show as "Not in use"), plus the MCP sidecar, GitHub auth, repo base directory and runtime pins. **Sign in** opens the CLI's own login in a browser terminal (Claude, Codex, opencode, Antigravity), and **Use API key** stores a key in the provider config instead; auth-failure escalations and the paused-provider banner link straight to it
- **First-run onboarding checklist** — a dismissible setup checklist on the Board for unconfigured instances, sequencing add a repo → configure a provider → create an agent config → create your first task, checking each off live and surfacing failing readiness checks inline
- **Agent log retention and archive** — automatic pruning of old agent logs (keep days, check interval) is DB-backed and editable at runtime from the Health page. With archiving on, each run's logs are first written to a gzipped JSONL file under `LOG_ARCHIVE_DIR` (with its own retention) and stay downloadable from the run; design revisions are trimmed to the newest 10 per task — see [docs/backup.md#agent-log-retention](docs/backup.md#agent-log-retention)
- **Prometheus `/metrics` endpoint** — dispatcher/pool, run, cost/token, WebSocket, and GitHub-sync metrics, plus standard Go runtime metrics; gated by `METRICS_TOKEN`, or by the API tokens when API auth is on (`METRICS_PUBLIC=true` opts out)
- **Bearer token auth** — optional `API_TOKEN`, or multiple named tokens via `API_TOKENS` so human-triggered transitions record *who* approved them in the label history audit trail; WebSocket auth via short-lived, single-use tickets (`POST /ws-ticket`), (the old `?token=` query fallback was removed)
- **Command palette** — Cmd/Ctrl+K jumps to a task by title or id, creates a task, opens any page or runs an action; keyboard shortcuts throughout
- **Board MCP and remote connector** — the Chat tab, a local chat client (e.g. Claude Desktop) or an opt-in claude.ai remote connector (Google sign-in, `MCP_REMOTE_ENABLED=true`) can list, create, approve and move tasks, read designs, costs and run logs, and (with the `admin` profile) set up workflows, agents, repos, templates and schedules — see [docs/board-mcp.md](docs/board-mcp.md)
- **Docker Compose deployment** — prebuilt multi-arch GHCR images (amd64 and arm64, plus an `-all-cli` variant with every provider CLI preinstalled); a single `./run.sh` to run everything
- **Installable as a PWA** — add the board to your phone's home screen for quick access
- **Browser notifications when a human is needed** — opt-in (off by default; enable from the sidebar); fires whenever an agent calls the `request_human` MCP tool, or a task lands on a label only a human can move it out of, driven by the existing WebSocket event stream, no extra backend or push infrastructure required
- **Outbound webhook notifications when a human is needed** — optional `NOTIFY_WEBHOOK_URL` POSTs the same class of signal (plus cost-budget warnings/trips) to an external URL, e.g. a Slack/Discord/ntfy relay, so you don't need a tab open — see [docs/websocket.md#outbound-webhook](docs/websocket.md#outbound-webhook)

See [docs/overview.md](docs/overview.md) for the full concepts and architecture reference.

---

## Screenshots

| | |
|---|---|
| **Board** — drag-and-drop Kanban across workflow columns | **Task detail** — live agent logs as they stream in |
| ![Board](docs/img/board.png) | ![Task detail with live logs](docs/img/task-logs.png) |
| **Diff viewer** — per-task diff, inline review comments, and the autonomy decision banner | **Workflow editor** — visual + YAML, edit labels and transitions |
| ![Diff viewer with inline comment](docs/img/diff-viewer.png) | ![Workflow editor](docs/img/workflow-editor.png) |
| **Home** — the control room: needs-you queue, auto-approving countdown, running agents and today's spend | **Health** — provider and infrastructure readiness checks |
| ![Home](docs/img/dashboard.png) | ![Health page](docs/img/health.png) |
| **Autonomy dial** — per-gate mode, guardrails, backtest, ask rules and step-down history | **Should have asked** — turn one bad auto-approval into a rule, a lesson and a send-back |
| ![Autonomy gate panel](docs/img/autonomy-gate.png) | ![Should have asked dialog](docs/img/should-have-asked.png) |

---

## Quick Start

Run from prebuilt, multi-arch (amd64 + arm64) images — no Go/Node toolchain, no
local build, and no full source checkout required:

```bash
curl -fsSL https://raw.githubusercontent.com/myinisjap/agent-task-editor/main/install.sh | bash
# or pin a release:  ATE_VERSION=v1.3.0 ./run.sh   (after install.sh has run once)
```

This downloads `run.sh` and the two Compose files it needs into
`./agent-task-editor` and starts the stack — nothing else from the repo. Prefer
`git clone` instead if you want the source (e.g. to build locally or
contribute):

```bash
git clone https://github.com/myinisjap/agent-task-editor
cd agent-task-editor
./run.sh
```

`run.sh` injects the runtime env vars for you (repo mount, GitHub token, Claude
auth, optional SSL bypass) and starts [`docker-compose.release.yml`](docker-compose.release.yml),
which references the published images:

- `ghcr.io/myinisjap/agent-task-editor-backend`
- `ghcr.io/myinisjap/agent-task-editor-frontend`

Prefer plain Compose? `ATE_VERSION=v1.3.0 docker compose -f docker-compose.release.yml up -d`.

Want the Codex/Qwen/Opencode/Antigravity CLIs preinstalled instead of building them yourself (see below)? Pass `--all-cli` to run the `-all-cli` backend image variant published alongside each release:

```bash
./run.sh --all-cli
```

Open **http://localhost:5173** in your browser.

`run.sh` also takes `stop`, `restart`, `pull`, `logs` (tails the backend),
`login` (runs `claude login` inside the container), and `shell` (drops into
the backend container), `backup [file]` and `restore [--yes] <file>` (database
snapshot and checked restore, see [docs/backup.md](docs/backup.md)). Run `./run.sh --help` any time for the subcommand/flag
list — it doesn't print env vars, so here's what `run.sh` itself reads
(export them, or put them in `agent-task-editor/.env`):

| Variable | Default | Purpose |
|---|---|---|
| `REPO_BASE_DIR` | `/tmp/repos` (warns) | Host directory containing the repos agents work in — set this to your real projects dir |
| `ATE_VERSION` | `latest` | Image tag to pull, e.g. `v1.3.0` |
| `ATE_CLI_SUFFIX` | _(empty)_ | Set to `-all-cli` to use the Codex/Qwen/Opencode/Antigravity-preinstalled backend image (or just pass `--all-cli`) |
| `GH_TOKEN` | _(from `gh auth token`)_ | GitHub token for all GitHub API calls (PR sync, issue import, PR creation); `GITHUB_TOKEN` is also accepted, and it is auto-detected if the `gh` CLI is logged in. `GITHUB_API_URL` overrides the API base (GitHub Enterprise) |
| `TRAEFIK_HOST` | _(empty)_ | If set, also loads `docker-compose.traefik.yml` to expose the app behind Traefik |
| `INSECURE_SKIP_SSL_VERIFY` | `false` | Set `true` to disable SSL verification (git/npm/Node) behind a corporate TLS proxy |
| `SSL_CA_CERT_PATH` | _(empty)_ | Path to a corporate CA `.pem` file to trust instead — safer alternative to `INSECURE_SKIP_SSL_VERIFY` |

Backend app config (`API_TOKEN`, etc.) is a separate set — see
[Key Environment Variables](#key-environment-variables) below.

> **Repo file ownership.** The backend container remaps its runtime user to your
> host user (`PUID`/`PGID`) at startup, so files agents write to bind-mounted
> repos are owned by you, not root. `run.sh` and `dev.sh` set these from
> `id -u`/`id -g` automatically; with plain Compose, export `PUID`/`PGID` or
> accept the `1000:1000` default. No rebuild needed.

Releases and their notes are on the
[Releases page](https://github.com/myinisjap/agent-task-editor/releases); see
[CHANGELOG.md](CHANGELOG.md) for the full history. Contributors add a
fragment under `changelog.d/` instead of editing CHANGELOG.md; see
[changelog.d/README.md](changelog.d/README.md).

### Mount the Claude CLI (if using the `claude` provider)

The default `docker-compose.yml` shares your existing Claude auth with the container:

```yaml
volumes:
  - ${HOME}/.claude:/home/node/.claude   # auth credentials
```

The `claude` CLI binary itself is baked into the backend image — you don't need to mount it from the host. You do need to authenticate on your host machine (`claude login`) so the credentials are present at `~/.claude` before starting the stack.

### Build args: optional CLI providers, SSL verification

Unlike `claude` (installed unconditionally), the Codex CLI (`codex_cli` provider), Qwen CLI (`qwen_code` provider), Opencode CLI (`opencode` provider) and Antigravity CLI (`antigravity` provider) are **not** installed in the default backend image — they're gated behind build args so the image doesn't grow for users who don't need them:

```bash
INSTALL_CODEX_CLI=true INSTALL_QWEN_CLI=true INSTALL_OPENCODE_CLI=true INSTALL_AGY_CLI=true docker compose build
```

Running from prebuilt images instead of building locally? Every release also publishes a backend image with all four CLIs (Codex, Qwen, Opencode, Antigravity) preinstalled, tagged with an `-all-cli` suffix (e.g. `ghcr.io/myinisjap/agent-task-editor-backend:latest-all-cli`). Run it with `./run.sh --all-cli`, or set `ATE_CLI_SUFFIX=-all-cli` if you're driving `docker-compose.release.yml` directly. It is the regular backend image plus those CLIs, built from the Dockerfile's `all-cli` target (`docker build --target all-cli ./backend` builds it locally).

`INSECURE_SKIP_SSL_VERIFY=true` is also available (see `backend/Dockerfile`) to disable SSL verification for git/npm/Node.js behind a corporate TLS proxy. For a safer alternative, set `SSL_CA_CERT_PATH=/path/to/ca.pem` to trust a specific CA instead — it's bind-mounted into the container and wired into git/npm/Node via `GIT_SSL_CAINFO`/`NODE_EXTRA_CA_CERTS`/`SSL_CERT_FILE`. It is also passed to the image builds as a BuildKit secret, so build-time downloads verify against it too (if the `.pem` is outside the project directory, compose asks you to allow reading it; non-interactive builds need `COMPOSE_BAKE=false`). See [docs/providers/codex_cli.md](docs/providers/codex_cli.md), [docs/providers/qwen_code.md](docs/providers/qwen_code.md) and [docs/providers/opencode.md](docs/providers/opencode.md) for authentication setup once installed.

### Mount your repositories

Agents run with their working directory set to the registered repo path. Add a volume for the projects you want agents to access:

```yaml
volumes:
  - /path/to/your/projects:/repos:rw
```

Then set `REPO_BASE_DIR=/repos` in the backend environment to prevent agents from accessing paths outside that subtree.

See [docs/getting-started.md](docs/getting-started.md) for the full setup guide, all environment variables, and local development instructions.

---

## First Steps After Startup

1. **Register a repository** — Repos → Add Repo. Enter the local filesystem path agents should work in.
2. **Create a provider config** — Settings → Providers → New Provider Config. Select a provider, enter a model, and add any required env vars/API keys. Provider configs are reusable — the same one can back multiple agent configs and/or chat sessions.
3. **Sign in to the provider CLI** — Settings → Health → **Sign in** on the CLI's row (or **Use API key**), if it isn't signed in already.
4. **Create an agent config** — Pipeline → Agents → New Agent. Select the provider config you just created, set target labels (e.g. `["plan", "work"]`), and optionally write a system prompt.
5. **Create a task** — Board → New Task. Select the repo and fill in the title and description.
6. **Move it to `plan`** — drag it or use the label selector. The dispatcher picks it up within 5 seconds.
7. **Watch the logs** — click the task to open the detail view; logs stream live as the agent works.

---

## Agent Provider Comparison

Five providers are available (`anthropic` and `llm` were removed in v0.17.0 — see [docs/providers/](docs/providers/)). Choose based on your auth setup, billing preference, and tool requirements.

| Provider | Auth Required | CLI Dependency | Built-in Tools | Label Transitions | Notes |
|---|---|---|---|---|---|
| **`claude`** | Claude subscription (authenticated via `~/.claude`, or the Health page **Sign in** button) or `ANTHROPIC_API_KEY` | ✅ `claude` CLI must be installed & authenticated on the host/container | `Edit`, `Read`, `Bash` + MCP tools | ✅ via MCP sidecar (`MCP_SERVER_PATH` must be set) | Without MCP, runs always complete with no label transition. Dangerous env vars (`PATH`, `LD_PRELOAD`, `HOME`, `SHELL`, etc.) are blocked for security. |
| **`opencode`** | Provider-specific (`opencode auth login`, the Health page **Sign in** button, or an API key) | ✅ `opencode` binary must be installed (see `INSTALL_OPENCODE_CLI` build arg) | opencode's built-in tools + MCP tools | ✅ via MCP sidecar, passed inline in `OPENCODE_CONFIG_CONTENT` | A text `OUTCOME:` marker is kept as a fallback. Authoritative cost from opencode's own step events. |
| **`qwen_code`** | Qwen auth (configured in `qwen` CLI) or an API key (Health page **Use API key**) | ✅ `qwen` binary must be installed (see `INSTALL_QWEN_CLI` build arg) | `Edit`, `Write`, `Read`, `Bash`, `Glob`, `Grep` + MCP tools | ✅ via MCP sidecar (`MCP_SERVER_PATH` must be set) | Same MCP setup as the `claude` provider. |
| **`codex_cli`** | ChatGPT account login (Health page **Sign in**, or `codex login`) or `OPENAI_API_KEY` | ✅ `codex` CLI must be installed (see `INSTALL_CODEX_CLI` build arg) | Codex's built-in tools + MCP tools | ✅ via MCP sidecar (`MCP_SERVER_PATH` must be set) | MCP wired via per-run `-c mcp_servers.*` config overrides. Runs fully unsandboxed/unattended (`--dangerously-bypass-approvals-and-sandbox`); command allowlist/denylist not enforced — Codex's own sandbox/approval system is bypassed instead. Cost is estimated from token counts via the pricing table. |
| **`antigravity`** | Google sign-in (Health page **Sign in** button, or `docker compose exec -u agent backend agy login --no-browser`) or `GEMINI_API_KEY` | ✅ `agy` CLI must be installed (see `INSTALL_AGY_CLI` build arg) | agy's built-in tools + MCP tools | ✅ via per-run workspace `.agents/mcp_config.json` (`call_mcp_tool`) | Text `OUTCOME:` marker kept as fallback. Verified on agy 1.6.3; see [docs/providers/antigravity.md](docs/providers/antigravity.md) |

### Key limitations to be aware of

- **`claude` without MCP** — If `MCP_SERVER_PATH` is not set, the agent has no way to call `signal_complete` or `request_human`. Every run will finish with status `completed` but the task label will **not** change. Always build and configure the MCP sidecar when using the `claude` provider.
- **Per-provider capability gaps** (allowlists, effort, permission mode, image attachments, cost accuracy) are listed in the generated table in [docs/agents.md](docs/agents.md).
- **`claude` env var restrictions** — The `env` field on a provider config cannot override system-critical variables (`PATH`, `LD_PRELOAD`, `HOME`, `SHELL`, and others). Attempts are blocked and logged as warnings.

---

## Supported Languages

Agent shell commands run inside the **backend** Docker container, against your bind-mounted repos — so the languages agents can build/test are whatever's installed in `backend/Dockerfile`'s runtime image. Out of the box that's **Go 1.27** and **Node.js 26 / npm** (covering Vite/React/TypeScript projects), plus `git`, `gh`, `bash`, and `build-essential` for cgo/native-module compilation. The image also ships `mise` and `uv`, so a repo can pin its own Node/Go/Python/… versions per repo instead (see [docs/runtime.md](docs/runtime.md)). To add another language/compiler to the image itself (Rust, Java, Ruby, etc.), edit the final stage of `backend/Dockerfile` and rebuild — see [docs/getting-started.md](docs/getting-started.md#supported-languages--extending-the-toolchain) for step-by-step instructions and caveats.

---

## Security

> **This tool executes arbitrary shell commands by design.** AI agents run `Bash` (claude provider, or the equivalent shell tool of the other providers) with full shell access as the server user. The security boundary is the container and the `REPO_BASE_DIR` mount — not the application itself.

**Default settings are for localhost only.** Before exposing this to any non-localhost network:

- [ ] Set `API_TOKEN` (or `API_TOKENS` for named, per-actor tokens — recommended so approvals are attributable in the audit trail) — without it, anyone who can reach port 8080 can create repos, dispatch agents, and run shell commands
- [ ] Set `REPO_BASE_DIR` — without it, agents can be pointed at any path on the host
- [ ] Set `CORS_ORIGINS` to your actual origin instead of `*` (both compose files read it from `.env`; it defaults to `http://localhost:5173`)
- [ ] Run behind a reverse proxy or VPN; do not expose port 8080 directly to the internet

`docker-compose.yml`/`docker-compose.release.yml` publish the backend (`8080`) and frontend
(`5173`) ports on `127.0.0.1` by default, so the stack is only reachable from localhost out of
the box. Set `ATE_BIND_ADDR=0.0.0.0` in `.env` (or the environment) to publish on all
interfaces — only do this alongside `API_TOKEN` and `CORS_ORIGINS` above.

Even on localhost, a web page open in your browser can try to reach the API. Without a token the
backend therefore rejects cross-origin state-changing requests (`Origin` must be in `CORS_ORIGINS`
or same-origin), non-JSON request bodies, and unexpected `Host` headers (DNS rebinding). If you
reach an unauthenticated instance by a custom hostname, add it to `ALLOWED_HOSTS`.

---

## Key Environment Variables

| Variable | Default | Description |
|---|---|---|
| `API_TOKEN` | _(empty)_ | Bearer token for API auth; empty = no auth required |
| `API_TOKENS` | _(empty)_ | Named bearer tokens (`name1:token1,name2:token2`) — resolves to an actor name recorded in the label history audit trail; see [docs/getting-started.md](docs/getting-started.md#authentication) |
| `METRICS_TOKEN` | _(empty)_ | Dedicated bearer token for `GET /metrics`; empty = API token(s) required when API auth is configured, else open |
| `METRICS_PUBLIC` | `false` | `true` leaves `GET /metrics` unauthenticated even when API auth is configured |
| `REPO_BASE_DIR` | _(empty)_ | Restrict repo registration to paths under this directory |
| `MCP_SERVER_PATH` | _(empty)_ | Path to the `mcp-server` binary; required for label transitions with the `claude` provider |
| `MAX_WORKERS` | `5` | Maximum number of concurrent agent runs |
| `MAX_DAILY_COST_USD` | `0` (unlimited) | Global cap on total recorded spend per UTC calendar day, across every task/provider; once reached, the dispatcher stops starting new runs system-wide until the next UTC day — see [docs/agents.md#global-cost-ceiling](docs/agents.md#global-cost-ceiling) |
| `MAX_MONTHLY_COST_USD` | `0` (unlimited) | Same as above, per UTC calendar month |
| `GITHUB_WEBHOOK_SECRET` | _(empty, disabled)_ | Enables `POST /api/v1/github/webhook` (HMAC-SHA256 signed) for instant PR-state refresh; polling remains the fallback — see [docs/task-sources.md](docs/task-sources.md#github-webhook-optional) |
| `SHUTDOWN_DRAIN_TIMEOUT` | `60s` | On SIGTERM, how long in-flight runs may finish before the rest are cancelled and marked `interrupted` (not `failed`); `0` = no drain — see [docs/getting-started.md](docs/getting-started.md) |
| `NOTIFY_WEBHOOK_URL` | _(empty, disabled)_ | Target URL for outbound "task needs a human" notifications — see [docs/websocket.md#outbound-webhook](docs/websocket.md#outbound-webhook) |

See [docs/getting-started.md](docs/getting-started.md) for the full variable reference.

---

## Local Development

The fastest path is the dev helper script:

```bash
./dev.sh dev   # starts backend + frontend + builds the MCP sidecar
```

Or run services individually:

```bash
# Backend (Go 1.27.5+)
cd backend && go run ./cmd/server

# Frontend (Node 26+)
cd frontend && npm install && npm run dev

# MCP sidecar (needed for claude provider label transitions)
cd backend && go build -o mcp-server ./cmd/mcp-server
```

Run the same checks as CI (lint, build, tests, generated-code drift, coverage floors) with `scripts/ci-check.sh`, or `scripts/ci-check.sh --fast` for the quick variant.

---

## Documentation

| Doc | Description |
|---|---|
| [docs/overview.md](docs/overview.md) | Core concepts, architecture diagram, default workflow |
| [docs/getting-started.md](docs/getting-started.md) | Installation, environment variables, local dev setup |
| [docs/workflows.md](docs/workflows.md) | State machine format, labels, transitions, YAML import/export, verify commands, autonomy per gate |
| [docs/designs.md](docs/designs.md) | Design workflow: spec, mockups and task breakdown, reviewed in the Design tab and approved into build tasks |
| [docs/multi-repo.md](docs/multi-repo.md) | Multi-repo change sets: per-repo children, cross-linked PRs, merge order |
| [docs/agents.md](docs/agents.md) | Providers, dispatcher, worker pool, run lifecycle, prompt construction |
| [docs/providers/](docs/providers/) | Per-provider deep-dives — `claude`, `codex_cli`, `opencode`, `qwen_code`, `antigravity` |
| [docs/task-sources.md](docs/task-sources.md) | GitHub Issues import and write-back, intake rules and webhooks, PR review, auto-merge, GitHub webhook |
| [docs/task-templates.md](docs/task-templates.md) | Task templates and recurring cron-scheduled task creation |
| [docs/lessons.md](docs/lessons.md) | Repo lessons injected into agent prompts, and the Lesson distiller |
| [docs/repo-map.md](docs/repo-map.md) | Generated, refreshed codebase guide for planning agents |
| [docs/skills.md](docs/skills.md) | Skills library and per-provider materialization |
| [docs/runtime.md](docs/runtime.md) | Per-repo agent toolchains via `mise`/`uv` |
| [docs/api.md](docs/api.md) | Full REST API endpoint reference |
| [docs/mcp-tools.md](docs/mcp-tools.md) | MCP sidecar tool reference (for `claude`, `qwen_code`, `codex_cli`, `opencode` and `antigravity`) |
| [docs/board-mcp.md](docs/board-mcp.md) | Board MCP tools: in-app chat, a local chat client, or the claude.ai remote connector |
| [docs/websocket.md](docs/websocket.md) | Live log streaming WebSocket protocol |
| [docs/backup.md](docs/backup.md) | Backup, restore, continuous replication, and agent log retention/archive |
| [docs/adr/](docs/adr/README.md) | Architecture Decision Records |
| [docs/screenshots.md](docs/screenshots.md) | How to regenerate the README/docs screenshots and hero GIF |

---

## License

MIT — see [LICENSE](LICENSE).
