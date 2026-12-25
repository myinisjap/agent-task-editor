# MCP Sidecar Tool Reference

The MCP (Model Context Protocol) sidecar is a small process (`mcp-server`) that runs alongside an agent subprocess, connected over stdio JSON-RPC. It exposes tools that let agents interact with the task system — signalling completion, requesting human input, persisting notes, and more.

> Looking to **create tickets from a chat client** (e.g. Claude Desktop)? That is a *separate* server, `mcp-board` — see [board-mcp.md](board-mcp.md). The sidecar documented here runs per agent run and intentionally does **not** expose task creation to the in-flow kanban agents.

## Which Providers Use It

| Provider | MCP Sidecar |
|---|---|
| `claude` | ✅ Yes (when `MCP_SERVER_PATH` is set) |
| `qwen_code` | ✅ Yes (when `MCP_SERVER_PATH` is set) |
| `codex_cli` | ✅ Yes (when `MCP_SERVER_PATH` is set) — via per-invocation `-c mcp_servers.*` config overrides |
| `antigravity` | ✅ Yes — via a per-run workspace `.agents/mcp_config.json` (server `task-editor`, called through agy's `call_mcp_tool`); `OUTCOME:` text marker kept as fallback |
| `opencode` | ✅ Yes (when `MCP_SERVER_PATH` is set) — opencode has no `--mcp-config` flag, so the server entry is passed inline in `OPENCODE_CONFIG_CONTENT`; the tools appear as `task-editor_<tool>` and a text `OUTCOME:` marker is kept as a fallback |

## How It Works

1. The runner (`ClaudeRunner` / `QwenRunner` / `CodexRunner` / `OpencodeRunner` / `AntigravityRunner`) calls `MCPManager.Prepare()` before starting the agent subprocess.
2. `Prepare()` writes a JSON config file that registers the `mcp-server` binary as an MCP server under the name `task-editor`.
3. For `claude`/`qwen_code`, the CLI receives `--mcp-config <tempfile>`, causing it to launch `mcp-server` as a child process. For `codex_cli`, which has no `--mcp-config` flag, the runner passes the same server entry as `-c mcp_servers.task-editor.*` config overrides on the command line, so no config file is written, concurrent runs can't clobber each other, and the user's own `CODEX_HOME` (login and session history) stays in use. For `opencode`, the entry goes into the inline `mcp` block of `OPENCODE_CONFIG_CONTENT`. For `antigravity`, the entry is written to a per-run workspace `.agents/mcp_config.json` (git-excluded, removed after the run) and called via `call_mcp_tool`.
4. The sidecar communicates over stdio using the MCP JSON-RPC protocol.
5. The sidecar reads `RUN_ID`, `RESULT_FILE`, and `TRANSITIONS` from its environment (set by `MCPManager.Prepare()`).
6. When `signal_complete` or `request_human` is called, the sidecar writes a result JSON file that the runner reads after the agent exits.

## Tool Reference

Tool names use the prefix `mcp__task-editor__` as injected by the CLI.

---

### `get_task_transitions`

Returns the available workflow transitions from the task's current label. Call this before `signal_complete` to know which outcome values are valid.

**Parameters:** none

**Returns:** JSON array of transition objects:
```json
[
  { "to_label": "agent-review", "path": "success" },
  { "to_label": "work", "path": "failure" }
]
```

Returns `"No transitions configured for this label."` if the workflow has no outgoing agent transitions from the current label.

---

### `signal_complete`

Call when your work is done. The system resolves the correct next workflow label based on the outcome + available transitions.

**Parameters:**

| Name | Type | Required | Description |
|---|---|---|---|
| `outcome` | `"success"` \| `"failure"` | ✅ | Whether the work succeeded or failed |
| `summary` | string | ✅ | Brief summary of what was done |

**Notes:**
- Always call `update_task_notes` before calling `signal_complete` to preserve context for subsequent agents.
- A missing or invalid `outcome` (anything but `success`/`failure`) is rejected with an error (`isError: true`); nothing is recorded, so call `signal_complete` again with a valid outcome.
- The sidecar also carries any notes/stored info accumulated during the run and flushes them alongside the result.
- If the agent exits with a non-zero code, the run is marked `failed` regardless of what was signalled.

---

### `request_human`

Pause the run and surface a message for human review. The task enters `waiting_human` status; no further agent processing occurs until a human approves or rejects.

**Parameters:**

| Name | Type | Required | Description |
|---|---|---|---|
| `message` | string | ✅ | Question or context for the human reviewer |

**Behaviour:**
- The task emits a `task.needs_human` WebSocket event with the message.
- The run's status is set to `waiting_human`.
- A human clicks Approve or Reject in the UI; the task transitions accordingly and `active_agent_run_id` is cleared.
- The agent subprocess is **not** killed when `request_human` is called — the sidecar returns `"pausing for human input"` and the agent should then exit (or the runner waits for it to finish).

---

### `update_task_notes`

Write structured notes to the task so subsequent agents in the workflow have context. Notes are markdown and are injected at the top of the next agent's prompt under `"NOTES FROM PRIOR AGENT:"`.

**Parameters:**

| Name | Type | Required | Description |
|---|---|---|---|
| `notes` | string | ✅ | Notes content (markdown supported) |
| `append` | boolean | — | If `true`, adds to the task's existing notes (from earlier stages and people) instead of replacing them. Default: `false` |

**Best practice:** Always call this before `signal_complete`. Use `append: true` if a prior agent's notes were present in your prompt (under "NOTES FROM PRIOR AGENT") to preserve them.

**Semantics:** the join happens when the run ends, against the task's notes as they are then, so a note a person adds mid-run survives. Several calls in one run combine in order; any call without `append: true` makes the run's combined text a replace. Task notes are capped at 64 KiB: the oldest 24 KiB (the plan) and the newest notes are kept, and the middle is trimmed with a marker.

---

### `store_info`

Store structured information about this run that will be visible in the task view after completion. Replaces any previously stored info for this run.

**Parameters:**

| Name | Type | Required | Description |
|---|---|---|---|
| `info` | string | ✅ | Information to store (markdown or plain text) |

**Use case:** Store a concise summary of what changed, what files were modified, or any notable decisions. This appears in the task detail view in the UI after the run completes.

Reviewer agents are encouraged to end with four short headings: **Changed**, **Risks**, **Verified**, **Not checked**. The [Review brief](workflows.md#review-brief) shows the latest `store_info` to the human approving the task.

---

### `resolve_comment`

Mark an inline diff review comment as addressed. It also resolves comments left on design files (the designer's prompt lists them with the artifact path). Open review comments appear in the agent's prompt under `"OPEN REVIEW COMMENTS"`, each with a `comment_id`. After making the fix for a comment, call this tool once with that ID.

**Parameters:**

| Name | Type | Required | Description |
|---|---|---|---|
| `comment_id` | string | ✅ | The `comment_id` from the OPEN REVIEW COMMENTS prompt section |
| `note` | string | ✅ | One-line description of how the comment was addressed |

**Behaviour:** resolutions are persisted immediately to the result file (so they survive even if the run never calls `signal_complete`), but the server only marks comments resolved in the database when the run finishes with status `completed` — a failed run's claimed fixes never landed on the branch. Unknown or already-resolved IDs are rejected with an error message. The resolution note is shown next to the comment in the diff viewer.

---

### `create_subtask`

Split the current task into a child task. **Only registered when the agent config has `subtasks_enabled`** (typically the planner). It writes live to `POST /tasks/{id}/subtasks`, so children appear on the board mid-run. The tool count above is 6, plus this one when enabled.

**Parameters:**

| Name | Type | Required | Description |
|---|---|---|---|
| `title` | string | ✅ | Short title of the subtask |
| `description` | string | ✅ | What the subtask should accomplish |
| `type` | string | | `feature` (default), `bug`, `chore`, `spike` |
| `file_scope` | string[] | | Repo-relative globs the subtask may change, e.g. `backend/internal/foo/**` (max 20 entries, 256 chars each; no leading `/` or `..`) |
| `repo_id` | string | | Id of another configured repo ([ADR 0041](adr/0041-multi-repo-work-as-parent-with-per-repo-children.md)). **Only advertised when the agent config also has `cross_repo_subtasks_enabled` or the task names related repos (`related_repo_ids` at creation); without the flag only those named repos are accepted.** The child is created there, forks from that repo's base, uses this task's workflow, and lands via its own pull request instead of merging back. Omit for this task's repo. When advertised, the planner prompt also lists registered repos (id, name, one-line description). |

**Behaviour:** the child lands on a human-gate (`agent_ignore`) label, branches off this task's branch, and merges back into it when it finishes. Depth is limited to 1 and the number of children is capped (`max_subtasks`, default 10). When the new subtask's `file_scope` overlaps a live sibling's, it automatically **depends on that sibling** and the tool result says so (`Its file scope overlaps <title> (<id>), so it depends on it and will run after it finishes.`). The subtask's prompt lists its scope, and files it changes outside the scope are flagged in its notes after the run (a warning, not a failure). When every subtask has finished, the parent gets an integration run (see [workflows.md](workflows.md#subtasks-agent-driven-decomposition)).

**When to fan out:** only when the task has **3 or more independent parts touching disjoint files**. Give each a directory-rooted `file_scope`. Otherwise don't fan out — write a single plan. Two parts, or parts that share files, should stay one task: overlapping scopes serialize and lose the benefit, and an unscoped subtask gets no overlap protection. A copy-paste planner prompt snippet is in [workflows.md](workflows.md#planner-prompt-guidance).

---

## Environment Variables (set by MCPManager)

The `mcp-server` binary reads these from its environment:

| Variable | Description |
|---|---|
| `RUN_ID` | UUID of the current agent run |
| `RESULT_FILE` | Path to a temp file where the sidecar writes the JSON result |
| `TRANSITIONS` | JSON array of `{"to_label":"...","path":"..."}` objects for the current task |
| `REVIEW_COMMENTS` | JSON array of the task's open review comments (used to validate `resolve_comment` IDs) |
| `SUBTASKS_ENABLED` | `"1"` when the run's config enables subtasks; gates `create_subtask` |
| `CROSS_REPO_SUBTASKS_ENABLED` | `"1"` when the config enables cross-repo subtasks (or the task names related repos); adds `repo_id` to `create_subtask` |
| `BACKEND_URL` / `TASK_ID` / `API_TOKEN` / `MAX_SUBTASKS` | Backend coordinates and per-run scoped token for `create_subtask`'s live POST (set when subtasks are enabled) |
| `PR_REVIEW` / `PR_REVIEW_PRIOR_IDS` | Set for review-only PR runs (`PR_REVIEW=1`); exposes `submit_pr_review` |
| `REVIEW_PASS` | `"1"` for a review fan-out pass; exposes only `submit_review_findings` |

## Building the MCP Server

```bash
cd backend
go build -o mcp-server ./cmd/mcp-server
```

Then set `MCP_SERVER_PATH=/path/to/mcp-server` in the server environment. When using `./dev.sh dev`, this is done automatically.

## `submit_pr_review`

Only listed for review-only PR runs (`PR_REVIEW=1`). Arguments: `summary`,
`comments[{path,line,start_line?,body}]` (line numbers on the head side of the
diff) and `resolved_prior[ids]` (earlier finding ids now fixed). ATE posts it
on the PR as a comment-only review. If never called, the run notes are used as
the summary.

## `submit_review_findings`

Only listed for review fan-out passes (`REVIEW_PASS=1`), where it is the **only**
tool: `get_task_transitions`, `signal_complete`, `request_human`, `store_info`,
`update_task_notes`, `resolve_comment`, `create_subtask` and `submit_pr_review`
are hidden and rejected. Arguments: `summary` and
`findings[{severity (blocker|major|minor|nit), confidence (high|medium|low), path?, line?, title, body}]`.
Call once; a second call replaces the first. A pass never decides pass/fail:
the pool aggregates all passes (see [Review fan-out](agents.md#review-fan-out)).
