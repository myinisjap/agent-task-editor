// Bucketing logic for the fun "factory" dashboard visualization, kept out of
// TaskFactory.tsx so that file only exports a component (Fast Refresh rule).
import type { Workflow } from '../api/client'

const DEFAULT_LABEL_NAMES = ['agent-review', 'done', 'not_ready', 'plan', 'review', 'review-plan', 'testing', 'work']

export type Buckets = { notReady: string[]; agentWorking: string[]; waitingHuman: string[] }

export function bucketize(workflow: Workflow): Buckets | null {
  const names = workflow.labels.map((l) => l.name).sort()
  if (names.length === DEFAULT_LABEL_NAMES.length && names.every((n, i) => n === DEFAULT_LABEL_NAMES[i])) {
    return null
  }

  const notReady: string[] = []
  const agentWorking: string[] = []
  const waitingHuman: string[] = []

  const agentFromLabels = new Set(
    workflow.transitions
      .filter((t) => t.trigger_type === 'agent' || t.trigger_type === 'both')
      .map((t) => t.from_label),
  )

  for (const label of workflow.labels) {
    if (label.agent_ignore === 1) {
      notReady.push(label.name)
    } else if (agentFromLabels.has(label.name)) {
      agentWorking.push(label.name)
    } else if (label.is_terminal !== 1) {
      waitingHuman.push(label.name)
    }
    // terminal labels that fall through are excluded from every bucket
  }

  return { notReady, agentWorking, waitingHuman }
}

/** Per-label counts of tasks whose active run is running / waiting_human. */
export type RunCounts = Record<string, { running: number; waiting_human: number }>

export type BucketCounts = {
  notReady: number
  /** Agent-stage tasks whose run is running right now. */
  agentWorking: number
  /** Agent-stage tasks that are not running (queued, starting, blocked, paused, held). */
  agentWaiting: number
  /** Human-gate tasks plus agent-stage tasks whose run asked a question. */
  waitingHuman: number
}

/**
 * The one counting rule for grouped workflows: "Agent working" is running runs
 * only; the rest of the agent stages is waiting; asking tasks are waiting on a
 * human. Totals are preserved (no task disappears).
 */
export function bucketCounts(b: Buckets, labelCounts: Record<string, number>, runCounts: RunCounts = {}): BucketCounts {
  const sum = (names: string[], f: (n: string) => number) => names.reduce((s, n) => s + f(n), 0)
  const total = (n: string) => labelCounts[n] ?? 0
  const running = sum(b.agentWorking, (n) => runCounts[n]?.running ?? 0)
  const asking = sum(b.agentWorking, (n) => runCounts[n]?.waiting_human ?? 0)
  return {
    notReady: sum(b.notReady, total),
    agentWorking: running,
    agentWaiting: Math.max(0, sum(b.agentWorking, total) - running - asking),
    waitingHuman: sum(b.waitingHuman, total) + asking,
  }
}

/** Labels that are agent stages (an agent/both transition leaves them, not agent_ignore). */
export function agentStageNames(workflow: Workflow): Set<string> {
  const from = new Set(
    workflow.transitions.filter((t) => t.trigger_type === 'agent' || t.trigger_type === 'both').map((t) => t.from_label),
  )
  return new Set(workflow.labels.filter((l) => l.agent_ignore !== 1 && from.has(l.name)).map((l) => l.name))
}

// ponytail: assert-based self-check for the only non-trivial logic here;
// full coverage lives in the colocated taskBuckets.test.ts.
function selfCheck() {
  const defaultWf: Workflow = {
    id: 'wf', name: '', description: '', created_at: '', updated_at: '',
    labels: DEFAULT_LABEL_NAMES.map((name, i) => ({
      id: name, workflow_id: 'wf', name, color: '#000', sort_order: i, agent_ignore: 0, is_terminal: name === 'done' ? 1 : 0, create_pr: 0, wip_limit: null, wip_limit_hard: 0, verify_mode: 'inherit', verify_command: '',
    })),
    transitions: [],
  }
  console.assert(bucketize(defaultWf) === null, 'default workflow should bucketize to null')
}
if (import.meta.env.DEV) selfCheck()
