-- Revision counters: every config write bumps it so stale saves can be refused (If-Match).
ALTER TABLE agent_configs ADD COLUMN revision INTEGER NOT NULL DEFAULT 1;
ALTER TABLE workflows ADD COLUMN revision INTEGER NOT NULL DEFAULT 1;
ALTER TABLE repos ADD COLUMN revision INTEGER NOT NULL DEFAULT 1;
