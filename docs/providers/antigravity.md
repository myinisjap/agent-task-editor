# Antigravity (`antigravity`)


  Health detects sign-in with `agy login --status`, falling back to `~/.gemini/antigravity-cli/antigravity-oauth-token` (verified on agy 1.5.21); the legacy `~/.gemini/oauth_creds.json`, `google_accounts.json`, `credentials.json` and `mcp-oauth-tokens.json` are still accepted. All under the agent home (`/home/agent`, the `agent-home` volume) as signed in.
Runs Google's Antigravity CLI (`agy`) headless: `agy -p "<prompt>" --output-format stream-json`.

> **Verified against live captures** (`docs/spikes/agy-live-output.md`, agy 1.5.21), and re-checked on agy 1.6.3 against a mock Gemini endpoint. Tool steps are `step_type: "tool"` with state ACTIVE/DONE/ERROR. `step_update` and `result` payloads are nested under their event name; steps use `state` (ACTIVE/DONE) and only DONE `tool` steps count toward max_turns. Final text comes from `result.response`; run usage is the sum of per-step usage (`result.usage` is cumulative across resumes). `agy --output-format json models` lists models at `command.data.models[]` (`{id,label}`, first is the default). The parser stays defensive (unknown events and fields are logged as stdout, never fatal).
>
> Notes: `agy --version` prints a bare version (`agy version` is invalid). A run with no sign-in waits ~60s for
> sign-in before failing.

The prompt stays in argv (`-p` takes text; no documented plain-stdin mode), so a prompt over ~120 KiB fails early with a clear "prompt too large" error. Known limit: agy silently truncates a prompt over about 192,000 bytes (`<truncated N bytes>`), even via stdin, which is why that early failure is kept (120 KiB is below it).

## Install

Not installed by default. Build the backend image with the build arg:

```bash
INSTALL_AGY_CLI=true docker compose build     # or ./dev.sh --all-cli
```

`backend/Dockerfile` does not use the official `install.sh` (it ignores version env vars and always installs the latest build). Instead it downloads a pinned tarball per arch (`AGY_CLI_URL_AMD64` / `AGY_CLI_URL_ARM64`), verifies it with the pinned sha512 (`AGY_CLI_SHA512_*`), installs the `antigravity` binary as `/usr/local/bin/agy`, and fails the build if `agy --version` differs from `AGY_CLI_VERSION` (1.6.3). To bump, copy `version`, `url` and `sha512` from the `linux_amd64.json` and `linux_arm64.json` manifests under `https://antigravity-cli-auto-updater-974169037036.us-central1.run.app/manifests/`. Builds need `storage.googleapis.com`; the run.app manifest host is only needed when bumping. The `-all-cli` release image includes it; `docker build --target all-cli ./backend` builds the same thing locally. The install logic lives in `backend/install-optional-clis.sh`.

**Permission rules:** the shared allow/deny command lists are translated to agy rules: a trailing `*` becomes a prefix (`rm -rf*` → `command(rm -rf)`), an inner `*` becomes an anchored regex (`git push * --force` → `command(regex:^git push .* --force$)`), and a `regex:<re>` pattern passes through. Deny rules apply even under `--dangerously-skip-permissions` (verified on agy 1.6.3 for both prefix and `regex:` rules, including inside a compound `cd x && cmd`).

**Auto-updater:** the task runner, chat terminal, login terminal and models call set `AGY_CLI_DISABLE_AUTO_UPDATE=true`
(the value must be exactly `true`; `1` still starts the updater).

## Authentication

- **Primary:** the agent user's Google sign-in (Pro/Ultra plan), stored by agy under `~/.gemini/` and/or the system
  keyring. Use the Health page **Sign in** button, or log in inside the container:

  ```bash
  docker compose exec -u agent backend agy login --no-browser
  ```

  agy prints a sign-in URL; open it in a browser, sign in, then paste the authorization code (or the full callback URL) back into the terminal. On **macOS** a login done on the host lands in
  the Keychain and does **not** carry into the container — sign in inside the container.
  `~/.gemini/` persists in the `agent-home` named volume (keyring-only logins may not persist). Reset: `docker compose down`, then `docker volume rm <project>_agent-home`.
- **Fallbacks** (add to the provider config's `env`, or the backend environment — all three are on the allowlist in
  `providers/cli.go`): `GEMINI_API_KEY` (AI Studio key, billed separately, no plan quota), `AGY_ADC_AUTH`,
  `GOOGLE_APPLICATION_CREDENTIALS` (Google Cloud ADC).

  agy ignores `GEMINI_API_KEY` unless its settings carry `modelProvider: "gemini"`, so ate adds that to the per-run
  `--settings` (and to the chat terminal and model list launch; the key itself never goes in argv). Precedence:
  1. a key in the provider/agent config `env` always wins, even over a Google sign-in;
  2. a key only inherited from the backend environment is used only when `~/.gemini/antigravity-cli/antigravity-oauth-token`
     is absent, so a signed-in user is never silently moved to metered API billing;
  3. ADC (`AGY_ADC_AUTH` / `GOOGLE_APPLICATION_CREDENTIALS`) never sets it, and ADC in config beats an inherited key.

  Caveat: a keyring-only sign-in leaves no token file, so an inherited key would be used there; put the key in
  config only if you want it to win.

The runner never overrides `HOME`, so the real `~/.gemini` login stays visible. The Health page always lists the Antigravity CLI row (even before an agent uses it, shown as "Not in use" when missing) and warns when `agy` is
present but not signed in. Health runs `agy login --status` (as the agent user with the antigravity env allowlist and `AGY_CLI_DISABLE_AUTO_UPDATE=true`, 3 s timeout, cached ~30 s), which also detects keyring-only logins; an API key or ADC env var still counts as configured. On timeout, an error or an older agy without the subcommand it falls back to the token-file check.

## What the runner executes

```
agy -p "<prompt + system prompt>" --output-format stream-json --dangerously-skip-permissions \
    --add-dir <worktree> [--settings <per-run file>] [--model <m>] [--effort <e>] [--conversation <id>]
```

- Runs with `cwd` = the worktree and also `--add-dir <worktree>` (one issue report says agy does not adopt the cwd as
  its workspace).
- No system-prompt flag is known, so the system prompt is appended to the `-p` text.
- `--dangerously-skip-permissions` is always passed (headless runs have no prompts; tools that would ask are
  auto-denied). agy still blocks its own system command denylist and honours explicit deny rules. Auto mode needs an
  OS sandbox (user namespaces) that Docker usually lacks, so it is not used.
- `--model`: an unknown model exits non-zero (no silent fallback). `--effort low|medium|high|xhigh|max` comes from the
  agent config's effort. If the model lacks the requested level, agy exits 1 before any model call with `invalid model selection (--model "" --effort "max"): <model> has no "max" effort (available: low, medium, high, xhigh)`; the runner retries once with the highest available level at or below the requested one (the lowest available if none is lower), or without `--effort` if the list cannot be parsed.
- **Model list (UI):** the model field is a dropdown filled from `agy --output-format json models` (global flags must precede the subcommand), run as the agent user with the antigravity env allowlist, so the list reflects that login (an API key set only in the provider config env is not used for listing). Cached 5 min (failures not cached), 15 s timeout; on failure the field falls back to free text. "Custom…" allows any id. **Unverified:** the JSON shape; the parser accepts string arrays, object arrays (`id`/`name`/`model`/`displayName`) and `models`/`data`/`items` wrappers.

## Permissions (`command_allowlist` / `command_denylist`)

Written to a per-run settings file (agy accepts only the keys `permissions`, `model`, `modelProvider`, `orchestrator`, `agentMode`, `enableTerminalSandbox`, `allowNonWorkspaceAccess`, `toolPermission`, `artifactReviewPolicy`; unknown keys are fatal) (private temp dir, mode 0600, removed after the run) passed with `--settings`:

```json
{"permissions": {"allow": ["command(git status*)", "mcp(task-editor/*)"], "deny": ["command(rm -rf*)"]}}
```

The shared lists are `*` globs, so only `command(<glob>)` rules are emitted (agy's `command(regex:...)` form is never
generated). Deny rules are verified on agy 1.6.3 to block under `--dangerously-skip-permissions`, for prefix and `regex:` rules alike. Glob matching is still approximate (a prefix match is broader than an exact one).
`claude`'s. Under `--dangerously-skip-permissions` an allowlist is not an exclusive restriction; rely on the denylist.

## MCP task tools

The task-editor sidecar is wired for agy task runs through a per-run workspace `<worktree>/.agents/mcp_config.json`
(agy 1.5.22 rejects `mcpServers` in `--settings`, and ate does not touch the global `~/.gemini/config/mcp_config.json`
because parallel runs would race on it). The file registers the server as `task-editor` with the scoped env
(`RESULT_FILE`, token, ...) built by `MCPManager.Prepare`, is written mode 0600, is added to `.git/info/exclude` so the
token can't be committed, and is removed when the attempt ends (success, failure, cancel, timeout; each resume or effort
retry writes and removes its own). A stale ate-written file left by a crash is replaced. Review passes run sequentially,
each with its own config and result file.

agy calls the tools through its generic `call_mcp_tool` with `{"ServerName":"task-editor","ToolName":"signal_complete",...}`;
the system prompt tells the model so (verified on agy 1.5.22 and 1.6.3). The MCP result takes priority; the
`OUTCOME: success|failure` text marker remains as a fallback.

If the repo tracks its own `.agents/mcp_config.json` (or an untracked file that isn't ate-shaped is there), ate leaves it
alone, logs a line, and runs without task tools; the prompt then says the tools are unavailable and the outcome comes from the
`OUTCOME:` marker.

The interactive chat terminal **does** get the board tools (`task-editor-board`) via a per-session workspace
`.agents/mcp_config.json` written into the session worktree. It holds a scoped token, is git-excluded, and is removed on
session cleanup. If the repo tracks its own `.agents/mcp_config.json`, ate leaves it alone and the chat runs without
board tools (a warning is logged). agy may prompt before an MCP tool call.

## Stream shape

The terminal event is nested: `{"event":"result","result":{"conversation_id","status","response","error","num_turns","usage":{"input_tokens","output_tokens","thinking_tokens","cache_read_tokens","total_tokens"},"finished_reason"}}`.
The parser also accepts the flat form and a nested `step_update` (`{"event":"step_update","step_update":{...}}`). `cache_read_tokens` is reported separately from `input_tokens`; the parser adds it to input and records it as cached. `output_tokens` already includes `thinking_tokens`, so thinking is not added again (verified on agy 1.5.22 and 1.6.3).

## Resume

`--conversation <id>`. The id is read from the top-level `conversation_id` of the `init` event (agy 1.6.3 puts it next to the nested `init` object, which also carries `init.model`; 1.5.21 had no model), then from `step_update.conversation_id`, then from the nested `result` id (which wins when present). A run stopped before `result` (steer, cancel, budget stop, max turns, timeout, truncated output) therefore keeps its id and the next run resumes it. If agy exits with
`conversation "<id>" not found`, the runner starts a fresh conversation once (like `claude`).

The chat terminal uses `agy --continue`, but only after the chat has received input. The marker is a file in the worktree's git dir, so it does not show in `git status`. An unused chat starts fresh, because agy's `--continue` falls back to a parent or child directory's conversation when the folder has none (verified on agy 1.5.22 and 1.6.3). Chats opened before this change start fresh once. The marker is set on the first Enter, so if that Enter only answered a startup prompt, a later reopen can still hit the fallback.

## Turn cap

agy has no max-turns flag. The runner counts completed tool `step_update` events (any `step_type` that is not
known model prose such as `planner_response`/`thinking`; step ids are de-duplicated) and, past `max_turns`, stops the
process and returns `ErrMaxTurns` (the task escalates to `waiting_human`). `turns_used` is set. Verified on agy 1.6.3:
tool steps are `step_type: "tool"` with state ACTIVE/DONE/ERROR, and only DONE tool steps count.
`step_type: "error_message"` steps (agy reporting an error it recovered from) never count toward `max_turns`/`turns_used`; they are logged as a system entry ("agy reported an error and continued (step N, …)") with the event's text when present. Quota or transient text is still recognised, but only affects a run that otherwise fails.

## Cost and pricing

agy reports token counts (input, output, `cache_read_tokens`) but no USD. Tokens are priced against the pricing
table by the model agy reports in `init.model` (agy 1.6.3; 1.5.21 reported none) when it has a price, else by the configured model, as for `qwen_code`; billed input = `input_tokens` (full rate) + `cache_read_tokens` (cached rate), output = `output_tokens` (includes thinking). **No Gemini prices
ship by default**: add a row for your model under *Settings → Pricing*, otherwise runs are flagged "cost unknown".

### Cost budget (mid-run)

Each DONE `agent_response` step carries `usage`, so `max_cost_usd` is enforced **during** the run: the cumulative
usage of this process's steps (each step counted once; cached tokens are a subset of input and priced at the cached
rate, not double counted) is priced by the same model: `init.model` when priced, else the configured one. Crossing the
warning ratio emits a `cost watchdog` warning; crossing the effective budget stops agy, records the tokens used so far,
and escalates the task to `waiting_human`. A resumed conversation counts only the steps of the new process —
`result.usage` is cumulative across resumes and is not used. A budget stop keeps the conversation id, so the next run
resumes it. When neither the reported nor the configured model has a price, one log line says the limit can't be enforced and only the pre-dispatch guard applies.

## Quota and errors

- `You have exhausted your quota on this model.` / `RESOURCE_EXHAUSTED` are classified as `rate_limit` in
  `agent/errclass.go`, so the provider pause logic applies.
- Exit code 3 with an `AGY_ERROR` line (a model/agent error after partial output) and `result.status == "ERROR"` mark
  the run failed; partial output stays in the log. `finished_reason: print_timeout` is treated as a timeout (retry).

## Other

- **Images:** `-p` has no attach flag; `.task_attachments/` paths are listed in the prompt. Verified on agy 1.6.3: the agent's `read_file` tool sends a worktree image to the model as real image data.
- **Skills:** copied into `.agents/skills/<name>/` (verified on agy 1.6.3: workspace skills are discovered and listed in the system prompt).
- **Review fan-out:** passes run sequentially (agy's on-disk conversation store under concurrency is unverified).
- **Usage pool:** all configs without their own API key/ADC share one `antigravity:login` pool.

## Sign in from the UI

An admin can launch `agy login --no-browser` in a browser terminal via `GET /api/v1/providers/antigravity/login` (see [api.md](../api.md#provider-cli-login-terminal-admin-only)). It prints a sign-in URL; open it, sign in with Google, and paste the authorization code (or full callback URL) into the terminal. The window closes when agy exits 0, or, as a backup, once the token file `~/.gemini/antigravity-cli/antigravity-oauth-token` is written. The already-signed-in check uses `agy login --status` (falling back to the token file). If already signed in, the modal says "Already signed in" unless you chose **Re-authenticate**, which launches `agy login --no-browser` without logging out first, so a cancelled re-auth keeps the old login. **Unverified:** the successful paste-code path and whether `agy login` re-prompts when already signed in. In the UI: Settings → Health → the provider's CLI row → **Sign in** (or **Re-authenticate**) opens it; "not logged in" escalations and the paused banner link straight to it (`/settings/health?signin=<provider>`). **Use API key** on the same row is the alternative.

**Chat:** the chat terminal gets this provider config's `env` too, built by the same code as task runs (snapshot at process start). See [providers/README.md](README.md#subprocess-environment).
