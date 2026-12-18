-- name: ListProviderConfigs :many
SELECT * FROM provider_configs ORDER BY created_at DESC;

-- name: ListProviderConfigsPage :many
-- Cursor-paginated provider-config listing, newest first. Positional params
-- (?1 after cursor = created_at then id of last row, ?2 limit) sidestep the
-- sqlc SQLite byte-offset bug; keep this comment ASCII-only. Ordering is
-- (created_at, id) descending so the cursor is a stable total order,
-- matching SearchTasksPage/ListAgentLogsPage.
SELECT p.* FROM provider_configs p
WHERE (
    ?1 = ''
    OR p.created_at < (SELECT created_at FROM provider_configs WHERE id = ?1)
    OR (p.created_at = (SELECT created_at FROM provider_configs WHERE id = ?1) AND p.id < ?1)
  )
ORDER BY p.created_at DESC, p.id DESC
LIMIT ?2;

-- name: GetProviderConfig :one
SELECT * FROM provider_configs WHERE id = ?;

-- name: CreateProviderConfig :one
INSERT INTO provider_configs (id, name, provider, model, env, monthly_credit_limit_usd, credit_reset_day)
VALUES (?, ?, ?, ?, ?, ?, ?)
RETURNING *;

-- name: UpdateProviderConfig :one
UPDATE provider_configs
SET name = ?, provider = ?, model = ?, env = ?, monthly_credit_limit_usd = ?, credit_reset_day = ?, updated_at = CURRENT_TIMESTAMP
WHERE id = ?
RETURNING *;

-- name: DeleteProviderConfig :exec
DELETE FROM provider_configs WHERE id = ?;

-- name: CountAgentConfigsByProviderConfig :one
-- Agent configs using the provider config as primary, as a fallback, or in an
-- escalation ladder rung (as its provider or one of its fallbacks).
SELECT COUNT(*) FROM agent_configs
WHERE provider_config_id = ?1
   OR EXISTS (SELECT 1 FROM json_each(agent_configs.fallback_provider_config_ids) WHERE json_each.value = ?1)
   OR EXISTS (SELECT 1 FROM json_each(agent_configs.escalation_ladder) r WHERE json_extract(r.value, '$.provider_config_id') = ?1
      OR EXISTS (SELECT 1 FROM json_each(json_extract(r.value, '$.fallback_provider_config_ids')) f WHERE f.value = ?1));

-- name: CountChatSessionsByProviderConfig :one
SELECT COUNT(*) FROM chat_sessions WHERE provider_config_id = ?;

-- name: ListInUseProviders :many
-- Distinct provider strings actually referenced by an *enabled* agent config
-- or by any chat session (chat sessions have no enabled/disabled concept, so
-- any session in the table counts as "in use"). Used by the /health/providers
-- check so unused/disabled provider configs don't produce noisy false-positive
-- readiness warnings (e.g. a missing API key for a provider nothing runs).
SELECT DISTINCT pc.provider FROM provider_configs pc
WHERE pc.id IN (SELECT provider_config_id FROM agent_configs WHERE enabled = 1)
   OR pc.id IN (SELECT j.value FROM agent_configs a, json_each(a.fallback_provider_config_ids) j WHERE a.enabled = 1)
   OR pc.id IN (SELECT json_extract(r.value, '$.provider_config_id') FROM agent_configs a, json_each(a.escalation_ladder) r WHERE a.enabled = 1)
   OR pc.id IN (SELECT f.value FROM agent_configs a, json_each(a.escalation_ladder) r, json_each(json_extract(r.value, '$.fallback_provider_config_ids')) f WHERE a.enabled = 1)
   OR pc.id IN (SELECT provider_config_id FROM chat_sessions);
