-- Design workflow foundations: workflow kind and design settings, the
-- design_gate label flag, design content tables, and task design origin.
ALTER TABLE workflows ADD COLUMN kind TEXT NOT NULL DEFAULT 'build' CHECK (kind IN ('build','design'));
ALTER TABLE workflows ADD COLUMN design_target_workflow_id TEXT REFERENCES workflows(id) ON DELETE SET NULL;
ALTER TABLE workflows ADD COLUMN design_target_label TEXT;
ALTER TABLE workflows ADD COLUMN design_save_path TEXT NOT NULL DEFAULT 'docs/designs/{slug}/';

ALTER TABLE workflow_labels ADD COLUMN design_gate INTEGER NOT NULL DEFAULT 0;

CREATE TABLE design_revisions (
    id           TEXT PRIMARY KEY,
    task_id      TEXT NOT NULL REFERENCES tasks(id) ON DELETE CASCADE,
    run_id       TEXT REFERENCES agent_runs(id) ON DELETE SET NULL,
    number       INTEGER NOT NULL,
    summary      TEXT NOT NULL DEFAULT '',
    base_sha     TEXT NOT NULL DEFAULT '',
    total_bytes  INTEGER NOT NULL DEFAULT 0,
    created_at   TEXT NOT NULL,
    UNIQUE (task_id, number)
);

CREATE TABLE design_artifacts (
    id           TEXT PRIMARY KEY,
    revision_id  TEXT NOT NULL REFERENCES design_revisions(id) ON DELETE CASCADE,
    path         TEXT NOT NULL,
    kind         TEXT NOT NULL,
    content      BLOB NOT NULL,
    size         INTEGER NOT NULL,
    sha256       TEXT NOT NULL,
    UNIQUE (revision_id, path)
);

CREATE TABLE design_proposed_tasks (
    id                TEXT PRIMARY KEY,
    revision_id       TEXT NOT NULL REFERENCES design_revisions(id) ON DELETE CASCADE,
    ordinal           INTEGER NOT NULL,
    title             TEXT NOT NULL,
    description       TEXT NOT NULL,
    type              TEXT NOT NULL DEFAULT 'feature',
    repo_id           TEXT,
    related_repo_ids  TEXT NOT NULL DEFAULT '[]',
    depends_on        TEXT NOT NULL DEFAULT '[]',
    file_scope        TEXT NOT NULL DEFAULT '[]',
    artifact_refs     TEXT NOT NULL DEFAULT '[]',
    phase             TEXT NOT NULL DEFAULT '',
    UNIQUE (revision_id, ordinal)
);

CREATE TABLE design_approvals (
    id                  TEXT PRIMARY KEY,
    task_id             TEXT NOT NULL REFERENCES tasks(id) ON DELETE CASCADE,
    revision_id         TEXT NOT NULL REFERENCES design_revisions(id),
    actor_id            TEXT NOT NULL,
    target_workflow_id  TEXT NOT NULL,
    target_label        TEXT NOT NULL,
    created_task_ids    TEXT NOT NULL,
    save_to_repo        INTEGER NOT NULL DEFAULT 0,
    save_path           TEXT NOT NULL DEFAULT '',
    save_status         TEXT NOT NULL DEFAULT 'none',
    save_pr_url         TEXT NOT NULL DEFAULT '',
    save_error          TEXT NOT NULL DEFAULT '',
    note                TEXT NOT NULL DEFAULT '',
    created_at          TEXT NOT NULL
);
CREATE INDEX idx_design_approvals_task ON design_approvals(task_id);

CREATE TABLE design_references (
    task_id             TEXT NOT NULL REFERENCES tasks(id) ON DELETE CASCADE,
    referenced_task_id  TEXT NOT NULL REFERENCES tasks(id) ON DELETE RESTRICT,
    revision_id         TEXT NOT NULL REFERENCES design_revisions(id),
    created_at          TEXT NOT NULL,
    PRIMARY KEY (task_id, referenced_task_id)
);
CREATE INDEX idx_design_references_referenced ON design_references(referenced_task_id);

ALTER TABLE tasks ADD COLUMN design_task_id TEXT REFERENCES tasks(id) ON DELETE SET NULL;
ALTER TABLE tasks ADD COLUMN design_revision_id TEXT;
CREATE INDEX idx_tasks_design_task_id ON tasks(design_task_id);

-- ADR 0037: a new tasks column means drop + recreate tasks_full.
DROP VIEW tasks_full;
CREATE VIEW tasks_full AS
SELECT
    t.id,
    t.title,
    t.description,
    t.type,
    t.label,
    t.repo_id,
    t.workflow_id,
    t.current_agent_run_id,
    t.agent_notes,
    t.active_agent_run_id,
    t.created_at,
    t.updated_at,
    CAST(COALESCE(g.branch, '') AS TEXT) AS branch,
    CAST(COALESCE(g.worktree_path, '') AS TEXT) AS worktree_path,
    CAST(COALESCE(g.base_ref, '') AS TEXT) AS base_ref,
    t.attachments,
    CAST(COALESCE(g.git_state, '') AS TEXT) AS git_state,
    t.paused,
    t.transient_retry_count,
    t.next_retry_at,
    t.source,
    t.source_ref,
    t.archived,
    CAST(COALESCE(g.pr_url, '') AS TEXT) AS pr_url,
    t.parent_task_id,
    t.created_by_run_id,
    t.merge_status,
    t.max_cost_usd,
    t.priority,
    CAST(COALESCE(w.writeback_in_progress_sent, 0) AS INTEGER) AS writeback_in_progress_sent,
    CAST(COALESCE(w.writeback_pr_commented, 0) AS INTEGER) AS writeback_pr_commented,
    CAST(COALESCE(w.writeback_closed, 0) AS INTEGER) AS writeback_closed,
    t.source_state,
    t.source_state_at,
    CAST(COALESCE(g.pr_mergeable, '') AS TEXT) AS pr_mergeable,
    t.cost_warned,
    t.matched_rule_id,
    t.consecutive_failure_count,
    t.always_ask,
    t.design_task_id,
    t.design_revision_id
FROM tasks t
LEFT JOIN task_git g ON g.task_id = t.id
LEFT JOIN task_writeback w ON w.task_id = t.id;
