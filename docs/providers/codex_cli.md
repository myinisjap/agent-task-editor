# Provider: `codex_cli`

The `codex_cli` provider runs OpenAI's Codex CLI (`codex exec`) in non-interactive mode. Like `qwen_code`, it supports the task-editor MCP sidecar, but Codex has its own JSON event schema and a fundamentally different, arguably stronger, command-execution safety model (a native sandbox + approval-mode system) rather than a simple allow/deny command-glob list — see below.

Everything in this document was initially verified against a live install of `@openai/codex` (npm, version `0.142.5`) — its `--help`/`codex exec --help` output, `codex mcp add`'s generated config, the upstream JSONL event schema (`codex-rs/exec/src/exec_events.rs`), and a real (unauthenticated) invocation — and re-checked against `0.163.0` (the version pinned in `backend/Dockerfile`) where noted below.

## Provider String

```
"provider": "codex_cli"
```

## How It Works

Runs:

```
codex exec --json --skip-git-repo-check --dangerously-bypass-approvals-and-sandbox --disable unbounded_connection_retries [--model <model>] [-c model_reasoning_effort="<level>"] [resume <thread_id>] [--image=<file>...] -   # prompt + system prompt are piped on stdin (`-`); on resume only the resume prompt (new information) is sent
```

- `codex exec` is the dedicated non-interactive/scriptable subcommand (as opposed to bare `codex`, which launches the interactive TUI).
- `--json` emits one JSON object per line (JSONL) to stdout. **Codex interleaves plain-text diagnostic lines** (Rust `tracing` `ERROR ...` log lines) with the JSONL events on the same stream — the parser (`classifyCodexJSON`) falls back to a raw stdout log entry for any line that doesn't parse as JSON, rather than erroring.
- `--disable unbounded_connection_retries` makes network outages fail fast. With unbounded retries on (the codex default) an offline run printed nothing for 60s+ and held a worker until the run timeout. With it off, codex emits `Reconnecting... 5/5`, then `turn.failed "Connection failed: error sending request"` and exits 1 in about 15s; that is classified transient and retried. Accepted by both `exec` and `exec resume` on 0.163.0.
- `--skip-git-repo-check` allows running inside a git worktree the CLI might not otherwise recognize as a "real" repo.
- `--dangerously-bypass-approvals-and-sandbox` skips **all** confirmation prompts and disables Codex's sandbox for the run. This is required for a headless run — without it, Codex pauses for interactive approval on every shell command the model wants to run. See "Command Allowlist / Denylist" below for the tradeoffs of this flag.
- `-c model_reasoning_effort="<level>"` is only appended when the agent config's `effort` field is set — see [Effort](#effort) below.
- There is no `--max-turns`-equivalent flag for `codex exec` (re-checked against 0.163.0), so the runner enforces `max_turns` itself; see [Max Turns](#max-turns).
- There is no separate `--system-prompt` flag; the system prompt is appended to the same prompt as the task prompt. The prompt is sent on stdin (`-`), not argv, to avoid the Linux 128 KiB per-argument limit.

## Credentials

The `codex` binary authenticates via **"Sign in with ChatGPT"** (`codex login`, interactively, once — writes `~/.codex/auth.json`) for Plus/Pro/Business/Edu/Enterprise ChatGPT plans, or the `OPENAI_API_KEY` environment variable for direct API billing. No server-side wiring beyond making sure the binary/credentials are available to the backend process (or container).

In Docker, use the Health page **Sign in** button, or log in inside the container (`docker compose exec -u agent backend codex login`); the credentials live in the `agent-home` named volume (mounted at `/home/agent`) and survive rebuilds/recreates. Reset: `docker compose down`, then `docker volume rm <project>_agent-home` (find it with `docker volume ls`).

**Subprocess environment:** the `codex` subprocess does not inherit the
backend's full environment (see [providers/README.md § Subprocess
environment](README.md#subprocess-environment)). It receives `PATH`/`HOME`
plus `OPENAI_API_KEY`, `OPENAI_BASE_URL`, `OPENAI_ORG`/`OPENAI_ORGANIZATION`,
`CODEX_HOME` if set on the
backend, plus a handful of locale/proxy/TLS vars, plus this agent config's
own `env` field. Any other backend env var will not reach the CLI.

## MCP Tools

**All 6 MCP tools are supported** (7 with `create_subtask`, which is exposed only when the agent config enables subtasks) when `MCP_SERVER_PATH` is set, via a different wiring mechanism than `claude`/`qwen_code`:

| Tool | Description |
|---|---|
| `mcp__task-editor__get_task_transitions` | Returns available workflow transitions |
| `mcp__task-editor__signal_complete` | Marks the run done with `success` or `failure` |
| `mcp__task-editor__request_human` | Pauses the run for human input |
| `mcp__task-editor__update_task_notes` | Writes persistent notes for subsequent agents |
| `mcp__task-editor__store_info` | Stores a summary visible in the task UI |
| `mcp__task-editor__resolve_comment` | Marks an open inline review comment as addressed |
| `mcp__task-editor__create_subtask` | Splits the task into a child task (only exposed when the agent config has `subtasks_enabled`; takes an optional `repo_id` for another repo when `cross_repo_subtasks_enabled` is also set) |

Codex reads MCP servers from `[mcp_servers.<name>]` sections of `$CODEX_HOME/config.toml`, but any config key can also be set per invocation with `-c key=value`. This provider passes the sidecar that way on every run: `-c mcp_servers.task-editor.command=...`, `-c mcp_servers.task-editor.args=[...]`, and one `-c mcp_servers.task-editor.env.<KEY>=...` per sidecar env var (verified with `codex mcp list` against 0.163.0). Chat sessions wire the board tools the same way.

The task sidecar is marked **required**: `-c mcp_servers.task-editor.required=true`, `startup_timeout_sec=30` and `tool_timeout_sec=<agent timeout_secs>` (so long `request_human`/`create_subtask` calls don't hit codex's default tool timeout). If the sidecar fails to start, codex exits immediately ("required MCP servers failed to initialize") and the run fails at once as a *genuine* (non-transient) failure whose log names the task-editor sidecar, instead of silently falling back to OUTCOME parsing and losing subtasks and human escalation. The chat board MCP server stays optional. These keys were verified on 0.163.0 with `--strict-config`.

No config file is written and `CODEX_HOME` is left alone, so concurrent runs can't clobber each other, and Codex keeps using the agent user's own `~/.codex` (or `CODEX_HOME`, if set on the backend). That matters because `CODEX_HOME` also holds the `codex login` credentials (`auth.json`) and the session history `codex exec resume` needs. Earlier versions pointed `CODEX_HOME` at a fresh per-run directory, which made every ChatGPT-login run fail as "Not logged in" whenever `MCP_SERVER_PATH` was set.

See [mcp-tools.md](../mcp-tools.md) for full tool reference.

## Image Attachments

**Supported.** The dispatcher copies a task's attachments into the worktree under `.task_attachments/` (as for every provider), and this runner passes each copy to `codex exec` as `--image=.task_attachments/<file>`, so the model receives the images visually, not just as files it could open. Two details, verified against `codex` 0.163.0:

- The `--image=<path>` form is used because `-i/--image` takes a variadic value list: a bare `--image a.png "<prompt>"` swallows the prompt as a second image and codex falls back to reading the prompt from stdin.
- On a resumed run the flags follow `resume <thread_id>`, since `codex exec resume` has its own `--image` for the prompt sent after resuming.

An attachment whose worktree copy is missing is skipped (codex fails the whole run on an unreadable image path); the prompt still lists every attachment.

## Command Allowlist / Denylist

**Neither `command_allowlist` nor `command_denylist` maps onto anything in this provider — both are unenforced.**

Codex has its own, arguably stronger, native safety system instead of a glob allow/deny list: a sandbox policy (`--sandbox read-only|workspace-write|danger-full-access`) and an approval policy (`--ask-for-approval untrusted|on-request|never`, plus the all-or-nothing `--dangerously-bypass-approvals-and-sandbox` this provider uses for headless operation). Because this provider must run fully unattended, it always passes `--dangerously-bypass-approvals-and-sandbox`, which **disables both the sandbox and the approval prompts** — Codex will execute any command the model proposes, unsandboxed, exactly like `qwen_code`'s `--approval-mode yolo` does for its CLI. If you need enforced command restrictions, prefer `claude` (denylist only); there is currently no way to combine Codex's finer-grained sandbox/approval system with this codebase's per-run non-interactive requirement.

## Session Resume

The `thread.started` event carries a `thread_id`, which the runner records. When a later run on the same task hits this same agent config (and the config's `resume_sessions` flag is on — the default), the runner invokes `codex exec ... resume <thread_id> "<prompt>"` where the prompt contains only the new information (human reply, steering, feedback, review comments; the thread already holds the task prompt and system prompt), so prior context carries forward instead of starting cold. Flags go before the `resume` subcommand and the prompt last; this parses correctly against a live CLI.

If Codex has no session file for that thread (it prints `no rollout found for thread id <id>`), the runner retries once as a fresh session instead of failing. That covers threads recorded before this provider stopped replacing `CODEX_HOME` per run, whose session files were deleted with the temp directory.

## Max Turns

`codex exec` has no turn-cap flag, so the runner enforces `max_turns` itself (0 means the same default of 50 as the other providers). Each completed tool step in the JSON stream counts as one turn: a `command_execution`, `file_change`, `mcp_tool_call` or `web_search` item. Once the count passes the cap, the runner stops Codex and the run escalates to `waiting_human` instead of retrying, just as when `claude` hits `--max-turns`. The count is recorded as the run's `turns_used`, so the Dashboard's turns column covers Codex too. A tool step is a little finer-grained than a claude turn (a claude turn can hold several parallel tool calls), so a Codex cap may need to be somewhat higher for the same task.

## Model Selection

Pass `model` on the referenced [Provider Config](../agents.md#provider-configs). It is passed via `--model <model>` to the CLI.

## Effort

**Partial support (clamped).** Codex has no `--effort` flag; the agent
config's `effort` field is instead translated to a `-c
model_reasoning_effort="<level>"` config override on `codex exec`. Codex
only accepts `minimal|low|medium|high` for this setting. Since this
codebase's `effort` enum has no `off`/`minimal` tier, `xhigh` and `max`
(levels codex has no equivalent tier for) are **clamped down to `high`**
rather than passed through unrecognized — `low`/`medium`/`high` map
through unchanged. Leaving `effort` unset (`""`, the default) omits the
`-c` flag entirely, leaving Codex's own default reasoning effort in place.
See [agents.md § Effort](../agents.md#effort).

## Fallback Outcome Parsing

This applies only when the agent finishes without calling `signal_complete`; a sidecar that failed to start fails the run instead (see MCP Tools).

If the agent completes without calling `signal_complete`, the runner scans the final completed `agent_message` thread item's text (`{"type":"item.completed","item":{"type":"agent_message","text":...}}`) for `OUTCOME: success` / `OUTCOME: failure`, the same convention used by every other CLI provider. In-progress (`item.started`/`item.updated`) `agent_message` items are intentionally NOT scanned — only the terminal `item.completed` event is trusted, since intermediate deltas could contain a stale/partial `OUTCOME:` marker.

## Cost & Usage Reporting

The `turn.completed` event reports `usage.input_tokens`, `usage.cached_input_tokens` (the part of the input served from the prompt cache) and `usage.output_tokens`. **The Codex CLI reports no cost figure**, and its model catalog (`codex debug models`) carries no prices, so these tokens are priced by `CodexRunner.Run` against the same pricing table the cost watchdog uses (DB-backed via Settings → Pricing, with a hardcoded fallback table; see `providers/pricing.go`). The result is an *estimated*, not authoritative, `cost_usd`:

- **Cached input** is billed at the pricing row's cached rate (`cached_input_per_1m`) when it has one, else at the input rate. Agent runs are mostly cache hits, so this is the biggest accuracy factor.
- **No model set.** When the provider config leaves the model empty, Codex picks its own default. The runner reads the model Codex actually used from the thread's session file (`$CODEX_HOME/sessions/.../rollout-*-<thread_id>.jsonl`, the last `turn_context` entry), logs it, and prices against it.
- **Resumed runs.** If Codex reports the session's running total rather than this run's own usage, the runner subtracts the total recorded in the session file before the run, so a resumed run never re-bills the earlier runs' tokens.
- **Runs stopped mid-turn** (max turns, timeout, crash) never emit `turn.completed`; the session file's last `token_count` total is used instead, so the tokens they did spend are still priced.

Reading the session file is best-effort: if it can't be found or read, pricing falls back to the configured model and the reported usage. When the model isn't in the pricing table, `cost_usd` stays `0` but the run is flagged `cost_unknown` so the UI shows "cost unknown" instead of a misleading `$0`. Under a ChatGPT plan there is no per-token bill, so the figure is an API-price equivalent, useful for budgets and comparisons. See [agents.md § Cost & Usage Tracking](../agents.md#cost--usage-tracking).

**Pre-dispatch `max_cost_usd` guard: supported** for models in the pricing table. The task's accumulated estimated spend across `codex_cli` runs blocks the next dispatch once the budget is exhausted. If any run's cost is unknown (unpriced model), the accumulated spend can't be trusted; see [agents.md § Cost Budgets](../agents.md#cost-budgets) for how that's handled.

**Mid-run cost kill switch: not supported.** The JSON stream carries usage only at `turn.completed`, so a mid-run cost projection isn't possible from it. Only the pre-dispatch guard above applies.

## Setup Checklist

1. Install the `codex` CLI (`npm i -g @openai/codex`) and add it to `PATH` (or mount it into the container; see the backend `Dockerfile`'s `INSTALL_CODEX_CLI` build arg)
2. Authenticate: use the Health page **Sign in** button, or run `codex login` (in Docker: `docker compose exec -u agent backend codex login`; persists in `agent-home`) to sign in with ChatGPT, or set `OPENAI_API_KEY`
3. Set `MCP_SERVER_PATH` to the path of the built `mcp-server` binary
4. Create a [Provider Config](../agents.md#provider-configs) with `"provider": "codex_cli"`, then an agent config referencing it via `provider_config_id`

## Sign in from the UI

An admin can run `codex login --device-auth` in a browser terminal via `GET /api/v1/providers/codex_cli/login` (see [api.md](../api.md#provider-cli-login-terminal-admin-only)); in the UI use Settings → Health → the provider's CLI row → **Sign in** (or **Re-authenticate**) opens it; "not logged in" escalations and the paused banner link straight to it (`/settings/health?signin=<provider>`). **Use API key** on the same row is the alternative. The device-auth flow is used because the default flow waits on a `localhost:1455` callback that a browser outside the container can't reach.

**Chat:** the chat terminal gets this provider config's `env` too, built by the same code as task runs (snapshot at process start). See [providers/README.md](README.md#subprocess-environment).
