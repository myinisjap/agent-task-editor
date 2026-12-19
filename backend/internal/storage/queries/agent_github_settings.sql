-- Singleton settings row controlling whether agents get the server's GitHub
-- token (111_agent_github_settings). Read fresh on every agent spawn.

-- name: GetAgentGitHubSettings :one
SELECT id, enabled, updated_at FROM agent_github_settings WHERE id = 1;

-- name: UpsertAgentGitHubSettings :one
INSERT INTO agent_github_settings (id, enabled, updated_at)
VALUES (1, ?, CURRENT_TIMESTAMP)
ON CONFLICT (id) DO UPDATE SET
    enabled = excluded.enabled,
    updated_at = CURRENT_TIMESTAMP
RETURNING id, enabled, updated_at;
