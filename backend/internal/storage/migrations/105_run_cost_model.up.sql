-- Model id the run's tokens were priced against via the pricing table, kept
-- so runs flagged cost_unknown can be traced to the unpriced model.
ALTER TABLE agent_runs ADD COLUMN cost_model TEXT NOT NULL DEFAULT '';
