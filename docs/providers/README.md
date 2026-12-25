# Providers

Each provider file describes the credentials, MCP support, limitations, and setup for a specific agent backend.

> **`anthropic` and `llm` were removed in v0.17.0.** New/updated provider configs using either are rejected by the
> API. Legacy configs that still reference them are kept but fail at dispatch with a clear error (the task escalates
> to `waiting_human`) and show up as an error on the Health page — switch them to a supported provider. See
> [anthropic.md](anthropic.md) and [llm.md](llm.md). An unrecognized provider string fails the run the same way.

| Provider string | File | MCP Tools | CLI Binary | Notes |
|---|---|---|---|---|
| `claude` | [claude.md](claude.md) | ✅ All 6 (7 w/ subtasks) | `claude` | Claude Max or API key; no `--image` flag (files via `.task_attachments/`) |
| `opencode` | [opencode.md](opencode.md) | ✅ All 6 (7 w/ subtasks) | `opencode` | MCP via inline `OPENCODE_CONFIG_CONTENT` (no `--mcp-config` flag); text OUTCOME marker kept as a fallback |
| `qwen_code` | [qwen_code.md](qwen_code.md) | ✅ All 6 (7 w/ subtasks) | `qwen` | Same MCP support as `claude` |
| `codex_cli` | [codex_cli.md](codex_cli.md) | ✅ All 6 (7 w/ subtasks) | `codex` | Sidecar via `-c mcp_servers.*` overrides (`CODEX_HOME` kept); native sandbox/approval system |
| `antigravity` | [antigravity.md](antigravity.md) | ✅ via workspace `.agents/mcp_config.json` | `agy` | Google sign-in or `GEMINI_API_KEY`; MCP sidecar via per-run workspace `.agents/mcp_config.json` (called through `call_mcp_tool`), OUTCOME text marker kept as fallback |

## MCP Tool Availability by Provider

| Tool | `claude` | `opencode` | `qwen_code` | `codex_cli` | `antigravity` |
|---|---|---|---|---|---|
| `get_task_transitions` | ✅ | ✅ | ✅ | ✅ | ✅ MCP |
| `signal_complete` | ✅ MCP | ✅ MCP | ✅ MCP | ✅ MCP | ✅ MCP |
| `request_human` | ✅ MCP | ✅ MCP | ✅ MCP | ✅ MCP | ✅ MCP |
| `update_task_notes` | ✅ MCP | ✅ MCP | ✅ MCP | ✅ MCP | ✅ MCP |
| `store_info` | ✅ MCP | ✅ MCP | ✅ MCP | ✅ MCP | ✅ MCP |
| `resolve_comment` | ✅ MCP | ✅ MCP | ✅ MCP | ✅ MCP | ✅ MCP |
| `create_subtask` (when `subtasks_enabled`) | ✅ MCP | ✅ MCP | ✅ MCP | ✅ MCP | ✅ MCP |

"MCP" = via MCP sidecar (requires `MCP_SERVER_PATH`). For `antigravity` the sidecar is delivered via a per-run workspace `.agents/mcp_config.json` and called through agy's `call_mcp_tool`; if the repo tracks its own copy, the outcome falls back to the text `OUTCOME: success|failure` marker (see [antigravity.md](antigravity.md)).

## Subprocess environment

The CLI-based providers (`claude`, `qwen_code`, `codex_cli`, `opencode`, `antigravity`) do **not**
inherit the backend process's full environment. Each provider subprocess only
receives:

- A small **per-provider allowlist** pulled from the backend's own
  environment — `PATH`/`HOME` (so the CLI can be found and can read its own
  credentials/config), a few locale/proxy/TLS-trust vars, and that provider's
  specific auth vars (e.g. `ANTHROPIC_API_KEY` for `claude`, `OPENAI_API_KEY`
  for `codex_cli`). See each provider's own "Credentials" section for the
  exact list, or `backend/internal/agent/providers/cli.go` for the
  authoritative allowlists.
- Whatever the agent config's own `env` field sets explicitly (filtered
  through a small execution-hijack denylist — `PATH`, `HOME`, `NODE_OPTIONS`, `BASH_ENV`, `LD_*`, `DYLD_*`, `GIT_*`,
  interpreter-path vars, CA-bundle vars,
  etc. can't be overridden this way).

This means a backend-only secret (e.g. the API's own `API_TOKEN`) is never visible to
an agent subprocess unless it happens to also be on that provider's
allowlist. If an agent needs a value that isn't on its provider's allowlist,
set it via that agent config's `env` field rather than relying on it being
present in the backend's environment.

The same env building applies to the **interactive chat terminal**
(`TerminalManager`, the `/chat/sessions/{id}/terminal` WebSocket). It launches
the same binaries with the same Bash access, so it gets the same per-provider
allowlist **plus the provider config's `env`**, built by the same code as task
runs (`providers.ProviderEnv`, wired in via `TerminalManager.ChatEnv`), with the
same credential rules (a custom base URL or the config's own credentials
withhold the server's key). Terminal vars, auto-update opt-outs, runtime paths
and board tools are applied after the config env, so it cannot undo them. A
running chat keeps the env it started with; a chat started again (idle reap,
Stop, server restart) uses the current config. If the config's credentials
cannot be used the chat fails with a message (WebSocket close code 4001; 4002 means the CLI exited and 4003 that another device took over the chat) instead
of using the server account.

## Monthly credit limits

A provider config can carry a monthly credit allowance (`monthly_credit_limit_usd`, `credit_reset_day`). ATE tracks it from its own run costs per account and falls back to the next provider when it is used up. See [agents.md#monthly-credit-limits](../agents.md#monthly-credit-limits).
