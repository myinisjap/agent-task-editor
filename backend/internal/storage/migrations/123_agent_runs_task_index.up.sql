-- Migration 008 rebuilt agent_runs and never recreated 001's idx_agent_runs_task.
CREATE INDEX IF NOT EXISTS idx_agent_runs_task ON agent_runs(task_id);
