-- name: ListAgentRuns :many
SELECT * FROM agent_runs WHERE task_id = ? ORDER BY created_at DESC;

-- name: ListAgentRunsPage :many
-- Cursor-paginated agent-run listing for a task, newest first. Positional
-- params (?1 task_id, ?2 after cursor = created_at then id of last row, ?3
-- limit) sidestep the sqlc SQLite byte-offset bug; keep this comment
-- ASCII-only. Ordering is (created_at, id) descending so the cursor is a
-- stable total order, matching SearchTasksPage/ListAgentLogsPage.
SELECT r.* FROM agent_runs r
WHERE r.task_id = ?1
  AND (
    ?2 = ''
    OR r.created_at < (SELECT created_at FROM agent_runs WHERE id = ?2)
    OR (r.created_at = (SELECT created_at FROM agent_runs WHERE id = ?2) AND r.id < ?2)
  )
ORDER BY r.created_at DESC, r.id DESC
LIMIT ?3;

-- name: GetAgentRun :one
SELECT * FROM agent_runs WHERE id = ?;

-- name: CreateAgentRun :one
INSERT INTO agent_runs (id, task_id, agent_config_id, status, feedback)
VALUES (?, ?, ?, 'pending', ?)
RETURNING *;

-- name: SetAgentRunProviderConfig :exec
-- Also records the provider type the run really used (fallbacks included).
UPDATE agent_runs
SET provider_config_id = ?1,
    provider = (SELECT pc.provider FROM provider_configs pc WHERE pc.id = ?1)
WHERE agent_runs.id = ?2;

-- name: SetAgentRunConfigVersion :exec
-- Tags a run with the config latest version (stays NULL if it has none).
UPDATE agent_runs SET agent_config_version = (SELECT MAX(v.version) FROM agent_config_versions v WHERE v.agent_config_id = ?1) WHERE agent_runs.id = ?2;

-- name: SetAgentRunExperiment :exec
UPDATE agent_runs SET experiment_id = ?, experiment_arm = ? WHERE id = ?;

-- name: SetAgentRunLadderRung :exec
UPDATE agent_runs SET ladder_rung = ? WHERE id = ?;

-- name: SetAgentRunFeedback :exec
UPDATE agent_runs SET feedback = ? WHERE id = ?;

-- name: ReplaceAgentRunFeedbackIfUnchanged :execrows
-- Compare-and-swap on agent_runs.feedback: used by the pool to drop the
-- feedback a successful run inherited without clobbering feedback written
-- concurrently (ghsync append, human reject).
UPDATE agent_runs SET feedback = ?1 WHERE id = ?2 AND feedback = ?3;

-- name: UpdateAgentRunStatus :one
UPDATE agent_runs
SET status = ?
WHERE id = ?
RETURNING *;

-- name: SetAgentRunStarted :one
UPDATE agent_runs
SET status = 'running', started_at = CURRENT_TIMESTAMP
WHERE id = ? AND status = 'pending'
RETURNING *;

-- name: SetAgentRunSession :exec
UPDATE agent_runs SET session_id = ? WHERE id = ?;

-- name: GetLatestTaskSession :one
-- Latest non-empty provider session recorded for this task under this agent
-- config and provider config, used to resume the session on the next run.
-- Honored today for claude, qwen_code, codex_cli, and opencode (see
-- agent.providerSupportsResume). Runs from before fallbacks (NULL
-- provider_config_id) used the agent config's primary, so they count only
-- when ?3 is that primary.
-- Positional params: ?1 task_id, ?2 agent_config_id, ?3 provider_config_id.
SELECT ar.session_id FROM agent_runs ar
WHERE ar.task_id = ?1 AND ar.agent_config_id = ?2 AND ar.session_id != ''
  AND (ar.provider_config_id = ?3
       OR (ar.provider_config_id IS NULL
           AND ?3 = (SELECT ac.provider_config_id FROM agent_configs ac WHERE ac.id = ?2)))
ORDER BY ar.created_at DESC, ar.id DESC
LIMIT 1;

-- name: GetSessionCostBaseline :one
-- The cumulative session cost recorded by the latest earlier run of this
-- session, subtracted from a resumed run's reported total so cost_usd holds
-- only that run's own spend.
SELECT session_cost_usd FROM agent_runs
WHERE task_id = ? AND session_id = ? AND session_cost_usd IS NOT NULL
ORDER BY created_at DESC, id DESC
LIMIT 1;

-- name: SetAgentRunCompleted :one
-- session_cost_usd is the provider's cumulative session cost (migration 071);
-- a NULL argument keeps the value already stored, so it is never wiped.
-- cache_read_tokens and cache_write_tokens (migration 121) work the same way.
UPDATE agent_runs
SET status = ?, stored_info = ?, notes = ?, input_tokens = ?, output_tokens = ?, cost_usd = ?, cost_unknown = ?, cost_model = ?, turns_used = ?, escalation_reason = ?,
    session_cost_usd = COALESCE(?, session_cost_usd), cache_read_tokens = COALESCE(?, cache_read_tokens), cache_write_tokens = COALESCE(?, cache_write_tokens), completed_at = CURRENT_TIMESTAMP
WHERE id = ?
RETURNING *;

-- name: ListAgentLogs :many
SELECT * FROM agent_logs WHERE agent_run_id = ? ORDER BY timestamp ASC, seq ASC, id ASC;

-- name: ListAgentLogsPage :many
-- Cursor-paginated log fetch, newest first. Returns the most recent entries
-- (up to the limit) for a run that are older than the cursor (the id of the
-- oldest entry the caller already has). An empty cursor returns the newest
-- entries (the tail). Callers reverse the slice for chronological display and
-- use the oldest returned id as the next cursor to "load earlier". Ordering is
-- (timestamp, seq, id) descending with seq then id as stable tiebreakers; the cursor
-- comparison reads the anchor row's own timestamp so it matches the ORDER BY
-- regardless of timestamp text format. Positional params (?1 run_id, ?2 before
-- cursor, ?3 limit) are used instead of @named ones to sidestep a byte-offset
-- bug in sqlc's SQLite analyzer that corrupts long named-parameter queries.
-- (Related: the doc comments on RunStatsByAgentConfig, ListRunDurationsBy-
-- AgentConfig, and ListTaskLastAgentConfig below intentionally use plain
-- ASCII hyphens instead of em-dashes, because a multi-byte UTF-8 character
-- anywhere in one of those comments hits the same byte-offset-vs-rune
-- assumption and truncates/corrupts the generated SQL string constant in
-- internal/storage/gen/runs.sql.go - verified by re-running `sqlc generate`
-- after switching those three to ASCII-only dashes.)
SELECT l.* FROM agent_logs l
WHERE l.agent_run_id = ?1
  AND (
    ?2 = ''
    OR l.timestamp < (SELECT timestamp FROM agent_logs WHERE id = ?2)
    OR (l.timestamp = (SELECT timestamp FROM agent_logs WHERE id = ?2) AND (
      l.seq < (SELECT seq FROM agent_logs WHERE id = ?2)
      OR (l.seq = (SELECT seq FROM agent_logs WHERE id = ?2) AND l.id < ?2)
    ))
  )
ORDER BY l.timestamp DESC, l.seq DESC, l.id DESC
LIMIT ?3;

-- name: CountAgentLogs :one
SELECT COUNT(*) FROM agent_logs WHERE agent_run_id = ?;

-- name: CountAgentLogsTotal :one
-- Total row count across all runs, surfaced on the Health page alongside DB
-- file size so agent_logs bloat is observable before it becomes a problem.
SELECT COUNT(*) FROM agent_logs;

-- name: CreateAgentLog :exec
INSERT INTO agent_logs (id, agent_run_id, timestamp, type, content, seq)
VALUES (?, ?, ?, ?, ?, ?);

-- name: ListArchivableRuns :many
-- Terminal runs that still have log rows and whose completed_at is older than
-- the cutoff, keyset-paged by id (?2 is the last id seen, empty for the
-- first page). The status/completed_at predicate MUST stay in sync with
-- DeleteOldAgentLogs below.
SELECT agent_runs.id, agent_runs.completed_at FROM agent_runs
WHERE status IN ('completed','failed','waiting_human','interrupted')
  AND completed_at IS NOT NULL
  AND completed_at < ?1
  AND agent_runs.id > ?2
  AND EXISTS (SELECT 1 FROM agent_logs l WHERE l.agent_run_id = agent_runs.id)
ORDER BY agent_runs.id
LIMIT ?3;

-- name: ListAgentLogsForArchive :many
-- Id-keyset paged dump of one run's logs so a huge run is never fully loaded.
SELECT id, agent_run_id, timestamp, type, content FROM agent_logs
WHERE agent_run_id = ?1 AND id > ?2
ORDER BY id
LIMIT ?3;

-- name: DeleteAgentLogsForRun :execrows
DELETE FROM agent_logs WHERE agent_run_id = ?1;

-- name: SetAgentRunLogsArchived :exec
UPDATE agent_runs SET logs_archived_at = CURRENT_TIMESTAMP, logs_archive_path = ?2 WHERE id = ?1;

-- name: ListExpiredLogArchives :many
-- Runs whose archive file is older than the cutoff (counted from
-- logs_archived_at), keyset-paged by id (?2 last id seen, empty at start).
SELECT id, completed_at, logs_archive_path FROM agent_runs
WHERE logs_archived_at IS NOT NULL AND logs_archived_at < ?1 AND id > ?2
ORDER BY id
LIMIT ?3;

-- name: ClearAgentRunLogsArchived :exec
UPDATE agent_runs SET logs_archived_at = NULL, logs_archive_path = NULL WHERE id = ?1;

-- name: DeleteOldAgentLogs :execrows
-- Deletes agent_logs rows belonging to runs in a terminal status
-- (completed/failed/waiting_human/interrupted) whose run completed_at is older than the
-- cutoff. Never touches logs for a run that is still pending/running (no
-- completed_at, or non-terminal status), so the active run and the WS
-- replay path (which reads the live run's logs) are unaffected. cutoff is
-- a DATETIME-comparable string (matching SQLite's CURRENT_TIMESTAMP text
-- format) computed by the caller from LOG_RETENTION_DAYS so the predicate
-- stays testable without relying on SQLite's date('now', ...).
DELETE FROM agent_logs
WHERE agent_run_id IN (
  SELECT id FROM agent_runs
  WHERE status IN ('completed','failed','waiting_human','interrupted')
    AND completed_at IS NOT NULL
    AND completed_at < ?1
);

-- name: CreateTaskLabelHistory :exec
INSERT INTO task_label_history (id, task_id, from_label, to_label, trigger, actor_id, note)
VALUES (?, ?, ?, ?, ?, ?, ?);

-- name: ListTaskLabelHistory :many
SELECT * FROM task_label_history WHERE task_id = ? ORDER BY created_at ASC, rowid ASC;

-- name: GetLatestTaskLabelHistory :one
SELECT * FROM task_label_history WHERE task_id = ? ORDER BY created_at DESC, rowid DESC LIMIT 1;

-- name: ListActiveAgentRuns :many
SELECT ar.*, t.title as task_title, ac.name as agent_name
FROM agent_runs ar
JOIN tasks t ON t.id = ar.task_id
JOIN agent_configs ac ON ac.id = ar.agent_config_id
WHERE ar.status = 'running'
ORDER BY ar.started_at DESC;

-- name: ListWaitingHumanRuns :many
-- Only surfaces a waiting_human run while it is still the task's active run.
-- A reply/approve/reject on a waiting_human run dispatches a new run and
-- repoints tasks.active_agent_run_id at it, but deliberately leaves the old
-- run's status as 'waiting_human' as a historical record (see ReplyRun's doc
-- comment in task_runs.go); without this join, that superseded run would
-- keep showing up in the dashboard's "needs your input" queue forever, even
-- after a new run for the same task is already active/running.
SELECT ar.*, t.title as task_title, t.label as task_label, t.workflow_id as task_workflow_id
FROM agent_runs ar
JOIN tasks t ON t.id = ar.task_id
WHERE ar.status = 'waiting_human'
  AND t.active_agent_run_id = ar.id
ORDER BY ar.created_at DESC;

-- name: SumTaskCost :one
-- Cumulative recorded cost for a task, across ALL runs regardless of status
-- (the spend_runs definition shared by every total). A cost budget must count spend
-- from every run that ran, including ones that failed or are mid-flight,
-- so a failing-then-retrying task cannot dodge its budget by never
-- reaching a terminal status. Used by the dispatcher's pre-dispatch
-- budget guard (see dispatch.go).
SELECT CAST(COALESCE(SUM(cost_usd),0) AS REAL) AS cost_usd
FROM spend_runs WHERE task_id = ?;

-- name: SumChildrenTaskCost :one
-- Cost of every run of every child of a parent (archived children included,
-- the money was spent). Added to the parent's own SumTaskCost for the
-- rolled-up cost on a multi-repo parent (ADR 0041).
SELECT CAST(COALESCE(SUM(ar.cost_usd),0) AS REAL) AS cost_usd
FROM spend_runs ar JOIN tasks c ON c.id = ar.task_id
WHERE c.parent_task_id = ?;

-- name: SumUsageByDay :many
-- Daily token/cost/run-count rollup for the dashboard's cost-by-day table,
-- most recent day first, capped at the last 30 days with recorded activity.
-- Days are UTC calendar days of created_at, the same boundary the spend cap
-- uses. Counts every spend run (see the spend_runs view).
SELECT CAST(substr(ar.created_at,1,10) AS TEXT) AS day,
       CAST(COALESCE(SUM(ar.input_tokens),0) AS INTEGER) AS input_tokens,
       CAST(COALESCE(SUM(ar.output_tokens),0) AS INTEGER) AS output_tokens,
       CAST(COALESCE(SUM(ar.cost_usd),0) AS REAL) AS cost_usd,
       COUNT(*) AS run_count,
       CAST(COALESCE(SUM(CASE WHEN ar.cost_unknown != 0 THEN 1 ELSE 0 END),0) AS INTEGER) AS unknown_count
FROM spend_runs ar
GROUP BY substr(ar.created_at,1,10)
ORDER BY day DESC
LIMIT 30;

-- name: SumUsageByTask :many
-- Per-task token/cost rollup over every spend run (see SumTaskCost above).
-- Ordered by cost descending so the caller can cheaply take a top-N slice.
SELECT ar.task_id AS task_id,
       CAST(COALESCE(SUM(ar.input_tokens),0) AS INTEGER) AS input_tokens,
       CAST(COALESCE(SUM(ar.output_tokens),0) AS INTEGER) AS output_tokens,
       CAST(COALESCE(SUM(ar.cost_usd),0) AS REAL) AS cost_usd,
       COUNT(*) AS run_count,
       CAST(COALESCE(SUM(CASE WHEN ar.cost_unknown != 0 THEN 1 ELSE 0 END),0) AS INTEGER) AS unknown_count
FROM spend_runs ar
GROUP BY ar.task_id
ORDER BY cost_usd DESC;

-- name: SumUsageTotal :one
SELECT CAST(COALESCE(SUM(input_tokens),0) AS INTEGER) AS input_tokens,
       CAST(COALESCE(SUM(output_tokens),0) AS INTEGER) AS output_tokens,
       CAST(COALESCE(SUM(cost_usd),0) AS REAL) AS cost_usd,
       COUNT(*) AS run_count,
       CAST(COALESCE(SUM(CASE WHEN cost_unknown != 0 THEN 1 ELSE 0 END),0) AS INTEGER) AS unknown_count
FROM spend_runs;

-- name: SumUsageByProvider :many
-- Grouped by the provider type the run really used (agent_runs.provider,
-- fallbacks included). The empty-string group is "unattributed": runs from
-- before the column existed, or whose provider config was deleted.
SELECT CAST(COALESCE(ar.provider,'') AS TEXT) AS provider,
       CAST(COALESCE(SUM(ar.input_tokens),0) AS INTEGER) AS input_tokens,
       CAST(COALESCE(SUM(ar.output_tokens),0) AS INTEGER) AS output_tokens,
       CAST(COALESCE(SUM(ar.cost_usd),0) AS REAL) AS cost_usd,
       COUNT(*) AS run_count,
       CAST(COALESCE(SUM(CASE WHEN ar.cost_unknown != 0 THEN 1 ELSE 0 END),0) AS INTEGER) AS unknown_count
FROM spend_runs ar
GROUP BY COALESCE(ar.provider,'')
ORDER BY cost_usd DESC;

-- name: RunStatsByAgentConfig :many
-- Per-agent-config run outcome, duration, and token/cost aggregates for the
-- Performance table. Counts every spend run (the spend_runs view), so the
-- rows add up to the usage total. Runs whose agent was deleted share one row
-- with an empty agent_config_id and agent_name. providers lists the provider
-- types the runs really used. Duration is only averaged over rows that have
-- both started_at and completed_at. avg_turns_used averages only runs that
-- reported a turn count (turns_used > 0). max_turns is the config's current
-- cap (0 for a deleted agent), not the cap in force when the runs executed.
SELECT CAST(COALESCE(ar.agent_config_id,'') AS TEXT) AS agent_config_id,
       CAST(COALESCE(ac.name,'') AS TEXT) AS agent_name,
       CAST(COALESCE(GROUP_CONCAT(DISTINCT COALESCE(ar.provider,'')),'') AS TEXT) AS providers,
       COUNT(*) AS run_count,
       CAST(COALESCE(SUM(CASE WHEN ar.status = 'completed' THEN 1 ELSE 0 END),0) AS INTEGER) AS completed_count,
       CAST(COALESCE(SUM(CASE WHEN ar.status = 'failed' THEN 1 ELSE 0 END),0) AS INTEGER) AS failed_count,
       CAST(COALESCE(SUM(CASE WHEN ar.status = 'waiting_human' THEN 1 ELSE 0 END),0) AS INTEGER) AS waiting_human_count,
       CAST(COALESCE(SUM(CASE WHEN ar.status = 'cancelled' THEN 1 ELSE 0 END),0) AS INTEGER) AS cancelled_count,
       CAST(COALESCE(SUM(CASE WHEN ar.status = 'interrupted' THEN 1 ELSE 0 END),0) AS INTEGER) AS interrupted_count,
       CAST(COALESCE(AVG(CASE WHEN ar.started_at IS NOT NULL AND ar.completed_at IS NOT NULL
                THEN (julianday(ar.completed_at) - julianday(ar.started_at)) * 86400.0
                ELSE NULL END), 0) AS REAL) AS avg_duration_secs,
       CAST(COALESCE(SUM(ar.input_tokens),0) AS INTEGER) AS input_tokens,
       CAST(COALESCE(SUM(ar.output_tokens),0) AS INTEGER) AS output_tokens,
       CAST(COALESCE(SUM(ar.cost_usd),0) AS REAL) AS cost_usd,
       CAST(COALESCE(SUM(CASE WHEN ar.cost_unknown != 0 THEN 1 ELSE 0 END),0) AS INTEGER) AS unknown_count,
       CAST(COALESCE(AVG(NULLIF(ar.turns_used, 0)), 0) AS REAL) AS avg_turns_used,
       CAST(COALESCE(ac.max_turns, 0) AS INTEGER) AS max_turns
FROM spend_runs ar
LEFT JOIN agent_configs ac ON ac.id = ar.agent_config_id
GROUP BY COALESCE(ar.agent_config_id,''), ac.name, ac.max_turns
ORDER BY run_count DESC;

-- name: ListRunDurationsByAgentConfig :many
-- Raw per-run duration (seconds) for completed, failed and waiting_human
-- runs, ordered by agent_config then duration ascending so the caller can
-- slice out a p90 per group in Go. Cancelled and interrupted runs are left
-- out ON PURPOSE: they stopped early and would skew the p90. Rows need both
-- started_at and completed_at.
SELECT CAST(COALESCE(ar.agent_config_id,'') AS TEXT) AS agent_config_id,
       CAST((julianday(ar.completed_at) - julianday(ar.started_at)) * 86400.0 AS REAL) AS duration_secs
FROM spend_runs ar
WHERE ar.status IN ('completed','failed','waiting_human')
  AND ar.started_at IS NOT NULL
  AND ar.completed_at IS NOT NULL
ORDER BY COALESCE(ar.agent_config_id,''), duration_secs ASC;

-- name: ListRunTurnsByAgentConfig :many
-- Raw per-run turn count for completed, failed and waiting_human runs, same
-- shape and same deliberate exclusion of cancelled and interrupted runs as
-- ListRunDurationsByAgentConfig above. Runs that reported no turn count
-- (turns_used = 0) are excluded rather than counted as zero-turn runs.
SELECT CAST(COALESCE(ar.agent_config_id,'') AS TEXT) AS agent_config_id,
       ar.turns_used AS turns_used
FROM spend_runs ar
WHERE ar.status IN ('completed','failed','waiting_human')
  AND ar.turns_used > 0
ORDER BY COALESCE(ar.agent_config_id,''), turns_used ASC;

-- name: ListTaskLastAgentConfig :many
-- For every task sitting on a terminal label, returns the agent_config_id of
-- its *last* run (by created_at/id, the same tiebreak used elsewhere) and the
-- task's current transient_retry_count. Note this is a live snapshot of
-- tasks.transient_retry_count, which resets to 0 on success or escalation -
-- it is NOT a lifetime/historical retry count. The retry snapshot is
-- attributed entirely to the task's last agent config, not proportionally
-- split across every config the task passed through (unlike avg_runs_per_task
-- below, which is a proportional split - see ListTaskRunCountsByAgentConfig).
SELECT t.id AS task_id,
       t.transient_retry_count AS transient_retry_count,
       (
         SELECT ar.agent_config_id FROM agent_runs ar
         WHERE ar.task_id = t.id AND ar.agent_config_id IS NOT NULL
         ORDER BY ar.created_at DESC, ar.id DESC
         LIMIT 1
       ) AS last_agent_config_id
FROM tasks t
JOIN workflow_labels wl ON wl.workflow_id = t.workflow_id AND wl.name = t.label
WHERE wl.is_terminal != 0;

-- name: ListTaskRunCountsByAgentConfig :many
-- For every task sitting on a terminal label, and for each agent_config that
-- contributed at least one run to that task, returns how many runs that
-- config contributed. Used to compute avg_runs_per_task per config: each
-- done task splits 1.0 "task credit" proportionally across every config that
-- worked on it (weighted by that config's share of the task's total runs),
-- rather than crediting the whole task to only its last-run config.
SELECT t.id AS task_id,
       ar.agent_config_id AS agent_config_id,
       COUNT(*) AS run_count
FROM tasks t
JOIN workflow_labels wl ON wl.workflow_id = t.workflow_id AND wl.name = t.label
JOIN agent_runs ar ON ar.task_id = t.id AND ar.agent_config_id IS NOT NULL
WHERE wl.is_terminal != 0
GROUP BY t.id, ar.agent_config_id;

-- name: SumCostForDay :one
-- Cumulative recorded cost across ALL runs regardless of status (same "every
-- run counts" rationale as SumTaskCost above), for a single UTC calendar day.
-- Used by the dispatcher's global daily spend-ceiling guard (see
-- Dispatcher.checkGlobalCostBudget) so a rate-limited/failed/in-flight run
-- that already burned spend still counts against the cap the same sweep it
-- happened, not just once it reaches a terminal status. day is a
-- half-open range [range_start, range_end) of canonical UTC
-- 'YYYY-MM-DD HH:MM:SS' strings (migration 058) so idx_agent_runs_created_at
-- is usable; the CASTs pin the generated Go param types to string.
SELECT CAST(COALESCE(SUM(cost_usd),0) AS REAL) AS cost_usd,
       COUNT(*) AS run_count,
       CAST(COALESCE(SUM(CASE WHEN cost_unknown != 0 THEN 1 ELSE 0 END),0) AS INTEGER) AS unknown_count
FROM spend_runs WHERE created_at >= CAST(sqlc.arg(range_start) AS TEXT) AND created_at < CAST(sqlc.arg(range_end) AS TEXT);

-- name: SumCostForMonth :one
-- Cumulative recorded cost across ALL runs regardless of status, for a
-- single UTC calendar month. Bounds are a half-open UTC range of
-- 'YYYY-MM-DD HH:MM:SS' strings, same as SumCostForDay. See SumCostForDay for the "every run counts" rationale and its
-- dispatcher usage.
SELECT CAST(COALESCE(SUM(cost_usd),0) AS REAL) AS cost_usd,
       COUNT(*) AS run_count,
       CAST(COALESCE(SUM(CASE WHEN cost_unknown != 0 THEN 1 ELSE 0 END),0) AS INTEGER) AS unknown_count
FROM spend_runs WHERE created_at >= CAST(sqlc.arg(range_start) AS TEXT) AND created_at < CAST(sqlc.arg(range_end) AS TEXT);

-- name: SumUsageByRepo :many
-- Per-repo token/cost rollup across ALL runs regardless of status (same
-- rationale as SumUsageByTask above), joined through tasks since agent_runs
-- has no repo_id of its own. Ordered by cost descending so the caller can
-- cheaply take a top-N slice for a "which repo is expensive" view -- the
-- natural companion to repos.max_concurrent_runs for an operator setting
-- per-repo limits.
SELECT t.repo_id AS repo_id,
       CAST(COALESCE(SUM(ar.input_tokens),0) AS INTEGER) AS input_tokens,
       CAST(COALESCE(SUM(ar.output_tokens),0) AS INTEGER) AS output_tokens,
       CAST(COALESCE(SUM(ar.cost_usd),0) AS REAL) AS cost_usd,
       COUNT(*) AS run_count,
       CAST(COALESCE(SUM(CASE WHEN ar.cost_unknown != 0 THEN 1 ELSE 0 END),0) AS INTEGER) AS unknown_count
FROM spend_runs ar
JOIN tasks t ON t.id = ar.task_id
GROUP BY t.repo_id
ORDER BY cost_usd DESC;

-- name: CountTaskCostUnknownRuns :one
-- Count of a task's agent_runs rows (across ALL statuses, same "every run
-- counts" rationale as SumTaskCost above) flagged cost_unknown = 1, i.e.
-- at least one token was consumed but no price could be resolved for the
-- configured model (see agent.Result.CostUnknown / providers.PriceResolver).
-- Used by the dispatcher's pre-dispatch budget guard to detect when
-- SumTaskCost's total can't be trusted as "true accumulated spend": a task
-- could sit well under a nonzero budget purely because one or more of its
-- runs recorded cost_usd = 0 for an unpriced model rather than a genuinely
-- free run.
--
-- NOTE: this comment must stay ASCII-only (no em dashes/smart quotes) --
-- sqlc v1.31.1's sqlite tokenizer mis-locates the query's final token when
-- a non-ASCII byte appears in a preceding "--" comment, silently truncating
-- the generated query string (confirmed by bisection while adding this
-- query; every other .sql file in this directory is ASCII-only for the
-- same likely reason).
SELECT CAST(COUNT(*) AS INTEGER) AS unknown_count
FROM spend_runs WHERE task_id = ? AND cost_unknown != 0;

-- name: ListUnpricedRunModels :many
-- Models that ran with tokens but no resolvable price (cost_unknown set),
-- newest first. Only runs recorded after cost_model existed are listed.
SELECT cost_model AS model, CAST(COUNT(*) AS INTEGER) AS run_count, CAST(MAX(created_at) AS TEXT) AS last_seen
FROM spend_runs
WHERE cost_unknown != 0 AND cost_model != ''
GROUP BY cost_model
ORDER BY last_seen DESC;

-- name: SumRunCostByProviderConfigByDay :many
-- Per provider config and UTC day: recorded cost and count of unpriced runs, for runs created at or after range_start. Feeds per-pool monthly credit tracking (agent/creditbudget.go).
SELECT provider_config_id AS provider_config_id,
       CAST(substr(created_at,1,10) AS TEXT) AS day,
       CAST(COALESCE(SUM(cost_usd),0) AS REAL) AS cost_usd,
       CAST(SUM(CASE WHEN cost_unknown != 0 THEN 1 ELSE 0 END) AS INTEGER) AS unpriced_count
FROM spend_runs
WHERE provider_config_id IS NOT NULL AND created_at >= CAST(sqlc.arg(range_start) AS TEXT)
GROUP BY provider_config_id, day;

-- name: SetAgentRunFinalizing :exec
UPDATE agent_runs SET finalizing_since = CURRENT_TIMESTAMP
WHERE id = ? AND status IN ('pending','running');

-- name: ClearAgentRunFinalizing :exec
UPDATE agent_runs SET finalizing_since = NULL WHERE id = ?;

-- name: ListCostUnknownRunsForReprice :many
-- Runs flagged cost_unknown that recorded the model they were priced by, so
-- they can be priced once that model has a price. An empty task_id means all
-- tasks. The cache columns are NULL for runs recorded before migration 121.
-- Reads agent_runs (not spend_runs) because the cache columns are not in the
-- view. NOTE: keep this comment ASCII-only (see CountTaskCostUnknownRuns).
SELECT id, cost_model, input_tokens, output_tokens, cache_read_tokens, cache_write_tokens
FROM agent_runs
WHERE cost_unknown != 0 AND cost_model != ''
  AND (CAST(sqlc.arg(task_id) AS TEXT) = '' OR task_id = CAST(sqlc.arg(task_id) AS TEXT));

-- name: RepriceAgentRun :exec
-- Record a late price for a run that was flagged cost_unknown.
UPDATE agent_runs SET cost_usd = ?, cost_unknown = 0
WHERE id = ? AND cost_unknown != 0;

-- name: CountTaskCostUnknownRunsNoModel :one
-- Of a task's cost_unknown runs, those with no recorded model: they can never
-- be priced later. ASCII-only comment, see CountTaskCostUnknownRuns.
SELECT CAST(COUNT(*) AS INTEGER) AS unknown_count
FROM spend_runs WHERE task_id = ? AND cost_unknown != 0 AND cost_model = '';

-- name: ListTaskUnpricedRunModels :many
-- Distinct models of a task's cost_unknown runs that have a recorded model.
-- ASCII-only comment, see CountTaskCostUnknownRuns.
SELECT DISTINCT cost_model AS model
FROM spend_runs WHERE task_id = ? AND cost_unknown != 0 AND cost_model != ''
ORDER BY cost_model;
