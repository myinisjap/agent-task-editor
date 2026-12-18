import { describe, expect, it } from 'vitest'
import { allWorkflowLabelNames } from './defaultWorkflow'
import { defaultWorkflow as wfFixture } from './__fixtures__/setupFixtures'
import type { Workflow } from '../api/client'

function wf(id: string, isDefault: boolean, labels: [string, number][]): Workflow {
  const base = wfFixture()
  return {
    ...base,
    id,
    name: id,
    is_default: isDefault,
    labels: labels.map(([name, sort_order]) => ({ ...base.labels[0], id: `${id}-${name}`, workflow_id: id, name, sort_order })),
  }
}

describe('allWorkflowLabelNames', () => {
  it('returns [] for no workflows', () => {
    expect(allWorkflowLabelNames([])).toEqual([])
  })

  it('includes labels from non-default workflows, default first, deduped', () => {
    const custom = wf('custom', false, [['design', 1], ['plan', 0], ['ship', 2]])
    const def = wf('default', true, [['work', 1], ['plan', 0]])
    expect(allWorkflowLabelNames([custom, def])).toEqual(['plan', 'work', 'design', 'ship'])
  })

  it('falls back to list order when no workflow is flagged default', () => {
    const a = wf('a', false, [['x', 0]])
    const b = wf('b', false, [['y', 0]])
    expect(allWorkflowLabelNames([a, b])).toEqual(['x', 'y'])
  })
})
