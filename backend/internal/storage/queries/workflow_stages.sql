-- Stage (workflow label) rename/removal support. See ADR 0042.
-- Keep this file ASCII-only.

-- name: RenameTaskLabelInWorkflow :exec
UPDATE tasks SET label = ?1, updated_at = CURRENT_TIMESTAMP
WHERE workflow_id = ?2 AND label = ?3;

-- name: CountLiveTasksOnLabel :one
SELECT COUNT(*) FROM tasks WHERE workflow_id = ?1 AND label = ?2 AND archived = 0;

-- name: CountArchivedTasksOnLabel :one
SELECT COUNT(*) FROM tasks WHERE workflow_id = ?1 AND label = ?2 AND archived != 0;

-- name: SampleTaskTitlesOnLabel :many
SELECT title FROM tasks WHERE workflow_id = ?1 AND label = ?2
ORDER BY archived ASC, created_at ASC LIMIT 5;

-- name: GetLiveRunTaskTitleOnLabel :one
-- A task whose dispatch lock points at a pending or running run.
SELECT t.title FROM tasks t
JOIN agent_runs ar ON ar.id = t.active_agent_run_id
WHERE t.workflow_id = ?1 AND t.label = ?2 AND ar.status IN ('pending', 'running')
LIMIT 1;

-- name: RenameAskRuleLabel :exec
UPDATE autonomy_ask_rules SET label = ?1 WHERE workflow_id = ?2 AND label = ?3;

-- name: CountAskRulesOnLabel :one
SELECT COUNT(*) FROM autonomy_ask_rules WHERE workflow_id = ?1 AND label = ?2;

-- name: RenameRuleProposalLabel :exec
UPDATE autonomy_rule_proposals SET label = ?1 WHERE workflow_id = ?2 AND label = ?3;

-- name: CountRuleProposalsOnLabel :one
SELECT COUNT(*) FROM autonomy_rule_proposals WHERE workflow_id = ?1 AND label = ?2;

-- name: ListWorkflowsTargetingLabel :many
SELECT id, name FROM workflows
WHERE design_target_workflow_id = ?1 AND design_target_label = ?2;

-- name: RenameDesignTargetLabel :exec
UPDATE workflows SET design_target_label = ?1, revision = revision + 1, updated_at = CURRENT_TIMESTAMP
WHERE design_target_workflow_id = ?2 AND design_target_label = ?3;

-- name: LabelNameUsedByOtherWorkflow :one
SELECT COUNT(*) FROM workflow_labels WHERE workflow_id != ?1 AND name = ?2;

-- name: ListReposWithStageSetting :many
SELECT id, name, workflow_id, pr_review_workflow_id, issue_sync_gone_label, pr_review_target_label
FROM repos WHERE issue_sync_gone_label = ?1 OR pr_review_target_label = ?1;

-- name: SetRepoGoneLabel :exec
UPDATE repos SET issue_sync_gone_label = ?1, revision = revision + 1 WHERE id = ?2;

-- name: SetRepoPRReviewTargetLabel :exec
UPDATE repos SET pr_review_target_label = ?1, revision = revision + 1 WHERE id = ?2;

-- name: ListSchedulesWithTargetLabel :many
SELECT s.id, s.target_label, tp.name AS template_name, r.name AS repo_name,
       tp.workflow_id AS template_workflow_id, r.workflow_id AS repo_workflow_id
FROM task_schedules s
JOIN task_templates tp ON tp.id = s.template_id
JOIN repos r ON r.id = s.repo_id
WHERE s.target_label = ?1;

-- name: SetScheduleTargetLabel :exec
UPDATE task_schedules SET target_label = ?1 WHERE id = ?2;

-- name: ListIntakeRulesWithTargetLabel :many
SELECT ir.id, ir.name, ir.apply_workflow_id,
       tp.workflow_id AS template_workflow_id, r.workflow_id AS repo_workflow_id
FROM intake_rules ir
LEFT JOIN task_templates tp ON tp.id = ir.apply_template_id
LEFT JOIN repos r ON r.id = ir.match_repo_id
WHERE ir.apply_target_label = ?1;

-- name: SetIntakeRuleTargetLabel :exec
UPDATE intake_rules SET apply_target_label = ?1 WHERE id = ?2;

-- name: ListIntakeEndpointsWithTargetLabel :many
SELECT e.id, e.name, e.workflow_id, r.workflow_id AS repo_workflow_id
FROM intake_endpoints e
LEFT JOIN repos r ON r.id = e.repo_id
WHERE e.target_label = ?1;

-- name: SetIntakeEndpointTargetLabel :exec
UPDATE intake_endpoints SET target_label = ?1 WHERE id = ?2;

-- name: SetAgentConfigLabels :exec
UPDATE agent_configs SET labels = ?1, revision = revision + 1, updated_at = CURRENT_TIMESTAMP WHERE id = ?2;
