-- name: InsertVerifySuggestRun :one
INSERT INTO verify_suggest_runs (id, repo_id, actor, status, provider_config_id, started_at)
VALUES (?1, ?2, ?3, 'running', ?4, ?5)
RETURNING *;

-- name: FinishVerifySuggestRun :one
UPDATE verify_suggest_runs
SET status = ?1, suggestion_count = ?2, error = ?3, cost_usd = ?4,
    input_tokens = ?5, output_tokens = ?6, finished_at = ?7
WHERE id = ?8
RETURNING *;
