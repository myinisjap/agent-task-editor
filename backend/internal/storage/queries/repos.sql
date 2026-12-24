-- name: ListRepos :many
SELECT * FROM repos ORDER BY created_at DESC;

-- name: ListReposPage :many
-- Cursor-paginated repo listing, newest first. Positional params (?1 after
-- cursor = created_at then id of last row, ?2 limit) sidestep the sqlc
-- SQLite byte-offset bug; keep this comment ASCII-only. Ordering is
-- (created_at, id) descending so the cursor is a stable total order,
-- matching SearchTasksPage/ListAgentLogsPage. ListIssueSyncRepos (the
-- internal issue-sync-enabled lookup) is deliberately left unpaginated.
SELECT r.* FROM repos r
WHERE (
    ?1 = ''
    OR r.created_at < (SELECT created_at FROM repos WHERE id = ?1)
    OR (r.created_at = (SELECT created_at FROM repos WHERE id = ?1) AND r.id < ?1)
  )
ORDER BY r.created_at DESC, r.id DESC
LIMIT ?2;

-- name: GetRepo :one
SELECT * FROM repos WHERE id = ?;

-- name: ListIssueSyncRepos :many
SELECT * FROM repos WHERE issue_sync_enabled != 0 AND clone_status = 'ready' ORDER BY created_at DESC;

-- name: CreateRepo :one
INSERT INTO repos (id, name, path, remote_url, workflow_id, issue_sync_enabled, issue_sync_label, issue_writeback_enabled, pr_review_auto_transition_enabled, issue_sync_update_policy, issue_sync_gone_action, issue_sync_gone_label, issue_comment_sync_enabled, max_concurrent_runs, issue_writeback_label, runtime_languages, verify_command, verify_timeout_seconds, preview_command, preview_routes, preview_paths_glob, auto_merge_mode, auto_merge_method, auto_merge_without_approval)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
RETURNING *;

-- name: UpdateRepo :one
UPDATE repos
SET name = ?, path = ?, remote_url = ?, workflow_id = ?, issue_sync_enabled = ?, issue_sync_label = ?, issue_writeback_enabled = ?, pr_review_auto_transition_enabled = ?, issue_sync_update_policy = ?, issue_sync_gone_action = ?, issue_sync_gone_label = ?, issue_comment_sync_enabled = ?, max_concurrent_runs = ?, issue_writeback_label = ?, runtime_languages = ?, verify_command = ?, verify_timeout_seconds = ?, preview_command = ?, preview_routes = ?, preview_paths_glob = ?, auto_merge_mode = ?, auto_merge_method = ?, auto_merge_without_approval = ?, revision = revision + 1
WHERE id = ?
RETURNING *;

-- name: SetRepoCloneStatus :exec
UPDATE repos
SET clone_status = ?, clone_error = ?
WHERE id = ?;

-- name: ClaimRepoCloneRetry :execrows
-- Atomically move a failed repo back to 'cloning' (optionally with a corrected
-- remote_url). Zero rows affected means another retry already claimed it, or
-- the repo is not in the 'error' state.
UPDATE repos
SET clone_status = 'cloning', clone_error = '', remote_url = ?2, revision = revision + 1
WHERE id = ?1 AND clone_status = 'error';

-- name: FailInterruptedClones :many
-- Startup recovery: a clone cannot survive a server restart, so any repo still
-- 'cloning' is marked failed. Returns id and path so the caller can remove the
-- clone's scratch directory.
UPDATE repos
SET clone_status = 'error', clone_error = 'clone was interrupted by a server restart; use Retry clone'
WHERE clone_status = 'cloning'
RETURNING id, path;

-- name: LockRepoRow :execrows
-- Takes SQLite's write lock as the first statement of a revision-checked write.
UPDATE repos SET revision = revision WHERE id = ?1;

-- name: DeleteRepo :exec
DELETE FROM repos WHERE id = ?;

-- name: CountTasksByRepo :one
SELECT COUNT(*) FROM tasks WHERE repo_id = ?;

-- name: SetRepoReviewReplySettings :one
UPDATE repos SET review_reply_enabled = ?, review_reply_resolve_enabled = ?, revision = revision + 1 WHERE id = ? RETURNING *;

-- name: SetRepoDesignKitPaths :one
UPDATE repos SET design_kit_paths = ?, revision = revision + 1 WHERE id = ? RETURNING *;
