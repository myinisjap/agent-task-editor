-- One definition of spend. provider records the provider type a run really
-- used (set at dispatch together with provider_config_id), so provider totals
-- no longer depend on the agent's current primary and survive provider config
-- deletion. Backfill only from the exact provider config a run recorded;
-- runs with a NULL or dangling provider_config_id stay NULL ("unattributed"),
-- because the agent's primary may have changed since they ran.
ALTER TABLE agent_runs ADD COLUMN provider TEXT;

UPDATE agent_runs
SET provider = (SELECT pc.provider FROM provider_configs pc WHERE pc.id = agent_runs.provider_config_id)
WHERE provider_config_id IS NOT NULL;

-- spend_runs is the single shared filter for every cost total, spend cap,
-- credit and report: every run that used tokens (or has a cost, or is flagged
-- unpriced), whatever its ending status. A later migration that rebuilds
-- agent_runs must drop and recreate this view first (as tasks_full is
-- handled in 082 and 106).
CREATE VIEW spend_runs AS
SELECT id, task_id, agent_config_id, provider_config_id, provider, status,
       input_tokens, output_tokens, cost_usd, cost_unknown, cost_model,
       turns_used, created_at, started_at, completed_at
FROM agent_runs
WHERE input_tokens > 0 OR output_tokens > 0 OR cost_usd > 0 OR cost_unknown != 0;
