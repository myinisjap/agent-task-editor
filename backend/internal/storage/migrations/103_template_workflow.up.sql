ALTER TABLE task_templates ADD COLUMN workflow_id TEXT REFERENCES workflows(id) ON DELETE SET NULL;
