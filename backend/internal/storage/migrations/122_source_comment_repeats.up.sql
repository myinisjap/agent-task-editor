ALTER TABLE task_source_comments ADD COLUMN repeat_count INTEGER NOT NULL DEFAULT 1;
ALTER TABLE task_source_comments ADD COLUMN last_seen_at TEXT;
