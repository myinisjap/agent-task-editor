-- name: GetTaskSourceBaseline :one
SELECT task_id, title, description, type, updated_at
FROM task_source_baseline WHERE task_id = ?;

-- name: UpsertTaskSourceBaseline :exec
INSERT INTO task_source_baseline (task_id, title, description, type)
VALUES (?, ?, ?, ?)
ON CONFLICT (task_id) DO UPDATE
SET title = excluded.title, description = excluded.description, type = excluded.type, updated_at = CURRENT_TIMESTAMP;
