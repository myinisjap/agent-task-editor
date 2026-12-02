-- Optional archiving of agent logs to gzipped JSONL files before the
-- retention pruner deletes the rows. archive_retention_days counts from
-- agent_runs.logs_archived_at; 0 keeps archive files forever.
ALTER TABLE log_retention_settings ADD COLUMN archive_enabled INTEGER NOT NULL DEFAULT 0;
ALTER TABLE log_retention_settings ADD COLUMN archive_retention_days INTEGER NOT NULL DEFAULT 0;
ALTER TABLE agent_runs ADD COLUMN logs_archived_at DATETIME;
ALTER TABLE agent_runs ADD COLUMN logs_archive_path TEXT;
