-- One row per "Ask AI" verify-command suggestion run, with its cost. Kept apart
-- from agent_runs like repo_map_runs (these runs belong to no task).
CREATE TABLE verify_suggest_runs (
    id                 TEXT PRIMARY KEY,
    repo_id            TEXT NOT NULL REFERENCES repos(id) ON DELETE CASCADE,
    actor              TEXT NOT NULL DEFAULT '',
    status             TEXT NOT NULL CHECK (status IN ('running','succeeded','failed')),
    provider_config_id TEXT,
    suggestion_count   INTEGER NOT NULL DEFAULT 0,
    error              TEXT NOT NULL DEFAULT '',
    cost_usd           REAL NOT NULL DEFAULT 0,
    input_tokens       INTEGER NOT NULL DEFAULT 0,
    output_tokens      INTEGER NOT NULL DEFAULT 0,
    started_at         DATETIME NOT NULL,
    finished_at        DATETIME
);
CREATE INDEX idx_verify_suggest_runs_repo ON verify_suggest_runs(repo_id, started_at);
