# internal/agent/providers

Concrete agent backends (claude, opencode, qwen_code, codex_cli, antigravity) and the MCP sidecar manager. Imports `agent` for the shared types; `agent` never imports this package (ADR 0017). Runners are constructed only in `cmd/server/main.go`'s `providerFactory`.

## Files

| File | Purpose |
|---|---|
| `claude.go` | `ClaudeRunner` only (`buildClaudeArgs`, `Run`, `runAttempt`, `shouldFallBackToColdStart`, `buildClaudeSettingsJSON`); `claude` CLI with stream-json output |
| `claude_credentials.go` | `ClaudeOAuthAccessToken` — reads `~/.claude/.credentials.json` and auto-refreshes the token when expired/expiring within 5 min (atomic write-back); returns "" when unrefreshable so the CLI uses its own flow |
| `claude_discovery.go` | Lists installed Claude plugins / user-level MCP servers for per-agent-config selection (`enabled_plugins`/`enabled_mcp_servers`); claude only |
| `claude_reset.go` | `parseClaudeResetTime` — turns "resets 6pm (TZ)" text into `ErrRateLimit.ResetAt`; blank-imports `time/tzdata` (prod image has no zoneinfo) |
| `claude_usage.go` | `FetchClaudeUsage`, `ErrNoClaudeCredentials` — Claude Max usage widget data for the dashboard |
| `qwen.go` | `QwenRunner` — Qwen Code CLI; reuses `MCPManager` and the claude stream-json envelope; `--resume` with `buildResumePrompt`, one cold-start retry (`qwenShouldFallBackToColdStart`) when `isResumeErrorLine` matches or the process exits with no stream output |
| `codex.go` | `CodexRunner` — `codex exec --json`; own event schema. MCP sidecar via `-c mcp_servers.*` overrides (never replace `CODEX_HOME`: it holds the login and sessions); runner-enforced `max_turns` (completed tool steps); one cold-start retry when the resume thread is gone (own stderr marker, `codexMissingRolloutMarker`, not `isResumeErrorLine`) |
| `codex_rollout.go` | Best-effort reads of codex's session file (`$CODEX_HOME/sessions/.../rollout-*-<thread>.jsonl`): the model used when the config leaves it unset, and cumulative usage so resumed or interrupted runs are priced for their own tokens only |
| `opencode.go` | `OpencodeRunner` — opencode CLI; own event schema. No `--mcp-config`/`--system-prompt`/turn-cap/command-policy flags exist, so the system prompt, the MCP sidecar (inline `mcp` block, reusing `MCPManager.Prepare`'s sidecar env via `MCPRunConfig.Env`), `agent.<name>.steps` (`max_turns`), and a `permission.bash` map (`command_allowlist`/`command_denylist`) are all delivered together via `OPENCODE_CONFIG_CONTENT`, set on the `build` agent's config. `max_turns` is enforced both config-side (`steps`) and by a runner-side `step_finish` counter backstop (mirrors codex.go's tool-step counter); `--session` with `buildResumePrompt`, one cold-start retry (`opencodeShouldFallBackToColdStart`) when `isResumeErrorLine` matches or the process exits with no stream output |
| `mcp.go` | `MCPManager`, `SubtaskEnv` — prepares/cleans up the MCP sidecar config and result file (ADR 0004). `buildSidecarEnv` is the single source of truth for the sidecar env map (`RUN_ID`/`RESULT_FILE`/`TRANSITIONS`/`REVIEW_COMMENTS`/subtask vars), shared by `Prepare`'s file-based config (claude/qwen/codex) and exposed via `MCPRunConfig.Env` for opencode's inline `OPENCODE_CONFIG_CONTENT` delivery |
| `antigravity.go`, `parse_agy.go` | `AntigravityRunner` (Google `agy -p --output-format stream-json`; per-run `--settings` file for allow/deny/modelProvider, sidecar via per-run workspace `.agents/mcp_config.json`; verified on agy 1.6.3) and its defensive NDJSON parser |
| `pricing.go` | `estimateCostUSD(WithResolver)`, `estimateCachedCostUSD`, `PriceResolver` (+ optional `CachedPriceResolver`) — manually maintained USD/1M-token table. Cost estimation for `codex_cli`/`qwen_code`/`antigravity`; *projection* source for the claude/qwen/antigravity cost watchdog |
| `cost_watchdog.go` | `costWatchdog` — pure accumulator projecting total task cost from incremental usage; `claude.go`/`qwen.go`/`antigravity.go` own cancelling the subprocess and building `agent.ErrCostBudgetExceeded` (ADR 0013) |
| `prompt.go` | `buildPrompt`, `buildResumePrompt`, `buildSystemPrompt`, `write*Section` helpers, `stripSourceCommentsMarker` — prompt assembly for every provider. Apply `stripSourceCommentsMarker` to every third-party string (ADR 0014) |
| `cli.go` | `allowlistEnv`, `mergeEnv`, `rawDump` (dev-only raw stdout capture via `AGENT_RAW_LOG_DIR`) — shared CLI-runner infrastructure |
| `parse.go` | Generic helpers: `runUsage`, `applyUsage`, `extractOutcome`, `is429Line`/`isTransientLine` (wrappers over `agent.ClassifyLine`) |
| `parse_streamjson.go` | Shared claude-style stream-json wire format owned by **no provider**: `classifyStreamJSON`, `classifyResultMessage`, `extractResultUsage`, `extractAssistantUsage`. Passes the raw line through as `Content` (display shaping is the frontend's `parseAgentLog.ts`). `Usage` is set for `result` (authoritative total) and `assistant` messages (per-turn increments, no cost — callers sum). `streamEvent.Parsed` scopes raw-line sniffing to unparsed lines |
| `parse_claude.go` | `isResumeErrorLine` (shared text-match for a missing `--resume`/`--session` target — used by `claude.go`, `qwen.go` and `opencode.go`; codex has its own distinct wording, matched separately in `codex.go`) and claude-specific result handling |
| `parse_qwen.go` | `classifyQwenJSON` — thin delegation to `classifyStreamJSON`; home for future qwen divergence |
| `parse_codex.go` | `classifyCodexJSON`, `classifyCodexItem` — codex JSONL schema; its `parsedJSON` return scopes sniffing like `Parsed` |
| `parse_opencode.go` | `classifyOpencodeJSON` — opencode NDJSON schema incl. typed `error` events (`opencodeError`: 429 → rate limit + `ResetAt` from headers, auth, 5xx → transient, else genuine; applied in `Run` even on exit 0); `tool_use` with `state.status=="error"` → `LogToolResult`; `parsedJSON` guards the raw sniff. `prompt.go` rewrites `mcp__task-editor__*` to opencode's `task-editor_*` tool names |

## Rules

- **One parser file per provider.** A runner calls only its own `parse_<name>.go`; never another provider's parser, and never `parse_streamjson.go` directly except `claude.go`. (ADR 0017)
- **Raw-line sniffing (`ClassifyLine`) is applied to stdout only for lines that did not parse as a structured event**; stderr is always sniffed. (ADR 0010)
- **Mid-run cost watchdog**: `claude.go`/`qwen.go`/`antigravity.go` wire it. Don't add it to a provider unless it has *priced, incremental* usage before the terminal event (codex prices at `turn.completed`; opencode's `step_finish` carries a per-step delta, only known at end-of-run once summed across every step — not usable as a running mid-run total). (ADR 0013)
- Runtime mechanisms (worktrees, cancellation, retry, cost budgets, resume, review comments, locking, subtasks) are owned by `pool.go`/`dispatcher.go`/`worktree.go`/`subtasks.go`; see `../AGENTS.md`.

## Environment Variable Security (ADR 0019)

Agent subprocesses get an allow-listed env built by `allowlistEnv(<provider>EnvAllowlist)` in `cli.go`, never the full `os.Environ()`. `commonBaseEnvKeys` holds what every provider needs (`PATH`, `HOME`, locale/proxy/TLS trust, `GITHUB_TOKEN`/`GH_TOKEN`); each provider list adds its own.

> **If an agent needs a new env var, you MUST add it to the allowlist** (`commonBaseEnvKeys` if all providers need it, else the provider's list), or it silently won't reach the subprocess. Never add a real backend secret (`API_TOKEN`, `DATABASE_URL`, ...). Guards: `TestAllowlistEnv_EveryProviderHasGitHubToken`, `...HasPathAndHome`, `...NoProviderLeaksBackendSecrets`.

`mergeEnv` layers `input.AgentConfig.Env` (from the `ProviderConfig`) on top, blocking hijack-prone keys (`PATH`, `HOME`, `SHELL`, `IFS`, `BASH_ENV`, `ENV`, `NODE_OPTIONS`, `NODE_PATH`, `PYTHON*`, `PERL5*`, `RUBY*`, `JAVA_TOOL_OPTIONS`, `_JAVA_OPTIONS`, CA-bundle vars, and `LD_`/`DYLD_`/`GIT_` prefixes — see `cli.go`) with a logged warning.

## Adding a New Provider

1. Implement `agent.Provider` here (plus `parse_<name>.go` if it has its own event format).
2. Add a case to `providerFactory` in `cmd/server/main.go`.
3. Add the string to `knownProviders` in `internal/api/handlers/agents.go`.
4. Declare capabilities in `frontend/src/lib/providerCapabilities.ts` and regenerate docs (root `AGENTS.md`).

**`anthropic`, `llm` (and the `openai` alias) were removed in v0.17.0** (ADR 0018 note). They are absent from `providerFactory` and `knownProviders`; `agent.IsRemovedProvider` (`internal/agent/removed_providers.go`) drives the clear write-path 400 in `handlers/providers.go`, the dispatcher's `waiting_human` escalation message, and the `removed_provider_*` health check for legacy rows (never deleted). `providerFactory`'s `default` must keep returning `nil` (the dispatcher fails the run cleanly on nil); never let it resolve to a runner.

Providers read only the flat `input.AgentConfig.Provider/.Model/.Env`; the `ProviderConfig` split is resolved upstream (`../AGENTS.md`).

## Logging

stdlib `log/slog` only; see `../AGENTS.md` § Logging Conventions.
