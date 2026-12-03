# Antigravity (`antigravity`)


  Health detects sign-in from `~/.gemini/antigravity-cli/antigravity-oauth-token` (verified on agy 1.5.21); the legacy `~/.gemini/oauth_creds.json`, `google_accounts.json`, `credentials.json` and `mcp-oauth-tokens.json` are still accepted. All under the agent home (`/home/agent`, the `agent-home` volume) as signed in.
Runs Google's Antigravity CLI (`agy`) headless: `agy -p "<prompt>" --output-format stream-json`.

The prompt stays in argv (`-p` takes text; no documented plain-stdin mode), so a prompt over ~120 KiB fails early with a clear "prompt too large" error.

> **UNVERIFIED — experimental.** Nobody has run `agy` live against this provider yet. Everything below comes from the
> agy CHANGELOG (1.0.0 – 1.5.21) and its GitHub issues, not from a live run. The parser is defensive (unknown events
> and fields are logged as stdout, never fatal), and every assumption is marked *unverified* in the code and in the
> capability matrix. A human should do the first live run and update this page.

## Install

Not installed by default. Build the backend image with the build arg:

```bash
INSTALL_AGY_CLI=true docker compose build     # or ./dev.sh --all-cli
```

`backend/Dockerfile` does not use the official `install.sh` (it ignores version env vars and always installs the latest build). Instead it downloads a pinned tarball per arch (`AGY_CLI_URL_AMD64` / `AGY_CLI_URL_ARM64`), verifies it with the pinned sha512 (`AGY_CLI_SHA512_*`), installs the `antigravity` binary as `/usr/local/bin/agy`, and fails the build if `agy --version` differs from `AGY_CLI_VERSION` (1.5.22). To bump, copy `version`, `url` and `sha512` from the `linux_amd64.json` and `linux_arm64.json` manifests under `https://antigravity-cli-auto-updater-974169037036.us-central1.run.app/manifests/`. Builds need `storage.googleapis.com`; the run.app manifest host is only needed when bumping. The `-all-cli` release image includes it.

**Permission rules:** the shared allow/deny command lists are translated to agy rules: a trailing `*` becomes a prefix (`rm -rf*` → `command(rm -rf)`), an inner `*` becomes an anchored regex (`git push * --force` → `command(regex:^git push .* --force$)`), and a `regex:<re>` pattern passes through. Deny rules apply even under `--dangerously-skip-permissions`.

**Auto-updater:** agy runs a background auto-updater and no disable switch is documented (none found in the
CHANGELOG). The running version can therefore drift from the pinned one; if the stream format changes, expect parser
surprises.

## Authentication

- **Primary:** the agent user's Google sign-in (Pro/Ultra plan), stored by agy under `~/.gemini/` and/or the system
  keyring. Use the Health page **Sign in** button, or log in inside the container:

  ```bash
  docker compose exec -u agent backend agy
  ```

  agy prints a sign-in URL; open it in a browser and finish the flow. On **macOS** a login done on the host lands in
  the Keychain and does **not** carry into the container — sign in inside the container.
  `~/.gemini/` persists in the `agent-home` named volume (keyring-only logins may not persist). Reset: `docker compose down`, then `docker volume rm <project>_agent-home`.
- **Fallbacks** (add to the provider config's `env`, or the backend environment — all three are on the allowlist in
  `providers/cli.go`): `GEMINI_API_KEY` (AI Studio key, billed separately, no plan quota), `AGY_ADC_AUTH`,
  `GOOGLE_APPLICATION_CREDENTIALS` (Google Cloud ADC).

The runner never overrides `HOME`, so the real `~/.gemini` login stays visible. The Health page always lists the Antigravity CLI row (even before an agent uses it, shown as "Not in use" when missing) and warns when `agy` is
present but no credentials are detected (a keyring-only login cannot be detected).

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
  agent config's effort.
- **Model list (UI):** the model field is a dropdown filled from `agy models --output-format json`, run as the agent user with the antigravity env allowlist, so the list reflects that login (an API key set only in the provider config env is not used for listing). Cached 5 min (failures not cached), 15 s timeout; on failure the field falls back to free text. "Custom…" allows any id. **Unverified:** the JSON shape; the parser accepts string arrays, object arrays (`id`/`name`/`model`/`displayName`) and `models`/`data`/`items` wrappers.

## Permissions (`command_allowlist` / `command_denylist`)

Written to a per-run settings file (private temp dir, mode 0600, removed after the run) passed with `--settings`:

```json
{"permissions": {"allow": ["command(git status*)", "mcp(task-editor/*)"], "deny": ["command(rm -rf*)"]}}
```

The shared lists are `*` globs, so only `command(<glob>)` rules are emitted (agy's `command(regex:...)` form is never
generated). **Unverified:** agy's matching semantics changed between builds, so what a glob matches may differ from
`claude`'s. Under `--dangerously-skip-permissions` an allowlist is not an exclusive restriction; rely on the denylist.

## MCP task tools

The task-editor sidecar (`signal_complete`, `request_human`, `update_task_notes`, `store_info`, `resolve_comment`,
`create_subtask`) is written as an `mcpServers` block into the per-run settings file **and** into
`mcp_config.json` in the same temp dir (agy's global location is `~/.gemini/config/mcp_config.json`). **Unverified:**
whether `--settings` accepts MCP servers, and no per-run config-dir flag is documented. If agy does not load the
sidecar, the runner still falls back to parsing `OUTCOME: success|failure` from the agent's text, as `opencode` does.
The interactive chat terminal has no board MCP for this provider.

## Resume

`--conversation <id>`. The id is read from the `init` event, falling back to the `result` event (the field name is
unverified; the parser tries `conversation_id`, `conversationId`, `session_id`, `id`). If agy exits with
`conversation "<id>" not found`, the runner starts a fresh conversation once (like `claude`). The interactive terminal
ignores resume (no confirmed "continue most recent" form).

## Turn cap

agy has no max-turns flag. The runner counts completed tool `step_update` events (any `step_type` that is not
known model prose such as `planner_response`/`thinking`; step ids are de-duplicated) and, past `max_turns`, stops the
process and returns `ErrMaxTurns` (the task escalates to `waiting_human`). `turns_used` is set. The `step_type`
vocabulary is unverified.

## Cost and pricing

agy reports token counts (input, output, `cache_read_tokens`) but no USD. Tokens are priced against the pricing
table, cached tokens at the cached rate (treated as a subset of input, as codex does — unverified). **No Gemini prices
ship by default**: add a row for your model under *Settings → Pricing*, otherwise runs are flagged "cost unknown".

## Quota and errors

- `You have exhausted your quota on this model.` / `RESOURCE_EXHAUSTED` are classified as `rate_limit` in
  `agent/errclass.go`, so the provider pause logic applies.
- Exit code 3 with an `AGY_ERROR` line (a model/agent error after partial output) and `result.status == "ERROR"` mark
  the run failed; partial output stays in the log. `finished_reason: print_timeout` is treated as a timeout (retry).

## Other

- **Images:** `-p` has no attach flag; `.task_attachments/` paths are listed in the prompt.
- **Skills:** copied into `.agents/skills/<name>/` (unverified directory).
- **Review fan-out:** passes run sequentially (agy's on-disk conversation store under concurrency is unverified).
- **Usage pool:** all configs without their own API key/ADC share one `antigravity:login` pool.

## Sign in from the UI

An admin can launch `agy` in a browser terminal via `GET /api/v1/providers/antigravity/login` (see [api.md](../api.md#provider-cli-login-terminal-admin-only)) to complete its interactive sign-in. `agy` shows a sign-in link on first launch; the window closes on its own once the token file `~/.gemini/antigravity-cli/antigravity-oauth-token` is written. If already signed in, the modal says "Already signed in" unless you chose **Re-authenticate** (which waits for the token to be rewritten). In the UI: Settings → Health → the provider's CLI row → **Sign in** (or **Re-authenticate**) opens it; "not logged in" escalations and the paused banner link straight to it (`/settings/health?signin=<provider>`). **Use API key** on the same row is the alternative.
