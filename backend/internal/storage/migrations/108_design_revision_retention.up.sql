-- Newest N revisions per design task are kept in full by the log-retention
-- pruner; older ones keep only markdown artifacts. 0 disables design pruning.
ALTER TABLE log_retention_settings ADD COLUMN design_revisions_keep INTEGER NOT NULL DEFAULT 10;
