import type { Workflow } from '../api/client'
import { agentTriggerableLabels } from './setupStatus'

// The server decides which workflow is the default (is_default on
// GET /workflows); this only reads the flag. list[0] is a safety net.
export function defaultWorkflow(list: Workflow[]): Workflow | undefined {
  return list.find((w) => w.is_default) ?? list[0]
}

export function resolveSelectedWorkflow(list: Workflow[], selectedId: string | null | undefined): Workflow | undefined {
  return list.find((w) => w.id === selectedId) ?? defaultWorkflow(list)
}

// Agents match a task's label by name in any workflow (dispatcher
// matchConfigs), so the agent label picker offers the agent-triggerable
// labels of every workflow: the default workflow's first in column order,
// then each other workflow's not already listed. Labels only a human moves
// tasks out of are left out, since no agent would ever be dispatched there.
export function agentLabelNames(list: Workflow[]): string[] {
  const def = defaultWorkflow(list)
  const ordered = def ? [def, ...list.filter((w) => w !== def)] : list
  return [...new Set(ordered.flatMap(agentTriggerableLabels))]
}
