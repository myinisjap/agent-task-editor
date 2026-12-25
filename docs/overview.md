# Agent Task Editor — Overview

Agent Task Editor is a self-hosted Kanban-style task board where AI agents automatically work through tasks as they move across workflow columns. You define the workflow, assign AI agents to specific columns, and the system dispatches, runs, and tracks every agent invocation against your code repositories.

![Board](img/board.png)

## Core Concepts

### Tasks
A task is the unit of work — it has a title, a description, a type (e.g. `feature`, `bug`, `chore`), and a **label** that represents its current position in the workflow. Tasks are always associated with a repository and a workflow.

The workflow is chosen **per task**, independently of the repo, at creation time (in the "New Task" modal, or via the `workflow_id` field on `POST /tasks` / the `create_task` MCP tool). If no workflow is specified, the task defaults to the workflow named "Default" (falling back to the alphabetically-first workflow if "Default" doesn't exist); other workflows are offered alphabetically in the picker. A repo also carries its own optional `workflow_id` setting, but that is only consulted by automated task sources that have no interactive workflow picker — GitHub issue import and scheduled/recurring tasks (see [task-sources.md](task-sources.md) and [task-templates.md](task-templates.md)).

Additional task fields:
- `branch` — the git branch provisioned for this task (`ate-<slug>-<id>`)
- `worktree_path` — path to the per-task git worktree (empty if not yet provisioned or already torn down)
- `base_ref` — the ref the branch was forked from (used for diff computation)
- `agent_notes` — persistent markdown notes written by agents across runs; injected into each new run's prompt
- `source` / `source_ref` — where the task was created from: `github` / `owner/repo#123` for GitHub Issues imports (see [task-sources.md](task-sources.md)), or `schedule` / `<schedule id>#<run marker>` for a fired task schedule (see [task-templates.md](task-templates.md)); empty for manually created tasks

### Workflows
A workflow is a directed state machine composed of **labels** (columns) and **transitions** (allowed moves between them). Each transition has a `trigger_type`:

- `agent` — an AI agent may execute this transition automatically
- `human` — only a human clicking Approve/Reject in the UI may execute it
- `both` — either can trigger it

Labels carry flags:
- `agent_ignore` — agents may not send tasks here (useful for parking spots like `not_ready`) (except a design workflow's `design_gate` label, which agents may enter but are never dispatched on)
- `is_terminal` — the task is finished; no further transitions apply (e.g. `done`)

Human-gated transitions carry a `path` (`success` or `failure`); Approve follows `success` and Reject follows `failure`.

### Default Workflow
The server seeds a default workflow on first run:

```
not_ready → plan → review-plan → work → testing → agent-review → review → done
```

Key behaviour:
- `not_ready → plan` requires human approval
- `plan → review-plan` is agent-triggered (dispatch kicks off automatically)
- `review-plan → work` (approved) and `review-plan → plan` (rejected) require human approval
- `review → done` (approved) and `review → work` (rejected) require human approval
- Feedback loops exist: `testing`, `agent-review`, and `review` can all move a task back to `work` on failure
- `not_ready` has `agent_ignore = true` — nothing runs while a task is parked there, and no transition routes back into it automatically

### Agent Configs
An agent config binds a set of labels to a specific AI provider with its settings (model, system prompt, token limits, timeout, extra env vars). When the dispatcher finds a task on one of those labels it creates an agent run using that config.

### Repositories
A repository is a local directory path registered in the system. Agents run with their working directory set to the repo path. Optionally, `REPO_BASE_DIR` restricts which paths can be registered.

### Git Worktrees
Each task gets its own git branch (`ate-<slug>-<id>`) provisioned in a separate git worktree the first time an agent is dispatched. This means:
- Concurrent agents working on the same repo don't conflict with each other
- Each agent has a clean, isolated view of the codebase
- When a task reaches a terminal label, the worktree is torn down (branch is preserved for PR review)

### Agent Notes
Tasks carry an `agent_notes` field — persistent markdown that agents write via `update_task_notes`. Notes survive across multiple runs and are injected at the top of each new run's prompt under `"NOTES FROM PRIOR AGENT:"`. This is how agents in a multi-step workflow hand off context to each other.

### Run Stored Info
Agents can call `store_info` to persist a summary of what they did. This content is stored in the agent run record and displayed in the task detail view in the UI after the run completes. Unlike `agent_notes` (which carry forward to the next agent), stored info is per-run.

### Agent Runs
Each time an agent is dispatched for a task, an **agent run** record is created. Runs have statuses: `pending → running → completed | failed | waiting_human | cancelled` (`cancelled` results from the run-cancel kill switch). Live stdout/tool call output is streamed over WebSocket and persisted to the database for replay on reconnect.

## Architecture

```
Browser ──── REST + WebSocket ──── Backend (Go)
                                       │
                               ┌───────┴────────┐
                               │                │
                          Dispatcher          Worker Pool
                          (5-sec sweep)      (N goroutines)
                               │                │
                          SQLite DB        Agent Provider
                                          ┌──────────────────┐
                                          │ ClaudeRunner      │ (claude CLI + MCP)
                                          │ OpencodeRunner    │ (opencode CLI + MCP)
                                          │ QwenRunner        │ (qwen CLI + MCP)
                                          │ CodexRunner       │ (codex CLI + MCP)
                                          │ AntigravityRunner │ (agy CLI + MCP)
                                          └──────────────────┘
```

The dispatcher polls the database every 5 seconds for tasks whose label matches an agent config. It creates a run record, marks the task's `active_agent_run_id`, and submits the job to the bounded worker pool. The pool streams logs to the WebSocket hub as they arrive and persists them to SQLite in batched transactions.

## Features at a Glance

- **Kanban board** with drag-and-drop between columns; empty columns auto-narrow, terminal columns collapse to a count, and an optional "Group by repo" toggle shows one swimlane per repo
- **Per-label WIP limits** — optional `count / limit` cap per column with an over-limit visual flag; opt-in hard mode makes the dispatcher hold new work back from a full column instead of piling up silently (see `docs/workflows.md`)
- **Live log streaming** — agent stdout, tool calls, and tool results streamed in real time
- **Log replay** — reconnecting clients receive all prior logs for the current run
- **Per-task git worktrees** — concurrent agents on the same repo don't conflict
- **One-click PR URL** — pre-filled GitHub compare URL with task description and agent notes
- **Workflow editor** — create/edit labels, transitions, trigger types; import/export YAML
- **Agent config UI** — manage multiple AI configs each targeting different workflow stages
- **Git diff viewer** — per-task branch diff against the base ref
- **Session resume** — re-runs on the same task continue the agent's previous
  conversation (`claude --resume`) with full prior context instead of starting
  cold; per-agent-config opt-out for stages that want fresh eyes
- **Steer a running agent** — the Steer box on Task Detail (or the `steer_run`
  board MCP tool) interrupts a running agent and continues its session with
  your note — see [agents.md](agents.md)
- **Reply to a waiting agent** — when an agent asks for help (`request_human`),
  answer with text and it continues in the same session, without moving the task
- **Browser notifications when a human is needed** — opt-in (off by default,
  enabled from the sidebar); fires on `request_human`/budget-exhaustion
  (`task.needs_human`) and when a task lands on a label only a human can move
  it out of, all driven client-side off the existing WebSocket stream — see
  [websocket.md](websocket.md#client-side-behaviour)
- **Inline diff review comments** — leave file/line-anchored comments on the diff; open comments are injected into every agent run's prompt until the agent resolves them via the `resolve_comment` MCP tool (resolutions show up threaded in the diff viewer)
- **File upload attachments** — attach images to tasks; copied into the agent's worktree under `.task_attachments/` and listed in the prompt so the agent can read them, and passed visually via `--image` on `codex_cli`, `-f` on `opencode`, `@path` on `qwen_code`, and `read_file` on `antigravity` (see [providers/](providers/) § Image Attachments)
- **GitHub PR state sync** — auto-sync task git state with GitHub PR state; once
  a PR is detected as merged, the task's local branch (and any leftover
  worktree) are automatically cleaned up (remote branches are left untouched)
- **GitHub Issues import** — per repo, opt-in: open issues (optionally filtered
  by a label like `agent-ok`) are periodically imported as tasks, with a link
  back to the issue and dedupe on re-sweeps; a second, independent per-repo
  opt-in (`issue_writeback_enabled`) writes task status back to the source
  issue — a comment when its PR opens, an `agent-in-progress` label when it
  first leaves `not_ready`, and the issue closed with a comment when the PR
  merges — see [task-sources.md](task-sources.md)
- **Task dependencies** — order tasks so one is not dispatched until another finishes (same workflow, no cycles) — see [api.md](api.md) and [board-mcp.md](board-mcp.md)
- **Design workflow** — a Designer agent writes a spec, HTML mockups and a task breakdown, a Design critic checks it, and you review it in the Design tab (sandboxed mockup viewer, revision compare, comments) and approve it into build tasks with dependencies — see [designs.md](designs.md)
- **Multi-repo change sets** — one task across several repos, with a child task, branch, verify run and PR per repo, cross-linked PRs and ordered merges — see [multi-repo.md](multi-repo.md)
- **Autonomy per gate** — Always ask / Ask on flags / Auto per human gate, with hard stops, a hold window, backtest, ask rules, "Should have asked", automatic step-down, and model-proposed ask rules that stay inert until accepted — see [workflows.md](workflows.md#autonomy-per-gate)
- **PR automation** — opt-in auto-merge when green, CI failure and merge-conflict feedback routed to a PR-fix label, replies on PR review threads, and agent reviews of PRs ATE did not write — see [task-sources.md](task-sources.md)
- **Repo lessons, repo map and skills** — curated lessons injected into prompts (with a distiller that proposes new ones), a generated codebase guide for planners, and a skills library materialized per provider — see [lessons.md](lessons.md), [repo-map.md](repo-map.md), [skills.md](skills.md)
- **Per-repo toolchains** — `mise`/`uv` version pins per repo, warned on when they drift from CI — see [runtime.md](runtime.md)
- **Task templates & recurring schedules** — reusable pre-filled title/description/type snippets for recurring shapes of work; a schedule fires a template as a new task on a repo on a cron expression (hourly/daily/weekly presets or raw cron), skipping a firing while an open task from a prior firing of the same schedule still exists — see [task-templates.md](task-templates.md)
- **Needs you / review popup** — Home's "Needs you" panel lists everything waiting on you in three sections named by what you do: **Decide** (approvals at human gates, with the brief's summary, diff size, cost, verify result, risk flags and preview count; Approve / Request changes; held source-issue edits), **Answer** (agent questions that take a reply) and **Fix setup** (login/toolchain/budget escalations, PR conflicts, failed side effects, paused providers). Two informational sections follow: **Auto-approving** (pending policy approvals with a countdown; Hold or Review now, `h` holds) and **Approved for you today** (last 24h; Undo, Should have asked). They never count toward the shared count, which the nav badge, tab badge and Home use. Clicking a row opens a review popup (a bottom sheet on phones) headed "Needs you · i of n" with the review brief, files and screenshots, Approve / Request changes, reply, retry, apply/discard or resume, and an Open full page link. `j`/`k` or arrows move, `a` approves, `r` requests changes (or focuses the reply), `Enter`/`o` opens the task, `Esc` closes the note, then the popup. The popup advances after each action of yours and shows "All clear" (closing after ~1.5s) when the queue empties. A reply or request-changes note you typed is kept while the app is open: it comes back when you reopen the popup for that task (a reply is kept per question, so it never shows on a newer one), and is cleared once sent; a reload drops it. It never switches by itself: if the open item is resolved elsewhere (another tab, someone else), the popup stays on it with a "resolved elsewhere" notice, keeps any text you typed so you can copy it, and offers Next. Single-key shortcuts are ignored for a moment after you type in a text field, right after the selection changes, on key repeat and with modifier keys. Approve and Request changes send the gate you were looking at, so an item that has already moved is refused rather than acted on. `/?task=<id>` is a deep link and Back closes the popup; `/inbox` and `/inbox?task=<id>` redirect to Home. The popup, the Task page reply panel and the list (as a one-line snippet) show the agent's open question, or the reason for a system escalation, and say so when the agent gave no text.
- **Home** — the control room at `/` (`/dashboard` redirects here; `/` goes to the Board until first-run setup is complete): a scene band ("Agent working" counts only tasks whose agent is running, the rest of the agent stages show as waiting; "Workers n / m" uses the real `MAX_WORKERS`; Office / Robots show one worker per real task: hover for its title and status, click to open it; Factory shows counts; collapsing to a pipeline strip on short or narrow screens, human gates in pink), a **Needs you** panel, **Running now** (with free worker slots and per-repo concurrency), **Today** (spend vs the global cap, Claude usage) and a dispatch status pill. Insights pages: Cost & Usage at `/dashboard/usage` (Claude rate-limit usage, plus cost/token tracking by provider, day, and task) and Agent Performance at `/dashboard/performance` (per-agent-config success rate, duration, retries). Board cards show a "Needs you" badge for the same set as Home. The page is live: a pink pulse and tint when something new needs you, a ticker of the last three events, the current tool call per running agent, done-today and verify pass rate, and a screen wake lock while visible.
- **Navigation** — the sidebar shows Home (with the needs-you badge), Board, Chat, Pipeline (Workflow + Agents tabs), Repos and Settings (Providers, Pricing, Intake Rules, Templates, Lessons, Skills, Health tabs, e.g. `/settings/pricing`); Cost & Usage and Performance live under a collapsed Insights group. Pre-existing URLs such as `/workflow` or `/health` redirect to the new tab locations.
- **Provider health page** (Settings → Health) — every provider CLI (Claude, Codex, opencode, Qwen Code, Antigravity) with version and sign-in status, even before an agent uses it, plus the MCP sidecar, GitHub auth, repo base directory and runtime pins. **Sign in** runs the CLI's login in a browser terminal, and **Use API key** stores a key on the provider config instead. The page also holds the agent log retention settings, including archiving logs to gzipped files before they are deleted (see [backup.md](backup.md#agent-log-retention))
- **Command palette** — Cmd/Ctrl+K to jump to a task, create one, open any page or run an action
- **Board MCP** — list, create and move tasks from the Chat tab, a local chat client, or an opt-in claude.ai remote connector — see [board-mcp.md](board-mcp.md)
- **Bearer token auth** — optional `API_TOKEN`, or multiple named tokens via `API_TOKENS` so human-triggered transitions (approve/reject/move label) record *who* performed them in the `task_label_history` audit trail (`GET /tasks/{id}/label-history`); WebSocket auth via short-lived single-use tickets (`POST /ws-ticket`)
- **Docker Compose deployment** — prebuilt multi-arch images (plus an `-all-cli` variant with every provider CLI); `./run.sh` or a single `docker compose up` to run everything

## Screenshots

**Task detail with live logs**

![Task detail with live logs](img/task-logs.png)

**Diff viewer with an inline review comment**

![Diff viewer with inline comment](img/diff-viewer.png)

A half-written diff comment is kept per task, file and line range while the app is open (Esc, clicking another line or switching tabs keep it; a "Draft" tag marks the line so you can continue). **Save comment** or **Cancel** clears it. New Task asks "Discard this task?" before Esc, a click outside, × or Cancel throws away typed text or attachments (not after a successful create).

**Workflow editor**

![Workflow editor](img/workflow-editor.png)

**Home**

![Dashboard](img/dashboard.png)

**Cost & Usage**

![Cost & Usage](img/dashboard-usage.png)

**Agent Performance**

![Agent Performance](img/dashboard-performance.png)

**Health**

![Health page](img/health.png)

**Chat**

![Interactive chat terminal](img/chat.png)
