ALTER TABLE agent_runs DROP COLUMN logs_archive_path;
ALTER TABLE agent_runs DROP COLUMN logs_archived_at;
ALTER TABLE log_retention_settings DROP COLUMN archive_retention_days;
ALTER TABLE log_retention_settings DROP COLUMN archive_enabled;
