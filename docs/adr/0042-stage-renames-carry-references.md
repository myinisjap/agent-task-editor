# 42. Stage renames carry their references; removals are refused or confirmed

Status: Accepted

## Context

A stage (workflow label) is referenced by name from tasks, agent configs
(`agent_configs.labels`, one JSON list shared by all workflows), autonomy ask
rules and rule proposals, repo / schedule / intake settings and other
workflows' design targets. A workflow save deleted and recreated the labels by
name, so a rename or removal stranded all of them: tasks had no column, agents
lost the stage, and an ask rule no longer stopped an auto gate. The graph editor
guarded this only in the browser. `UpdateWorkflowYAML` also renamed the
workflow before opening its transaction, so a failed save still changed the name.

## Decision

- **A rename is explicit.** Labels carry no id in the payload, so a label may
  carry `renamed_from: <old name>` (JSON and YAML, input only, never exported,
  rejected on import). We chose this over label ids or guessing from position or
  colour: it is unambiguous, works for the YAML tab and MCP, and a client that
  does not send it behaves as before (a removal plus an addition).
- **One shared server step** (`handlers/workflow_stages.go`) runs inside the
  save transaction before the labels are deleted: `planStageChanges` validates
  (old name stored, not still in the payload, used once), `applyStageChanges`
  checks and moves. Any refusal rolls the transaction back, so nothing changes,
  name and description included (the YAML handler now updates them in the tx).
- **Rename moves** tasks (archived too), ask rules, rule proposals, design
  targets of other workflows, and repo / schedule / intake settings whose
  effective workflow is this one (resolved the way the runtime resolves it; if
  the workflow is ambiguous and another workflow has the name, the setting is
  left and reported). **History rows keep the old name.**
- **Agent labels are shared names.** The agent gains the new name and drops the
  old one only if no other workflow still has it. Agents are never enabled or
  disabled; an enabled agent that would then share a label with another enabled
  agent gives `agent_label_conflict` (the one-active-agent rule).
- **Removal**: tasks (archived included) on a removed stage always refuse (409
  `stage_has_tasks`). Agents, rules or settings only: refuse (409
  `stage_has_references`) unless `confirm_remove` is set. A confirmed removal
  leaves the references untouched: they are inert, they come back to life if the
  stage name returns, and deleting an agent's label or a user's rule on a side
  effect of a layout edit seemed worse.
- **Live runs**: a running agent on a renamed or removed stage refuses (409
  `stage_has_live_run`) instead of changing the stage under the run.
- The MCP client-side pre-check is gone; the server is authoritative (it also
  covers archived tasks). The graph editor lets stages with tasks be renamed,
  and keeps the delete lock as a hint.

## Consequences

- A swap or chain of names in one save is refused; do it in two saves.
- Pending autonomy decisions keep their old label string; they are rechecked
  after the commit against the task's new stage.
- Agent label changes made by a rename do not create `agent_config_versions` rows.
