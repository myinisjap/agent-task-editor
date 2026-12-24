-- Per-bucket cache token counts of a run (claude only; they are already
-- included in input_tokens). NULL means no split is known (legacy rows and
-- providers that do not report one). Used to reprice a run that was flagged
-- cost_unknown once its model gets a price. spend_runs keeps its explicit
-- column list, so it needs no change.
ALTER TABLE agent_runs ADD COLUMN cache_read_tokens INTEGER;
ALTER TABLE agent_runs ADD COLUMN cache_write_tokens INTEGER;
