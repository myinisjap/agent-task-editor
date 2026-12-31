-- name: ListTasks :many
SELECT * FROM tasks_full ORDER BY created_at DESC;

-- name: CountAllTasksByLabel :many
-- Per-(workflow, label) counts of non-archived tasks, for the dashboard's
-- label_counts and workflow_label_counts maps. Scans only (workflow_id,
-- label, archived) instead of pulling every column (including the full
-- description text) of every task row via ListTasks.
SELECT workflow_id, label, COUNT(*) AS count
FROM tasks
WHERE archived = 0
GROUP BY workflow_id, label;

-- name: CountActiveRunStatusByWorkflowLabel :many
-- Per-(workflow, label, active-run status) counts of non-archived tasks whose
-- active run lock points at a running or waiting_human run, for Home's
-- "Agent working" (running only) and "Waiting on human" split.
SELECT t.workflow_id, t.label, r.status, COUNT(*) AS count
FROM tasks t
JOIN agent_runs r ON r.id = t.active_agent_run_id
WHERE t.archived = 0 AND r.status IN ('running', 'waiting_human')
GROUP BY t.workflow_id, t.label, r.status;

-- name: ListTaskTitlesByIDs :many
-- Titles for a specific set of task ids, e.g. resolving the top-N-by-cost
-- table on the dashboard without pulling every column of every task row.
SELECT id, title FROM tasks WHERE id IN (sqlc.slice('task_ids'));

-- name: SearchTasks :many
-- Filterable task listing. Every filter is optional: an empty string means
-- "no filter" for that dimension. @archived is tri-state: '' hides archived
-- tasks (the default board view), 'only' returns just archived tasks, and
-- 'all' returns everything.
SELECT * FROM tasks_full
WHERE (@query = '' OR title LIKE '%' || @query || '%' OR description LIKE '%' || @query || '%')
  AND (@label = '' OR label = @label)
  AND (@repo_id = '' OR repo_id = @repo_id)
  AND (@type = '' OR type = @type)
  AND (@git_state = '' OR git_state = @git_state)
  AND (
    (@archived = '' AND archived = 0)
    OR (@archived = 'only' AND archived != 0)
    OR @archived = 'all'
  )
ORDER BY created_at DESC;

-- name: SearchTasksPage :many
-- Cursor-paginated variant of SearchTasks. Positional params are used instead
-- of @named ones to sidestep a byte-offset bug in sqlc's SQLite analyzer that
-- corrupts long named-parameter queries. Argument order:
--   query, query, label, label, repo_id, repo_id, type, type,
--   git_state, git_state, archived, archived, archived,
--   after, after (cursor: created_at then id of the last row), limit,
--   attention (?9, appended last on purpose: non-empty keeps only tasks with a
--   failed side effect or an undismissed held source edit).
-- Ordering is (created_at, id) descending so the cursor is a stable total order.
SELECT t.* FROM tasks_full t
WHERE (?1 = '' OR t.title LIKE '%' || ?1 || '%' OR t.description LIKE '%' || ?1 || '%')
  AND (?2 = '' OR t.label = ?2)
  AND (?3 = '' OR t.repo_id = ?3)
  AND (?4 = '' OR t.type = ?4)
  AND (?5 = '' OR t.git_state = ?5)
  AND (
    (?6 = '' AND t.archived = 0)
    OR (?6 = 'only' AND t.archived != 0)
    OR ?6 = 'all'
  )
  AND (
    ?7 = ''
    OR t.created_at < (SELECT created_at FROM tasks WHERE id = ?7)
    OR (t.created_at = (SELECT created_at FROM tasks WHERE id = ?7) AND t.id < ?7)
  )
  AND (
    ?9 = ''
    OR EXISTS (SELECT 1 FROM task_side_effects se WHERE se.task_id = t.id AND se.status = 'failed')
    OR EXISTS (SELECT 1 FROM task_source_pending sp WHERE sp.task_id = t.id AND sp.dismissed = 0)
  )
ORDER BY t.created_at DESC, t.id DESC
LIMIT ?8;

-- name: GetTask :one
SELECT * FROM tasks_full WHERE id = ?;

-- name: createTask :exec
INSERT INTO tasks (id, title, description, type, label, repo_id, workflow_id, attachments, priority)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?);

-- name: createSourcedTask :exec
-- priority and max_cost_usd default to the normal/unset zero values when a
-- caller has no intake rule to apply (0 is PriorityNormal, 0 is no budget
-- cap); matched_rule_id is NULL unless an intake rule matched this item,
-- see internal/intake.
INSERT INTO tasks (id, title, description, type, label, repo_id, workflow_id, attachments, source, source_ref, priority, max_cost_usd, matched_rule_id)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?);

-- name: CountTasksBySource :one
SELECT COUNT(*) FROM tasks WHERE source = ? AND source_ref = ?;

-- name: GetTaskBySource :one
-- The fetching counterpart to CountTasksBySource: looks up the task already
-- imported for a given external item, so the importer can diff it against a
-- freshly fetched Source.Fetch item instead of only detecting duplicates.
SELECT * FROM tasks_full WHERE source = ? AND source_ref = ?;

-- name: ListTasksBySourceRepo :many
-- Every imported task for a given source + repo, including archived ones (an
-- archived task whose issue reopens should be un-flagged) -- the reconciliation
-- pass's candidate set for "did this task's item disappear from the fetch".
SELECT * FROM tasks_full WHERE source = ? AND repo_id = ? AND source_ref != '';

-- name: updateTask :exec
-- cost_warned is unconditionally reset to 0 here: any edit through this path
-- (including a raised max_cost_usd) should let the one-shot pre-dispatch
-- cost-warning fire again if spend later approaches the (possibly new)
-- ceiling, rather than staying silently suppressed from a warning issued
-- against a since-changed budget.
UPDATE tasks
SET title = ?, description = ?, type = ?, repo_id = ?, max_cost_usd = ?, priority = ?, cost_warned = 0, updated_at = CURRENT_TIMESTAMP
WHERE id = ?;

-- name: SetTaskCostWarned :exec
-- One-shot guard for the dispatcher's pre-dispatch cost-warning (see
-- Dispatcher.checkCostBudget) -- set once a task's cumulative spend crosses
-- the warn-ratio line so the warning event fires only once per budget
-- "generation" (reset by UpdateTask above whenever max_cost_usd changes).
UPDATE tasks SET cost_warned = 1 WHERE id = ?;

-- name: updateTaskFromSource :exec
-- Applies upstream title/description/type drift detected by the issue-sync
-- importer. Deliberately narrow: never touches label, archived, or any
-- writeback_* flag, so reconciliation can never move a task or interfere
-- with write-back idempotency.
UPDATE tasks
SET title = ?, description = ?, type = ?, updated_at = CURRENT_TIMESTAMP
WHERE id = ?;

-- name: updateTaskLabel :exec
UPDATE tasks
SET label = ?, current_agent_run_id = ?, active_agent_run_id = NULL, updated_at = CURRENT_TIMESTAMP
WHERE id = ?;

-- name: SetTaskActiveRun :exec
UPDATE tasks
SET current_agent_run_id = ?, active_agent_run_id = ?, updated_at = CURRENT_TIMESTAMP
WHERE id = ?;

-- name: ClaimTaskActiveRunIfFree :execrows
-- Compare-and-swap acquire of the dispatch lock for the sweep: succeeds only
-- while the task is still on the label the caller read AND still has no active
-- run. Zero rows affected means the race was lost (a human moved the task, or
-- another dispatch took the lock first). Escalation bookkeeping uses
-- SetTaskActiveRun / SetTaskActiveRunOnly instead, which are unconditional.
UPDATE tasks
SET current_agent_run_id = ?, active_agent_run_id = ?, updated_at = CURRENT_TIMESTAMP
WHERE id = ? AND label = ? AND active_agent_run_id IS NULL;

-- name: ClaimTaskActiveRunIfHeldBy :execrows
-- Compare-and-swap hand-off of the dispatch lock for a human reply: succeeds
-- only while the task is still on the label the caller read AND the lock is
-- still held by the waiting run being replied to. Zero rows affected means the
-- race was lost (a concurrent reply already moved the lock, or the task moved).
UPDATE tasks
SET current_agent_run_id = ?, active_agent_run_id = ?, updated_at = CURRENT_TIMESTAMP
WHERE id = ? AND label = ? AND active_agent_run_id = ?;

-- name: SetTaskActiveRunOnly :exec
-- Sets ONLY active_agent_run_id, leaving current_agent_run_id pointing at the
-- last real run. Used by the dispatcher's phantom waiting_human escalations
-- (cost budget exhausted / cost-unknown / disabled-or-unknown provider), whose
-- synthetic run has no logs and no feedback: it legitimately needs the
-- re-dispatch lock, but must never become the run that WS replay shows or that
-- the next dispatch reads rework feedback from (see issue #344).
UPDATE tasks
SET active_agent_run_id = ?, updated_at = CURRENT_TIMESTAMP
WHERE id = ?;

-- name: upsertTaskWorktree :exec
INSERT INTO task_git (task_id, branch, worktree_path, base_ref)
SELECT id, CAST(sqlc.arg(branch) AS TEXT), CAST(sqlc.arg(worktree_path) AS TEXT), CAST(sqlc.arg(base_ref) AS TEXT) FROM tasks WHERE id = sqlc.arg(id)
ON CONFLICT(task_id) DO UPDATE SET branch = excluded.branch, worktree_path = excluded.worktree_path, base_ref = excluded.base_ref;

-- name: touchTask :exec
-- Bumps updated_at. The task_git writers above live in a side table, so the
-- wrappers in gen/tasks_compat.go pair them with this call.
UPDATE tasks SET updated_at = CURRENT_TIMESTAMP WHERE id = ?;

-- name: clearTaskWorktreePath :exec
-- Clears only worktree_path (branch/base_ref are kept: the branch survives
-- in the repo's main clone after the worktree dir is removed).
UPDATE task_git SET worktree_path = '' WHERE task_id = ?;

-- name: ClearActiveAgentRun :exec
-- UNUSED -- do not call (ADR 0003). Unconditional clear, keyed only on task id.
-- Rerun is owner-scoped too. Any caller acting on behalf of a specific
-- run must use the owner-scoped ClearActiveAgentRunIfOwner below instead --
-- otherwise a finished run can wipe a lock a concurrent (re-)dispatch has
-- since taken, letting two agents share one worktree (see issue #244).
UPDATE tasks
SET active_agent_run_id = NULL, updated_at = CURRENT_TIMESTAMP
WHERE id = ?;

-- name: ClearActiveAgentRunIfOwner :execrows
-- Owner-scoped release of the dispatch lock: only clears active_agent_run_id
-- when it still points at the run that is releasing it. A finished run must
-- never wipe a lock a concurrent (re-)dispatch has since taken -- otherwise two
-- agents can share one worktree (see issue #244). Returns rows affected so the
-- caller can log a no-op release.
UPDATE tasks
SET active_agent_run_id = NULL, updated_at = CURRENT_TIMESTAMP
WHERE id = ? AND active_agent_run_id = ?;

-- name: DeleteTask :exec
DELETE FROM tasks WHERE id = ?;

-- name: ListGhSyncEligibleTasks :many
-- Tasks worth polling GitHub for PR status: branch-bearing, not archived, and
-- not in a terminal PR state (pr_merged / pr_closed). Filtering here instead of
-- in Go keeps the number of `gh` calls per sweep bounded by open work.
SELECT * FROM tasks_full WHERE branch != '' AND archived = 0 AND git_state NOT IN ('pr_merged', 'pr_closed') AND source NOT IN ('github_pr', 'gitea_pr') ORDER BY created_at DESC;

-- name: ListTasksByLabel :many
SELECT * FROM tasks_full WHERE label = ? ORDER BY created_at DESC;

-- name: CountTasksByLabel :one
-- Occupancy of a label column for WIP-limit purposes; mirrors the board's
-- default view, which hides archived tasks.
SELECT COUNT(*) FROM tasks WHERE workflow_id = ? AND label = ? AND archived = 0;

-- name: ListAgentPickupTasks :many
SELECT t.* FROM tasks_full t
WHERE t.label IN (
    SELECT wt.from_label FROM workflow_transitions wt
    WHERE wt.workflow_id = t.workflow_id
      AND wt.trigger_type IN ('agent', 'both')
)
AND t.label NOT IN (
    SELECT wl.name FROM workflow_labels wl
    WHERE wl.workflow_id = t.workflow_id
      AND wl.agent_ignore != 0
)
AND t.active_agent_run_id IS NULL
AND t.paused = 0
AND t.archived = 0
-- next_retry_at and CURRENT_TIMESTAMP are both canonical UTC
-- 'YYYY-MM-DD HH:MM:SS' (see storage.FormatTime and migration 058), so a plain
-- string comparison is correct and can use indexes.
AND (t.next_retry_at IS NULL OR t.next_retry_at <= CURRENT_TIMESTAMP)
-- Dependency gate: never dispatch a task that still has an unsatisfied blocker.
-- A blocker is satisfied once it is archived or sits on a terminal label.
AND NOT EXISTS (
    SELECT 1 FROM task_dependencies d
    JOIN tasks dt ON dt.id = d.depends_on_task_id
    WHERE d.task_id = t.id
      AND dt.archived = 0
      AND NOT EXISTS (
          SELECT 1 FROM workflow_labels wl
          WHERE wl.workflow_id = dt.workflow_id
            AND wl.name = dt.label
            AND wl.is_terminal != 0
            AND (dt.parent_task_id IS NULL OR EXISTS (SELECT 1 FROM subtask_landed sl WHERE sl.task_id = dt.id))
      )
)
ORDER BY t.priority DESC, t.created_at ASC;

-- name: CountActiveRunsByRepo :many
-- Per-repo worker-slot usage, used by the dispatcher to enforce
-- repos.max_concurrent_runs (and by the block-reason resolver and Dashboard).
-- Only a task whose active run lock points at a run that is actually executing
-- or queued (status pending or running) consumes a slot. active_agent_run_id also
-- stays set for waiting_human runs and for phantom escalation runs (cost
-- budget, unknown provider, runtime prep failure) so they block re-dispatch,
-- but those occupy no worker, so they must not count against capacity,
-- otherwise enough tasks waiting on a human stall the whole repo.
SELECT t.repo_id, COUNT(*) AS in_use
FROM tasks t
JOIN agent_runs ar ON ar.id = t.active_agent_run_id
WHERE t.archived = 0
  AND ar.status IN ('pending', 'running')
GROUP BY t.repo_id;

-- name: setTaskTransientRetry :exec
UPDATE tasks
SET transient_retry_count = ?, next_retry_at = ?, updated_at = CURRENT_TIMESTAMP
WHERE id = ?;

-- name: resetTaskTransientRetry :exec
UPDATE tasks
SET transient_retry_count = 0, next_retry_at = NULL, updated_at = CURRENT_TIMESTAMP
WHERE id = ?;

-- name: updateTaskNotes :exec
UPDATE tasks
SET agent_notes = ?, updated_at = CURRENT_TIMESTAMP
WHERE id = ?;

-- name: updateTaskAttachments :exec
UPDATE tasks
SET attachments = ?, updated_at = CURRENT_TIMESTAMP
WHERE id = ?;

-- name: upsertTaskGitState :exec
-- git_state lives in task_git (rows are created lazily). The SELECT source
-- keeps an unknown task id a silent no-op instead of a foreign key error.
INSERT INTO task_git (task_id, git_state)
SELECT id, CAST(sqlc.arg(git_state) AS TEXT) FROM tasks WHERE id = sqlc.arg(id)
ON CONFLICT(task_id) DO UPDATE SET git_state = excluded.git_state;

-- name: setTaskPaused :exec
UPDATE tasks
SET paused = ?, updated_at = CURRENT_TIMESTAMP
WHERE id = ?;

-- name: setTaskArchived :exec
UPDATE tasks
SET archived = ?, updated_at = CURRENT_TIMESTAMP
WHERE id = ?;

-- name: upsertTaskPR :exec
INSERT INTO task_git (task_id, git_state, pr_url)
SELECT id, CAST(sqlc.arg(git_state) AS TEXT), CAST(sqlc.arg(pr_url) AS TEXT) FROM tasks WHERE id = sqlc.arg(id)
ON CONFLICT(task_id) DO UPDATE SET git_state = excluded.git_state, pr_url = excluded.pr_url;

-- name: upsertTaskPRMergeable :exec
-- Records GitHub's mergeability verdict for the task's PR: mergeable,
-- conflicting, unknown, or empty when there is no PR / it has not been
-- checked. Deliberately does not touch updated_at: ghsync refreshes this on
-- every sweep and a background poll should not make a task look freshly edited.
INSERT INTO task_git (task_id, pr_mergeable)
SELECT id, CAST(sqlc.arg(pr_mergeable) AS TEXT) FROM tasks WHERE id = sqlc.arg(id)
ON CONFLICT(task_id) DO UPDATE SET pr_mergeable = excluded.pr_mergeable;

-- name: SetTaskWritebackInProgress :exec
-- Marks that the "agent-in-progress" label write-back has been applied (or
-- best-effort attempted) for this task, so it is never retried.
INSERT INTO task_writeback (task_id, writeback_in_progress_sent)
SELECT id, 1 FROM tasks WHERE id = ?
ON CONFLICT(task_id) DO UPDATE SET writeback_in_progress_sent = 1;

-- name: SetTaskWritebackPRCommented :exec
-- Marks that the "PR opened" comment write-back has been posted for this task.
INSERT INTO task_writeback (task_id, writeback_pr_commented)
SELECT id, 1 FROM tasks WHERE id = ?
ON CONFLICT(task_id) DO UPDATE SET writeback_pr_commented = 1;

-- name: SetTaskWritebackClosed :exec
-- Marks that the source issue has been closed (with a comment) after this
-- task's PR merged.
INSERT INTO task_writeback (task_id, writeback_closed)
SELECT id, 1 FROM tasks WHERE id = ?
ON CONFLICT(task_id) DO UPDATE SET writeback_closed = 1;

-- name: SetTaskSourceState :exec
-- Records the issue-sync reconciliation state: '' means the item was present
-- in the last sweep's fetch, 'gone' means it closed or no longer matches the
-- repo's filter label. Setting it back to '' un-flags a task whose issue
-- reappears in a later fetch.
UPDATE tasks SET source_state = ?, source_state_at = CURRENT_TIMESTAMP WHERE id = ?;

-- name: createSubtask :exec
-- Creates a child task under a parent. parent_task_id groups it; created_by_run_id
-- records the agent run that requested it. Inherits the parent's repo + workflow.
INSERT INTO tasks (id, title, description, type, label, repo_id, workflow_id, attachments, parent_task_id, created_by_run_id)
VALUES (?, ?, ?, ?, ?, ?, ?, '[]', ?, ?);

-- name: ListSubtasks :many
-- Direct children of a parent task, newest first.
SELECT * FROM tasks_full WHERE parent_task_id = ? ORDER BY created_at DESC;

-- name: CountSubtasks :one
SELECT COUNT(*) FROM tasks WHERE parent_task_id = ?;

-- name: setTaskMergeStatus :exec
UPDATE tasks
SET merge_status = ?, updated_at = CURRENT_TIMESTAMP
WHERE id = ?;

-- name: ListSubtaskRollups :many
-- Per-parent rollup counts, restricted to tasks that actually have children so
-- the board can render "3/5 done" badges in one query. A child counts as "done"
-- when it sits on a terminal label. Also surfaces how many children are in a
-- merge_conflict state so the parent card can flag it.
SELECT
    p.id AS parent_id,
    COUNT(c.id) AS total,
    SUM(CASE WHEN EXISTS (
        SELECT 1 FROM workflow_labels wl
        WHERE wl.workflow_id = c.workflow_id AND wl.name = c.label AND wl.is_terminal != 0
    ) THEN 1 ELSE 0 END) AS done,
    SUM(CASE WHEN c.merge_status = 'merge_conflict' THEN 1 ELSE 0 END) AS conflicts
FROM tasks p
JOIN tasks c ON c.parent_task_id = p.id
GROUP BY p.id;

-- name: ListSubtaskRollupsForParents :many
-- Same as ListSubtaskRollups but scoped to a specific set of parent ids, so
-- callers that already know which tasks they're rendering (a single task, or
-- one page of a list) don't pay for a self-join across the whole table.
SELECT
    p.id AS parent_id,
    COUNT(c.id) AS total,
    SUM(CASE WHEN EXISTS (
        SELECT 1 FROM workflow_labels wl
        WHERE wl.workflow_id = c.workflow_id AND wl.name = c.label AND wl.is_terminal != 0
    ) THEN 1 ELSE 0 END) AS done,
    SUM(CASE WHEN c.merge_status = 'merge_conflict' THEN 1 ELSE 0 END) AS conflicts,
    COUNT(DISTINCT CASE WHEN c.repo_id != p.repo_id AND c.archived = 0 THEN c.repo_id END) AS foreign_repos
FROM tasks p
JOIN tasks c ON c.parent_task_id = p.id
WHERE p.id IN (sqlc.slice('parent_ids'))
GROUP BY p.id;

-- name: ListForeignChildIDsForTasks :many
-- Of the given task ids, the ones that are children living in a different
-- repo than their parent (multi-repo change-set children, ADR 0041).
SELECT c.id AS task_id
FROM tasks c
JOIN tasks p ON p.id = c.parent_task_id
WHERE c.id IN (sqlc.slice('task_ids')) AND c.repo_id != p.repo_id;

-- name: IncrementTaskFailureCount :one
-- Bumps the consecutive genuine-failure counter and returns the new value. The
-- pool escalates to waiting_human once it reaches the threshold so a task that
-- keeps failing is not re-dispatched forever.
UPDATE tasks
SET consecutive_failure_count = consecutive_failure_count + 1, updated_at = CURRENT_TIMESTAMP
WHERE id = ?
RETURNING consecutive_failure_count;

-- name: ResetTaskFailureCount :exec
-- Zeroes the consecutive genuine-failure counter. Called on a successful run,
-- on any label transition, and when a human replies or force re-runs.
UPDATE tasks
SET consecutive_failure_count = 0
WHERE id = ? AND consecutive_failure_count != 0;

-- name: ListActiveRunStatusesForTasks :many
-- Status of each given task's active agent run (the re-dispatch lock holder),
-- so list responses can tell a live pending/running run apart from a
-- waiting_human one without a query per task. Tasks with no active run, or
-- whose active run row is missing, are absent from the result.
SELECT t.id AS task_id, r.status AS status
FROM tasks t
JOIN agent_runs r ON r.id = t.active_agent_run_id
WHERE t.id IN (sqlc.slice('task_ids'));

-- name: MarkTaskMergeCleanupPending :exec
-- Durable intent: ghsync still owes this merged task a worktree/branch cleanup.
INSERT INTO task_git (task_id, merge_cleanup_pending, merged_head_sha)
SELECT id, 1, CAST(sqlc.arg(merged_head_sha) AS TEXT) FROM tasks WHERE id = sqlc.arg(id)
ON CONFLICT(task_id) DO UPDATE SET merge_cleanup_pending = 1, merged_head_sha = excluded.merged_head_sha;

-- name: ClearTaskMergeCleanupPending :exec
UPDATE task_git SET merge_cleanup_pending = 0 WHERE task_id = ?;

-- name: ListPendingMergeCleanups :many
SELECT task_id, merged_head_sha FROM task_git
WHERE merge_cleanup_pending = 1 AND git_state = 'pr_merged';

-- name: compareAndSetTaskNotes :execrows
UPDATE tasks SET agent_notes = sqlc.arg(new_notes), updated_at = CURRENT_TIMESTAMP
WHERE id = sqlc.arg(id) AND agent_notes = sqlc.arg(old_notes);

-- name: ListStuckHomeSubtaskMerges :many
-- Home children (same repo as the parent) that sit on a terminal label but never
-- merged back: merge_status is unset or pending, the parent has no run in flight
-- (a deferred merge waits for that run) and no terminal side effect is queued or
-- parked as failed (a failed one is retried by a human from Needs you).
SELECT c.id FROM tasks c
JOIN tasks p ON p.id = c.parent_task_id
JOIN workflow_labels wl ON wl.workflow_id = c.workflow_id AND wl.name = c.label
WHERE wl.is_terminal != 0
  AND c.archived = 0
  AND p.archived = 0
  AND (c.repo_id = p.repo_id OR c.repo_id = '')
  AND c.merge_status IN ('', 'pending')
  AND p.active_agent_run_id IS NULL
  AND NOT EXISTS (
      SELECT 1 FROM task_side_effects se
      WHERE se.task_id = c.id AND se.kind = 'terminal' AND se.status IN ('pending', 'running', 'failed')
  );

-- name: CountInboundActiveRunsByLabel :many
-- Tasks outside the target column with a pending/running run, grouped by the
-- label they currently sit at; the caller keeps the groups whose success
-- transition lands in the WIP-limited column. Excludes the task being
-- dispatched so it never blocks itself, and the target label itself (already
-- counted by CountTasksByLabel).
SELECT t.label AS label, COUNT(*) AS n FROM tasks t
JOIN agent_runs ar ON ar.id = t.active_agent_run_id
WHERE t.workflow_id = ? AND t.archived = 0
  AND ar.status IN ('pending', 'running')
  AND t.label != ?
  AND t.id != ?
GROUP BY t.label;
