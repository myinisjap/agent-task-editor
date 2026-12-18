import { describe, expect, it } from 'vitest'
import { agentLabelNames } from './defaultWorkflow'
import { defaultWorkflow as wfFixture } from './__fixtures__/setupFixtures'
import type { Workflow } from '../api/client'

// labels: [name, sort_order, agent_ignore]; transitions: [from, to, trigger_type]
function wf(
  id: string,
  isDefault: boolean,
  labels: [string, number, boolean?][],
  transitions: [string, string, 'agent' | 'human' | 'both'][],
): Workflow {
  const base = wfFixture()
  return {
    ...base,
    id,
    name: id,
    is_default: isDefault,
    labels: labels.map(([name, sort_order, ignore]) => ({
      ...base.labels[0], id: `${id}-${name}`, workflow_id: id, name, sort_order, agent_ignore: ignore ? 1 : 0, is_terminal: 0,
    })),
    transitions: transitions.map(([from_label, to_label, trigger_type]) => ({
      ...base.transitions[0], id: `${id}-${from_label}-${to_label}`, workflow_id: id, from_label, to_label, trigger_type,
    })),
  }
}

describe('agentLabelNames', () => {
  it('returns [] for no workflows', () => {
    expect(agentLabelNames([])).toEqual([])
  })

  it('lists agent-triggerable labels of every workflow, default first, deduped', () => {
    const custom = wf('custom', false, [['design', 1], ['plan', 0], ['ship', 2]], [
      ['plan', 'design', 'agent'], ['design', 'ship', 'both'],
    ])
    const def = wf('default', true, [['work', 1], ['plan', 0], ['review', 2]], [
      ['plan', 'work', 'agent'], ['work', 'review', 'agent'], ['review', 'work', 'human'],
    ])
    expect(agentLabelNames([custom, def])).toEqual(['plan', 'work', 'design'])
  })

  it('leaves out human-only and agent_ignore labels', () => {
    const w = wf('w', true, [['not_ready', 0, true], ['work', 1], ['review', 2], ['done', 3]], [
      ['not_ready', 'work', 'agent'], ['work', 'review', 'agent'], ['review', 'done', 'human'],
    ])
    expect(agentLabelNames([w])).toEqual(['work'])
  })

  it('falls back to list order when no workflow is flagged default', () => {
    const a = wf('a', false, [['x', 0], ['x2', 1]], [['x', 'x2', 'agent']])
    const b = wf('b', false, [['y', 0], ['y2', 1]], [['y', 'y2', 'agent']])
    expect(agentLabelNames([a, b])).toEqual(['x', 'y'])
  })
})
