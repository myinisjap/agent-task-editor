import type { Workflow } from '../api/client'

// The server decides which workflow is the default (is_default on
// GET /workflows); this only reads the flag. list[0] is a safety net.
export function defaultWorkflow(list: Workflow[]): Workflow | undefined {
  return list.find((w) => w.is_default) ?? list[0]
}

export function resolveSelectedWorkflow(list: Workflow[], selectedId: string | null | undefined): Workflow | undefined {
  return list.find((w) => w.id === selectedId) ?? defaultWorkflow(list)
}

// Agents match a task's label by name in any workflow (dispatcher
// matchConfigs), so the agent label picker offers every workflow's labels:
// the default workflow's first in its column order, then each other
// workflow's labels not already listed.
export function allWorkflowLabelNames(list: Workflow[]): string[] {
  const def = defaultWorkflow(list)
  const ordered = def ? [def, ...list.filter((w) => w !== def)] : list
  const names: string[] = []
  const seen = new Set<string>()
  for (const wf of ordered) {
    for (const l of [...(wf.labels ?? [])].sort((a, b) => a.sort_order - b.sort_order)) {
      if (seen.has(l.name)) continue
      seen.add(l.name)
      names.push(l.name)
    }
  }
  return names
}
