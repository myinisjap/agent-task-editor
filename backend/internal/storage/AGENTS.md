# internal/storage

SQLite database layer: connection management, schema migrations, sqlc-generated queries, and seed data.

## Files

| File | Purpose |
|---|---|
| `db.go` | Opens SQLite connection with WAL mode; runs migrations |
| `premigrate.go` | Pre-migration `VACUUM INTO` snapshot next to the DB file when migrations are pending (keeps 3; aborts startup on failure unless `SKIP_PREMIGRATE_SNAPSHOT=true`; skipped for `:memory:`/`file:` DSNs) |
| `queries/backup_status.sql` | last success/failure of the automatic backup scheduler (singleton `backup_status` table) |
| `queries/designs.sql` | (in `queries/`) design revisions, artifacts, proposed tasks, approvals, references |
| `seed.go` | Seeds the default workflow on first startup |
| `migrations/` | SQL migration files (`NNN_name.up.sql` / `NNN_name.down.sql`) |
| `queries/` | Source SQL files for sqlc codegen |
| `gen/` | **Auto-generated** Go code — do not hand-edit |

## Database

SQLite with WAL (Write-Ahead Logging) enabled for better concurrent read performance. The file path defaults to `agent-task-editor.db` (configurable via `DB_PATH`). `DB.Path()` returns the raw path passed to `Open`; `DB.Backup(ctx, dstPath)` writes a consistent snapshot via `VACUUM INTO` (safe under concurrent writes; `dstPath` must not exist), used by `GET /api/v1/backup` and `internal/backup` (`docs/backup.md`).

## Migrations

`golang-migrate`, files `NNN_description.up.sql` / `.down.sql` (zero-padded). Run at startup; when any are pending a `VACUUM INTO` snapshot is taken first. SQLite can't add a `NOT NULL REFERENCES` column to a populated table, so such changes use the table-swap pattern (see `008_agent_runs_fk_set_null`, `039_provider_configs`). Column defaults apply only to INSERTs that omit the column. Migration history is `git log` / the files themselves; design rationale is in `docs/adr/`.

## sqlc Code Generation

`sqlc.yaml` configures codegen. SQL query files are in `queries/`:

- `tasks.sql` — task CRUD + label moves + dispatch queries
- `human_decisions.sql` — one row per waiting_human run; question written at escalation, reply on DispatchReply; read by startRun for the HUMAN DECISIONS prompt section; not pruned by log retention
- `workflows.sql` — workflow, label, transition, history CRUD
- `autonomy.sql` — per-label autonomy config write, `tasks.always_ask` write, `autonomy_decisions` insert/latest plus pending/claim/hold/outcome queries, `autonomy_escapes` (decision_id, actor, note, rule_id, reset_by_change_id; insert/list/step-down count/reset), `autonomy_ask_rules` CRUD + applicable + hit counts, `autonomy_changes`, pending-at-gate supersede, step-down label update; `autonomy_settings.sql` — singleton step-down N/W plus the rule-proposal provider config and interval; `autonomy_proposals.sql` — `autonomy_proposal_runs` and `autonomy_rule_proposals` (ADR 0040: create/refresh by `rule_key`, accept/dismiss only from `proposed`), gate rejections with notes
- `agents.sql` — agent config CRUD
- `providers.sql` — provider config CRUD (provider/model/env, shared by agent configs and chat sessions)
- `chat.sql` — chat session CRUD (interactive PTY terminal sessions)
- `repos.sql` — repository CRUD
- `runs.sql` — agent run CRUD and log storage
- `previews.sql` — task preview screenshot captures + images
- `dashboard.sql` — aggregate queries for the dashboard
- `repo_lessons.sql` — curated per-repo/global lessons injected into agent prompts
- `repo_map.sql` — repo map: per-repo opt-in config (`repo_map_config`, absent row = off), global injection settings singleton (`repo_map_global`), generation runs with cost (`repo_map_runs`) and pages of the last few successful runs (`repo_map_pages`, pruned by `PruneRepoMapPages`)
- `verify_suggest.sql` — "Ask AI" verify-command suggestion runs with cost (`verify_suggest_runs`, written by `internal/verifysuggest`; not part of `agent_runs` spend)
- `review_comments.sql` — inline diff review comment CRUD, both locally-created and GitHub-ingested, plus design-artifact comments (design_revision_id + artifact_path; line 0 = whole file)
- `pr_review_state.sql` — per-task GitHub PR review/check ingestion cursor (`task_pr_review_state`)

Long or paginated queries use positional `?N` params, not `@named` (ADR 0020). After editing any `.sql` file, run `sqlc generate` (or `go generate ./...` from the backend root) to regenerate `gen/`.

## Important Query Invariants

**Dispatch lock (ADR 0001–0003)**
- `UpdateTaskLabel` always sets `active_agent_run_id = NULL`. The engine's transition write is an equivalent raw-SQL **compare-and-swap** (`AND label = ?`) on the tx, because sqlc miscompiles the extra param (ADR 0020); the generated query is for tests/other callers.
- `SetTaskActiveRun` sets `current_` and `active_` run ids atomically. `SetTaskActiveRunOnly` sets only `active_agent_run_id`; use it for synthetic escalation runs (cost-budget phantom runs) that must not become the WS replay run or the source of rework feedback. The nil-provider escalation uses `SetTaskActiveRun` with `CurrentAgentRunID` restored.
- `ClearActiveAgentRun` (task id only) is unused and must not be called (`Rerun` is owner-scoped too); every cleanup on behalf of a run uses `ClearActiveAgentRunIfOwner` (requires the caller's run id, `:execrows`).
- `ClaimTaskActiveRunIfFree` / `ClaimTaskActiveRunIfHeldBy` are the dispatch CAS claims.

**Pickup (ADR 0027)**
- `ListAgentPickupTasks` filters: `active_agent_run_id IS NULL`, `paused = 0`, not archived, `next_retry_at` not in the future, no unsatisfied blocker (`NOT EXISTS`, derived, never a column); orders `priority DESC, created_at ASC`. It is the only query whose `ORDER BY` affects dispatch order.
- Dependency edges (`task_dependencies`, FKs `ON DELETE CASCADE`) are added in a transaction with cycle detection before `CreateTaskDependency`. `ListTaskDependencyCountsForTasks` / `ListSubtaskRollupsForParents` are the `sqlc.slice` variants scoped to returned ids; use them on hot read paths, not the unscoped originals.
- Subtask satisfaction (home: merged back; foreign child, ADR 0041: PR open/merged and latest verify passed, no verify = pass) lives only in the `subtask_landed` view (migration 098), used by the pickup/dependency queries; `ListLatestVerifyStatusForTasks` batches latest verify status. Go mirror: `agent.SubtaskReadiness`.
- `task_related_repos` (migration 099, queries in `related_repos.sql`): repos a human/API caller named at `POST /tasks` (related_repo_ids + foreign children). Per-task opt-in read by `create_subtask` and the planner prompt; written only inside the create-task transaction.
- Subtasks: `tasks.parent_task_id` (`ON DELETE SET NULL`), `created_by_run_id`, `merge_status` (``/`pending`/`merged`/`merge_conflict`, plus `pr_open`/`pr_closed` for foreign children in another repo, ADR 0041); `agent_configs.cross_repo_subtasks_enabled` gates cross-repo `create_subtask`; `create_subtask` inserts the child and the dependency edge in one transaction. `ListSubtaskRollupsForParents` also returns `foreign_repos` (distinct non-archived foreign child repos → `change_set_repo_count`); `ListForeignChildIDsForTasks` derives `foreign_child`; `SumChildrenTaskCost` feeds `rolled_up_cost_usd` (all children incl. archived).
- Review fan-out: `agent_configs.review_fanout_enabled` / `review_fanout_min_lines` (default 400) / `review_fanout_min_files` (default 15), migration 102; `sqlc.yaml` lists schema files explicitly, so a new migration that alters a table sqlc queries touch must be added there.
- `SearchTasks`: every param treats `''` as "no filter"; sqlc types them `interface{}`, pass strings; `archived` is tri-state.

**Ingestion and sync (ADR 0036)**
- `ListGhSyncEligibleTasks` filters in SQL to keep `gh` calls bounded.
- Tasks dedupe by `(source, source_ref)` partial unique index; schedule firings use `source_ref = "<schedule_id>#<marker>"` and `HasOpenTaskForSchedule` (`LIKE '<id>#%'`).
- Intake webhooks (`intake_endpoints.sql`): tasks use `source = 'webhook'`, `source_ref = "<endpoint_id>#<keyhash>#<nanos>"` (or `<endpoint_id>#<uuid>` with no dedupe key); `GetOpenIntakeTaskIDByRefPrefix` finds the open task for a dedupe key. `intake_endpoints.secret` is plaintext (HMAC needs it) and is never returned by list/get.
- `SetTaskPR` (now an upsert into `task_git`) sets `git_state` + `pr_url` together; callers preserve an existing URL when the live query surfaces none. `SetTaskPRMergeable` leaves `updated_at` alone.
- `repos.clone_status` (`ready`/`cloning`/`error`) + `clone_error` are written by `SetRepoCloneStatus` (async auto-clone). `ClaimRepoCloneRetry` atomically moves `error` to `cloning` (retry); `FailInterruptedClones` (startup, `storage.RecoverInterruptedClones`) marks leftover `cloning` rows `error`. `ListIssueSyncRepos` and `ListPRReviewRepos` only return `ready` repos.
- Repo-create/update handlers name every column, so defaults don't apply; see ADR 0036.

**Pagination (ADR 0025)** — `SearchTasksPage`, `ListAgentLogsPage`, `ListAgentRunsPage`, `ListProviderConfigsPage`, `ListAllAgentConfigsPage`, `ListReposPage`, `ListWorkflowsPage`: newest first, cursor = last row's id, positional `?N` params, ASCII-only comments. `ListAgentConfigs` (enabled only) and `ListIssueSyncRepos` stay unpaginated. `SumTaskCost` backs `Task.cumulative_cost_usd`.

**Other**
- `provider_configs` is referenced by `agent_configs` and `chat_sessions` via `provider_config_id`; delete is blocked (409) while referenced. `ListInUseProviders` backs `GET /health/providers` (ADR 0018).
- `backup_settings` is a singleton (`CHECK (id = 1)`) edited via `PUT /api/v1/backup/settings` (`interval_seconds >= 600`, `keep >= 1`) — ADR 0031.
- `backup_status` is a singleton (`CHECK (id = 1)`) written by the backup scheduler (`internal/backup`): last success/failure time and a sanitised error, read on start so Health can flag a failing/overdue backup across restarts.
- `agent_runs.session_id` + `GetLatestTaskSession` back `claude --resume` (ADR 0028).

> **Keep `queries/*.sql` strictly ASCII.** One multi-byte character (an em dash in a comment is enough) silently corrupts the generated SQL for the queries that follow it in that file; it surfaces only at runtime as `near "…": syntax error` (ADR 0020). Prefer a new per-table file over appending to `tasks.sql`. Check:
>
> ```bash
> grep -lP '[^\x00-\x7F]' internal/storage/queries/*.sql   # must print nothing
> ```
>
> Keep migrations ASCII too (they have proven tolerant, but it costs nothing).
>
> **Task columns (ADR 0037).** `tasks` holds board state only. Git/worktree/PR fields (`branch`, `worktree_path`, `base_ref`, `git_state`, `pr_url`, `pr_mergeable`) live in `task_git` and the write-back flags in `task_writeback` (lazy rows, upserted on write; missing row = old defaults). Reads select `*` from the `tasks_full` view (LEFT JOINs + COALESCE), which sqlc `rename` maps to `gen.Task`; the bare table is `gen.TaskBase`. When adding a `tasks` column, add it to the table **and** to a new migration that drops and recreates `tasks_full` (any migration that rebuilds `tasks` must do the same). `RETURNING` cannot read the view, so task writes that return a row are unexported `:exec` queries wrapped by `gen/tasks_compat.go` (hand-written; write, then `GetTask`). Do not hand-edit the generated files, but do keep `tasks_compat.go` in sync with `queries/tasks.sql`.

## Schema Key Tables

```
tasks               — title, description, type, label, repo_id, workflow_id,
                      current_agent_run_id, active_agent_run_id (board state)
task_git            — task_id, branch, worktree_path, base_ref, git_state, pr_url, pr_mergeable
task_writeback      — task_id, writeback_in_progress_sent/_pr_commented/_closed
design_revisions / design_artifacts / design_proposed_tasks / design_approvals / design_references — design workflow content (migration 106, queries in `queries/designs.sql`); all cascade on task delete except design_references.referenced_task_id (RESTRICT). workflows gained kind build|design, design_target_workflow_id, design_target_label, design_save_path; workflow_labels gained design_gate (written by SetWorkflowLabelDesignGate); tasks.design_task_id / design_revision_id are in tasks_full as of 106
tasks_full (view)   — tasks + task_git + task_writeback, the flat 37-column read model
workflow_labels     — name, color, sort_order, agent_ignore, is_terminal, verify_mode/verify_command (per-label verify override); pr_feedback_label (ghsync PR-feedback target, empty = failure path); autonomy_mode ask|on_flags|auto, autonomy_ask_on (JSON), autonomy_hold_seconds, autonomy_max_cost_usd (written by SetWorkflowLabelAutonomy, not CreateWorkflowLabel)
autonomy_decisions  — task_id, workflow_id, label, run_id, mode, decision approve|ask, reasons JSON [{code, detail}]; tasks.always_ask is a tasks column (in tasks_full)
autonomy_escapes   — task_id, workflow_id, label, source undo|should_have_asked|rejected_later|reopened, decision_id, actor, note, rule_id, reset_by_change_id
autonomy_ask_rules  — repo_id? workflow_id label? path_globs JSON task_type? min_changed_lines? hit_count; autonomy_changes — from_mode, to_mode, actor, reason; autonomy_settings — singleton (step_down_escapes, step_down_window_days, proposal_provider_config_id, proposal_interval_hours)
autonomy_proposal_runs — workflow_id, label, trigger schedule|manual, status running|succeeded|failed|skipped, cost/tokens, flag_ideas JSON, error (ADR 0040)
autonomy_rule_proposals — rule conditions + rule_key (unique per gate), evidence JSON, caught/evidence_total/cost/clean_approvals/unknown, status proposed|accepted|dismissed, accepted_rule_id; never read by the evaluator
workflow_transitions — from_label, to_label, trigger_type (agent|human|both)
agent_runs          — task_id, status, feedback, started_at, completed_at
run_verifications   — run_id (PK), task_id, command, status pass|fail|timeout|error, exit_code, output tail (ADR 0038)
agent_logs          — agent_run_id, type, content, timestamp
task_label_history  — task_id, from_label, to_label, trigger, actor_id, note
```

- `task_git.merge_cleanup_pending` / `merged_head_sha` (migration 113): ghsync's durable post-merge worktree/branch cleanup intent. `MarkTaskMergeCleanupPending` upserts it when a PR merge is seen, `ClearTaskMergeCleanupPending` clears it after cleanup, `ListPendingMergeCleanups` feeds the retry at the end of each ghsync sweep.

## Record revisions (stale-save check)

`agent_configs`, `workflows` and `repos` have a `revision` column (migration 119, listed in `sqlc.yaml`). **Every `UPDATE` of editable config on these tables must set `revision = revision + 1`** (`TestConfigUpdatesBumpRevision` enforces it). Exceptions: the `Lock*Row` queries and clone-status writes (`SetRepoCloneStatus`, `FailInterruptedClones`), which are not editable settings. Do not use triggers: `RETURNING` does not see their writes. A write to a child table that the workflow editor also writes (`workflow_labels`, e.g. autonomy step-down) must call `BumpWorkflowRevision`.

Revision-checked handlers use lock-then-compare: the first statement in the tx is `Lock<Table>Row` (a no-op `UPDATE ... SET revision = revision`, which takes SQLite's write lock and avoids a stale read snapshot), then read the row, compare with `If-Match`, then write. This sidesteps sqlc's trouble with extra params in conditional WHERE clauses (ADR 0020). See `api/handlers/revision.go`.
