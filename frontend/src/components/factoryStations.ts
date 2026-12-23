// Station layout for the "factory assembly line" dashboard visualization. Kept
// out of FactoryLine.tsx so that file only exports a component (Fast Refresh
// rule), mirroring taskBuckets.ts alongside TaskFactory.tsx.
import { labelDisplayName } from '../lib/labelDisplay'
import type { Workflow } from '../api/client'
import { bucketize, bucketCounts, agentStageNames, type RunCounts } from './taskBuckets'
import { DEFAULT_FACTORY_ACTIONS, BUCKET_FACTORY_ACTIONS, type FactoryAction } from './factoryMachines'

export type FactoryStation = {
  key: string
  name: string
  color: string
  action: FactoryAction
  /** Tasks at the station (the stage total; for grouped "Agent working" this is running + waiting). */
  count: number
  /** Agent stations only: how many of `count` have a running agent run. */
  running?: number
}

// The seeded default workflow gets one bespoke machine per label; any custom
// workflow collapses to the same 3 buckets the office scene uses.
export function stationsFor(workflow: Workflow, labelCounts: Record<string, number>, runCounts: RunCounts = {}): FactoryStation[] {
  const buckets = bucketize(workflow)
  if (buckets) {
    const c = bucketCounts(buckets, labelCounts, runCounts)
    return [
      { key: 'notReady', name: 'Not ready', color: '#94a3b8', action: BUCKET_FACTORY_ACTIONS.notReady, count: c.notReady },
      { key: 'agentWorking', name: 'Agent working', color: '#6366F1', action: BUCKET_FACTORY_ACTIONS.agentWorking, count: c.agentWorking + c.agentWaiting, running: c.agentWorking },
      { key: 'waitingHuman', name: 'Waiting on human', color: '#EC4899', action: BUCKET_FACTORY_ACTIONS.waitingHuman, count: c.waitingHuman },
    ]
  }
  const agentStages = agentStageNames(workflow)
  return [...workflow.labels]
    .sort((a, b) => a.sort_order - b.sort_order)
    .map((label) => ({
      key: label.id,
      name: labelDisplayName(label),
      color: label.color,
      action: DEFAULT_FACTORY_ACTIONS[label.name] ?? 'idle',
      count: labelCounts[label.name] ?? 0,
      running: agentStages.has(label.name) ? (runCounts[label.name]?.running ?? 0) : undefined,
    }))
}
