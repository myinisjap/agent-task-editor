import { describe, it, expect, beforeEach, vi } from 'vitest'
import { renderHook } from '@testing-library/react'
import { useInboxCount, useInboxSections, useInboxStore } from './inbox'
import { useNeedsMeStore } from './needsMe'
import { useHealthStore } from './health'

beforeEach(() => {
  useNeedsMeStore.setState({ items: [], byTask: {} })
  useInboxStore.setState({ failedEffects: [], sourceEdits: [], loaded: true })
  useHealthStore.setState({ checks: [], paused: [], loaded: true })
})

describe('useInboxCount', () => {
  it('counts needs-me, failed effects, source edits and paused providers, matching the sections', () => {
    useNeedsMeStore.setState({
      items: [{ task_id: 'a', task_title: 'A', repo_id: 'r', workflow_id: 'w', label: 'l', reason: 'human_gate', since: '2026-01-01T00:00:00Z' }],
      byTask: {},
    } as never)
    useInboxStore.setState({
      failedEffects: [{ task: { id: 'f' }, effects: [], since: '2026-01-01T00:00:00Z' }],
      sourceEdits: [{ task: { id: 's' }, since: '2026-01-01T00:00:00Z' }],
    } as never)
    useHealthStore.setState({ paused: [{ provider: 'claude', reason: 'x', paused_at: '2026-01-01T00:00:00Z' }] } as never)
    const { result } = renderHook(() => ({ n: useInboxCount(), s: useInboxSections() }))
    expect(result.current.n).toBe(4)
    expect(result.current.s.decide.length + result.current.s.answer.length + result.current.s.fix.length).toBe(4)
  })
})

describe('useInboxStore.refresh', () => {
  it('asks only for attention tasks in summary view and follows the cursor past 5 pages', async () => {
    const { api } = await import('../api/client')
    const list = vi.spyOn(api.tasks, 'list')
    const effect = { id: 'e', kind: 'create_pr', status: 'failed', attempts: 8, next_at: '2026-01-01T00:00:00Z' }
    list.mockImplementation(async (_f, opts) => {
      const n = opts?.after ? Number(opts.after) : 0
      const items = [{ id: `t${n}`, side_effects: [effect] }] as never
      return { items, nextCursor: n < 7 ? String(n + 1) : null }
    })
    await useInboxStore.getState().refresh()
    expect(list.mock.calls[0][0]).toEqual({ attention: true, view: 'summary' })
    expect(list).toHaveBeenCalledTimes(8)
    expect(useInboxStore.getState().failedEffects).toHaveLength(8)
    list.mockRestore()
  })

  it('yields the same entries as the old full-list response for the same flagged tasks', async () => {
    const { api } = await import('../api/client')
    const { failedEffectTasks, sourceEditTasks } = await import('../lib/inbox')
    const effect = { id: 'e', kind: 'create_pr', status: 'failed', attempts: 8, next_at: '2026-01-01T00:00:00Z' }
    const full = [
      { id: 'f', title: 'F', description: 'long text', agent_notes: 'notes', side_effects: [effect] },
      { id: 's', title: 'S', description: 'long text', source_pending_update: { title: 'n', description: 'held', type: 'bug', created_at: '2026-01-02T00:00:00Z', updated_at: '2026-01-02T00:00:00Z' } },
      { id: 'plain', title: 'P', description: 'x' },
    ] as never[]
    const summary = (full as { id: string }[]).filter((t) => t.id !== 'plain').map((t) => {
      const { description: _d, agent_notes: _a, ...rest } = t as Record<string, unknown>
      return rest
    })
    const list = vi.spyOn(api.tasks, 'list').mockResolvedValue({ items: summary as never, nextCursor: null })
    await useInboxStore.getState().refresh()
    const s = useInboxStore.getState()
    expect(s.failedEffects.map((e) => e.task.id)).toEqual(['f'])
    expect(s.sourceEdits.map((e) => e.task.id)).toEqual(['s'])
    expect(s.failedEffects.map((e) => e.task.id)).toEqual(failedEffectTasks(full).map((e) => e.task.id))
    expect(s.sourceEdits.map((e) => e.task.id)).toEqual(sourceEditTasks(full).map((e) => e.task.id))
    list.mockRestore()
  })
})
