-- name: CreateDesignRevision :one
INSERT INTO design_revisions (id, task_id, run_id, number, summary, base_sha, total_bytes, created_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?)
RETURNING *;

-- name: GetDesignRevision :one
SELECT * FROM design_revisions WHERE id = ?;

-- name: GetDesignRevisionByNumber :one
SELECT * FROM design_revisions WHERE task_id = ? AND number = ?;

-- name: GetLatestDesignRevision :one
SELECT * FROM design_revisions WHERE task_id = ? ORDER BY number DESC LIMIT 1;

-- name: ListDesignRevisions :many
SELECT * FROM design_revisions WHERE task_id = ? ORDER BY number ASC;

-- name: ListLatestDesignRevisionNumbers :many
SELECT task_id, CAST(MAX(number) AS INTEGER) AS number FROM design_revisions GROUP BY task_id;

-- name: NextDesignRevisionNumber :one
SELECT CAST(COALESCE(MAX(number), 0) + 1 AS INTEGER) FROM design_revisions WHERE task_id = ?;

-- name: CreateDesignArtifact :exec
INSERT INTO design_artifacts (id, revision_id, path, kind, content, size, sha256)
VALUES (?, ?, ?, ?, ?, ?, ?);

-- name: ListDesignArtifacts :many
-- Metadata only; content is fetched per artifact with GetDesignArtifact.
SELECT id, revision_id, path, kind, size, sha256
FROM design_artifacts WHERE revision_id = ? ORDER BY path ASC;

-- name: GetDesignArtifact :one
SELECT * FROM design_artifacts WHERE revision_id = ? AND path = ?;

-- name: CreateDesignProposedTask :exec
INSERT INTO design_proposed_tasks
    (id, revision_id, ordinal, title, description, type, repo_id, related_repo_ids, depends_on, file_scope, artifact_refs, phase)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?);

-- name: ListDesignProposedTasks :many
SELECT * FROM design_proposed_tasks WHERE revision_id = ? ORDER BY ordinal ASC;

-- name: CreateDesignApproval :one
INSERT INTO design_approvals
    (id, task_id, revision_id, actor_id, target_workflow_id, target_label, created_task_ids,
     save_to_repo, save_path, save_status, save_pr_url, save_error, note, created_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
RETURNING *;

-- name: GetDesignApprovalForTask :one
SELECT * FROM design_approvals WHERE task_id = ? ORDER BY created_at DESC, id DESC LIMIT 1;

-- name: ListDesignApprovals :many
SELECT * FROM design_approvals WHERE task_id = ? ORDER BY created_at ASC, id ASC;

-- name: CreateDesignReference :exec
INSERT INTO design_references (task_id, referenced_task_id, revision_id, created_at)
VALUES (?, ?, ?, ?);

-- name: ListDesignReferences :many
SELECT * FROM design_references WHERE task_id = ? ORDER BY created_at ASC;

-- name: ListDesignReferencedBy :many
SELECT * FROM design_references WHERE referenced_task_id = ? ORDER BY created_at ASC;

-- name: SetTaskDesignOrigin :exec
UPDATE tasks SET design_task_id = ?, design_revision_id = ?, updated_at = CURRENT_TIMESTAMP WHERE id = ?;

-- name: ListTasksByDesignTask :many
SELECT * FROM tasks_full WHERE design_task_id = ? ORDER BY created_at ASC;

-- name: ListPrunableDesignRevisions :many
-- Revisions outside the newest `keep` for their task that still have
-- non-markdown artifacts and aren't approved/referenced/task-origin.
SELECT r.id FROM design_revisions r
WHERE r.id > sqlc.arg(cursor)
  AND (SELECT COUNT(*) FROM design_revisions r2
       WHERE r2.task_id = r.task_id AND r2.number > r.number) >= CAST(sqlc.arg(keep) AS INTEGER)
  AND NOT EXISTS (SELECT 1 FROM design_approvals a WHERE a.revision_id = r.id)
  AND NOT EXISTS (SELECT 1 FROM design_references d WHERE d.revision_id = r.id)
  AND NOT EXISTS (SELECT 1 FROM tasks t WHERE t.design_revision_id = r.id)
  AND EXISTS (SELECT 1 FROM design_artifacts x WHERE x.revision_id = r.id AND x.kind <> 'markdown')
ORDER BY r.id LIMIT sqlc.arg(lim);

-- name: DeleteNonMarkdownDesignArtifacts :execrows
DELETE FROM design_artifacts WHERE revision_id = ? AND kind <> 'markdown';

-- name: RecomputeDesignRevisionBytes :exec
UPDATE design_revisions SET total_bytes =
  (SELECT COALESCE(SUM(size),0) FROM design_artifacts WHERE revision_id = design_revisions.id)
WHERE design_revisions.id = ?;
