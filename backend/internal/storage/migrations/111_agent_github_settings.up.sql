-- Singleton settings row: whether agents (chat sessions and headless runs)
-- are handed the server's GitHub token as GH_TOKEN/GITHUB_TOKEN so `gh` and
-- `git push` over https work. Read fresh on every spawn, so a change takes
-- effect without a restart. Default on.
CREATE TABLE agent_github_settings (
    id         INTEGER PRIMARY KEY CHECK (id = 1),
    enabled    INTEGER NOT NULL DEFAULT 1,
    updated_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
);

INSERT INTO agent_github_settings (id, enabled) VALUES (1, 1);
