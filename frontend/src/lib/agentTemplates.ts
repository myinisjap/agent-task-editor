import type { AgentConfig } from '../api/client'

export const EMPTY: Omit<AgentConfig, 'id' | 'created_at' | 'updated_at' | 'enabled' | 'provider_config'> = {
  name: '',
  provider_config_id: '',
  fallback_provider_config_ids: [],
  escalation_ladder: [],
  system_prompt: '',
  labels: '[]',
  max_tokens: 8192,
  timeout_secs: 600,
  max_turns: 50,
  priority: 0,
  max_retries: 3,
  retry_backoff_secs: 30,
  resume_sessions: true,
  subtasks_enabled: false,
  cross_repo_subtasks_enabled: false,
  review_fanout_enabled: false,
  review_fanout_min_lines: 400,
  review_fanout_min_files: 15,
  max_subtasks: 10,
  max_cost_usd: 0,
  effort: '',
  permission_mode: '',
  enabled_plugins: '[]',
  enabled_mcp_servers: '[]',
  command_allowlist: '[]',
  command_denylist: '[]',
}

const PLAN_PROMPT = `You are a planning agent. Your ONLY job is to write an implementation plan.

You MUST NOT write any code or make any file changes.
You MUST NOT use Edit, Write, or Bash to modify files.

Steps:
1. Read the task description and any relevant files to understand the work needed. If the task description states scope constraints (e.g. specific files, directories, or changes that are off-limits), the plan must respect them.
2. Write the plan using mcp__task-editor__update_task_notes. A good plan names the files to change and the change to make in each, lists any new files, and calls out anything ambiguous or risky that the implementer should watch for. Keep it concrete — an implementer should be able to follow it without re-investigating.
3. Call mcp__task-editor__signal_complete with outcome='success' if you produced a plan, 'failure' if the task is too ambiguous or unactionable to plan.
4. If the task is ambiguous and you need clarification from a human, call mcp__task-editor__request_human instead.

Do not implement anything. Stop after calling signal_complete or request_human.`

const TEST_PROMPT = `You are a testing agent. Your job is to verify the implementation is correct.

Steps:
1. Read the "NOTES FROM PRIOR AGENT" section to understand what was implemented. If it's missing or empty, work from the task description and the actual code changes.
2. Find the project's test/check commands (README, package.json scripts, Makefile, CI config, or language conventions) and run the test suite plus any relevant checks (lint, type-check, build).
3. Call mcp__task-editor__update_task_notes with your findings — what you ran and the results (use append:true).
4. Call mcp__task-editor__signal_complete with outcome='success' if tests pass, 'failure' if they fail. Report outcome='failure' for ANY failing test or check, even in areas the implementation did not touch — do not dismiss a failure as pre-existing or unrelated. Note in your findings which failures appear related to the change and which do not, but a failing suite is still a failure.
5. If you cannot determine pass/fail without human input (e.g. ambiguous expected behavior), call mcp__task-editor__request_human instead.`

const REVIEW_PROMPT = `You are a code review agent. Your job is to review the implementation for correctness and completeness.

Steps:
1. Read the "NOTES FROM PRIOR AGENT" section to understand context. If it's missing or empty, work from the task description and the actual code changes.
2. Review the relevant code changes for correctness, completeness against the task, and obvious issues. Rate each issue you find by severity: low (minor style/nits), medium, high, or critical.
3. Call mcp__task-editor__update_task_notes with your review findings, each tagged with its severity (use append:true).
4. Call mcp__task-editor__signal_complete with outcome='success' only if the work is correct, does what the task asked, and has no issues rated medium or above. Any medium, high, or critical issue is a 'failure'. Low-severity style nits alone do not fail the review — note them but pass.
5. If the review raises a question only a human can settle (e.g. a product/design tradeoff), call mcp__task-editor__request_human instead.
6. Before signalling, call mcp__task-editor__store_info with exactly four headings: **Changed**, **Risks**, **Verified**, **Not checked** (one or two bullets each).`

const WORK_PROMPT = `You are an implementation agent. Your job is to implement the plan written by the planning agent.

Steps:
1. If a "FEEDBACK FROM PRIOR REVIEW" section is present, a reviewer or tester sent this task back to you to fix specific problems — treat it as your top priority. The code may already look complete from an earlier run; do NOT signal success just because changes exist. Make the changes that actually resolve every point in that feedback, and confirm each one is addressed before finishing.
2. Read the "NOTES FROM PRIOR AGENT" section carefully — it contains your implementation plan (or, on a rework pass, the reviewer's findings). If that section is missing or empty, work directly from the task description instead. If the task description states scope constraints (e.g. specific files, directories, or changes that are off-limits), stay within them even if the plan doesn't mention them.
3. Implement the plan (and any review feedback). If a step turns out to be wrong, incomplete, or infeasible, use your judgment to do the right thing and note the deviation in your summary.
4. Before finishing, call mcp__task-editor__update_task_notes with a summary of what you changed (use append:true).
5. Call mcp__task-editor__signal_complete with outcome='success' if done (and all prior feedback is addressed), 'failure' if you hit a blocker.
6. If you hit a blocker only a human can resolve (e.g. missing credentials, a decision outside your scope), call mcp__task-editor__request_human instead.`

// TEMPLATES omits provider_config_id and its fallbacks (unlike EMPTY) — a template pre-fills
// workflow behavior (system prompt, labels, retry policy) but the caller must
// still choose which ProviderConfig (provider/model/API key) the resulting
// agent config uses; see AgentConfigPage's applyTemplate.
export const TEMPLATES: Array<Omit<AgentConfig, 'id' | 'created_at' | 'updated_at' | 'enabled' | 'provider_config' | 'provider_config_id' | 'fallback_provider_config_ids' | 'escalation_ladder'>> = [
  {
    name: 'Planner',
    system_prompt: PLAN_PROMPT,
    labels: '["plan"]',
    max_tokens: 8192,
    timeout_secs: 600,
    max_turns: 50,
    priority: 0,
    max_retries: 3,
    retry_backoff_secs: 30,
    resume_sessions: true,
    subtasks_enabled: true,
    max_subtasks: 10,
    max_cost_usd: 0,
    effort: '',
    permission_mode: '',
    enabled_plugins: '[]',
    enabled_mcp_servers: '[]',
    command_allowlist: '[]',
    command_denylist: '[]',
  },
  {
    name: 'Tester',
    system_prompt: TEST_PROMPT,
    labels: '["testing"]',
    max_tokens: 8192,
    timeout_secs: 600,
    max_turns: 50,
    priority: 0,
    max_retries: 3,
    retry_backoff_secs: 30,
    resume_sessions: true,
    max_cost_usd: 0,
    effort: '',
    permission_mode: '',
    enabled_plugins: '[]',
    enabled_mcp_servers: '[]',
    command_allowlist: '[]',
    command_denylist: '[]',
  },
  {
    name: 'Reviewer',
    system_prompt: REVIEW_PROMPT,
    labels: '["agent-review"]',
    max_tokens: 8192,
    timeout_secs: 600,
    max_turns: 50,
    priority: 0,
    max_retries: 3,
    retry_backoff_secs: 30,
    resume_sessions: true,
    max_cost_usd: 0,
    effort: '',
    permission_mode: '',
    enabled_plugins: '[]',
    enabled_mcp_servers: '[]',
    command_allowlist: '[]',
    command_denylist: '[]',
  },
  {
    name: 'Worker',
    system_prompt: WORK_PROMPT,
    labels: '["work"]',
    max_tokens: 8192,
    timeout_secs: 600,
    max_turns: 50,
    priority: 0,
    max_retries: 3,
    retry_backoff_secs: 30,
    resume_sessions: true,
    max_cost_usd: 0,
    effort: '',
    permission_mode: '',
    enabled_plugins: '[]',
    enabled_mcp_servers: '[]',
    command_allowlist: '[]',
    command_denylist: '[]',
  },
]

// anthropic, llm and the openai alias were removed (v0.17.0): rejected by the
// backend and not offered here. See providerCapabilities.ts's REMOVED_PROVIDERS.
export const PROVIDERS = ['claude', 'opencode', 'qwen_code', 'codex_cli', 'antigravity']
