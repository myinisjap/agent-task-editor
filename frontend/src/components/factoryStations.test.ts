import { humanizeLabelName } from '../lib/labelDisplay'
import { describe, it, expect } from 'vitest'
import { stationsFor } from './factoryStations'
import { machineSvg, itemSvg, safeColor, FACTORY_FALLBACK_COLOR, DEFAULT_FACTORY_ACTIONS, type FactoryAction } from './factoryMachines'
import type { Workflow } from '../api/client'

function label(overrides: Partial<Workflow['labels'][number]>): Workflow['labels'][number] {
  return {
    id: overrides.name ?? 'id',
    workflow_id: 'wf',
    name: 'name',
    color: '#000',
    sort_order: 0,
    agent_ignore: 0,
    is_terminal: 0,
    create_pr: 0,
    wip_limit: null,
    wip_limit_hard: 0, verify_mode: 'inherit', verify_command: '',
    ...overrides,
  }
}

function workflow(labels: Workflow['labels'], transitions: Workflow['transitions'] = []): Workflow {
  return { id: 'wf', name: 'wf', description: '', labels, transitions, created_at: '', updated_at: '' }
}

const DEFAULT_NAMES = ['not_ready', 'plan', 'review-plan', 'work', 'testing', 'agent-review', 'review', 'done']

describe('stationsFor', () => {
  it('maps the seeded default workflow to one bespoke machine per label, in sort order', () => {
    const wf = workflow(
      DEFAULT_NAMES.map((name, i) => label({ name, sort_order: DEFAULT_NAMES.length - i, is_terminal: name === 'done' ? 1 : 0 })),
    )
    const counts = { work: 4, done: 2 }
    const stations = stationsFor(wf, counts)

    // sorted by sort_order (reversed above), so 'done' (sort_order 1) comes first
    expect(stations.map((s) => s.name)).toEqual([...DEFAULT_NAMES].reverse().map(humanizeLabelName))
    expect(stations.find((s) => s.name === 'Work')!.action).toBe('hammering')
    expect(stations.find((s) => s.name === 'Agent review')!.action).toBe('robot')
    expect(stations.find((s) => s.name === 'Done')!.action).toBe('packing')
    expect(stations.find((s) => s.name === 'Work')!.count).toBe(4)
    expect(stations.find((s) => s.name === 'Plan')!.count).toBe(0)
  })

  it('collapses a custom workflow into the 3 buckets with summed counts', () => {
    const wf = workflow(
      [
        label({ name: 'todo', agent_ignore: 1 }),
        label({ name: 'doing' }),
        label({ name: 'review' }),
        label({ name: 'shipped', is_terminal: 1 }),
      ],
      [{ id: 't1', workflow_id: 'wf', from_label: 'doing', to_label: 'review', trigger_type: 'agent' }],
    )
    const stations = stationsFor(wf, { todo: 3, doing: 1, review: 2, shipped: 5 })

    expect(stations.map((s) => s.key)).toEqual(['notReady', 'agentWorking', 'waitingHuman'])
    expect(stations.map((s) => s.action)).toEqual(['idle', 'robot', 'approving'])
    expect(stations.find((s) => s.key === 'notReady')!.count).toBe(3)
    expect(stations.find((s) => s.key === 'agentWorking')!.count).toBe(1)
    expect(stations.find((s) => s.key === 'waitingHuman')!.count).toBe(2)
  })
})

describe('machineSvg / itemSvg', () => {
  it('renders a single <svg> for every factory action', () => {
    const actions = [...new Set(Object.values(DEFAULT_FACTORY_ACTIONS))] as FactoryAction[]
    for (const action of actions) {
      const svg = machineSvg(action, '#8B5CF6')
      expect(svg.startsWith('<svg')).toBe(true)
      expect(svg.match(/<svg/g)).toHaveLength(1)
      expect(svg).toContain('#8B5CF6') // accent threaded through
    }
  })

  it('accretes markup as the part advances through the build stages', () => {
    let prev = itemSvg(0, '#10B981').length
    for (let stage = 1; stage <= 6; stage++) {
      const len = itemSvg(stage, '#10B981').length
      expect(len).toBeGreaterThan(prev)
      prev = len
    }
  })

  it('falls back to the intake machine for an unknown action', () => {
    expect(machineSvg('nope' as FactoryAction, '#fff')).toBe(machineSvg('idle', '#fff'))
  })
})

// Regression tests for #343 (stored XSS via workflow label color): a
// malicious color must never survive into the SVG markup that FactoryLine.tsx
// injects with dangerouslySetInnerHTML / innerHTML.
describe('safeColor / markup safety', () => {
  const PAYLOAD = '#fff"/></svg><img src=x onerror=alert(1)>'

  it('passes through well-formed hex colors unchanged', () => {
    expect(safeColor('#fff')).toBe('#fff')
    expect(safeColor('#abc')).toBe('#abc')
    expect(safeColor('#3366FF')).toBe('#3366FF')
    expect(safeColor('#11223344')).toBe('#11223344')
  })

  it('falls back to the default for non-hex / malicious input', () => {
    expect(safeColor(PAYLOAD)).toBe(FACTORY_FALLBACK_COLOR)
    expect(safeColor('red')).toBe(FACTORY_FALLBACK_COLOR)
    expect(safeColor('red; background:url(x)')).toBe(FACTORY_FALLBACK_COLOR)
    expect(safeColor(undefined)).toBe(FACTORY_FALLBACK_COLOR)
    expect(safeColor(null)).toBe(FACTORY_FALLBACK_COLOR)
    expect(safeColor('')).toBe(FACTORY_FALLBACK_COLOR)
  })

  it('machineSvg neutralizes a malicious color and never emits the payload', () => {
    const svg = machineSvg('idle', PAYLOAD)
    expect(svg).not.toContain('<img')
    expect(svg).not.toContain('onerror')
    expect(svg).toContain(FACTORY_FALLBACK_COLOR)
  })

  it('itemSvg neutralizes a malicious color independently of machineSvg', () => {
    const svg = itemSvg(6, 'red; background:url(x)')
    expect(svg).not.toContain('background:url')
    expect(svg).toContain(FACTORY_FALLBACK_COLOR)
  })
})

describe('stationsFor running split', () => {
  const custom = workflow(
    [label({ name: 'todo', agent_ignore: 1 }), label({ name: 'build', sort_order: 1 }), label({ name: 'gate', sort_order: 2 }), label({ name: 'ship', sort_order: 3, is_terminal: 1 })],
    [{ id: 'x', workflow_id: 'wf', from_label: 'build', to_label: 'gate', trigger_type: 'agent' } as Workflow['transitions'][number]],
  )
  it('grouped: working = running, the rest waiting, asking counted as waiting on human', () => {
    const s = stationsFor(custom, { build: 8, gate: 1 }, { build: { running: 2, waiting_human: 1 } })
    expect(s.find((x) => x.key === 'agentWorking')).toMatchObject({ count: 7, running: 2 })
    expect(s.find((x) => x.key === 'waitingHuman')!.count).toBe(2)
  })
  it('stage-by-stage: total stays, running is set on agent stages only', () => {
    const wf = workflow(
      DEFAULT_NAMES.map((name, i) => label({ name, sort_order: i })),
      [{ id: 'x', workflow_id: 'wf', from_label: 'work', to_label: 'testing', trigger_type: 'agent' } as Workflow['transitions'][number]],
    )
    const s = stationsFor(wf, { work: 7 }, { work: { running: 2, waiting_human: 1 } })
    expect(s.find((x) => x.name === 'Work')).toMatchObject({ count: 7, running: 2 })
    expect(s.find((x) => x.name === 'Review')!.running).toBeUndefined()
  })
})
