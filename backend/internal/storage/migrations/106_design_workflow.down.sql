DROP VIEW tasks_full;
DROP INDEX idx_tasks_design_task_id;
ALTER TABLE tasks DROP COLUMN design_revision_id;
ALTER TABLE tasks DROP COLUMN design_task_id;
CREATE VIEW tasks_full AS
SELECT
    t.id,
    t.title,
    t.description,
    t.type,
    t.label,
    t.repo_id,
    t.workflow_id,
    t.current_agent_run_id,
    t.agent_notes,
    t.active_agent_run_id,
    t.created_at,
    t.updated_at,
    CAST(COALESCE(g.branch, '') AS TEXT) AS branch,
    CAST(COALESCE(g.worktree_path, '') AS TEXT) AS worktree_path,
    CAST(COALESCE(g.base_ref, '') AS TEXT) AS base_ref,
    t.attachments,
    CAST(COALESCE(g.git_state, '') AS TEXT) AS git_state,
    t.paused,
    t.transient_retry_count,
    t.next_retry_at,
    t.source,
    t.source_ref,
    t.archived,
    CAST(COALESCE(g.pr_url, '') AS TEXT) AS pr_url,
    t.parent_task_id,
    t.created_by_run_id,
    t.merge_status,
    t.max_cost_usd,
    t.priority,
    CAST(COALESCE(w.writeback_in_progress_sent, 0) AS INTEGER) AS writeback_in_progress_sent,
    CAST(COALESCE(w.writeback_pr_commented, 0) AS INTEGER) AS writeback_pr_commented,
    CAST(COALESCE(w.writeback_closed, 0) AS INTEGER) AS writeback_closed,
    t.source_state,
    t.source_state_at,
    CAST(COALESCE(g.pr_mergeable, '') AS TEXT) AS pr_mergeable,
    t.cost_warned,
    t.matched_rule_id,
    t.consecutive_failure_count,
    t.always_ask
FROM tasks t
LEFT JOIN task_git g ON g.task_id = t.id
LEFT JOIN task_writeback w ON w.task_id = t.id;

DROP INDEX idx_design_references_referenced;
DROP TABLE design_references;
DROP INDEX idx_design_approvals_task;
DROP TABLE design_approvals;
DROP TABLE design_proposed_tasks;
DROP TABLE design_artifacts;
DROP TABLE design_revisions;

ALTER TABLE workflow_labels DROP COLUMN design_gate;

ALTER TABLE workflows DROP COLUMN design_save_path;
ALTER TABLE workflows DROP COLUMN design_target_label;
ALTER TABLE workflows DROP COLUMN design_target_workflow_id;
ALTER TABLE workflows DROP COLUMN kind;
