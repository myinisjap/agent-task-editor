# Provider: `claude`

The `claude` provider runs the Claude CLI in headless mode and is the most feature-rich option — it supports MCP tools, session resume, plugins and user MCP servers, and uses the `~/.claude` OAuth credentials so a Claude Max subscription covers all costs.

## Provider String

```
"provider": "claude"
```

## How It Works

Runs: `claude -p <prompt> --system-prompt <system> --output-format stream-json --verbose --allowedTools <tools> --max-turns <max_turns> --bare`

The prompt stays in argv (claude's `--help` does not document reading it from stdin), so a prompt over ~120 KiB fails early with a clear "prompt too large" error instead of `argument list too long`.

### Auto memory

`--bare` also disables native skill discovery and the `Skill` tool, so ate lists the run's enabled, copied skills (name, sanitized description, absolute SKILL.md path; capped) in the system prompt and the agent reads them with `Read`; see [skills](../skills.md#claude). `--bare` also skips Claude Code auto-memory and CLAUDE.md auto-discovery (listed under `--bare` in `claude --help` for the pinned CLI, 2.1.325). Each task runs in its own `.ate-worktrees/<id>`, so memories would be written per worktree and never read again. Cross-task knowledge comes from [repo lessons](../lessons.md) instead. Interactive chat sessions do not use `--bare` and keep the normal memory behaviour. When bumping `CLAUDE_CLI_VERSION` in `backend/Dockerfile`, re-check that `claude --help` still lists auto-memory under `--bare`. Also run `ATE_CLAUDE_CAPTURE=1 go test ./internal/agent/providers -run Capture -v` (backend dir): it runs the real CLI against a local stand-in API (no paid call) and checks the request tools, the skill listing and that CLAUDE.md, repo settings and `.mcp.json` do not reach it.



`<max_turns>` comes from the agent config's `max_turns` field (defaults to `50` when unset or `0`).

Output is parsed as NDJSON (stream-json format). The MCP sidecar is launched as a subprocess alongside `claude` and connected via `--mcp-config <tempfile>`.

## Session Resume

Every stream-json envelope carries the conversation's `session_id`; the runner
extracts it and the pool persists it on the run row. When the same agent
config runs the task again (and the config's `resume_sessions` flag is on —
the default), the CLI is invoked with `--resume <session_id>` and a
**condensed prompt** containing only the new information (human reply,
rejection feedback, open review comments) — the resumed conversation already
contains the task context as its own turns.

- **Fallback:** if the CLI prints a session-not-found error (best-effort text
  match: "No conversation found …"), or exits with an error before producing
  any stream output, the runner retries once cold with the full prompt.
- **System prompt:** rebuilt from `--system-prompt` on every invocation —
  sessions persist the transcript, not the system prompt — so the config's
  system prompt applies on resume too. Worth re-verifying against a live CLI
  run if resume behavior looks off after a CLI upgrade (same spirit as the
  `--allowedTools` wildcarding note below).

## Credentials

- **Claude Max subscription** (recommended) — authenticate once with `claude login` on the host; credentials live in `~/.claude/.credentials.json`
- **Or Anthropic API key** — set `ANTHROPIC_API_KEY` in the environment; Claude CLI will use it directly

When using Docker, mount the `~/.claude` directory into the container so the credentials are available:

```yaml
volumes:
  - ${HOME}/.claude:/home/node/.claude
  - ${HOME}/.claude.json:/home/node/.claude.json
  - ${HOME}/.claude:/home/agent/.claude
  - ${HOME}/.claude.json:/home/agent/.claude.json
```

The `claude` CLI binary is baked into the backend image (you don't need to mount it from the host).

The `ANTHROPIC_AUTH_TOKEN` is auto-injected from `~/.claude/.credentials.json` at run time, only when the config supplies no credential and no custom base URL is in effect.

#### Per-config credentials

Precedence: a credential in the provider config (`ANTHROPIC_API_KEY`, `ANTHROPIC_AUTH_TOKEN`, `CLAUDE_CODE_OAUTH_TOKEN`, Bedrock/Vertex flags) > a `CLAUDE_CONFIG_DIR` login > the server login. When the config has its own credential the server token is not added and inherited server credentials are dropped. `--bare` runs do not read a login directory, so the server reads `<CLAUDE_CONFIG_DIR>/.credentials.json` and injects it; if there is no login the run fails instead of falling back to the server login. Login tokens are never sent to a custom `ANTHROPIC_BASE_URL` (config or server env); `CLAUDE_CONFIG_DIR` with a custom URL is an error. API keys the operator put in the server environment next to a server-env base URL keep working, and a config's own key goes to that URL. Credential values are never logged. The usage pool follows the same rule.

Task runs use `--bare`, which never reads the credentials file itself, so they depend on this injected token. The server must be able to read the file. A Health page sign-in runs `claude auth login` as the agent user, and that leaves the file owner-only to the agent. So before reading it, the server re-grants group read/write, running `chmod` as the agent user when it doesn't own the file. Interactive chat (no `--bare`) reads the file directly.

**Chat.** The chat terminal uses the same precedence and the same code. Differences: the interactive CLI reads and refreshes its own login, so the server injects no token. The server login is read from `~/.claude/.credentials.json` by the CLI, and a `CLAUDE_CONFIG_DIR` login is read from that dir (it is passed through; the server checks it has a login first, and if not the chat fails with a message instead of using the server login). A custom `ANTHROPIC_BASE_URL` still withholds the server's credentials. The interactive CLI asks "use this API key?" (default No, which would fall back to the server login) for an `ANTHROPIC_API_KEY` it has not seen, so when the config supplies the key the server first records the approval (last 20 characters, as the CLI does) in `~/.claude.json` (or `<CLAUDE_CONFIG_DIR>/.claude.json`), keeping its other fields. Known limit: the interactive CLI also reads `~/.claude/settings.json`, whose `env` block can override the config's values; do not put credentials there (not verified against the pinned CLI). A running chat keeps its environment until it is restarted.

**Subprocess environment:** the `claude` subprocess does not inherit the
backend's full environment (see [providers/README.md § Subprocess
environment](README.md#subprocess-environment)). It receives `PATH`/`HOME`
plus `ANTHROPIC_API_KEY`, `ANTHROPIC_AUTH_TOKEN`, `ANTHROPIC_BASE_URL`,
`ANTHROPIC_MODEL`, `CLAUDE_CODE_USE_BEDROCK`, `CLAUDE_CODE_USE_VERTEX`,
`DISABLE_TELEMETRY`, `DISABLE_AUTOUPDATER` (if set on the backend), plus a
handful of locale/proxy/TLS vars, plus this agent config's own `env` field.
Any other backend env var will not reach the CLI.

### Automatic OAuth token refresh

OAuth access tokens expire after a few hours. Before injecting the token
(and before the dashboard usage widget calls Anthropic), the server checks
the credentials file's `expiresAt`: if the token is expired or expires
within 5 minutes, it is refreshed against Anthropic's OAuth token endpoint
(`https://console.anthropic.com/v1/oauth/token`, using Claude Code's public
client ID) with the stored `refreshToken`, and the rotated
access/refresh tokens are written back to `~/.claude/.credentials.json`
atomically (0600 perms, all other fields preserved) so this app and Claude
Code on the same machine stay in sync. Refreshes are serialized behind a
process-wide mutex because Anthropic rotates the refresh token on use.

Previously the raw `accessToken` was injected as-is, so once it expired
every run got 401s until you ran Claude Code interactively on the host to
refresh the file. That manual step is no longer needed. Failure modes:

- **Proactive refresh fails but the token is still valid** → the current
  token is used.
- **Token expired and refresh fails** (e.g. refresh token revoked) →
  nothing is injected; the `claude` CLI falls back to its own refresh flow
  against the credentials file. If that fails too, a fresh `claude login`
  is required — the run escalates to `waiting_human` via the `auth`
  classification as before.

## MCP Tools

**All 6 MCP tools are supported** (7 with `create_subtask`, which is exposed only when the agent config enables subtasks) when `MCP_SERVER_PATH` is set.

| Tool | Description |
|---|---|
| `mcp__task-editor__get_task_transitions` | Returns available workflow transitions |
| `mcp__task-editor__signal_complete` | Marks the run done with `success` or `failure` |
| `mcp__task-editor__request_human` | Pauses the run for human input |
| `mcp__task-editor__update_task_notes` | Writes persistent notes for subsequent agents |
| `mcp__task-editor__store_info` | Stores a summary visible in the task UI |
| `mcp__task-editor__resolve_comment` | Marks an open inline review comment as addressed |
| `mcp__task-editor__create_subtask` | Splits the task into a child task (only exposed when the agent config has `subtasks_enabled`; takes an optional `repo_id` for another repo when `cross_repo_subtasks_enabled` is also set) |

Without `MCP_SERVER_PATH`, these tools are unavailable and the run completes with status `completed` (no label transition is attempted).

See [mcp-tools.md](../mcp-tools.md) for full tool reference.

## Tool restriction and repo config isolation

Task runs also pass `--tools <builtins> --setting-sources user --system-prompt-snapshot off --strict-mcp-config` (plus `--mcp-config` when ate has servers). `--allowedTools` only auto-approves; `--tools` removes built-ins (EnterWorktree, cron, web tools, etc.). The built-in set is `Edit,Read,Bash` (captured against CLI 2.1.325: under `--bare` Write, Glob, Grep and Skill are not sent to the model even when requested); review fan-out passes and PR reviews get the read-only `Read,Bash` (and Edit is not auto-approved). Other planning/review agent configs keep the normal set since there is no role field. A repo's `.mcp.json` and `.claude/settings*.json` are ignored; ate's own `--settings` JSON still applies. `--system-prompt-snapshot off` ensures each resume gets a fresh system prompt. When bumping `CLAUDE_CLI_VERSION`, re-check these flags in `claude --help`.

## Allowed Tools (passed via `--allowedTools`)

```
Edit, Read, Bash
mcp__task-editor__get_task_transitions
mcp__task-editor__signal_complete
mcp__task-editor__request_human
mcp__task-editor__update_task_notes
mcp__task-editor__store_info
mcp__task-editor__resolve_comment
```

Note that `mcp__task-editor__create_subtask` is **not** in this list even when
subtasks are enabled. That is harmless: `--allowedTools` is an auto-approve
list, not an exclusive allowlist (see "Command Allowlist / Denylist" below), so
omitting a tool does not block it — verified against v2.1.220, where a `Bash`
call succeeded with only `Read` passed to `--allowedTools` and an empty
`permission_denials` array in the result.

For each MCP server name in the agent config's `enabled_mcp_servers`, a bare `mcp__<server>` entry is also appended so that server's tools aren't blocked by the allowlist (server-level wildcarding, inferred from CLI docs — worth re-verifying against a live run if tool calls from a selected MCP server are unexpectedly denied).

## Plugins & User MCP Servers (per-agent-config selection)

Each `claude`-provider agent config can select which locally-installed Claude plugins and user-level MCP servers are enabled, via the `enabled_plugins` and `enabled_mcp_servers` fields. **Both default to empty (all off).** Options are discovered dynamically — not hardcoded — from:

- `~/.claude/plugins/installed_plugins.json` for plugins
- the global `mcpServers` key in `~/.claude.json` for MCP servers (project-scoped servers are not included)

`GET /agents/claude-options` exposes the current discovery snapshot for the frontend to render as selectable options.

At run time:

- **Plugins** are enabled/disabled via `--settings '{"enabledPlugins": {...}}'`. This replaces the previous hardcoded `--settings '{"enabledPlugins":{"oh-my-claudecode@omc":false}}'` — the settings payload is now built dynamically: every plugin discovered on the machine defaults to `false`, and only IDs present in `enabled_plugins` are set to `true`.
- **Plugin skills, commands and hooks are not loaded in task runs** (`--bare`); use the Skills library instead.
- **MCP servers** selected in `enabled_mcp_servers` have their raw config entries copied from `~/.claude.json`'s global `mcpServers` map into the same `--mcp-config` temp file used for the task-editor sidecar (an MCP config file is generated even if the task-editor sidecar itself is disabled, as long as at least one user MCP server is selected). The reserved name `task-editor` is always skipped to avoid colliding with the sidecar entry.

See [agents.md § Claude Plugins & MCP Servers](../agents.md#claude-plugins--mcp-servers) for more detail. This feature is `claude`-provider-only for now.

## Command Allowlist / Denylist

`command_allowlist` and `command_denylist` (both JSON arrays of `"*"`-wildcard glob
patterns, defaulting to `[]`/no restriction) are translated into Claude Code's native
`permissions.allow` / `permissions.deny` settings keys, passed via the same
`--settings` JSON blob used for `enabledPlugins`. Each pattern is wrapped as
`Bash(pattern)` — identical to the syntax Claude Code's `--allowedTools` /
`--disallowedTools` flags accept.

**`command_denylist` is fully enforced and reliable.** This was smoke-tested against a
live `claude` binary (v2.1.198): a `permissions.deny` entry matching a requested Bash
command caused the CLI to refuse the tool call (`permission_denials` in the result
JSON), both via the `--settings` JSON route and the equivalent `--disallowedTools`
flag. Denylist is checked by the Claude CLI before any allow entries and always wins.

**`command_allowlist` is *not* an effective restriction for this provider — known
gap.** Live testing showed that `permissions.allow` / `--allowedTools` entries for
`Bash(pattern)` only *auto-approve* matching commands (skip the confirmation
prompt); they do not make Bash default-deny for non-matching commands. Because the
bare `Bash` tool is already granted (required so the agent can run any command at
all), a command that matches no `command_allowlist` pattern is still executed — it is
simply not silently auto-approved. This was verified with both the `--settings`
JSON `permissions.allow` route and the `--allowedTools "Bash(pattern)"` flag route,
with and without bare `Bash` present in `--allowedTools`; in every case a
non-matching command still ran without any permission denial. There is currently no
known `claude` CLI mechanism to make Bash itself default-deny while allowing only
specific patterns (short of `--disallowedTools "Bash"` plus enumerating every
allowed exact command via denylist-of-everything-else, which isn't practical for
glob-style allowlisting). **If you need to restrict which commands an agent can run,
rely on `command_denylist` for the `claude` provider; `command_allowlist` is
currently a no-op here** (the field/UI still exists for forward-compatibility).

Denylist enforcement here is done by the Claude CLI itself (not task-editor's own
process) — but it is still glob-pattern
matching on the command string, not a sandbox.

## Permission Mode

`permission_mode` (agent config field, empty by default) is passed as the
claude CLI's `--permission-mode <value>` flag when non-empty, appended in
`buildClaudeArgs` right after `--effort`. Empty (`""`) omits the flag
entirely — byte-identical to every claude spawn before this field existed —
leaving the CLI's own default (`auto`, a cloud safety classifier) in place.

Accepted values: `""`, `default`, `auto`, `acceptEdits`, `bypassPermissions`
(validated at the API layer; anything else is rejected with 400). See
[docs/agents.md#permission-mode](../agents.md#permission-mode) for what each
value does and why this field exists (the `auto` classifier's `Classifier
unavailable` false-denials on plain commands like `gofmt`).

**`command_denylist` is still enforced under `bypassPermissions`.** Verified
empirically against a live `claude` binary (v2.1.238) in a scratch
repository: `claude -p 'run: echo test-marker' --settings
'{"permissions":{"deny":["Bash(echo:*)"]}}' --permission-mode
bypassPermissions --allowedTools Bash --max-turns 2 --output-format
stream-json` produced a `"type":"system","subtype":"permission_denied"`
event and a populated `permission_denials` array in the terminal result —
the Bash call was refused despite `bypassPermissions`. `bypassPermissions`
skips the interactive *approval* prompt; it does not override an explicit
`permissions.deny` rule. This is why the frontend does not warn that
`bypassPermissions` disables the denylist — it doesn't.

This provider-specific flag is not applied to the interactive chat/terminal
spawn (`internal/agent/terminal.go`'s `terminalCommand`): that path takes
only `provider, model, resume` and has no `AgentConfig` in scope. Left as-is
deliberately — chat sessions are interactive (a human is present at the
terminal to approve tool calls), so there is no "classifier denies a
harmless command with nobody around to retry it" failure mode to fix there.

## Image Attachments

**Not visually supported, but available as files.** The `claude` CLI has no
flag for passing local image paths for visual model input (verified against
v2.1.220: `error: unknown option '--image'`, and the string appears nowhere in
the CLI bundle), so `buildClaudeArgs` does not attempt to pass one.

Instead, the dispatcher copies every task attachment into the run's worktree
under `.task_attachments/` and the prompt lists their relative paths, so the
agent can open them with its normal `Read` tool. This gives the agent access
to attachment contents (e.g. text files, or an image's bytes/metadata via
`Read`), but it is not the same as true multimodal visual input into the
model.

If real visual image input is wanted later, it would require a different
mechanism — the CLI's `--file <file_id:relative_path>` resource specs, not
local absolute paths — and is not currently implemented.

The CLI's `Read` tool also rejects any image whose pixel dimensions exceed
2000x2000px outright ("Unable to resize image — dimensions exceed the
2000x2000px limit and image processing failed."). To avoid that failure mode,
the backend downscales oversized attachments (preserving aspect ratio) at
upload time — see `saveUploadedAttachments` in
`backend/internal/api/handlers/task_uploads.go` — so every attachment handed
to the agent already fits within the bound.

## Model Selection

Pass `model` on the referenced [Provider Config](../agents.md#provider-configs) (e.g. `claude-sonnet-4-6`, `claude-opus-4`). If empty, the Claude CLI uses its own default.

## Effort

`effort` (agent config field) is passed as claude's `--effort <level>` flag —
verified against a live `claude` CLI, v2.1.223 — appended in `buildClaudeArgs`
alongside `--model`/`--resume`. Accepted values are exactly `low`, `medium`,
`high`, `xhigh`, and `max`; leaving the field unset (`""`, the default) omits
the flag entirely and leaves the CLI's own default effort in place. There is
no `off`/`minimal` tier — this flag cannot force zero reasoning.

**This can degrade silently — validate on write, verify from logs.** An
unrecognized `--effort` value does **not** make the CLI exit non-zero: it
prints `Warning: Unknown --effort value '<v>' — ignoring it and using the
default effort. Valid values: low, medium, high, xhigh, max.` to stderr and
continues at the default. The backend rejects any value outside `"", low,
medium, high, xhigh, max` with a 400 on create/update, which is the only
thing standing between a typo/drift and a silently-degraded run — the CLI
itself will not catch it. Two further ways effort can be a no-op even with a
valid value, both outside this codebase's control: **not every model
supports effort levels**, and **an Anthropic organization can restrict which
effort levels are available**. The runner logs `requested effort=<level>` as
a system log line on every run where effort is set, so you can
cross-reference what was actually requested against the run's log output
(and the CLI's own stderr warning, if present) if the effect looks wrong.

Higher effort increases token spend — see [Cost & Usage
Reporting](#cost--usage-reporting) below and [agents.md §
Effort](../agents.md#effort) for the cost-budget interaction.

## Cost & Usage Reporting

Token usage and cost are parsed from the CLI's `result` stream-json message (`usage` + `total_cost_usd`) and are **authoritative** — the CLI itself knows whether it's running under a Claude Max subscription (often `$0`) or metered API billing, so no estimation is applied. See [agents.md § Cost & Usage Tracking](../agents.md#cost--usage-tracking).

**Mid-run cost kill switch: supported.** `claude` is one of three providers (with `qwen_code` and `antigravity`, when priced) that watches incremental token usage from `assistant` stream-json messages as a run progresses, projects total cost via the pricing table, and cancels the subprocess if it crosses `max_cost_usd`, escalating to `waiting_human`. Because this projection is estimated from the pricing table (the CLI's own `total_cost_usd` above is only known at the end), it can be nonzero — and can still trigger a kill — even under a Claude Max subscription where the real marginal cost is `$0`. See [agents.md § Cost Budgets](../agents.md#cost-budgets).

**Runs that end without a final result** (cancelled, steered, timed out, killed): the tokens seen so far (deduplicated by message id) are recorded and priced from the pricing table with the same cache-aware rates as the watchdog; a model with no price marks the run `cost_unknown` with `cost_usd = 0`. The session baseline (`session_cost_usd`) is still written, so the next resumed run neither repeats nor loses this part. See [agents.md § Session baseline and partial runs](../agents.md#session-baseline-and-partial-runs).

The CLI's `assistant` usage block reports `cache_read_input_tokens`/`cache_creation_input_tokens` as counters *additional to* `input_tokens`, not a subset of it. The watchdog prices each bucket at its own rate — cache reads (prompt-cache hits) well below the full input rate, cache writes (first-time cache-prefix writes) somewhat above it — via the optional `cached_input_per_1m`/`cache_write_input_per_1m` columns in Settings → Pricing (`PUT /api/v1/settings/pricing`); a model row with neither set bills both at the plain input rate, same as before this existed. Long agent runs are mostly cache reads once the system prompt/tool definitions/conversation history are cached, so pricing everything at the full input rate used to over-project cost several times over and could kill a run well before its real budget. The watchdog (and the partial cost of a run that ends early) prices by the model the CLI reports on the stream-json `system`/`init` event whenever that model has a price, even when `AgentConfig.Model` is set. That matters for the short names `sonnet`, `opus` and `haiku`, which have no price row of their own. If the reported model has no price it falls back to the configured one. If neither has a price the watchdog is a no-op (never a false $0/$∞ guess) and writes one run-log line: `cost watchdog: no price for model "<id>" (configured "<name>") - the cost limit ($N) can't be enforced for this run; add a price at Configuration -> Pricing`. Matching is exact, or exact after a trailing date / `[1m]` suffix, so a new model version is unpriced until it gets a row; built-in rows cover the current Claude models (see [agents.md](../agents.md#cost--usage-tracking)). Cache read/write token counts are stored on the run (`cache_read_tokens`/`cache_write_tokens`) so a run flagged cost unknown can be repriced exactly once its model gets a price.

Claude Code can split one API message into several `assistant` events that share the same `message.id`, each repeating that message's *full* usage rather than a delta — the watchdog dedupes by `message.id` so a split message isn't double- or triple-counted into the running projection.

The run's final persisted `input_tokens` count (and the Dashboard's token totals) includes cache read/creation tokens, reported separately by the terminal `result` event; `cost_usd` is always the CLI's own authoritative `total_cost_usd`, never re-derived from the token counts.

## Rate Limit Handling

The runner detects 429 responses in stderr, and in stdout lines that aren't structured `stream-json` events (an already-parsed event is classified via its own typed path below instead — see "Fix 2" in issue #335), by an anchored text match (`429` in an HTTP-status-ish context, `Request rejected`, `rate limit`, `session limit`, `usage limit`) and returns `ErrRateLimit`. The dispatcher will back off and retry.

For the CLI's structured `stream-json` terminal `"result"` event, the runner also
checks the `api_error_status` field directly (treating `429` as an unconditional
rate limit regardless of wording) and parses Anthropic's session/usage-limit
message text for an exact reset time, e.g.:

```
"You've hit your session limit · resets 6pm (America/Chicago)"
```

`parseClaudeResetTime` (in `claude_reset.go`) extracts the clock time and IANA
zone, resolves it to the next occurrence of that wall-clock time (today or
tomorrow, whichever is later than the current time), and adds a 1-minute
buffer — the task is then rescheduled to retry ~1 minute after the limit
actually resets, instead of always falling back to generic exponential
backoff. If no reset clue can be parsed, `ErrRateLimit.ResetAt` is left zero
and the pool falls back to `BlockWithBackoff` as before.

`claude_reset.go` blank-imports `time/tzdata` to embed the IANA time zone
database into the compiled binary, so `time.LoadLocation("America/Chicago")`
doesn't depend on the container image shipping `/usr/share/zoneinfo` (it
didn't on the old `node:26-alpine` base; the current `node:26-bookworm-slim`
base happens to include it, but the embedded import means reset-time parsing
doesn't silently degrade to backoff-only if that ever changes again).

## Insights: Live Claude Usage Widget

The Cost & Usage page (Insights → Cost & Usage, `/dashboard/usage`) shows a "Claude usage" widget with the current account's
rate-limit utilization for the rolling 5-hour window and the weekly (7-day)
window, plus each window's reset time — the same numbers `claude`/the OMC
HUD plugin show. This is fetched live from Anthropic's OAuth usage endpoint
(`GET https://api.anthropic.com/api/oauth/usage`) using the OAuth access
token from `~/.claude/.credentials.json` (i.e. it requires a Claude Max/Pro
account authenticated via `claude login` — a bare `ANTHROPIC_API_KEY`
does not produce this file).

Accounts with a monthly credit limit (Team/Enterprise) also report an
`extra_usage` object (`is_enabled`, `monthly_limit`, `used_credits`,
`utilization`); it is shown as "Monthly credits $used / $limit (N%)" (values
in USD). 5-hour/weekly bars are hidden when the account has no such window
(`five_hour`/`seven_day` null). The `extra_usage` field names come from
third-party clients and are undocumented, so parsing is best-effort and a
missing or oddly-shaped object never fails the fetch.

It is unrelated to the "Cost & usage" section further down the Dashboard,
which aggregates token/cost totals from this app's own `agent_runs` table.

The widget degrades silently: if `~/.claude/.credentials.json` is missing
(no `claude login`, Docker deployment without `~/.claude` mounted, CI/test
environment, or an API-key-only setup) or the live fetch to Anthropic fails
for any reason, `/dashboard`'s `claude_usage.available` is `false` and the
widget is simply omitted — it never causes the Dashboard to error or hang.
The server also caches the result for ~45s to avoid calling Anthropic's
usage endpoint on every WS-triggered dashboard refresh.

## Environment Variable Security

The `env` field on the referenced [Provider Config](../agents.md#provider-configs) passes extra vars to the subprocess. Execution/trust-hijack keys are blocked and logged as warnings (key name only): `PATH`, `HOME`, `SHELL`, `IFS`, `BASH_ENV`, `ENV`, `NODE_OPTIONS`, `NODE_PATH`, `PYTHONPATH`/`PYTHONSTARTUP`/`PYTHONHOME`, `PERL5LIB`/`PERL5OPT`, `RUBYOPT`/`RUBYLIB`, `JAVA_TOOL_OPTIONS`/`_JAVA_OPTIONS`, `SSL_CERT_FILE`/`SSL_CERT_DIR`/`NODE_EXTRA_CA_CERTS`/`REQUESTS_CA_BUNDLE`/`CURL_CA_BUNDLE`, and anything starting with `LD_`, `DYLD_` or `GIT_`. `ANTHROPIC_BASE_URL` is allowed (LiteLLM/OpenRouter), but when it is set the backend's inherited `ANTHROPIC_API_KEY`/`ANTHROPIC_AUTH_TOKEN` and the host Claude OAuth token are withheld so they are never sent to the custom endpoint; supply the key in the same `env`.

## Setup Checklist

1. Install the `claude` CLI: `npm install -g @anthropic-ai/claude-code` (or equivalent)
2. Authenticate: `claude login`
3. Set `MCP_SERVER_PATH` to the path of the built `mcp-server` binary
4. Mount `~/.claude` and the `claude` binary into Docker (if using Docker)
5. Create a [Provider Config](../agents.md#provider-configs) with `"provider": "claude"`, then an agent config referencing it via `provider_config_id`

## Sign in from the UI

An admin (full API token, or any caller in open mode) can run `claude auth login` in a browser terminal via `GET /api/v1/providers/claude/login` (see [api.md](../api.md#provider-cli-login-terminal-admin-only)); in the UI use Settings → Health → the provider's CLI row → **Sign in** (or **Re-authenticate**) opens it; "not logged in" escalations and the paused banner link straight to it (`/settings/health?signin=<provider>`). **Use API key** on the same row is the alternative. Credentials are written to the agent user's HOME.
