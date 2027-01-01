# REST API Reference

Base path: `/api/v1`

Authentication: `Authorization: Bearer <API_TOKEN>` on all requests (if `API_TOKEN` is set).

Request bodies are JSON unless noted. Responses are JSON. Request bodies are limited to 1 MB (task creation allows 50 MB for image uploads).

**Errors:** every `/api/v1/*` error response is JSON with a single consistent
shape, `{ "error": "message" }`, regardless of status code (400/401/404/409/
5xx/...). The one exception is a genuine WebSocket protocol-level upgrade
failure (a rejection that happens *inside* the upgrade handshake itself,
after auth has already passed) — those are logged server-side and the
connection is simply not established, with no HTTP body to parse. Pre-upgrade
rejections (bad/missing auth token or ticket) are JSON like everything else.

**List pagination:** `GET /tasks`, `GET /tasks/{id}/runs`, `GET
/provider-configs`, `GET /agents`, `GET /repos`, and `GET /workflows` are all
cursor-paginated on `(created_at, id)`, newest first. Each accepts
`?limit=` (clamped to an endpoint-specific max) and `?after=` (the id of the
last item from the previous page); when more items remain, the response
carries an `X-Next-Cursor` response header with the id to pass as the next
`after` — absent on the final page. The response body stays a plain JSON
array in every case. `GET /tasks/{id}/runs/{run_id}/logs` uses the same
cursor mechanics but with `before`/`X-Prev-Cursor`/`X-Has-More` since it pages
backwards from the most recent entry (see that endpoint below).

---

## Tasks

### Task Object

Key fields returned by task endpoints:

| Field | Type | Description |
|---|---|---|
| `id` | UUID | Task identifier |
| `title` | string | Task title |
| `description` | string | Task description |
| `type` | string | Task type (`feature`, `bug`, `chore`, etc.) |
| `label` | string | Current workflow label |
| `repo_id` | UUID | Associated repository |
| `workflow_id` | UUID | Associated workflow |
| `branch` | string | Git branch name (`ate-<slug>-<id>`); empty if not yet provisioned |
| `worktree_path` | string | Absolute path to the per-task git worktree; empty if torn down |
| `base_ref` | string | The git ref the branch was forked from |
| `agent_notes` | string | Persistent markdown notes written by agents |
| `git_state` | string | `""`, `pushed`, `pr_open`, `pr_merged`, `pr_closed` |
| `pr_url` | string | URL of the GitHub PR for the branch (set by `POST /tasks/{id}/pr` or the ghsync sweep); empty until a PR exists |
| `pr_mergeable` | string | `""`, `mergeable`, `conflicting`, `unknown` — GitHub's verdict on whether the PR still merges cleanly into its base branch, refreshed by the ghsync sweep; `unknown` while GitHub is still computing the test merge |
| `attachments` | string[] | Relative paths to uploaded attachment files |
| `paused` | boolean | Paused tasks are never picked up by the dispatcher |
| `archived` | boolean | Archived tasks are hidden from the default board view, skipped by the GitHub PR sweep, and never dispatched |
| `active_agent_run_id` | UUID? | Set while an agent run is in progress |
| `current_agent_run_id` | UUID? | ID of the most recent *real* agent run. A cost-budget or provider-unavailable "phantom" `waiting_human` escalation (no logs, no feedback) does not take this field — see [agents.md](agents.md#cost-budgets) |
| `priority` | integer | Dispatch priority: `-1`=low, `0`=normal (default), `1`=high, `2`=urgent. `ListAgentPickupTasks` orders eligible tasks by priority desc, then oldest first — see [agents.md#task-priority](agents.md#task-priority) |
| `queue_position` | integer? | Derived, read-time 0-based rank in the start order. Runs already queued in the worker pool (pending) come first, in the pool's order (human replies/steering, then priority desc, then arrival), followed by pickup-eligible tasks (priority desc, then oldest first). Only set when the task is queued **or** eligible for dispatch **and** the worker pool has no free slot (workers busy or already claimed by queued runs) |
| `cumulative_cost_usd` | number | Task's lifetime recorded cost across every run regardless of status (matching the dispatcher's cost-budget guard). Only populated on `GET /tasks/{id}`, since `GET /tasks/{id}/runs` is paginated — omitted (`0`) on list responses |
| `block_reason` | object? | Derived, read-time explanation of why a pickup-eligible task isn't currently being dispatched: `{code, message, clears_at, detail}`, where `code` is one of `paused`, `cost_budget_global`, `agent_ignore`, `dependency`, `retry_backoff`, `repo_not_ready`, `no_config`, `repo_concurrency`, `rate_limited`, `credit_limit`, `cost_budget`, `wip_limit`. Only the first reason the dispatcher would actually hit is reported, evaluated in that same order, so it never drifts from real dispatch behavior. `clears_at` is set only for the transient reasons (`rate_limited`, `credit_limit`, `retry_backoff`). `cost_budget_global` (the server's daily/monthly spend ceiling — see [agents.md#global-cost-ceiling](agents.md#global-cost-ceiling)) is checked second, right after `paused`, since it blocks every dispatch-eligible task at once rather than being task-specific. `null`/absent when the task isn't currently a dispatch candidate, or is a candidate with nothing blocking it (see `queue_position`, a separate concern) — see [agents.md#dispatcher](agents.md#dispatcher) |
| `auto_merge` | object? | Latest auto-merge verdict `{state, reason, message}` when the repo is `when_green`; blocking `reason`s include `checks_unreadable` / `reviews_unreadable` (the token cannot read checks / reviews), `change_set_order` (a change-set predecessor PR has not merged) and `change_set_sibling_failed` (a sibling PR is closed or failing) and `forge_unsupported` (Gitea is not supported yet; auto-merge is GitHub-only); see [task-sources.md](task-sources.md#auto-merge-when-green-opt-in) |
| `merge_order_pending` | array | Foreign child with an open PR: change-set predecessors whose PR has not merged, `[{task_id, title, pr_url}]`. Advisory (manual merges are never blocked); always an array |

---

### `GET /tasks`
List tasks, newest first. Returns an array of task objects (the body shape is
unchanged; pagination is carried in a response header). Archived tasks are
excluded unless `archived` is passed.

Query params (all optional, combinable):

| Param | Meaning |
|---|---|
| `q` | Case-insensitive substring search over title and description |
| `label` | Filter by label name |
| `repo_id` | Filter by repository |
| `type` | Filter by task type (`feature`, `bug`, …) |
| `git_state` | Filter by git state (`pushed`, `pr_open`, …) |
| `archived` | `all` includes archived tasks, `only` returns just archived tasks; omitted = hide archived |
| `limit` | Page size (default 200, clamped to 500) |
| `after` | Cursor for the next page — the id of the last task from the previous page |
| `view` | `summary` omits `description` and `agent_notes` from each task (the keys are absent, not empty); fetch `GET /tasks/{id}` for the full text. Omitted = full tasks, so the default body is unchanged. Any other value is a `400` |
| `attention` | `true` returns only tasks with a permanently failed side effect or an undismissed held source edit (filtered in SQL, so `limit`/`X-Next-Cursor` apply to the filtered set). `false` or omitted = no filter; other values are a `400` |

**Pagination:** results are cursor-paginated on `(created_at, id)`. When more
tasks remain, the response includes an `X-Next-Cursor` header whose value is the
id to pass as `after` on the next request. The header is absent on the final
page. To load everything, page until `X-Next-Cursor` is no longer present.

### `POST /tasks`
Create a task. Accepts JSON body or `multipart/form-data` (for image attachments).

**JSON body:**
```json
{
  "title": "string (required)",
  "description": "string",
  "type": "feature | bug | chore | ...",
  "repo_id": "uuid (required)",
  "workflow_id": "uuid (required)",
  "label": "string (optional, default not_ready)",
  "priority": "-1 | 0 | 1 | 2 (optional, default 0)"
}
```

**Multipart form** (`Content-Type: multipart/form-data`):
Same fields as form values, plus `attachments` (multiple file fields). Images are validated (max 10 MB each, image/* MIME type only) and stored in `UPLOAD_DIR`. Images wider or taller than 2000x2000px are downscaled on upload, preserving aspect ratio (GIF/WebP are re-encoded to PNG when resized); images that already fit, that declare a resolution above 4096x4096px, or that can't be decoded, are stored unchanged (the 4096x4096px decode ceiling protects against a small, highly-compressed file declaring an enormous pixel count).

The stored filename is always `<uuid><ext>`, where `<ext>` is derived from the *sniffed* image MIME type (`image/png`→`.png`, `image/jpeg`→`.jpg`, `image/gif`→`.gif`, `image/webp`→`.webp`) — the client-supplied filename's extension is discarded and never written to disk (#142). Uploads whose sniffed type isn't one of these are rejected with 400, even if the client extension looked plausible.

**Multi-repo fields** (optional, [ADR 0041](adr/0041-multi-repo-work-as-parent-with-per-repo-children.md)):
- `related_repo_ids: ["repo-uuid", ...]`: other repos the change touches; `repo_id` stays the primary repo. The names are stored per task (`task_related_repos`), the planner prompt says the change spans them and asks for one child per listed repo, and `create_subtask` may then target those repos even when the agent config's `cross_repo_subtasks_enabled` is off (naming repos here is the opt-in for this task).
- `children: [{"repo_id", "title", "description"}]`: children created in the same transaction as the task, with parent→child dependency edges, exactly as `create_subtask` would (same code path). `repo_id` may equal the task's. They land on the workflow's human-gate (`agent_ignore`) label whatever `label` the parent uses, so a parent created on `work` simply waits for its children. Both fields may be combined; the planner covers repos not named by a child.
- Multipart: repeat `related_repo_ids` as form values; send `children` as one JSON-encoded form field.
- Validation happens before anything is written (and before attachments are saved); a failure creates nothing: `400` for an unknown repo, a duplicate or primary repo in `related_repo_ids`, an empty child title or `repo_id`, or a child with any key other than `repo_id`/`title`/`description` (depth limit 1); `422` for more than 10 children or a workflow without an `agent_ignore` label.
- The `201` body is the task plus, when either field was sent, `related_repo_ids` (every repo stored) and `children` (`id`, `repo_id`, `repo_name`, `title`, `label`). Without the fields the request and response are unchanged.
- Task templates and schedules do not support these fields (out of scope).

New tasks default to the `not_ready` label. Pass `label` to place a task
directly on any column defined in the workflow (e.g. `work` to make it
immediately agent-eligible). Because this is initial placement rather than a
state-machine transition, it is not restricted to the workflow's transition
edges; an unknown label returns `400`. The [board MCP server](board-mcp.md)
uses this to create tickets straight into `work` from a chat client.

### `GET /tasks/{id}`
Get a single task.

### `PATCH /tasks/{id}`
Update task fields (title, description, type, repo_id, max_cost_usd, priority).
`max_cost_usd` is an advisory per-task cost budget cap in USD (optional,
defaults to 0/unlimited if omitted the field is preserved from the
existing value) — see [agents.md#cost-budgets](agents.md#cost-budgets).
`priority` is one of `-1` (low), `0` (normal), `1` (high), `2` (urgent);
omitted preserves the existing value — see
[agents.md#task-priority](agents.md#task-priority).

### `DELETE /tasks/{id}`
Delete a task and all associated runs/logs. Also tears down the per-task git worktree and removes uploaded attachments.

### `PATCH /tasks/{id}/label`
Move the task to a different label via the workflow engine. Goes through normal transition validation — `to_label` must be a valid transition from the current label.

```json
{ "to_label": "label-name", "note": "optional note", "force": false }
```

Set `"force": true` for a **force move**: an escape hatch for a wedged task that bypasses the workflow's transition table and moves the task to *any* label of its workflow (including back to `not_ready`). It is for human API callers only (agents move labels in-process, not through this endpoint). It still refuses with `409` while the task's agent run is live, returns `400` if `to_label` is not a label of the task's workflow, and otherwise behaves like a normal move: `active_agent_run_id` is cleared, `task.label_changed` is published, and terminal / create-PR hooks fire. The history row is recorded with trigger `human`, the token's actor, and a note of `Forced move` (or `Forced move: <your note>`).

Returns `400` if no transition exists, `403` if the transition requires human auth or the target label is `agent_ignore` (a `design_gate` label is the exception: agents may move tasks into it), `409` if the task's active agent run is still live (`pending`/`running`) — cancel the run first (see issue #244).

### `POST /tasks/{id}/side-effects/retry`
Re-queues the task's failed side effects (branch push, PR creation, source-issue write-back, change-set PR cross-link updates). These run from a durable outbox after the label change commits, with up to 8 retries and exponential backoff; once exhausted they show as `failed`. This makes the failed rows pending again with a fresh attempt budget and the background worker picks them up immediately. A task's terminal (branch cleanup) effect never runs while a still-wanted `create_pr` effect is outstanding; while it waits it shows as `pending` with last error "waiting for the pull request to be created" and this does not use up its attempts. Returns the task, including its `side_effects` array (the outstanding or failed effects, also returned by `GET /tasks` and `GET /tasks/{id}`). `404` if the task does not exist, `409` if it has no failed side effects. Progress is published as the `task.side_effect` WebSocket event.

### `DELETE /tasks/{id}/side-effects`
Dismisses (deletes) the task's failed side effects without retrying them, for ones that no longer apply. `204` on success, `404` if the task does not exist, `409` if it has no failed side effects.

### `POST /tasks/{id}/source-update/apply`
With `issue_sync_update_policy: always`, an edit to the source issue made *after* a human approved the task is held in `source_pending_update` instead of overwriting the task. This applies the held title, description and type to the task, clears the hold and publishes `task.updated`. Returns the task. `404` if the task does not exist, `409` if nothing is pending. See [task-sources.md](task-sources.md).

### `DELETE /tasks/{id}/source-update`
Discards the held source-issue edit without applying it. The same upstream text is not held again; a further edit to the issue is. Returns the task. `404` / `409` as above.

### `GET /tasks/{id}/human-decisions`
Returns the human replies to the task's `waiting_human` runs, oldest first (replied rows only; unanswered questions are excluded). Each item has `run_id`, `label`, `escalation_reason`, `question`, `reply`, `replied_at`, `asked_at` and `agent_name` (empty if the agent config was deleted). `404` if the task does not exist.

### `GET /tasks/{id}/label-history`
Returns the task's label-transition audit trail (`task_label_history`), oldest first:

```json
[
  {
    "id": "...",
    "task_id": "...",
    "from_label": "in_review",
    "to_label": "done",
    "trigger": "human",
    "actor_id": "alice",
    "note": "looks good",
    "created_at": "2026-01-01T00:00:00Z"
  }
]
```

Reserved actors: `policy` (autonomy auto-approvals), `pr-feedback-sync` (PR-feedback auto-transitions) and `auto-merge` (ATE merged the PR itself). They keep trigger `human` but are not human decisions; gate metrics and rule proposals exclude `pr-feedback-sync` and `auto-merge`.

`actor_id` is the resolved named-token actor (see `API_TOKENS` in
[getting-started.md](getting-started.md)) for human-triggered transitions —
`null`/empty when the legacy single shared `API_TOKEN` (or no auth) was used,
since that token has no associated name. For agent-triggered transitions,
`actor_id` is the agent run ID. `from_label` is `null` for the task's initial
label assignment.

### `POST /tasks/{id}/approve`
Human approval — follows the `success` human transition from the task's current label.

```json
{ "note": "optional note recorded in label history", "expected_label": "optional gate the caller saw", "expected_head": "optional commit the caller reviewed" }
```

Body is optional. Returns `400` if no `success` human transition is defined for the current label. If `expected_label` is given and the task is no longer on that label, returns `409` and nothing changes (the UI always sends it, so two quick approvals cannot pass two gates). If `expected_head` is given (the `head_sha` of the diff or review brief the caller saw) and the task's branch is now at a different commit, returns `409` with `code: "head_moved"` (plus `expected_head` and `current_head`), or `code: "branch_gone"` if the branch was removed; nothing changes. The check runs just before the transition and only resolves the ref. Callers that send nothing (MCP, policy approvals, bulk) are not checked, and neither are tasks without a branch.

### `POST /tasks/{id}/reject`
Human rejection — follows the `failure` human transition from the task's current label. The `note` is stored as feedback on the prior agent run and appears at the top of the next agent's prompt. `to_label` overrides the auto-resolved target.

```json
{
  "note": "optional feedback message",
  "to_label": "optional override label",
  "expected_label": "optional gate the caller saw"
}
```

Returns `400` if no `failure` human transition is defined and `to_label` is not provided. A stale `expected_label` returns `409` and nothing changes.

### `PATCH /tasks/{id}/notes`
Update the task's agent notes directly. Useful for UI or tooling that wants to set notes without an agent run.

```json
{ "notes": "markdown content", "append": false }
```

If `append` is `true`, new content is appended to existing notes with a blank line separator.

### `POST /tasks/{id}/rerun`
Releases the dispatch lock (`active_agent_run_id`) and resets the consecutive-failure count so the dispatcher re-dispatches the task. Returns `409` ("task has a run in progress; cancel it first") while the active run is `pending`/`running` — cancel it first via `POST /tasks/{id}/runs/{run_id}/cancel`. The lock is released only if it still points at the run that was read (compare-and-swap); if a new run claimed it meanwhile, the call is a `409` and changes nothing. A `running` run with no live process is cleared by restarting the server (startup recovery marks it interrupted).

Returns `204 No Content`.

### `GET /tasks/{id}/diff`
Get the task's accumulated changes — the diff of its per-task branch against the merge-base with the ref it forked from.

Returns `{ "branch": "...", "diff": "...", "head_sha": "..." }`. `head_sha` is the commit the diff was computed against (empty without a branch). If the branch no longer exists (usually deleted after a merge) it returns `410` with `{ "error": "...", "code": "branch_gone", "pr_url": "..." | null }` instead of a 500. `diff` is empty until an agent has been dispatched and a branch provisioned. When the task reaches a terminal label and the worktree is torn down, the diff is computed against the main repo clone (branch is preserved).

### `GET /tasks/{id}/diff/head`
Cheap check of the task's branch head, for an open review to notice that the branch moved. Returns `{ "branch": "...", "head_sha": "...", "branch_gone": false }`. It only resolves the ref (no diff is computed, no git locks). Without a branch: empty `branch` and `head_sha`.

### `GET /tasks/{id}/design`
Latest design revision of a task (see [designs.md](designs.md)). Returns `{revision, revision_count, previous_revision_number, artifacts, removed_paths, proposed_tasks, approval, save_default_path}`. `save_default_path` is the workflow's `design_save_path` rendered for this task (the approval panel's prefill). Each artifact is `{path, kind, size, sha256, change}` where `change` is `new`, `changed` or `unchanged` relative to the previous revision (everything is `new` for revision 1); `removed_paths` lists paths present in the previous revision but not this one. Proposed tasks carry decoded arrays (`related_repo_ids`, `depends_on` ordinals, `file_scope`, `artifact_refs`). `approval` is the approval of this revision or `null`. `404` with `"no design revisions"` when the task has none (distinct from `"task not found"`). Artifact content is not included; fetch it from the files route.

### `GET /tasks/{id}/design/revisions`
Array (oldest first, `[]` when empty) of revisions `{id, number, summary, base_sha, total_bytes, run_id, created_at, artifact_count, proposed_task_count}`.

### `GET /tasks/{id}/design/revisions/{n}`
Same shape as `GET /tasks/{id}/design`, for revision number `n` (>= 1). `400` for a non-numeric or non-positive `n`, `404` for an unknown revision.

### `GET /tasks/{id}/design/revisions/{n}/files/{path}`
Raw artifact content; `path` may contain `/` (e.g. `mockups/home.html`) and is percent-decoded, then validated (no `..`, absolute, backslash or hidden segments → `400`); unknown file → `404`. Every `200` carries:

- `Content-Security-Policy: default-src 'none'; style-src 'unsafe-inline'; script-src 'unsafe-inline'; img-src data:; font-src data:; sandbox allow-scripts`
- `X-Content-Type-Options: nosniff`
- `Content-Type` chosen by extension only: `.html` → `text/html`, `.md` → `text/markdown`, `.txt`/`tasks.yaml` → `text/plain`, `.png` → `image/png`, `.jpg` → `image/jpeg`, `.svg` → `image/svg+xml` (never HTML), otherwise `application/octet-stream`.
- `Content-Disposition: inline` for `.html` only; everything else (including SVG) is `attachment; filename=...`.

### `GET /tasks/{id}/design/diff?from=&to=`
Unified diff between two revisions, in the same git format as `GET /tasks/{id}/diff` (`diff --git a/<path> b/<path>`, `/dev/null` for added/removed files). Returns `{from, to, diff}`. Only text artifacts (markdown, html, text incl. `tasks.yaml`) are diffed; images are skipped. `from == to` gives an empty diff. `400` for missing/invalid params, `404` for an unknown revision.
### `POST /tasks/{id}/design/approve`
Approves a design revision (see [designs.md](designs.md)). Body: `{revision, target_workflow_id?, target_label?, tasks?, save?, note?}`. The target defaults to the design workflow's configured target and must be a build workflow with a non-terminal label. `tasks` holds per-task overrides keyed by proposed `ordinal`: `{ordinal, include?, title?, description?, repo_id?, related_repo_ids?, depends_on?}`; proposed tasks not listed are kept unchanged. `depends_on` replaces the proposed edges. Repos must be the design's repo or one of its related repos. In one transaction it creates the kept tasks on the target label (with `design_task_id`/`design_revision_id`, file scope, related repos and `depends_on` edges), records the approval and takes the gate's `success` transition; `created_task_ids` is in ordinal order. `201` with the approval; `200` with the existing approval when this revision was already approved (idempotent). `400` for an invalid body or target, a kept task that depends on an excluded one (unless `depends_on` drops the edge), a dependency cycle, an unknown ordinal, or an invalid `save` (see below). `404` for an unknown task or revision. `409` when the task is not on the design gate, the revision is not the latest, or an agent run is live. Publishes `task.design_approved`. `POST /tasks/{id}/approve` on a design gate returns `400` pointing here.

`save` is `{enabled, path?, mode?}`. With `enabled` true and mode `own_pr` (default) the approved revision's files are committed to a `design/<slug>` branch from the default branch and a docs PR is opened after the approval commits (best-effort, asynchronous). `path` is a repo-relative directory, default the workflow's `design_save_path` rendered (`{slug}`, `{date}`). `400` when the path is absolute, contains `..` or `.git`, would overwrite a non-design file, the repo has no supported forge remote, or (own_pr) the repo has no supported forge remote. Mode `first_task` instead commits the files onto the first created task's branch when its worktree is created, so they land in that task's PR; it needs every kept task in the design's repo with no related repos (`400` otherwise) and the `201` approval has `save_status` `waiting_task` (then `committed`, or `failed` with `save_error`). For own_pr the `201` approval has `save_status` `pending`; poll `GET /tasks/{id}/design` for `pr_open` (with `save_pr_url`) or `failed` (with `save_error`).

### `POST /tasks/{id}/design/save`
Retries (or enables) saving an approved design. Optional body `{path?}` overrides the stored path. Returns `202` with the approval (`save_status` `pending`); the result lands asynchronously. `400` for a non-design task, invalid path or no forge remote, `404` when the design is not approved, `409` when the docs PR is already open/merged or a save is running.


### `GET /tasks/{id}/design/build`
Build progress of an approved design: `{approval, total, done, tasks, docs}`. `tasks` follow the approval's creation order; each has `id, title, label, workflow_id, repo_id, archived, done, pr_url, merge_status, verify_status, blocked_by`. `done` is true when the task is archived or on a terminal label of its own workflow; `total` counts tasks that still exist (deleted ones drop out). `verify_status` is the latest verification (`pass`, `fail`, `timeout`, `error`) or empty. `blocked_by` lists only unsatisfied blockers (`{task_id, title, label}`) and may name tasks outside the design. `docs` is `{enabled, path, status, pr_url, error}` from the approval's save state. `404` for an unknown task or a design with no approval (`design not approved`). Task responses also carry derived `design_title` for tasks created from a design.

### `POST /tasks/{id}/design/follow-up`
Starts a follow-up design from an approved design. Body: `{title?, description?, reference_task_ids?}`; the title defaults to `Follow-up: <source title>`. Creates a task in the same design workflow (on `idea`, else the workflow's default start label, same repo and related repos) that references the source plus any extra approved designs (at most 5 references). `201` with the task. `400` when an extra reference is unknown or not an approved design, `404` unknown task, `409` when the source is not an approved design.

### `GET /tasks/{id}/design/links`
`{based_on: [{task_id, title, label, revision_number}], follow_ups: [{task_id, title, label}]}`: the approved designs this task references and the designs that reference it. Works before the first revision exists.

### Approved design lock
A design-workflow task on its terminal label can't change label: `PATCH /tasks/{id}/label` (including `force`), `POST /tasks/{id}/rerun`, `approve`, `reject` and bulk `move` return `409` (bulk: a per-task failure) with `approved designs can't be reopened; start a new design from it`. `POST /tasks` accepts `reference_design_task_ids` (design workflows only; each must be an approved design, else `400`).

### `GET /tasks/{id}/review-brief`
Deterministic review brief for a task waiting on a human (see
[workflows.md § Review brief](workflows.md#review-brief)). Returns `human_gate`,
`changed` (`files`, `additions`, `deletions`, `top_files`), `risk_flags`
(`[{code, reason, files}]`; codes `migration`, `auth_or_security`,
`dependencies`, `tests_removed`, `ci_config`, `large_change`,
`outside_plan_scope`), `verification` (latest verify result with `output_tail`,
or `null`), `runs` (`total`, `failed`, `rework_loops`, `cost_usd`,
`cost_unknown`), `agent_summary` (latest `store_info`, else the tail of
`agent_notes`; or `null`), `diff_available` (false without a resolvable
branch), `truncated` and `computed_at`. Works for any task, `404` if unknown.
No LLM calls; flags are advisory.

### `GET /tasks/{id}/autonomy-decision`
Latest autonomy decision for the task's current label (see
[workflows.md § Autonomy per gate](workflows.md#autonomy-per-gate)):
`{id, task_id, workflow_id, label, run_id, mode, decision, reasons: [{code, detail}], created_at, outcome, hold_seconds, due_at, note, outcome_at, outcome_actor}`
where `decision` is `approve` or `ask`. `outcome` is null for `ask`, otherwise
`pending`, `approved`, `held`, `superseded`, `skipped`, `failed` or `undone`; the
other outcome fields are null until set. `404` if the task is unknown or no
decision was recorded for its current label.

### `POST /tasks/{id}/autonomy/hold`
Cancels a pending auto-approval for the task's current label (decision outcome
`held`); the task becomes a normal review. Returns the decision (same shape as
above). `404` if the task is unknown; `409` if nothing is pending (for example
it was already approved: use undo).

### `POST /tasks/{id}/autonomy/undo`
Moves a task back to the gate it left by auto-approval. Only valid when the last
gate exit was by actor `policy`. Records label history (actor = caller, note
`Undo auto-approval`) and an `autonomy_escapes` row (source `undo`). Returns
`{task, pr_left_open, message}`; an already opened PR is left in place and
`pr_left_open` is true. `404` unknown task; `409` when archived, the last gate
exit was not by `policy`, the task is terminal-merged, or a run is live.

### `GET /tasks/{id}/autonomy/suggestions`
Candidate ask-rule conditions derived from the task (see
[workflows.md § Should have asked](workflows.md#should-have-asked)):
`{task_id, workflow_id, repo_id, label, policy_approved, decision_id,
diff_available, changed_files, changed_lines, path_globs: [{glob, kind, files}],
task_type, min_changed_lines}`. Without a diff `path_globs` is `[]` and
`min_changed_lines` null. `404` unknown task.

### `POST /tasks/{id}/autonomy/should-have-asked`
Body `{rule?: {path_globs?, task_type?, min_changed_lines?}, scope_repo,
label_scope: "this_gate"|"all_gates", send_back_note?, lesson?: {body, kind?}}`.
Records an escape (source `should_have_asked`) against the task's latest policy
approval, optionally creates the ask rule and an active lesson (same globs),
optionally sends the task back through its failure path, then may step the gate
down. Returns `{escape, rule, lesson, sent_back, send_back_error?, step_down,
task}`. `400` invalid rule/lesson/`label_scope`; `404` unknown task; `409` task
archived, not approved by the policy, or (with `send_back_note`) no failure path
or a live run. Nothing is written on a 4xx.

### `GET /autonomy/ask-rules`
Query `workflow_id`, `label`, `repo_id` (all optional). The `label` and `repo_id`
filters also return all-gates / all-repos rules. Newest first.

### `POST /autonomy/ask-rules`
Body `{workflow_id, label?, repo_id?, path_globs?, task_type?,
min_changed_lines?, source_task_id?}` with at least one condition. `201` with
the rule (`hit_count`, `last_hit_at`, `summary`); `400` for no condition, an
invalid glob (max 20, 256 chars each), `min_changed_lines < 1`, or an unknown
workflow, label or repo.

### `PATCH /autonomy/ask-rules/{id}`
Same fields; an explicit `null` clears `label`, `repo_id`, `task_type` or
`min_changed_lines`. `workflow_id` cannot change. The merged rule is
re-validated. `404` unknown rule.

### `DELETE /autonomy/ask-rules/{id}`
`204`, or `404`.

### `GET /workflows/{id}/labels/{label}/autonomy/history`
`{workflow_id, label, current_mode, changes: [{id, from_mode, to_mode, actor,
reason, created_at}], escapes: [{id, task_id, task_title, source, decision_id,
actor, note, rule_id, created_at, counted}], step_down: {escapes_counted,
threshold, window_days}}`, newest first, 200 each. `404` only for an unknown
workflow.

### `GET /settings/autonomy` / `PUT /settings/autonomy`
`{step_down_escapes (0–100, 0 = never step down; default 2),
step_down_window_days (1–365; default 14), proposal_provider_config_id (null =
rule proposals off), proposal_interval_hours (0–720, 0 = only on demand;
default 24)}`. The step-down fields are required on PUT; absent proposal fields
keep their stored values, and `proposal_provider_config_id: null` or `""` turns
proposals off. `400` for an unknown provider config.

### `GET /autonomy/rule-proposals`
Model-proposed ask rules (see [workflows.md § Suggested ask
rules](workflows.md#suggested-ask-rules)). Filters `workflow_id`, `label`,
`status` (`proposed` by default, `accepted`, `dismissed`, `all`). Each item:
`{id, workflow_id, label, repo_id, path_globs, task_type, min_changed_lines,
summary, rationale, evidence: [{task_id, title, kind: escape|rejected,
source}], caught, evidence_total, cost, clean_approvals, unknown, status,
run_id, provider_config_id, accepted_rule_id, decided_by, decided_at,
created_at, updated_at}`, best catches first, up to 200.

### `POST /autonomy/rule-proposals/{id}/accept`
Creates the ask rule (scoped to the proposal's gate, `created_by` the caller)
and marks the proposal accepted. `201 {proposal, rule}`. `404` unknown; `409`
already decided, an identical rule exists, or the gate or repo is gone.

### `POST /autonomy/rule-proposals/{id}/dismiss`
`200` with the proposal; `404` unknown; `409` already decided.

### `POST /workflows/{id}/labels/{label}/autonomy/proposals/run`
Starts a proposal run for the gate in the background. `202` with the run
(`status: running`). `400` not a human gate or no usable provider config set;
`404` unknown workflow or label; `409` a run is already in progress.

### `GET /workflows/{id}/labels/{label}/autonomy/proposal-runs`
Recent runs, newest first (`limit` 1–100, default 10): `{id, workflow_id,
label, trigger: schedule|manual, actor, status: running|succeeded|failed|skipped,
provider_config_id, evidence_count, proposal_count, flag_ideas: [{idea,
rationale}], error, cost_usd, input_tokens, output_tokens, started_at,
finished_at}`.

### `PATCH /tasks/{id}/always-ask`
Body `{"always_ask": true|false}`. Sets the per-task override that makes the
autonomy policy always ask a human at gates. Returns the task (with
`always_ask`); `404` if unknown.

### `GET /tasks/{id}/review-comments`
List all inline diff review comments on the task (open and resolved), ordered oldest-first.

### `POST /tasks/{id}/review-comments`
Add a persistent, file/line-anchored review comment to the task's diff:

```json
{
  "file_path": "src/main.go",
  "side": "new",
  "start_line": 10,
  "end_line": 12,
  "quoted_text": "x := 1",
  "body": "use the existing helper here"
}
```

Design-file comments add `design_revision_id` and `artifact_path` (both or neither; `file_path` is then set to `artifact_path`). The revision must belong to the task and contain the artifact. `start_line`/`end_line` of `0`/`0` means a whole-file comment (any artifact kind); line comments (`>= 1`) are only accepted on `markdown`/`text` artifacts. Responses and list entries carry `design_revision_id`/`artifact_path` (null for diff comments). Line `0` is otherwise invalid.

While a comment is **open**, it is injected into every subsequent agent run's prompt under `"OPEN REVIEW COMMENTS"` with its `comment_id`. Agents address the comment and resolve it via the MCP sidecar's `resolve_comment` tool; the server applies resolutions only when the run completes successfully. Humans can resolve/reopen via `PATCH`.

### `PATCH /tasks/{id}/review-comments/{comment_id}`
Resolve or reopen a comment:

```json
{ "status": "resolved", "resolution_note": "renamed in abc123" }
```

`{"status": "open"}` reopens a resolved comment (clears the resolution note and resolving run). Resolving an already-resolved comment returns `404`.

### `DELETE /tasks/{id}/review-comments/{comment_id}`
Delete a comment entirely. Returns `204 No Content`.

### `GET /tasks/{id}/pr-url`
Returns `{ "url": "..." }` — a GitHub `compare` URL with the PR **title and body pre-filled** (task title, description, agent notes, and commit subjects). Open it to create a fully-described PR in one click; no GitHub auth or `gh` CLI needed. Requires the repo to have a GitHub remote and the task to have a provisioned branch (else `400`).

### `POST /tasks/{id}/pr`
One-click PR creation. Pushes the task's branch to origin, then opens the PR via the GitHub REST API with the title from the task and a body assembled from the description, agent notes, and commit subjects. Stores the resulting PR URL and git state on the task and returns:
```json
{ "pr_url": "https://github.com/owner/repo/pull/42", "git_state": "pr_open" }
```
**Idempotent** — if a PR already exists for the branch, that PR is returned instead of erroring. Requires the repo to have a GitHub remote, the task to have a provisioned branch (else `400`), and a GitHub token (`GH_TOKEN`/`GITHUB_TOKEN`, or a `gh auth login`) (a PR-creation failure returns `502`).

### `GET /tasks/{id}/github-status`
Fetches live GitHub PR state for the task's branch, and (when a PR exists) refreshes GitHub's merge-conflict verdict for it. Returns:
```json
{ "git_state": "pr_open", "pr_url": "https://github.com/...", "pr_mergeable": "conflicting" }
```

### `PATCH /tasks/{id}/git-state`
Manually set the git state. Valid values: `""`, `pushed`, `pr_open`, `pr_merged`, `pr_closed`.

```json
{ "git_state": "pr_merged" }
```

### `PATCH /tasks/{id}/pause`
Pause or unpause a task. A paused task is never picked up by the dispatcher
(enforced in `ListAgentPickupTasks`), regardless of its current label. Pausing
does not change the task's `label` and does not interrupt an agent that is already
executing. It does stop a run that is still `pending` (queued in the worker pool)
or has not yet reached its provider: that run is cancelled before it starts. The flag persists across server restarts (it's
a DB column, not in-memory state).

```json
{ "paused": true }
```

Returns the updated `Task` object (with `paused: true`/`false`).

### `PATCH /tasks/{id}/archive`
Archive or unarchive a task. Archived tasks are hidden from the default board
view (`GET /tasks` excludes them unless `archived=all|only` is passed),
excluded from the GitHub PR status sweep, and never picked up by the
dispatcher. Archiving does not change the task's `label`, so unarchiving
restores it exactly where it was.

```json
{ "archived": true }
```

Returns the updated `Task` object. Archiving also reclaims the task's worktree,
so it returns `409` (`a run is currently active on this task; cancel the run
before archiving it`) while the task's run is `pending`/`running`. A run parked
in `waiting_human` does not block archiving (same as `DELETE /tasks/{id}`).
Unarchiving is never refused.

### `POST /tasks/bulk`
Apply one action to many tasks. Each task is processed independently — one
failure doesn't abort the rest.

```json
{
  "ids": ["uuid", "uuid"],
  "action": "move | pause | resume | archive | unarchive",
  "to_label": "required when action is move",
  "note": "optional transition note (move only)"
}
```

`move` transitions are validated through the workflow engine per task, exactly
like `PATCH /tasks/{id}/label`. A task whose active agent run is still live
(`pending`/`running`) is refused with a per-task error (the same message
`PATCH /tasks/{id}/label` returns as a `409`) rather than being moved — this
is the same guard, just reported per-task instead of aborting the whole
request. `archive` is refused per task the same way (the `409` message of
`PATCH /tasks/{id}/archive`); the other tasks are still archived. Response is `200` if every task succeeded,
`207 Multi-Status` if any failed:

```json
{
  "results": [
    { "id": "uuid", "ok": true },
    { "id": "uuid", "ok": false, "error": "no transition defined between these labels" }
  ]
}
```

---

## Task Dependencies

Peer task dependencies are a pure dispatch gate: a task with an unsatisfied
blocker is never picked up by the dispatcher, but humans can still move it
anywhere. Blocked-ness is derived at read time from the blocker's
label/archived state — it is never stored. Adding or removing an edge
publishes `task.updated` (see [websocket.md](websocket.md)) for both affected
tasks.

### `GET /tasks/{id}/dependencies`
List a task's dependency edges in both directions.

```json
{
  "blocked_by": [
    { "task_id": "uuid", "title": "...", "label": "...", "archived": false, "satisfied": true }
  ],
  "blocking": [
    { "task_id": "uuid", "title": "...", "label": "...", "archived": false, "satisfied": false }
  ],
  "blocked_by_count": 1,
  "blocking_count": 1
}
```

`blocked_by_count` is the number of *unsatisfied* blockers. `satisfied` on
`blocking` entries is always `false` — it isn't meaningful from this task's
perspective (a dependent's satisfaction is relative to its own other
blockers), the field is only present for shape symmetry with `blocked_by`.

### `POST /tasks/{id}/dependencies`
Add a dependency edge: this task depends on (is blocked by) `depends_on_task_id`.

```json
{ "depends_on_task_id": "uuid" }
```

Returns `204 No Content`. `400` if the two tasks are the same task, are in
different workflows, or the blocker's workflow has no terminal label (such an
edge could never be satisfied). `409` if the edge already exists, or if adding
it would create a cycle — the error message includes the cycle path, e.g.
`"dependency would create a cycle: A → B → C → A"`.

### `DELETE /tasks/{id}/dependencies/{dep_id}`
Remove a dependency edge. Idempotent — returns `204` even if the edge didn't
exist.

---

## Subtasks

Agent-driven child tasks (the `create_subtask` MCP tool posts here live during
a planning run so children appear on the board mid-run and the agent gets real
task ids back). Humans can also call this directly.

### `POST /tasks/{id}/subtasks`
Create a child task under the parent named in the path.

```json
{
  "title": "string (required)",
  "description": "string",
  "type": "feature | bug | ...",
  "label": "optional agent_ignore label override",
  "file_scope": ["repo-relative/globs/**"],
  "repo_id": "optional id of another configured repo (ADR 0041)"
}
```

- Depth limit 1 — a subtask cannot itself have subtasks (`400` if the parent
  is itself a subtask).
- The child lands on the workflow's first `agent_ignore` (human-gate) label by
  default, or the first label overall if the workflow has none. `label` can
  override this, but only to another `agent_ignore` label (`400` otherwise).
- Per-parent subtask cap: `10` by default, or the creating agent config's
  `max_subtasks` if the config that produced the parent's active run has
  `subtasks_enabled` and sets `max_subtasks` (`403` if `subtasks_enabled` is
  off for that config). Returns `422` if the cap is already reached.
- `file_scope` (optional): up to 20 repo-relative globs, 256 chars each, no newlines,
  no leading `/`, no `..` segments (`400` otherwise). If it overlaps the scope of a
  live (non-terminal, non-archived) scoped sibling, the new child gets a dependency
  on that sibling so they run sequentially. Unscoped subtasks get no overlap check.
  Creating a child resets the parent's `integration_status`.
- `repo_id` (optional, [ADR 0041](adr/0041-multi-repo-work-as-parent-with-per-repo-children.md)): omitted or equal to the parent's repo creates a normal child that merges back. Another repo creates a *foreign child*: it uses the **parent's workflow** (not the other repo's default), forks from that repo's base, and on reaching a terminal label is pushed and gets its own PR instead of merging into the parent branch. Its `merge_status` follows the PR: `pending` → `pr_open` → `merged` (or `pr_closed`). An unknown `repo_id` is `400`. When a creating run is in flight its config must have `cross_repo_subtasks_enabled` for a foreign `repo_id`, unless the repo is named in the parent's `related_repo_ids` (set at `POST /tasks`); `403` otherwise. With no creating run in scope (a human calling the endpoint directly) `repo_id` is allowed, mirroring how `subtasks_enabled` is only enforced for an in-flight run. Overlap serialization compares only siblings in the same repo. Depth limit and the per-parent cap apply unchanged.
- Readiness: the parent edge to a child is satisfied when a same-repo child is merged back (`merged`/`merge_conflict`), or a foreign child's PR is open/merged and its latest verify passed (none configured = passed). While not satisfied, the parent's `dependency` block reason lists each child with `waiting_on` (`merge_back|awaiting_pr|pr_closed|verify_failed`).
- Auto-creates a parent→child dependency edge (see Task Dependencies above) so
  the parent can't be dispatched again until every child finishes.
- Publishes `task.created` (with `parent_id`) and `task.updated` (for the
  parent) — see [websocket.md](websocket.md).

Returns `201` with the created task object (same shape as `POST /tasks`) plus
`overlap_dependencies: [{task_id, title, globs}]` (empty when none). Task objects
carry `file_scope` (always an array) and, for parents, `integration_status`
(`""`, `pending` or `done`).


Derived multi-repo fields on task objects (computed on read, never stored): `change_set_repo_count` (distinct repos across a multi-repo parent and its non-archived children, always >= 2, else `0`), `foreign_child` (the task's repo differs from its parent's), and, on `GET /tasks/{id}` only for a task with children, `rolled_up_cost_usd` (own cost plus every child's run cost, archived children included; `cumulative_cost_usd` stays the task's own cost). No parent cost cap is enforced.

### `GET /tasks/{id}/change-set`

Read-only change-set view ([ADR 0041](adr/0041-multi-repo-work-as-parent-with-per-repo-children.md)); `{id}` may be the parent or any child. For a family with at least one foreign child it returns `{multi_repo: true, parent: {task_id, title, repo_id, label, rolled_up_cost_usd}, merge_order: [child ids], children: [...]}`, children in created order (archived excluded). Each child has `task_id, title, repo_id, foreign, label, branch, git_state, pr_url, merge_status`, `verification` (`pass|fail|timeout|error|not_run`), `changed` (`{files, additions, deletions}` or `null` without a branch/diff), `auto_merge` (`{state, reason, message}` or `null`, e.g. reason `change_set_order`) and `merge_position` (1-based, or `null` when no child-to-child dependency exists). Otherwise `{multi_repo: false, merge_order: [], children: []}`. `404` for an unknown task. It runs git for the diff stats, so it is not part of the list endpoints.
---

## Task Templates

Reusable pre-filled `title`/`description`/`type` for recurring shapes of work
("upgrade dependency X", "fix flaky test"), plus an optional `workflow_id` that
tasks created from the template use (null/empty = repo/board default). In the
new-task form a template pre-fills the fields (and selects its workflow);
schedules create tasks in the template's workflow, falling back to the repo's.

### `GET /templates`
List all templates, sorted by name.

### `POST /templates`
Create a template. `name` is required and unique (`409` on conflict); `type`
defaults to `feature`. `workflow_id` is optional (`400` if the workflow does not exist).

```json
{ "name": "Upgrade dependency", "title": "Upgrade <pkg> to latest", "description": "…", "type": "chore", "workflow_id": null }
```

### `GET /templates/{id}`
Get a single template.

### `PUT /templates/{id}`
Update a template (same body as create; omitting `workflow_id` clears it). `404` if missing, `400` on unknown workflow, `409` on name conflict.

### `DELETE /templates/{id}`
Delete a template. Returns `204`.

---

## Skills

Provider-neutral Agent Skills library (see [skills.md](skills.md)). Admin-only:
the MCP sidecar's scoped tokens are rejected with 403 on every route here.

### `GET /skills`
List skills: `[{id, name, description, enabled, created_at, updated_at, agent_config_ids, repo_ids}]`.
`agent_config_ids` / `repo_ids` (list only, omitted when empty) are the ids the skill is attached to.

### `POST /skills`
Create from JSON `{"skill_md": "---\nname: x\ndescription: y\n---\n..."}` or an
`application/zip` body (max 1 MB; path traversal, absolute paths and symlinks
are rejected). `201` with the skill; `400` for invalid frontmatter/zip; `409`
if the name exists.

### `GET /skills/{id}`
The skill plus `skill_md` and `files`.

### `PATCH /skills/{id}`
`{"enabled"?: bool, "skill_md"?: string}` or a zip body to replace content (the
frontmatter `name` must stay the same).

### `DELETE /skills/{id}`
Deletes the skill and its folder; detaches it from all agents and repos.

### `GET /agents/{id}/skills`, `PUT /agents/{id}/skills`
### `GET /repos/{id}/skills`, `PUT /repos/{id}/skills`
`PUT` replaces the attached set: `{"skill_ids": ["..."]}`; `400` on an unknown
id. At run start the union of the agent's and repo's enabled skills is copied
into the worktree.

## Repo Lessons

Short curated lessons injected into agent prompts; see [lessons.md](lessons.md).
A lesson has `repo_id` (null = global), `kind`
(`convention|trap|command|decision|preference`), `body` (max 300 characters),
`path_globs[]`, `stages[]`, `citations[]`, `source` (`human|agent|distiller`),
`source_task_id`, `status` (`proposed|active|stale|retired`), `injected_count`,
`created_at`, `updated_at`, `last_checked_at`. Lists are not paginated.

### `GET /repos/{id}/lessons`
List the repo's own lessons (not global ones), newest first. Optional `?status=`.
`404` if the repo is missing, `400` for an invalid status.

### `POST /repos/{id}/lessons`
Create a repo lesson. `kind` and `body` are required; `status` defaults to
`active`, `source` to `human`, `citations` to `[]`. Returns `201`; `400` for an
invalid kind/status/source, empty or over-long body, non-array citations, or
globs/stages containing commas or newlines; `404` if the repo is missing.

### `GET /lessons`
List global lessons (`repo_id` null). Optional `?status=`.

### `POST /lessons`
Create a global lesson (same body as above). Returns `201`.

### `PATCH /lessons/{id}`
Partial update: omitted fields are kept. `repo_id` cannot change. `404` if
missing, `400` on invalid values.

### `DELETE /lessons/{id}`
Returns `204`, or `404` if missing.

### `POST /repos/{id}/lessons/distill`
Start the lesson distiller for a repo (background; returns `202` with the run).
`400` when no proposal provider config is set (`PUT /settings/autonomy`), `404`
for an unknown repo, `409` while a run is in progress. Drafts are stored as
lessons with `status: proposed`, `source: distiller`, `source_task_id` and
`citations` (`[{task_id,title,kind,quote}]`). See [lessons.md](lessons.md#distiller-proposed-lessons).

### `GET /repos/{id}/lessons/distill-runs`
Recent distiller runs, newest first (`?limit=`, default 10): status
(`running|succeeded|failed|skipped`), `evidence_count`, `proposal_count`,
`error`, `cost_usd`, tokens.

### `POST /lessons/{id}/dismiss`
Dismiss a proposed distiller lesson. It is deleted and its text remembered so the
same lesson is not offered again. `204`; `404` if missing; `409` if the lesson is
not a proposed distiller lesson. To accept a proposal use `PATCH /lessons/{id}`
with `{"status":"active"}` (plus any edits).

---

## Repo Map

A generated, refreshed codebase guide per repo; see [repo-map.md](repo-map.md).

### `GET /repos/{id}/map`
The latest successful map: `config` (`enabled`, `provider_config_id`,
`refresh_interval_hours`, `min_commits_behind`), `pages[]` (`slug`, `title`,
`body` markdown, `commit_sha`), `commit_sha`, `generated_at`, `head_sha`,
`commits_behind` (null when unknown), `layout_changed`, `stale`, `running` and
`last_run`. `pages` is empty before the first successful run.

### `PUT /repos/{id}/map/config`
Partial update of the per-repo opt-in and refresh policy. `400` for an unknown
provider config, enabling without one, or an out-of-range value.

### `POST /repos/{id}/map/generate`
Starts a run in the background; `202` with the running run row. `400` when the
map is not enabled or its provider is unavailable, `409` when a run is already
in progress or a global cost ceiling is reached.

### `GET /repos/{id}/map/runs`
Runs newest first (`?limit=` 1-100, default 10), each with `status`, `trigger`,
`commit_sha`, `page_count`, `char_count`, `error`, `cost_usd` and token counts.

### `GET /settings/repo-map`, `PUT /settings/repo-map`
Global `inject_labels` (default `["plan"]`) and `excluded_agent_ids`.

---

## Task Schedules

Recurring instantiation of a task template against a repo on a cron
expression. A background sweep fires due, enabled schedules and creates a
task, skipping the firing while an open task from a prior firing of the same
schedule still exists. See [task-templates.md](task-templates.md) for the
full behavior (dedup semantics, cron format, `not_ready` vs. unattended
agent-label targets).

### `GET /schedules`
List all schedules.

### `POST /schedules`
Create a schedule. `template_id`, `repo_id`, and `cron_expr` are required.
`400` if `cron_expr` fails to parse, if `template_id`/`repo_id` is missing,
if the repo has no workflow assigned, or if `target_label` isn't one of that
workflow's labels; `404` if `template_id` or `repo_id` doesn't exist.
`target_label` defaults to `not_ready`; `enabled` defaults to `true`.

```json
{ "template_id": "uuid", "repo_id": "uuid", "cron_expr": "0 6 * * 1", "target_label": "not_ready", "enabled": true }
```

### `GET /schedules/{id}`
Get a single schedule.

### `PUT /schedules/{id}`
Update a schedule's `cron_expr`/`target_label`/`enabled` (template/repo are
immutable after creation). `400` on invalid `cron_expr` or a `target_label`
that isn't one of the schedule's repo's workflow labels; `404` if missing.

### `DELETE /schedules/{id}`
Delete a schedule. Returns `204`.

---

## Intake Routing Rules

A match→apply table evaluated first-match-wins (by `sort_order`) at
task-creation time for the `issue` (issue import) and `schedule` sources. See
[task-sources.md](task-sources.md#intake-routing-rules) for the full
semantics — matching fields, the auto-start safety gate, and the
`issue_sync_label` deprecation.

### `GET /intake-rules`
List all rules, ordered by `sort_order` then `created_at` (the same order
evaluation walks).

### `POST /intake-rules`
Create a rule. `name` is required; every other field is optional and
defaults to "no constraint" (match fields) or "leave the caller's default"
(apply fields).

```json
{
  "name": "Bug triage",
  "match_source": "issue",
  "match_repo_id": "uuid",
  "match_labels": ["bug"],
  "apply_template_id": "uuid",
  "apply_priority": 1,
  "apply_target_label": "not_ready"
}
```

`400` if `match_source` isn't a recognized value, a `match_title_pattern`/
`match_body_pattern` doesn't compile as a Go regexp, `apply_priority` isn't
one of `-1`/`0`/`1`/`2`, `apply_max_cost_usd` is negative, `apply_target_label`
isn't a label in the effective workflow (`apply_workflow_id` if set, else the
repo pointed to by `match_repo_id`), or — the most important check —
`apply_target_label` targets an agent-triggerable (non-`agent_ignore`) label
without `match_author_assoc` restricted to `OWNER`/`MEMBER`/`COLLABORATOR`
(see the auto-start safety gate in task-sources.md). `404` if `match_repo_id`,
`apply_template_id`, or `apply_workflow_id` is set but doesn't exist.

### `GET /intake-rules/{id}`
Get a single rule. `404` if missing.

### `PUT /intake-rules/{id}`
Update a rule (same body and validation as create). `404` if missing.

### `DELETE /intake-rules/{id}`
Delete a rule. Returns `204`. Tasks that were previously matched by it keep
their `matched_rule_id` set to null (`ON DELETE SET NULL`) rather than being
altered.

### `POST /intake-rules/preview`
Preview which of a repo's most recently imported tasks (up to `limit`,
capped at 50) an unsaved or being-edited rule body would have matched,
using the same matcher the importer/scheduler call at runtime.

```json
{ "repo_id": "uuid", "limit": 20, "rule": { "match_labels": ["bug"] } }
```

```json
{
  "matches": [
    { "task_id": "uuid", "title": "Fix crash on startup", "matched": true, "target_label": "work" }
  ]
}
```

`400` if `repo_id` is missing; `404` if the repo doesn't exist.

---

## Agent Runs

### AgentRun Object

| Field | Type | Description |
|---|---|---|
| `id` | UUID | Run identifier |
| `task_id` | UUID | Associated task |
| `agent_config_id` | UUID | Agent config used for this run |
| `status` | string | `pending`, `running`, `completed`, `failed`, `waiting_human`, `cancelled` |
| `feedback` | string? | Feedback pending for the next run (failure summary, verify failure, PR review / rejection note); a run's inherited feedback is cleared once it succeeds |
| `finalizing_since` | string? | Set while the server finishes a run the agent already ended (safety-net commit, verify command, label move). The task is still busy: move, rerun, delete and archive return `409`, steer returns `409`, and Stop cancels verification (including child processes). Cleared on boot recovery |
| `stored_info` | string? | Info stored by the agent via `store_info`; visible in the task UI |
| `created_at` | RFC3339 | When the run was created |
| `started_at` | RFC3339? | When the run started executing |
| `completed_at` | RFC3339? | When the run finished |
| `input_tokens` | integer | Total input/prompt tokens consumed across the run (summed across all turns); `0` if the provider doesn't report usage |
| `output_tokens` | integer | Total output/completion tokens consumed across the run |
| `cost_usd` | number | Cost of the run in USD. Authoritative (CLI-reported) for `claude`/`opencode`; estimated from tokens against the user-editable pricing table (falling back to an internal hardcoded table) for `codex_cli`, `qwen_code`, and `antigravity`. See [agents.md § Cost & Usage Tracking](agents.md#cost--usage-tracking) |
| `cost_unknown` | integer | `1` if tokens were consumed but no pricing table row matched the model, so `cost_usd` was left at `0` as a placeholder rather than a computed figure. Set on the `codex_cli`, `qwen_code`, and `antigravity` estimation paths, and also for a `claude` run that ended before the CLI reported its final cost (cancelled, steered, timed out) on a model with no price. A `claude`/`opencode` run that reports its own cost keeps it (even a legitimate `0` under a subscription plan); a `claude` run that did not is estimated from the tokens seen so far via the price table. |
| `session_id` | string | Provider-side conversation session for this run (`claude`/`qwen_code` `session_id`, `opencode` `sessionID`, `codex_cli` `thread_id`, `antigravity` `conversation_id`); used to resume the session on a later run (see [agents.md § Session Resume](agents.md#session-resume)). Empty when the provider has no session |
| `turns_used` | integer | Internal agent turns this run actually consumed, to compare against the agent config's `max_turns` cap. `0` means *not reported*, never "zero turns": `claude`/`qwen_code` report the CLI's turn count, while `codex_cli`/`opencode`/`antigravity` report completed tool steps / `step_finish` events as a proxy |

### `GET /tasks/{id}/runs`
List a page of agent runs for a task (newest first) — cursor-paginated on
`(created_at, id)`, the same convention as `GET /tasks`.
Each run also carries `open_question`: the unanswered question while the run is the task's active `waiting_human` run (`""` when no text was given), `null` otherwise. The same field is on `GET /tasks/{id}/runs/{run_id}`.

Query params:

| Param | Meaning |
|---|---|
| `limit` | Page size (default 100, clamped to 500) |
| `after` | Cursor for the next page — the id of the last run from the previous page |

When more runs remain, the response includes an `X-Next-Cursor` header whose
value is the id to pass as `after` on the next request. The header is absent on
the final page. A long-lived task with retries/reruns can accumulate runs
without bound, so **do not** sum `cost_usd` over a single page to get a task's
total spend — use `Task.cumulative_cost_usd` (from `GET /tasks/{id}`) instead,
which is computed server-side across every run.

### `GET /tasks/{id}/runs/{run_id}`
Get a single run record.

### `GET /tasks/{id}/runs/{run_id}/logs/archive`
Download the run's archived logs as a gzip-compressed JSONL file
(`Content-Type: application/gzip`, `Content-Disposition: attachment;
filename="<run_id>.jsonl.gz"`). Available only after the log-retention pruner
archived the run (the run object then has `logs_archived_at` and
`logs_archive_path` set); `404` if the run isn't archived, belongs to another
task, the archive file is gone (expired or missing), or `LOG_ARCHIVE_DIR` is
unset. The file path is derived server-side from the run row only. See
[backup.md](backup.md#archiving-logs-before-deletion).

### `GET /tasks/{id}/verifications`
The task's repo verify-command results, newest first (at most 20); `[]` when
none. Each element is a `RunVerification`: `run_id`, `task_id`, `command`,
`status` (`pass`, `fail`, `timeout`, `error`), `exit_code` (null unless the
process exited on its own), `output` (tail of combined stdout/stderr, max
16 KiB), `truncated`, `duration_ms`, `head_sha` (worktree commit verified, may be
empty), `reused_from_run_id` (null unless the pass was reused from an earlier
run on the same commit and command), `created_at`. See
[workflows.md § Verify commands](workflows.md#verify-commands). Repos carry
`verify_command` and `verify_timeout_seconds`; workflow labels carry
`verify_mode` and `verify_command`; they also carry an optional `display_name` (UI title, max 64 chars). Labels may also set `pr_feedback_label` (see [workflows.md](workflows.md)). Workflows carry `kind` (`build`|`design`), `design_target_workflow_id`, `design_target_label` and `design_save_path`, and labels a `design_gate` flag; see [workflows.md § Design workflows](workflows.md#design-workflows-kind-design).

### `POST /repos/{id}/verify/try`, `GET /repos/{id}/verify/try`
"Try it" for a repo's verify command. `POST` takes `{"command": "...",
"timeout_seconds": 90}` (`command` required; same rules as `verify_command`: at
most 4096 characters, no NUL; `timeout_seconds` 1-3600, default the repo's
verify timeout, else 600) and starts a one-off run of that command (saved or
not) in a throwaway detached worktree of the repo's default branch, as the agent
user with the repo's runtime pins applied. The worktree is removed afterwards.
It returns `202` with a `VerifyTryResult` (`status: "running"`); poll `GET` until
`status` is no longer `running`. Fields: `id`, `repo_id`, `command`,
`timeout_seconds`, `status` (`running`, `pass`, `fail`, `timeout`, `error`),
`exit_code` (null unless the process exited on its own), `timed_out`,
`duration_ms`, `output_tail` (last 200 lines, at most 64 KiB), `truncated`,
`started_at`, `finished_at`. Errors: `400` bad command or timeout, `404`
unknown repo (or, for `GET`, no try yet), `409` a try is already running for
the repo or the repo isn't ready, `503` not available. Only one try runs per
repo at a time; the latest result is kept in memory only. It records nothing on
any task. Same auth tier as `PATCH /repos/{id}`.

### `GET /tasks/{id}/previews`
The latest preview screenshot capture, `{"capture": null}` when none.
`capture` has `id`, `status` (`running`, `ok`, `failed`), `error` (the failure
reason; for `ok` it lists routes that failed), `created_at`, `finished_at` and
`images` (`id`, `route`, `variant` = `after`, `width`, `height`, `url` served by
`GET /uploads/{task_id}/{filename}`). See
[workflows.md § Preview screenshots](workflows.md#preview-screenshots). Repos
carry `preview_command`, `preview_routes` (newline-separated paths, max 20) and
`preview_paths_glob` (newline-separated, empty = defaults); all three are
accepted on `POST`/`PATCH /repos`.

### `POST /tasks/{id}/runs/{run_id}/cancel`
Stop a pending or running agent run (kill switch). A `pending` run still waiting
in the pool queue is cancelled synchronously: it never starts, is marked
`cancelled`, the task is paused and the lock released before the response
(`202`, `status: "cancelled"`). For a running run the pool cancels the run's context —
killing CLI provider subprocesses and aborting HTTP provider requests — then,
once the provider returns, marks the run `cancelled` (not `failed`, and without
consuming retry budget), **pauses the task** so it isn't immediately
re-dispatched, clears the active-run lock, and broadcasts `task.agent_done`.

For a running run cancellation is asynchronous: a `202 Accepted` (`{ "status": "cancelling",
"run_id": "..." }`) means it was signalled, not that the run has fully stopped —
watch for the `task.agent_done` WebSocket event. Returns `409` if the run isn't
currently `pending` or `running` (already finished, or racing to finish) and `404` if the run
doesn't belong to the task. Resume the task (unpause) or hit re-run to dispatch
again.

### `POST /tasks/{id}/runs/{run_id}/reply`
Answer a `waiting_human` run's `request_human` question with text and let the
agent continue. Body: `{ "message": "..." }`. Starts a **new run** that resumes
the prior provider session where supported (`claude`, `qwen_code`, `codex_cli`, `opencode`, `antigravity`, unless the agent config
has `resume_sessions` off) so the reply lands as the next message of the same
conversation; otherwise it starts cold with the reply injected into the
prompt under `RESPONSE FROM HUMAN`. The task stays on its current label — a
reply is a conversation, not a workflow transition — and the replied-to run
keeps its `waiting_human` status (matching approve/reject). The reply is
recorded at the top of the new run's log.

Returns `202` with `{ "run_id": "<new run>" }`, `400` for an empty message,
`404` if the run doesn't belong to the task, `409` if the run isn't the task's
active `waiting_human` run (or no enabled agent config can serve it), `503` if
the worker pool is saturated.

### `POST /tasks/{id}/runs/{run_id}/steer`
Send a steering note to a run that is currently `running`. Body:
`{ "message": "..." }`. The provider subprocess is interrupted gracefully and a
**follow-up run** on the same task and label resumes the same provider session
(all five providers support resume; if the session or config can't resume it
cold-starts with the normal prompt) with the note under
`STEERING NOTE FROM HUMAN`. The interrupted run ends `interrupted`, not
`failed`: no retry-budget or consecutive-failure increment, no escalation, no
rework count, and the task is not paused. The dispatch lock is handed to the
follow-up run with a compare-and-swap, so it is never free in between. The note
is stored in `task_human_decisions` (`kind = 'steer'`, with the named-token
actor) and shown to later runs under `HUMAN DECISIONS ON THIS TASK`. A
`waiting_human` run keeps using `/reply`.

Returns `202` with `{ "status": "steering", "run_id": "<interrupted run>" }`,
`400` for an empty message, `404` if the run doesn't belong to the task, `409`
if the run isn't `running` or is no longer active, `503` if steering isn't
available.


### `GET /tasks/{id}/runs/{run_id}/logs`
Get a page of a run's persisted log entries, in chronological order (oldest
first). A long verbose run can produce tens of thousands of entries, so the
endpoint is paginated.

Entries are ordered by `(timestamp, seq)`. Timestamps have one-second
resolution, so each entry carries a monotonic int64 `seq` that gives a stable
order within the same second.

Query params:

| Param | Meaning |
|---|---|
| `limit` | Page size (default 200, clamped to 1000) |
| `before` | Cursor to load earlier entries — the id of the oldest entry you already have |

Omit `before` to get the most recent page (the tail). When earlier entries
remain, the response includes `X-Has-More: true` and an `X-Prev-Cursor` header
whose value is the id to pass as `before` to load the previous page. This is the
"load earlier" path that complements the capped WebSocket log replay.

```json
[
  {
    "id": "uuid",
    "agent_run_id": "uuid",
    "type": "system | stdout | stderr | tool_call | tool_result",
    "content": "string",
    "timestamp": "RFC3339"
  }
]
```

---

## Uploads

### `GET /uploads/{task_id}/{filename}`
Serve a task attachment image. Auth-gated like the rest of the API (sits inside the bearer-auth route group). Used by the frontend to display attached images.

Responses set `X-Content-Type-Options: nosniff` and `Content-Disposition: inline; filename=""`. `Content-Type` is derived from the stored file extension, which itself is derived from the sniffed image MIME type at upload time rather than any client-supplied filename — see the `attachments` note below (#142).

---

## Workflows

### `GET /workflows`
List a page of workflows, newest first (cursor-paginated on `(created_at,
id)`; `limit` default 200, max 500 — see Pagination note above).

### `POST /workflows`
Create a workflow.

```json
{ "name": "string", "description": "string" }
```

### `GET /workflows/{id}`
Get a workflow with its labels and transitions.

### `PUT /workflows/{id}`
Replace a workflow's full definition (labels + transitions).

### `DELETE /workflows/{id}`
Delete a workflow (fails if any tasks reference it).

### `GET /workflows/{id}/export.yaml`
Download the workflow as a YAML file.

### `PUT /workflows/{id}/yaml`
Replace a workflow's definition from YAML. Body is `application/yaml` or `text/yaml`. Design settings (`kind`, `design_target_*`, `design_save_path`, label `design_gate`) left out of the document keep their stored values; send `kind: build` or `design_gate: false` to remove them. Transition `agent_config` is persisted. See [workflows.md](workflows.md#design-workflows-kind-design).

### `POST /workflows/import`
Import a workflow from YAML. Body is `application/yaml` or `text/yaml`.

---

## Agent Configs

### `GET /agents`
List a page of agent configs (enabled or not), newest first (cursor-paginated
on `(created_at, id)`; `limit` default 200, max 500 — see Pagination note
above).

### `POST /agents`
Create an agent config.

```json
{
  "name": "string",
  "provider_config_id": "string",
  "fallback_provider_config_ids": ["string"],
  "labels": ["label1", "label2"],
  "system_prompt": "string",
  "max_tokens": 0,
  "timeout_secs": 600,
  "max_turns": 50,
  "max_retries": 3,
  "retry_backoff_secs": 30,
  "max_cost_usd": 0
}
```

`provider_config_id` references a [Provider Config](#provider-configs)
(provider/model/env — created separately via `POST /provider-configs`) and is
required. `provider`/`model`/`env` are no longer fields on the agent config
itself; `GET`/list responses embed the resolved provider config as
`provider_config` for convenience (see below).

`fallback_provider_config_ids` (optional, default `[]`) is the ordered list of
provider configs tried after `provider_config_id` when the earlier ones are at
their usage limit or paused (see
[agents.md#provider-list](agents.md#provider-list)). Each id must exist, be
distinct and differ from `provider_config_id` (`400` otherwise). On update,
omitting it keeps the stored list (minus a fallback promoted to primary); `[]`
clears it.

`escalation_ladder` (optional, default `[]`) is an array of `{provider_config_id, effort?, fallback_provider_config_ids?}` rungs; see [agents.md#escalation-ladder](agents.md#escalation-ladder). Unknown provider ids or invalid effort return `400`; omitted on update keeps the stored ladder. Runs carry `ladder_rung` (null when the config has no ladder).

`note` (optional string on create/update) is recorded on the config's new version. Responses carry `current_version` (latest version number, null if none). Behavioural edits write a version (see [agents.md#version-history](agents.md#version-history)); runs carry `agent_config_version` (null for runs from before version history).

- `GET /agents/{id}/versions` — version history, newest first, each with its `snapshot`, `actor_id`, `note`, `created_at`.
- `GET /agents/{id}/versions/{version}` — one version (`400` non-integer, `404` unknown).
- `POST /agents/{id}/versions/{version}/restore` — body `{note?}`; applies the snapshot as a new version and returns the updated config (`400` if it references a deleted provider config).

`GET /agents/{id}` also carries `running_experiment` (`{id, share_percent, started_at, note, control_tasks, candidate_tasks}` or null). A/B experiments (see [agents.md#experiments-ab](agents.md#experiments-ab)); runs carry `experiment_id` / `experiment_arm`:

- `GET /agents/{id}/experiments` — newest first, without results.
- `POST /agents/{id}/experiments` — body `{candidate: AgentConfigSnapshot, share_percent: 1-90, note?}`; `201` with the experiment (`400` invalid share/candidate or identical to the current config, `404`, `409` one already running).
- `GET /agents/{id}/experiments/{experimentId}` — the experiment with per-arm `results`.
- `POST /agents/{id}/experiments/{experimentId}/stop` — `409` unless running.
- `POST /agents/{id}/experiments/{experimentId}/promote` — body `{note?}`; writes the candidate as a new version, returns `{experiment, config}` (`400` if it references a deleted provider config, `409` unless running).

`max_retries`/`retry_backoff_secs` configure auto-retry for *transient*
provider errors (rate limits, network blips, upstream 5xx) — see
[agents.md#retry-policy](agents.md#retry-policy). Both are optional on
create/update and default to `3`/`30`.

`max_cost_usd` is an advisory per-task cost budget cap in USD, checked by
the dispatcher before each sweep-dispatch against the task's cumulative
recorded run cost — see [agents.md#cost-budgets](agents.md#cost-budgets).
Optional on create/update, defaults to `0` (unlimited). Tasks can also carry
their own `max_cost_usd` (see `PATCH /tasks/{id}` below); when both are set
the lower of the two applies.

If a label conflict exists with an already-enabled config, the new config is created in disabled state. The response includes an `X-Label-Conflict` header with the conflicting config name.

### `GET /agents/{id}`
Get a single agent config.

### `PUT /agents/{id}`
Replace an agent config. Supports `"enabled": true|false` to enable/disable. Enabling checks for label conflicts.

### `DELETE /agents/{id}`
Delete an agent config.

### `GET /agents/models?provider=<provider>`
Get the list of available models for a provider. Currently supports:
- `provider=claude` — returns a static list of Claude models
- `provider=opencode` — runs `opencode models` and returns its output
- `provider=antigravity` — runs `agy models --output-format json` as the agent user (antigravity env allowlist) and returns `[]` on failure; cached for 5 minutes

Returns:
```json
{
  "provider": "claude",
  "default_model": "claude-sonnet-4-6",
  "models": ["claude-sonnet-4-6", "claude-opus-4"]
}
```

### `GET /agents/claude-options`
Returns the Claude plugins and user-level MCP servers discovered on this
machine (from `~/.claude/plugins/installed_plugins.json` and the global
`mcpServers` key in `~/.claude.json`), for the frontend to present as
per-agent-config selection options. Claude-provider-specific for now; other
providers have no equivalent.

```json
{
  "plugins": [{ "id": "string", "name": "string", "marketplace": "string" }],
  "mcp_servers": ["string"]
}
```

---

## Provider Configs

The provider/model/env (API key) triple, split out of Agent Config so it can
be shared across multiple agent configs and chat sessions. See
[agents.md#provider-configs](agents.md#provider-configs) for the full field
reference.

### `GET /provider-configs`
List a page of provider configs, newest first (cursor-paginated on
`(created_at, id)`; `limit` default 200, max 500 — see Pagination note
above).

### `POST /provider-configs`
Create a provider config.

```json
{
  "name": "string",
  "provider": "claude | opencode | qwen_code | codex_cli | antigravity | ...",
  "model": "string",
  "env": "{\"ANTHROPIC_API_KEY\":\"sk-...\"}"
}
```

`env` is a JSON object *encoded as a string*, not a nested JSON object.

Optional: `monthly_credit_limit_usd` (number, `0`/`null` = no limit, negative = `400`) and `credit_reset_day` (integer 1-28, default `1`, otherwise `400`); see [agents.md#monthly-credit-limits](agents.md#monthly-credit-limits).

### `GET /provider-configs/{id}`
Get a single provider config.

### `PUT /provider-configs/{id}`
Partial update — omitted fields (including `model`) keep their existing
values.

### `GET /providers/usage`
Monthly credit state of every usage pool that has a limit: `{"pools": [{pool, provider_config_ids, provider_config_names, limit_usd, spent_usd, percent, reset_day, period_start, resets_at, unpriced_run_count, exhausted}]}`. Pools without a limit are omitted.

### `DELETE /provider-configs/{id}`
Delete a provider config. Blocked with `409` if any agent config or chat
session still references it.

### `env` is write-only

`env` values are **never returned** by any of the endpoints above, nor by
the `provider_config` embedded in `GET /agents`/`GET /agents/{id}` responses
or a chat session's `GET /chat/sessions/{id}` response. Every read masks each
value as the literal string `"***"`; key names are left visible so the UI can
show what's configured.

Writes resolve `env` against whatever is already stored, key by key:

- A value of `"***"` means "keep the value already stored for this key" —
  this is what makes it safe to fetch a config, edit an unrelated field, and
  PUT the whole thing back without wiping secrets you never saw.
- Any other value (including `""`) is an explicit overwrite.
- A key present in the stored `env` but **omitted** from the `env` object you
  send is deleted.
- Omitting `env` from the request body altogether (as opposed to sending an
  empty `{}`) means "leave the whole thing unchanged" — this is unrelated to
  per-key deletion above and is the only way to leave every key untouched
  without knowing what they currently are.

A malformed `env` (not a JSON object of string values) is rejected with
`400` on both `POST` and `PUT`.

This is redaction in the API response only — `env` is still stored in
cleartext in the SQLite database, and `GET /backup` (a raw DB snapshot)
still contains real values. See
[agents.md#environment-variable-security](agents.md#environment-variable-security).

---

## Repositories

### `GET /repos`
List a page of registered repositories, newest first (cursor-paginated on
`(created_at, id)`; `limit` default 200, max 500 — see Pagination note
above).

### `POST /repos`
Register a repository.

```json
{ "name": "string", "path": "/absolute/path/to/repo" }
```

If `REPO_BASE_DIR` is set, `path` must be within that directory.

### `GET /repos/{id}`
Get a repository record.

### `PATCH /repos/{id}`
Partial update. All fields are optional and merge with the repo's existing
values; setting `remote_url` or `workflow_id` to an empty string clears it.
The path is only validated (inside `REPO_BASE_DIR`, a git repository) when it changes, so the settings of a repo whose clone failed can still be edited.

```json
{
  "name": "string",
  "path": "/absolute/path/to/repo",
  "remote_url": "string|null",
  "workflow_id": "string|null",
  "issue_sync_enabled": true,
  "issue_sync_label": "string",
  "issue_writeback_enabled": true,
  "pr_review_auto_transition_enabled": true
}
```

`pr_review_auto_transition_enabled` (requires `remote_url`): when set,
`internal/ghsync` automatically transitions a task along its workflow's
"failure" human path (same target as a manual Reject) the first time a sweep
ingests new PR review feedback for it — a `changes_requested` review, a new
inline review comment, a newly-failing GitHub Actions check, or a
newly-detected merge conflict with the PR's base branch. Off by default; feedback is always ingested and surfaced in the next run's prompt
regardless of this flag. See [task-sources.md](task-sources.md).

### `DELETE /repos/{id}`
Unregister a repository.
Also stops a clone that is still running for the repo (its scratch directory is removed; the destination folder is never touched).

### `POST /repos/{id}/clone/retry`
Retry the clone of a repo whose `clone_status` is `error`. Optional body `{"remote_url": "..."}` supplies a corrected address; it gets the same checks as `POST /repos`. Returns `202` with the repo now `cloning` (watch `repo.clone_done` / `repo.clone_failed`). `400` for a bad address, or when the destination folder already exists (the message names it and says how to add it by path instead); `409` when the repo is already cloned or a clone is already running (two concurrent retries start one clone). The clone runs in a scratch directory next to the destination and is renamed into place, so a folder that existed before is never deleted.

While a repo is not `ready` its tasks are not dispatched (`repo_not_ready` block reason), issue import and PR review ingest skip it, and `POST /repos/{id}/runtime/detect`, `/verify/suggest`, `/verify/suggest-ai` and `/verify/try` return `409`. A clone that times out (30 minutes) or is interrupted by a server restart is recorded as `error`. URL credentials are removed from `clone_error`.

### `GET /repos/{id}/tree`
List files in the repository (recursive, respects `.gitignore`).

---

## GitHub

### `GET /github/auth-status`
Returns whether GitHub CLI credentials are present (used by the frontend to show/hide GitHub-related UI). Not a hard auth check.

### `POST /github/webhook`
Optional receiver for GitHub webhook deliveries, so PR state refreshes immediately instead of waiting for the next poll. **Not behind bearer auth** (GitHub cannot send the API token): it is authenticated by the HMAC-SHA256 `X-Hub-Signature-256` header, computed with `GITHUB_WEBHOOK_SECRET`. It returns `404` while that variable is unset. Request bodies are capped at 2 MB and must be `application/json`. Responses: `200` (`pong` for a ping, `duplicate` for a repeated `X-GitHub-Delivery`), `202` accepted (matching tasks refresh in the background), `204` event not handled, `400` bad body, `401` bad signature. The payload only selects which tasks to refresh; state is always re-fetched from GitHub. Setup and the handled event list are in [task-sources.md](task-sources.md#github-webhook-optional).

---

## Dashboard

### `GET /dashboard`
Returns aggregated statistics. `max_workers` is the global worker-pool size (`MAX_WORKERS`; per-repo caps are in `repo_concurrency`). `workflow_label_run_counts` gives, per workflow id and label, the non-archived tasks whose active run is `running` or `waiting_human` (only labels with at least one appear; `{}` when none). Pending, blocked, paused and held tasks are the label total in `workflow_label_counts` minus these. Home's "Agent working" is the running count; each running task uses one worker (review passes run inside that one run).

```json
{
  "label_counts": { "plan": 5, "work": 3 },
  "workflow_label_run_counts": { "<workflow id>": { "work": { "running": 2, "waiting_human": 1 } } },
  "max_workers": 4,
  "active_agents": [
    { "run_id": "...", "task_id": "...", "task_title": "...", "agent_name": "...", "started_at": "..." }
  ],
  "intervention_queue": [
    { "run_id": "...", "task_id": "...", "task_title": "...", "message": null, "created_at": "..." }
  ],
  "cost_total": { "input_tokens": 12345, "output_tokens": 6789, "cost_usd": 0.42, "run_count": 10, "unknown_count": 0 },
  "cost_by_provider": [
    { "provider": "claude", "unattributed": false, "input_tokens": 12345, "output_tokens": 6789, "cost_usd": 0.42, "run_count": 10, "unknown_count": 0 }
  ],
  "agent_config_stats": [
    {
      "agent_config_id": "...",
      "agent_name": "opus-on-review",
      "deleted": false,
      "provider": "claude",
      "providers": ["claude"],
      "run_count": 42,
      "completed_count": 35,
      "failed_count": 5,
      "waiting_human_count": 2,
      "cancelled_count": 0,
      "interrupted_count": 0,
      "unknown_count": 0,
      "success_rate_percent": 83.3,
      "avg_duration_secs": 187.4,
      "p90_duration_secs": 412.0,
      "avg_turns_used": 14.2,
      "p90_turns_used": 31.0,
      "max_turns": 50,
      "avg_runs_per_task": 1.6,
      "avg_transient_retries": 0.3,
      "tasks_with_retries": 4,
      "input_tokens": 512345,
      "output_tokens": 98765,
      "cost_usd": 3.87
    }
  ],
  "cost_by_day": [
    { "day": "2026-07-07", "input_tokens": 45678, "output_tokens": 12345, "cost_usd": 0.31, "run_count": 6, "unknown_count": 0 }
  ],
  "cost_by_task": [
    { "task_id": "...", "task_title": "Refactor auth flow", "input_tokens": 89012, "output_tokens": 23456, "cost_usd": 0.58, "run_count": 12, "unknown_count": 0 }
  ],
  "cost_by_repo": [
    { "repo_id": "...", "repo_name": "backend", "input_tokens": 89012, "output_tokens": 23456, "cost_usd": 0.58, "run_count": 12, "unknown_count": 0 }
  ],
  "claude_usage": {
    "available": true,
    "five_hour_percent": 42.5,
    "five_hour_resets_at": "2026-07-03T18:00:00Z",
    "weekly_percent": 12.0,
    "weekly_resets_at": "2026-07-10T00:00:00Z",
    "five_hour_available": true,
    "weekly_available": true,
    "monthly_credits_enabled": true,
    "monthly_credits_used": 125.0,
    "monthly_credits_limit": 500.0,
    "monthly_credits_percent": 25.0
  },
  "global_cost_budget": {
    "daily_limit_usd": 25.0,
    "monthly_limit_usd": 500.0,
    "daily_spent_usd": 4.10,
    "monthly_spent_usd": 88.20,
    "daily_unknown_count": 0,
    "monthly_unknown_count": 0,
    "tripped": false,
    "daily_forecast_usd": 9.75,
    "monthly_forecast_usd": 195.0
  },
  "today": { "day": "2026-07-07", "cost_usd": 0.31, "run_count": 6, "unknown_count": 0, "done_count": 3, "verify_total": 5, "verify_passed": 4, "runs_started": 9 },
  "cost_day_boundary": "UTC"
}
```

- **One definition of spend.** Every cost figure below (`cost_total`, `cost_by_day`, `cost_by_provider`, `cost_by_repo`, `cost_by_task`, `agent_config_stats`, `today`, the global spend caps, the monthly credits and the `get_costs` board tool) counts **every run that used tokens (or has a cost), whatever its ending**: completed, failed, waiting_human, cancelled, interrupted or still running. The shared filter is the `spend_runs` view. Each total carries `unknown_count`: the runs in it with no known price, whose cost is not in `cost_usd`. Show "unknown" or "+ n unpriced" instead of $0.00. **Days are UTC calendar days** of the run's `created_at`, the same boundary the spend cap uses; `cost_day_boundary` names it. After an upgrade totals can change, because cancelled and interrupted runs are now counted.
- `today` — activity since **UTC** midnight (the same day boundary as the spend cap and `cost_by_day`), window `[midnight, next midnight)`; `day` is that date. `cost_usd` / `run_count` / `unknown_count` are today's spend (always present, whether or not a cap is set). `done_count` is the number of distinct non-archived tasks that entered an `is_terminal` label (from label history), at most once per task. `verify_total` / `verify_passed` count verification records (same source as the `task.verification` WS event; `verify_passed` is status `pass`; archived tasks are not filtered out); the client computes the percentage. `runs_started` counts agent runs by `started_at`.
- `label_counts` — number of tasks currently in each workflow label.
- `active_agents` — agent runs currently in progress.
- `intervention_queue` — runs in `waiting_human`, awaiting a human. Each item includes the task's current `task_label` and `workflow_id` so clients can tell whether approve/reject apply (a human `success`/`failure` transition from that label) or only a reply does. (The Dashboard UI now uses [`GET /needs-me`](#get-needs-me) instead, which also covers human gates and PR conflicts.)
- `cost_total` / `cost_by_provider` — aggregate token/cost usage across every
  spend run (see above), computed from data already recorded in this app's own
  database. `cost_by_provider` groups by the provider each run **really
  used** (`agent_runs.provider`, set at dispatch, so a fallback run is credited
  to the fallback). Runs with no recorded provider (older runs, or a provider
  config deleted before the provider was recorded) form one row with
  `provider: ""` and `unattributed: true`, so the rows add up to the total.
- `agent_config_stats` — per-agent-config run analytics, sorted by
  `run_count` descending, so you can see which model/provider/agent config
  is actually performing rather than guessing. For each agent config still
  present in the database it aggregates: completed/failed/waiting_human
  counts and the resulting `success_rate_percent`; average and p90 run
  duration (`avg_duration_secs` / `p90_duration_secs`, seconds); average
  runs per task (`avg_runs_per_task` — how many `agent_runs` rows a done
  task needed under this config before reaching a terminal label; note this
  counts *dispatch/retry cycles*, not the internal LLM turns within a
  single run that `max_turns` caps, which are reported separately as
  `avg_turns_used`/`p90_turns_used` — see
  [`docs/agents.md`](agents.md#agent-configs) for that distinction);
  average and p90 *internal agent turns* actually used per run
  (`avg_turns_used` / `p90_turns_used`), alongside the config's current
  `max_turns` cap, so the cap can be tuned against real usage rather than
  guesswork. Both turn aggregates average only over runs that actually
  reported a count: `claude`/`qwen_code` report the CLI's turn count,
  while `codex_cli`/`opencode`/`antigravity` report completed tool steps /
  `step_finish` events as a proxy (see `turns_used` on the run object);
  a transient-retry snapshot (`avg_transient_retries`, `tasks_with_retries`);
  and token/cost totals. Every spend run is included, so the rows add up to
  `cost_total`; runs of a deleted agent config share one row with
  `deleted: true` and an empty `agent_config_id`/`agent_name`. `providers`
  lists every provider the runs really used (`provider` is the first, kept
  for compatibility). `cancelled_count` and `interrupted_count` are reported
  next to the other outcomes. **`p90_duration_secs` and `p90_turns_used`
  leave out cancelled and interrupted runs on purpose**, since they stopped
  early. Two important caveats:
  1. **Proportional split vs. last-run attribution**: `avg_runs_per_task` is
     a proportional split — each done task contributes 1.0 "task credit"
     divided across every agent config that ran on it, weighted by that
     config's share of the task's total runs. A task retried twice under
     agent A and then finished by agent B in one run gives A 2/3 of a task
     credit (and 2 runs) and B 1/3 of a task credit (and 1 run). The retry
     fields (`avg_transient_retries`, `tasks_with_retries`), by contrast,
     are still attributed entirely to the task's **last** run's agent
     config.
  2. **Live, resettable retry snapshot**: the retry fields read
     `tasks.transient_retry_count` as it stands *right now* for tasks
     currently sitting on a terminal label. That counter resets to `0` on
     success or escalation to a human, so these numbers are a live snapshot
     of "how many done tasks currently have a nonzero retry count", **not**
     a lifetime/historical count of every transient retry that ever
     happened for that agent config.
- `claude_usage` — **live** rate-limit utilization for the current Claude
  account, fetched directly from Anthropic's OAuth usage endpoint (distinct
  from `cost_total`, which is derived from local run records). `available`
  is `false` (with other fields zeroed/omitted) when the server has no
  Claude OAuth credentials (`~/.claude/.credentials.json`, from `claude
  login`) or the live fetch failed for any reason — this never causes the
  `/dashboard` request itself to fail. See
  [`docs/providers/claude.md`](providers/claude.md) for details on the
  credential requirement.
- `cost_by_day` — daily token/cost/run-count rollup, most recent day first,
  capped at the last 30 days with recorded activity. Same spend definition
  as `cost_total`; `day` is the UTC date of `created_at`.
- `cost_by_task` — the 20 highest-cost tasks by cumulative `cost_usd`.
  Same spend definition as `cost_total`, which is also what the
  dispatcher's cost-budget guard counts — see
  [agents.md#cost-budgets](agents.md#cost-budgets).
- `cost_by_repo` — per-repo token/cost rollup, sorted by cost descending,
  joined through `tasks` since `agent_runs` has no `repo_id` of its own.
  Same spend definition as `cost_by_task`. The companion to
  `cost_by_task`/`cost_by_provider` for answering "which repo is expensive"
  before setting a per-repo `repos.max_concurrent_runs` limit.
- `global_cost_budget` — the server's global daily/monthly spend-ceiling
  status (`MAX_DAILY_COST_USD`/`MAX_MONTHLY_COST_USD`) plus a simple
  burn-rate forecast per configured period — see
  [agents.md#global-cost-ceiling](agents.md#global-cost-ceiling). Present
  only when at least one of the two env vars is configured; `tripped_reason`
  (`"daily"` or `"monthly"`) is present only when `tripped` is `true`.
  `daily_forecast_usd`/`monthly_forecast_usd` are present only when the
  corresponding limit is configured.

### `GET /needs-me`

The single server-side definition of "needs me". Returns `{ "items": [...] }`,
oldest first (`since` ascending). Each task appears at most once with one
primary `reason`; precedence is `waiting_human` > `change_set_partial` > `pr_conflict` > `auto_approving` > `human_gate`.
The response also carries `approved_by_policy`: policy approvals from the last 24h
(`task_id, task_title, repo_id, workflow_id, label, gate_label, approved_at, note,
decision_id, pr_url?, undoable, changed?`; `changed` is the diff size `{files, additions, deletions}` when computable), latest per task, always an array.

```json
{ "items": [
  { "task_id": "...", "task_title": "...", "repo_id": "...", "workflow_id": "...", "label": "review",
    "reason": "human_gate", "since": "2026-01-01T12:00:00Z" },
  { "task_id": "...", "task_title": "...", "repo_id": "...", "workflow_id": "...", "label": "work",
    "reason": "waiting_human", "run_id": "...", "message": "Which DB?",
    "since": "2026-01-01T12:05:00Z" }
] }
```

- `waiting_human` — the task's active run is `waiting_human`; `run_id` and
  `message` are set when present. `message` is the open question: the agent's question for `escalation_reason` `agent_question`, or the system's reason text for other escalations (turn limit, budget, repeated failures), falling back to the run's feedback, then notes, when none is stored. An answered question, or one whose run is no longer the task's active run, is not reported.
- `change_set_partial` — reported on a multi-repo **parent** (ADR 0041): at least one foreign child's PR is merged and another failed (PR closed unmerged, or never landed after a permanent push/PR failure). Item carries `message` and `change_set: { merged: [...], failed: [...] }`, each entry `{ task_id, title, repo_id, pr_url?, state }` with `state` `pr_merged`, `pr_closed` or `land_failed`. Shown even when the parent is paused or terminal. ATE never reverts merged work; rerun the failed child or archive it to clear.
- Design gate: a `human_gate`/`auto_approving` item on a `design_gate` label with at least one revision also carries `design: { revision, docs, mockups, proposed_tasks }` (latest revision; docs = markdown files, mockups = html/image files). Task objects carry a derived `design_revision_number` (latest revision, `0` when none).
- `pr_conflict` — `git_state` is `pr_open` and `pr_mergeable` is `conflicting`.
- `auto_approving` — a pending auto-approval exists for the task's current gate
  label; `due_at` is when it will be approved and `decision_id` the decision.
  The task is not also reported as `human_gate`. Hold it with
  `POST /tasks/{id}/autonomy/hold`.
- `human_gate` — the task is on a non-terminal label with no agent-triggerable
  outbound transition and at least one human transition (same rule as
  `workflow.IsHumanGateLabel`), with no pending/running run. `agent_ignore`
  backlog labels (e.g. `not_ready`) are not gates here.
  Gate items may carry `risk_flags` (an array of review-brief flag codes, see
  [`GET /tasks/{id}/review-brief`](#get-tasksidreview-brief)); it is omitted when
  the branch diff is unavailable or no flag fired. Gate items also carry best-effort
  decision context built from the same cached review brief: `summary` (one line of the
  agent summary), `changed` (`files`, `additions`, `deletions`; only with a diff),
  `cost_usd` / `cost_unknown`, `verification` (`pass`/`fail`/`timeout`/`error`/`not_run`)
  and `preview_count`. They are omitted for non-gate items and when the brief cannot be built.

Archived tasks are excluded; paused tasks are excluded except for
`waiting_human`. The Dashboard queue, the board's "Needs you" badge and the
nav count are all driven by this endpoint.

### `GET /dashboard/cost-by-task`
Returns the full per-task cost rollup (no top-20 cap, no `task_title`) as a
flat array: `[{ "task_id": "...", "input_tokens": 0, "output_tokens": 0,
"cost_usd": 0.0, "run_count": 0, "unknown_count": 0 }]`. Same spend
definition as `Dashboard.cost_by_task` above. Backs the Board page's "Filtered cost" badge, which needs a cost
figure for every currently-visible task rather than just the top 20.

### `GET /dashboard/outcome-quality`
Per-agent-config **outcome-quality** analytics: whether the work actually
stuck, not just whether a run exited cleanly (which is all
`agent_config_stats.success_rate_percent` tells you). Optional `?repo_id=`
scopes every metric to a single repo instead of the cached all-repos
snapshot — aggregate cross-repo numbers can hide a config that's excellent
on one codebase and poor on another.

```json
{
  "configs": [
    {
      "agent_config_id": "...",
      "agent_name": "opus-on-review",
      "provider": "claude",
      "tasks_done": 42,
      "avg_cost_to_done_usd": 0.87,
      "rework_rate_percent": 14.3,
      "rework_n": 42,
      "low_sample_rework": false,
      "human_touch_rate_percent": 9.5,
      "human_touch_n": 42,
      "low_sample_human_touch": false,
      "avg_review_comments": 1.2,
      "runs_finished": 45,
      "escalation_rate_percent": 4.4,
      "low_sample_escalation": false
    }
  ]
}
```

One row per agent config still present in the database:
- `tasks_done` — number of tasks whose **last** run was under this config
  and which reached a terminal label (`workflow_labels.is_terminal`). This
  is the shared denominator for `avg_cost_to_done_usd`,
  `rework_rate_percent`, `human_touch_rate_percent`, and
  `avg_review_comments` — same last-run attribution convention as
  `agent_config_stats`'s retry fields (`avg_transient_retries`,
  `tasks_with_retries`).
- `avg_cost_to_done_usd` — average, across those tasks, of the **total**
  `cost_usd` recorded across every run of that task (including failed and
  mid-flight runs), from creation until it reached a terminal label. Same
  "every run counts" rationale as `cost_by_task`/`SumTaskCost`.
- `rework_rate_percent` — percentage of `tasks_done` tasks that moved
  **backward** into a label they had already occupied at least once before
  reaching a terminal label ("rework": the task got bounced back for more
  work). The numerator is attributed to whichever run most recently
  preceded the backward transition — the config that caused the
  bounce-back — which can differ from the task's last-run config; the
  denominator (`rework_n`) is still `tasks_done`.
- `human_touch_rate_percent` — percentage of `tasks_done` tasks whose label
  history includes at least one human-triggered transition (the task
  needed a human to move it along its workflow at some point, not just a
  final approval step).
- `avg_review_comments` — average number of `task_review_comments` (open
  and resolved) received per `tasks_done` task — review burden.
- `runs_finished` / `escalation_rate_percent` — of this config's runs that
  reached a terminal **run** status (`completed` or `waiting_human`), the
  percentage that ended `waiting_human` rather than `completed`. This is a
  run-level count, independent of `tasks_done`.
- `low_sample_rework` / `low_sample_human_touch` / `low_sample_escalation`
  — `true` when that rate's sample size (`rework_n` / `human_touch_n` /
  `runs_finished`) is below 10. Small samples make a percentage extremely
  noisy (2 tasks at 100% is not more reliable than 200 tasks at 85%); the
  frontend greys these out rather than hiding them, since the raw number
  and its `n` are still informative together.
- `ladder_rungs` — only for configs whose runs carry a `ladder_rung`: per finishing rung (the rung of the config's last laddered run on each terminal task) `{rung, tasks_done, avg_cost_to_done_usd}`. Independent of the last-run attribution used by `tasks_done`.

**Breakdown.** `?group_by=` accepts `config` (default), `version`, `provider_config`, `repo` or `task_type` (`400` otherwise). Rows are then per (agent config, dimension) and carry `group_key`, `group_value` (`v3` / `unversioned`, provider config or repo name, task type) plus `version` / `provider_config_id` / `repo_id` / `task_type`. Version and provider config come from the run (`agent_runs.agent_config_version`; provider falls back to the config's primary for older runs); repo and task type come from the task. Task-level metrics follow the task's last run, rework follows the run preceding the backward transition, escalation follows each run. Non-config modes only emit groups that have data. Every row has `low_sample` (`tasks_done < 5`).

Computed from a full scan of `task_label_history` and `agent_runs` — both
grow without bound (log retention prunes `agent_logs`, not these) — so
results are cached server-side for a short TTL rather than being live; a
repo-filtered request recomputes on the spot instead of waiting out a
separate cache slot for that repo.

---

## Health

### `GET /healthz`
Liveness probe. Returns `200 OK` with `{"status":"ok","version":"<version>"}`.
`version` is the running build's version: `"dev"` for local/unstamped builds,
or the release tag (e.g. `"v1.4.0"`) for GHCR images, stamped at build time
via `-ldflags "-X main.Version=<tag>"` (see `backend/Dockerfile`'s `VERSION`
build-arg and `.github/workflows/release.yml`). Deliberately a static stub —
it never touches the DB or the dispatcher, so it can't detect a wedged
backend (see `/readyz` below for that). (Served at the server root, **not**
under `/api/v1`, and mounted **outside** `API_TOKEN`/`API_TOKENS` bearer
auth — like `/metrics`, it's intentionally unauthenticated so
container/orchestrator healthchecks work without needing to inject the
token. It returns only a static status/version and leaks no sensitive data.)

### `GET /readyz`
Readiness probe. Unlike `/healthz`, this actually verifies the backend can do
useful work: it pings the database and checks that the dispatch loop (the
sweeper that picks up agent-triggerable tasks) has ticked recently.

- `200 OK` with `{"status":"ok","version":"<version>"}` when the DB responds
  to a ping and the dispatch loop's last sweep began less than ~30s ago (a
  comfortable multiple of the dispatcher's 5s sweep interval, chosen so a
  single slow-but-healthy sweep doesn't flap the probe).
- `503 Service Unavailable` with `{"status":"unhealthy","db":"error","detail":"..."}`
  if the DB ping fails (e.g. a locked/corrupted SQLite file).
- `503 Service Unavailable` with `{"status":"unhealthy","dispatcher":"stale"}`
  if the dispatch loop hasn't ticked recently (e.g. it's wedged on a hung git
  operation inside a sweep).

If the global daily/monthly spend ceiling (see
[agents.md#global-cost-ceiling](agents.md#global-cost-ceiling)) is
currently tripped, the `200 OK` response also carries
`"global_cost_tripped": true` and `"global_cost_tripped_reason": "daily"|"monthly"`
— this does **not** flip the response to `503`, since a tripped cap is
intentional backpressure (the dispatcher stopping *new* dispatch on
purpose), not a broken backend, but it's surfaced here too since this is
what orchestrators/uptime checks actually poll.

This is the endpoint the Docker Compose healthcheck now targets (see
`docker-compose.yml` / `docker-compose.release.yml`), so a backend with a
locked DB or a wedged dispatch loop is reported unhealthy and restarted
instead of appearing healthy forever. Like `/healthz`, it's served at the
server root and mounted **outside** bearer auth so orchestrators can probe
without `API_TOKEN`.

### `GET /health/providers`
Provider / onboarding readiness checks. Surfaces first-run misconfiguration at a
glance instead of letting it show up as a failed agent run. Returns an ordered
list of checks:

```json
{
  "checks": [
    { "id": "claude_cli", "name": "Claude CLI", "status": "ok", "detail": "claude CLI installed and credentials found (version 2.1.325)" },
    { "id": "qwen_cli", "name": "Qwen CLI", "status": "info", "detail": "qwen binary not found on PATH (required by qwen_code provider); not used by any enabled agent", "hint": "Install the qwen CLI and ensure it's on the server's PATH." },
    { "id": "mcp_sidecar", "name": "MCP sidecar", "status": "warn", "detail": "MCP_SERVER_PATH is not set", "hint": "Set MCP_SERVER_PATH to the mcp-server binary to enable signal_complete/request_human for claude/qwen agents." },
    { "id": "repo_base_dir", "name": "Repo base directory", "status": "error", "detail": "REPO_BASE_DIR is set but does not exist: /repos", "hint": "Create the directory or point REPO_BASE_DIR at an existing path." },
    { "id": "version", "name": "Version", "status": "ok", "detail": "running v1.4.0" },
    { "id": "update_check", "name": "Update available", "status": "warn", "detail": "update available: v1.5.0 (running v1.4.0)", "hint": "https://github.com/myinisjap/agent-task-editor/releases" }
  ],
  "global_cost": {
    "daily_limit_usd": 25.0,
    "monthly_limit_usd": 500.0,
    "daily_spent_usd": 4.10,
    "monthly_spent_usd": 88.20,
    "tripped": false
  }
}
```

- `status` is `ok` (green — ready), `info` (gray — informational, not blocking), `warn` (yellow — optional/degraded, or a
  credential we couldn't detect heuristically), or `error` (red — a required
  item is missing and runs using it will fail).
- Every provider CLI row (`claude_cli`, `codex_cli`, `opencode_cli`, `qwen_cli`, `antigravity`) is always listed. Severity is `error`/`warn` only when an enabled agent uses that provider; otherwise a missing or unsigned CLI is `info` (detail ends with "not used by any enabled agent"). Claude counts as used when no agents are configured. When the binary is on PATH, the detail gets ` (version …)` from `<bin> --version` (2s timeout, cached ~10 min, best-effort; it never changes status). For antigravity, `agy login --status` (agent user, 3 s timeout, cached ~30 s) decides signed in/out, detecting keyring-only logins; an API key/ADC env var counts first, and on timeout or an older agy the credential-file check is used instead.
- `paused_providers` — accounts (usage pools) paused by the provider circuit breaker
  (`[{provider, account, shared_login, account_label, provider_config_ids,
  provider_config_names, reason, hint, paused_at, failures, next_check_at}]`, empty
  when none). See
  [agents.md#provider-circuit-breaker](agents.md#provider-circuit-breaker).
  `POST /health/providers/{provider}/resume` lifts a pause manually and returns
  `{"resumed": true|false}`; `?account=<account>` resumes just that account,
  otherwise every paused account of the kind. A paused shared server login marks
  the provider's check row `error`; a paused own-key account adds a `warn`
  naming it (`Paused (<label>): <reason>`).
- `usage_limits` — accounts dispatch is holding off on (`[{pool, provider,
  provider_config_ids, provider_config_names, kind: "rate_limit"|"credits",
  resets_at (null when unknown), spent_usd, limit_usd}]`, empty when none).
- `in_use_providers` — provider kinds used by enabled agents; with
  `paused_providers` it tells "all work stopped" from "some work held up".
- The `auto_backup` row reflects the scheduler's last success/failure and is
  `error` when the last attempt failed or a backup is overdue
  ([backup.md](backup.md#automatic-local-backups)).
- `global_cost` — same global daily/monthly spend-ceiling snapshot as
  `GET /dashboard`'s `global_cost_budget` (minus the forecast fields) — see
  [agents.md#global-cost-ceiling](agents.md#global-cost-ceiling). Present
  whenever the server has a dispatcher wired (effectively always in
  production), regardless of whether `MAX_DAILY_COST_USD`/
  `MAX_MONTHLY_COST_USD` are actually configured — unlike the Dashboard
  field, which is additionally gated on at least one cap being set. `*_limit_usd`
  fields read `0` when that cap isn't configured, and `tripped` is always
  `false` in that case.
- `hint` is a one-line fix, present whenever `status` is not `ok`.
- Checks covered: the `claude` CLI (present + authenticated), an error per removed
  provider (`removed_provider_anthropic`/`_llm`/`_openai`) still used by an enabled
  agent config, all five provider CLI rows (`claude_cli`, `codex_cli`, `opencode_cli`,
  `qwen_cli`, `antigravity`), the MCP sidecar binary
  (`MCP_SERVER_PATH`), GitHub auth — a token from `GH_TOKEN`/`GITHUB_TOKEN`/`gh auth token`, no network call (same probe as `/github/auth-status`),
  `REPO_BASE_DIR`, `auto_backup` (whether the automatic local-snapshot
  scheduler is enabled via `BACKUP_DIR` — see [backup.md](backup.md)), and
  `version` (the running build's version — see `GET /healthz` above).
- Checks are cheap and side-effect free (PATH lookups, credential/config-file
  existence, env/config values). No real agent invocation is made, so a green
  `claude` row means credentials were **found**, not that a live token was
  validated. Rendered by the frontend's **Health** page.
- `update_check` is an **opt-in** row (env var `UPDATE_CHECK_ENABLED=true` /
  YAML `update_check_enabled: true`, default `false`) that shells out to
  `gh release view` to compare the running version against the latest
  published GitHub release tag. Disabled by default so the app never "phones
  home" without the operator explicitly enabling it. It is best-effort and
  bounded by a short timeout: if `gh` is unavailable, unauthenticated, or
  there's no network, it degrades to `warn` ("could not check for updates")
  rather than `error`, and never blocks or fails the rest of the response.

### `GET /metrics`
Prometheus text-exposition-format metrics for scraping (served at the server
root, **not** under `/api/v1`). Auth modes, in order:

1. `METRICS_TOKEN` set: requests must carry `Authorization: Bearer $METRICS_TOKEN`
   (the API tokens are not accepted).
2. `METRICS_TOKEN` unset and API auth configured (`API_TOKEN` / `API_TOKENS`):
   requests must carry one of the API tokens. Set `METRICS_TOKEN` to give
   Prometheus a dedicated token instead.
3. `METRICS_PUBLIC=true` (and no `METRICS_TOKEN`): `/metrics` is unauthenticated
   even though API auth is configured.
4. No auth configured at all: open, as before.

The active mode is logged at startup.

```bash
curl -H "Authorization: Bearer $API_TOKEN" http://localhost:8080/metrics
# or, if METRICS_TOKEN is set:
curl -H "Authorization: Bearer $METRICS_TOKEN" http://localhost:8080/metrics
```

In addition to the standard Go runtime/process collectors (`go_*`,
`process_*`), the following application metrics are exposed:

**Dispatcher / pool**
- `ate_dispatch_eligible_tasks` (gauge) — tasks eligible for pickup on the most recent sweep.
- `ate_memguard_cancels_total` (counter) — runs cancelled by the memory guard for low container memory.
- `ate_dispatch_memory_pauses_total` (counter) — times new dispatch was paused after a burst of memory-guard cancels.
- `ate_dispatch_memory_pause_active` (gauge) — 1 while that global pause is active, else 0.
- `ate_dispatched_runs_total` (counter) — runs successfully started by the dispatcher.
- `ate_pool_queue_depth` (gauge) — jobs currently waiting in the worker pool's in-memory priority queue.
- `ate_pool_busy_workers` (gauge) — workers currently running a job.
- `ate_pool_max_workers` (gauge) — configured `MAX_WORKERS`.
- `ate_pool_submit_rejected_total` (counter) — jobs refused on the defensive path (an unreserved, non-human submit with the queue full). The sweep reserves a slot before creating a run, so it never increments this.

**Runs**
- `ate_run_terminal_total{status}` (counter) — runs by terminal status (`completed`/`failed`/`cancelled`/`waiting_human`).
- `ate_run_classification_total{classification}` (counter) — failed runs by classification (`genuine`/`transient`/`rate_limit`/`auth`).
- `ate_run_duration_seconds{provider}` (histogram) — run duration from start to terminal outcome.

**Cost / tokens**
- `ate_run_cost_usd_total{provider,agent_config_name}` (counter).
- `ate_run_input_tokens_total{provider,agent_config_name}` (counter).
- `ate_run_output_tokens_total{provider,agent_config_name}` (counter).

**WebSocket**
- `ate_ws_connected_clients` (gauge) — currently connected WS clients.
- `ate_ws_broadcast_dropped_total` (counter) — events dropped due to a full client send buffer.

**Sync loops**
- `ate_ghsync_sweep_duration_seconds` (histogram) — GitHub PR-status sweep duration.
- `ate_tasksource_sweep_duration_seconds` (histogram) — GitHub issue-import sweep duration.
- `ate_gh_calls_total{command}` (counter) — GitHub REST API calls by logical command (`pr_list`, `pr_create`, `issue_list`, `auth_status`, `branch_check`, `issue_label_add`, `issue_comment`, `issue_close`), an early warning signal for GitHub API rate limiting.

**Outbound notifications** (see [websocket.md#outbound-webhook](websocket.md#outbound-webhook); all zero/no-op when `NOTIFY_WEBHOOK_URL` is unset)
- `ate_notify_delivered_total` (counter) — webhook notifications successfully delivered.
- `ate_notify_failed_total` (counter) — webhook notifications that failed after exhausting retries.
- `ate_notify_suppressed_total` (counter) — notifications suppressed by the debounce window.
- `ate_notify_dropped_total` (counter) — events dropped because the internal delivery queue was full.

---

## Backup

### `GET /backup`
Streams a consistent point-in-time snapshot of the SQLite database as
`application/octet-stream`, generated via SQLite's `VACUUM INTO` (not a raw
file copy), so it's safe to call even while the app is under active write
load. Requires the same Bearer auth as the rest of `/api/v1`.

```bash
curl -H "Authorization: Bearer $API_TOKEN" http://localhost:8080/api/v1/backup -o backup-$(date +%F).db
```

The frontend's **Health** page also has a "Download backup" button that hits
this endpoint for one-click on-demand snapshots. See
[backup.md](backup.md) for the full restore procedure, the optional
`BACKUP_DIR`/`BACKUP_INTERVAL`/`BACKUP_KEEP` automatic local-snapshot
scheduler, and a Litestream sidecar example for continuous offsite
replication.

### `GET /backup/settings` / `PUT /backup/settings`
Reads/updates the DB-backed interval (`interval_seconds`) and retention
count (`keep`) for the automatic local-backup scheduler. Changes take effect
on the scheduler's next scheduled run without a restart. `interval_seconds`
must be at least `600` (10 minutes); `keep` must be at least `1`. Defaults
to `86400` (once a day) / `7`, matching the scheduler's previous
env-var-only defaults. Whether the scheduler is enabled at all remains a
deploy-time-only choice (`BACKUP_DIR`) — this endpoint only controls how
often it runs and how many snapshots it keeps once enabled.

```bash
curl -H "Authorization: Bearer $API_TOKEN" http://localhost:8080/api/v1/backup/settings
curl -X PUT -H "Authorization: Bearer $API_TOKEN" -H "Content-Type: application/json" \
  -d '{"interval_seconds": 3600, "keep": 7}' \
  http://localhost:8080/api/v1/backup/settings
```

The frontend's **Health** page has an "Automatic backup schedule" form that
calls these endpoints. See [backup.md](backup.md#changing-the-intervalretention-count-at-runtime).

### `GET /log-retention/settings` / `PUT /log-retention/settings`
Reads/updates the DB-backed agent-log retention settings:
`days` (raw logs kept in the DB; `0` disables cleanup), `interval_seconds`
(min `60`), `archive_enabled` (write logs to gzipped JSONL before deleting),
`archive_retention_days` (delete archive files this many days after they were
archived; `0` = keep forever; must be `>= 0`), and the read-only
`archive_dir_configured` (whether `LOG_ARCHIVE_DIR` is set). On `PUT`,
`archive_enabled` and `archive_retention_days` are optional — omitted fields
keep their stored values.

```bash
curl -X PUT -H "Authorization: Bearer $API_TOKEN" -H "Content-Type: application/json" \
  -d '{"days": 30, "interval_seconds": 3600, "archive_enabled": true, "archive_retention_days": 365}' \
  http://localhost:8080/api/v1/log-retention/settings
```

See [backup.md](backup.md#agent-log-retention).

### `GET /settings/pricing` / `PUT /settings/pricing`
Reads/replaces the user-editable per-model USD-per-1M-token pricing table
used to estimate `codex_cli`, `qwen_code`, and `antigravity` run costs (and `claude` mid-run watchdog / partial run costs; see [agents.md § Editable
pricing table](agents.md#editable-pricing-table)). `GET` returns every row,
ordered by model. `PUT` replaces the *entire* table with the submitted array
in a single transaction — add/remove/edit a model are all expressed
client-side as a new full list. Rejects an empty or duplicate `model`, or a
negative `input_per_1m`/`output_per_1m`, with `400`. A `null`/missing body is always refused with `400`, and so is an empty array unless the request has `?confirm_empty=true` (so a client that failed to load the table cannot wipe it). `GET` and `PUT` responses carry an `ETag` fingerprint of the table; an optional `If-Match` header on `PUT` with a stale value is refused with `409` (the table changed since it was loaded). Omitting `If-Match` skips the check. Takes effect on the very
next run completion without a restart. A model not listed
here falls back to a small hardcoded table; a model matching neither has
that run's `cost_unknown` flag set to `1` instead of a silent `$0` (see the
`AgentRun` object above).

```bash
curl -H "Authorization: Bearer $API_TOKEN" http://localhost:8080/api/v1/settings/pricing
curl -X PUT -H "Authorization: Bearer $API_TOKEN" -H "Content-Type: application/json" \
  -d '[{"model": "claude-sonnet-4-5", "input_per_1m": 3, "output_per_1m": 15}]' \
  http://localhost:8080/api/v1/settings/pricing
# clear the whole table (explicit confirmation required)
curl -X PUT -H "Authorization: Bearer $API_TOKEN" -H "Content-Type: application/json" \
  -d '[]' "http://localhost:8080/api/v1/settings/pricing?confirm_empty=true"
```

The frontend's **Settings → Pricing** page provides an editable table
UI (add/remove rows, Save) for this endpoint.

#### Stale saves: record revisions and `If-Match`

Agents, workflows and repos carry an integer `revision` (starts at 1) that every config write bumps by at least one (a request can move it by more than one). `GET /agents/{id}`, `GET /workflows/{id}`, `GET /repos/{id}` and `GET /workflows/{id}/export.yaml` also return it as a quoted `ETag`. Saves that replace a whole record accept `If-Match: "<revision>"`: `PUT /agents/{id}`, `PUT /workflows/{id}`, `PUT /workflows/{id}/yaml` and `PATCH /repos/{id}` (and, optionally, `PATCH /agents/{id}`). If the stored revision differs, nothing is saved and the answer is `409` with `{"error": "...", "code": "stale_revision", "current_revision": N}` (no `stages` array, so it is not mistaken for a stage conflict). The check and the write are one transaction. A missing header or `*` skips the check, so MCP tools and scripts work as before; an unreadable value gives `400`. Never compute `revision + 1` on the client; read the revision from the response.

`PATCH /agents/{id}` changes only what the body says: `enabled`, `add_labels`, `remove_labels` (an empty body is `400`). The Active switch, bulk enable and the stage checkboxes use it, so they never send a draft. Enabling sets `X-Label-Conflict` like `PUT`. Restore, promote and the auto-disable after a label conflict at create also bump the revision. Clone-status updates do not (they are not editable settings).

### `GET /settings/cost-warning` / `PUT /settings/cost-warning`
Reads/replaces the single global **cost early-warning threshold**: the
fraction of a task's effective `max_cost_usd` budget at which a
`task.cost_warning` WebSocket event fires, ahead of the hard budget
guard/mid-run kill switch at 100% (see [agents.md § Cost
Budgets](agents.md#cost-budgets)). `GET` returns the current setting. `PUT`
validates `warn_ratio` is `> 0` and `<= 1`, rejecting otherwise with `400`.
Takes effect on the very next dispatch/run check without a restart — both
the dispatcher's pre-dispatch check and the provider-side mid-run watchdog
read it fresh.

```bash
curl -H "Authorization: Bearer $API_TOKEN" http://localhost:8080/api/v1/settings/cost-warning
curl -X PUT -H "Authorization: Bearer $API_TOKEN" -H "Content-Type: application/json" \
  -d '{"warn_ratio": 0.8}' \
  http://localhost:8080/api/v1/settings/cost-warning
```

```json
{ "warn_ratio": 0.8, "updated_at": "2026-07-28T12:00:00Z" }
```

### `GET /settings/agent-github` / `PUT /settings/agent-github`
Reads/sets whether agents (chat sessions and headless runs) are handed the
server's GitHub token as `GH_TOKEN`/`GITHUB_TOKEN`. `PUT` takes
`{"enabled": bool}` (required). Read fresh on every spawn, so no restart is
needed. The response also reports whether the server has a token to hand out;
the token itself is never returned.

```json
{ "enabled": true, "token_available": true, "token_source": "GH_TOKEN env var", "updated_at": "2026-07-28T12:00:00Z" }
```

---

## WebSocket Auth

### `POST /ws-ticket`
Mints a random, single-use ticket for authenticating the `GET /ws` upgrade
without putting the long-lived `API_TOKEN` in the URL (query strings are
commonly captured by reverse-proxy access logs and browser history). Requires
the same Bearer auth as the rest of `/api/v1` — minting a ticket already
requires holding the token. No request body.

```bash
curl -X POST -H "Authorization: Bearer $API_TOKEN" http://localhost:8080/api/v1/ws-ticket
```

```json
{ "ticket": "opaque-random-string", "expires_in": "30s" }
```

The ticket is valid for ~30 seconds and is consumed on first use — connect
with `ws://host/ws?ticket=<ticket>` before it expires; a replayed or expired
ticket is rejected with `401`. See [websocket.md](websocket.md) for the full
connection flow. The former `?token=<API_TOKEN>` query-string fallback has
been removed; `/ws?token=...` now returns `401`.

Tickets record whether the minting caller was an admin (full API token or open mode); scoped sidecar tokens and the remote MCP mint non-admin tickets, which `/ws` and the chat terminal accept but the provider login terminal rejects.

### Provider CLI login terminal (admin only)

Lets an admin (re)authenticate a provider CLI from the browser instead of
`docker compose exec -u agent backend <cli> login`. The Health page CLI rows have a **Sign in** / **Re-authenticate** button that opens this terminal (`/settings/health?signin=<provider>` opens it directly).

- `GET /api/v1/providers/{provider}/login?ticket=<ticket>` — WebSocket. Mounted
  outside Bearer auth like the chat terminal; authenticated by a single-use
  ticket from `POST /ws-ticket` that must have been **minted by an admin
  caller** (a full `API_TOKEN`/`API_TOKENS` token). Tickets minted by scoped
  sidecar tokens or the remote MCP are non-admin and get `401`; requests through
  the remote MCP endpoint get `403`. With no API token configured it is open
  (consistent with [ADR 0005](adr/0005-repo-base-dir-and-auth-are-warn-only.md); a startup and first-use
  warning is logged).
- `DELETE /api/v1/providers/{provider}/login` — Bearer-gated, admin only: kills
  a running login session (`204`, or `404` if none is running).

Protocol is the chat terminal's: output arrives as binary frames; the client
sends keystrokes and the `\0resize:<cols>,<rows>` text frame. When the process
exits the server sends a final text frame `{"type":"exit","exit_code":N}` and
closes with reason `exit:N` (`N` is `-1` if it was killed), so the UI can
re-check provider health.

Credential watcher (a secondary signal; the login process exiting 0 also ends the session): the server polls the provider's primary credential file
(antigravity: `~/.gemini/antigravity-cli/antigravity-oauth-token`, in the agent
home) and, once it appears or its mtime changes versus session start, waits ~2s
to flush, kills the process and reports exit code `0`. Optional query
parameter `reauth=1`: without it, for antigravity, if a credential file already
exists (or `agy login --status` reports signed in) the server immediately sends
`{"type":"exit","exit_code":0,"already_signed_in":true}` and closes `exit:0`
without launching agy.

Limits and safety: one session per provider (a second connection reattaches to
it); hard 10-minute timeout; the process is killed ~30s after the last socket
closes. It runs as the agent user with the provider's env allowlist in the
agent HOME (not a repo), so credentials land where the runners read them.
Terminal input/output is never logged, persisted, added to chat scrollback or
raw-log captured. An audit line (provider, actor from named tokens, exit code,
reason, duration) is logged, no content.
Output printed before a terminal attaches, or while it is briefly disconnected
(within the grace period), is held in memory (capped at 64 KiB), delivered on
attach, then cleared.

| Provider | Command run |
|---|---|
| `claude` | `claude auth login` |
| `codex_cli` | `codex -c check_for_update_on_startup=false login --device-auth` (device flow; the default flow waits on a `localhost:1455` callback the browser can't reach) |
| `opencode` | `opencode auth login` |
| `antigravity` | `agy login --no-browser` (prints a sign-in URL, then waits for the pasted code; exits 0 on success) |
| `qwen_code` | not supported (`422`): current qwen has no `auth` command; configure an API key |

Unknown providers get `400`.

---

## Intake webhooks

Signed inbound events that create tasks; see
[task-sources.md](task-sources.md#intake-webhooks-signed-inbound-events).

### `POST /intake/{endpoint_id}` (no bearer token)
Authenticated by `X-ATE-Signature-256: sha256=<hex>` (HMAC-SHA256 of the raw
body with the endpoint secret). Max 256 KB, JSON object, 30/min per endpoint.
`201 {task_id, created}` / `200 {task_id, deduped}` / `400` / `401` / `403`
(disabled) / `404` / `413` / `415` / `422` / `429`.

### `GET /intake-endpoints`, `GET /intake-endpoints/{id}`
Endpoints without the secret (`secret_set` and `url_path` are included).

### `POST /intake-endpoints`
Body: `name`, `repo_id`, `title_template` (required); `workflow_id`,
`target_label`, `enabled`, `description_template`, `dedupe_key_template`.
`201` returns the endpoint plus `secret` (the only time it is shown).

### `PUT /intake-endpoints/{id}`
Same body/validation; does not change the secret. `DELETE` returns `204`.

### `POST /intake-endpoints/{id}/rotate-secret`
Returns `{secret}`; the old secret stops working.

### `POST /intake-endpoints/{id}/test`
Body `{payload, title_template?, description_template?, dedupe_key_template?}`.
Returns the rendered `title`, `description`, `dedupe_key`, resolved `label`,
`workflow_id`, `priority`, `matched_rule_id`, `existing_task_id`. Creates nothing.
