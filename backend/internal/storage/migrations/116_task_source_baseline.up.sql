CREATE TABLE task_source_baseline (
    task_id     TEXT PRIMARY KEY REFERENCES tasks(id) ON DELETE CASCADE,
    title       TEXT NOT NULL,
    description TEXT NOT NULL,
    type        TEXT NOT NULL,
    updated_at  DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
);
ALTER TABLE task_source_pending ADD COLUMN source_title TEXT NOT NULL DEFAULT '';
ALTER TABLE task_source_pending ADD COLUMN source_description TEXT NOT NULL DEFAULT '';
ALTER TABLE task_source_pending ADD COLUMN source_type TEXT NOT NULL DEFAULT '';
UPDATE task_source_pending SET source_title = title, source_description = description, source_type = type;
