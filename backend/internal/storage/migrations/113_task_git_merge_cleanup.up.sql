-- Durable intent for ghsync's post-merge worktree/branch cleanup. Cleanup is
-- deferred while the task's run is live, its worktree is dirty, or the local
-- branch has commits beyond the merged PR head; the flag lets later sweeps
-- retry. merged_head_sha is the PR head at merge time.
ALTER TABLE task_git ADD COLUMN merge_cleanup_pending INTEGER NOT NULL DEFAULT 0;
ALTER TABLE task_git ADD COLUMN merged_head_sha TEXT NOT NULL DEFAULT '';

-- Flag merged tasks that still hold a worktree so the retry sweep reclaims it.
UPDATE task_git SET merge_cleanup_pending = 1
WHERE git_state = 'pr_merged' AND worktree_path != '';
