-- name: ListTaskTemplates :many
SELECT id, name, title, description, type, created_at, updated_at, recipe_id, workflow_id FROM task_templates ORDER BY name;

-- name: GetTaskTemplate :one
SELECT id, name, title, description, type, created_at, updated_at, recipe_id, workflow_id FROM task_templates WHERE id = ?;

-- name: CreateTaskTemplate :one
INSERT INTO task_templates (id, name, title, description, type, workflow_id)
VALUES (?, ?, ?, ?, ?, ?)
RETURNING id, name, title, description, type, created_at, updated_at, recipe_id, workflow_id;

-- name: UpdateTaskTemplate :one
UPDATE task_templates
SET name = ?, title = ?, description = ?, type = ?, workflow_id = ?, updated_at = CURRENT_TIMESTAMP
WHERE id = ?
RETURNING id, name, title, description, type, created_at, updated_at, recipe_id, workflow_id;

-- name: DeleteTaskTemplate :exec
DELETE FROM task_templates WHERE id = ?;
