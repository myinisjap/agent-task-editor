import { pausedFx } from '../test/paused'
import { describe, it, expect, vi, beforeEach } from 'vitest'
import { renderHook, act } from '@testing-library/react'
import { useInboxActions } from './useInboxActions'
import type { InboxEntry } from './inbox'
import { useNeedsMeStore } from '../stores/needsMe'
import { useInboxStore } from '../stores/inbox'
import { useHealthStore } from '../stores/health'

const m = { approve: vi.fn(), reject: vi.fn(), retry: vi.fn(), dismiss: vi.fn(), apply: vi.fn(), discard: vi.fn(), rerun: vi.fn(), resume: vi.fn(), reply: vi.fn() }
vi.mock('../api/client', async () => {
  const actual = await vi.importActual<typeof import('../api/client')>('../api/client')
  return {
    ...actual,
    api: {
      needsMe: { get: () => Promise.resolve({ items: [], approved_by_policy: [] }) },
      tasks: {
        list: () => Promise.resolve({ items: [], nextCursor: null }),
        approve: (...a: unknown[]) => m.approve(...a),
        reject: (...a: unknown[]) => m.reject(...a),
        rerun: (...a: unknown[]) => m.rerun(...a),
        retrySideEffects: (...a: unknown[]) => m.retry(...a),
        dismissSideEffects: (...a: unknown[]) => m.dismiss(...a),
        applySourceUpdate: (...a: unknown[]) => m.apply(...a),
        discardSourceUpdate: (...a: unknown[]) => m.discard(...a),
        replyRun: (...a: unknown[]) => m.reply(...a),
      },
      health: { providers: () => Promise.resolve({ checks: [], paused_providers: [] }), resumeProvider: (...a: unknown[]) => m.resume(...a) },
    },
  }
})

const gate = { kind: 'needs_me', item: { task_id: 't1', task_title: 'T', label: 'review', reason: 'human_gate', since: '2026-01-01T00:00:00Z' } } as unknown as InboxEntry
const answer = { kind: 'needs_me', item: { task_id: 't3', reason: 'waiting_human', run_id: 'run1', since: '2026-01-01T00:00:00Z' } } as unknown as InboxEntry
const fx = { kind: 'side_effect', failed: { task: { id: 't2', title: 'P' }, effects: [], since: '2026-01-01T00:00:00Z' } } as unknown as InboxEntry
const src = { kind: 'source_edit', edit: { task: { id: 't4', title: 'E' }, since: '2026-01-01T00:00:00Z' } } as unknown as InboxEntry
const prov = { kind: 'provider', provider: pausedFx({ provider: 'claude', reason: 'x', paused_at: '2026-01-01T00:00:00Z' }) } as unknown as InboxEntry

beforeEach(() => {
  Object.values(m).forEach((f) => { f.mockReset(); f.mockResolvedValue({}) })
  useNeedsMeStore.setState({ items: [], byTask: {}, loaded: false })
  useInboxStore.setState({ failedEffects: [], sourceEdits: [], loaded: false })
  useHealthStore.setState({ checks: [], paused: [], loaded: false })
})

describe('useInboxActions', () => {
  it('approve calls the API and onSuccess with the advance key', async () => {
    const onSuccess = vi.fn()
    const { result } = renderHook(() => useInboxActions({ onSuccess }))
    await act(() => result.current.approve(gate, 'next'))
    expect(m.approve).toHaveBeenCalledWith('t1', undefined, 'review', undefined)
    expect(onSuccess).toHaveBeenCalledWith('next')
  })

  it('approve carries the head of the brief that was shown', async () => {
    const { result } = renderHook(() => useInboxActions())
    act(() => result.current.previewProps(gate, undefined, undefined).onBriefHead?.('abc1234'))
    await act(() => result.current.approve(gate))
    expect(m.approve).toHaveBeenCalledWith('t1', undefined, 'review', 'abc1234')
  })

  it('a 409 head_moved shows the message and reloads the brief', async () => {
    const { ApiError } = await import('../api/client')
    m.approve.mockRejectedValue(new ApiError('The branch has new commits since you looked.', 409, { code: 'head_moved' }))
    const { result } = renderHook(() => useInboxActions())
    act(() => result.current.previewProps(gate, undefined, undefined).onBriefHead?.('abc1234'))
    expect(result.current.previewProps(gate, undefined, undefined).briefNonce).toBe(0)
    await act(() => result.current.approve(gate))
    expect(result.current.errorFor(gate)).toMatch(/new commits/)
    expect(result.current.previewProps(gate, undefined, undefined).briefNonce).toBe(1)
  })

  it('request changes sends the trimmed note and closes it', async () => {
    const { result } = renderHook(() => useInboxActions())
    act(() => {
      result.current.openNote('t1')
      result.current.previewProps(gate, undefined, undefined).setNote('  fix it ')
    })
    expect(result.current.isNoteOpen('t1')).toBe(true)
    await act(() => result.current.sendChanges(gate))
    expect(m.reject).toHaveBeenCalledWith('t1', 'fix it', undefined, 'review')
    expect(result.current.isNoteOpen('t1')).toBe(false)
  })

  it('reply, effects, source edits, provider resume', async () => {
    const { result } = renderHook(() => useInboxActions())
    act(() => result.current.previewProps(answer, undefined, undefined).setReply('PG'))
    await act(() => result.current.sendReply(answer))
    expect(m.reply).toHaveBeenCalledWith('t3', 'run1', 'PG')
    await act(() => result.current.retryEffects(fx))
    expect(m.retry).toHaveBeenCalledWith('t2')
    await act(() => result.current.dismissEffects(fx))
    expect(m.dismiss).toHaveBeenCalledWith('t2')
    await act(() => result.current.applySource(src))
    expect(m.apply).toHaveBeenCalledWith('t4')
    await act(() => result.current.discardSource(src))
    expect(m.discard).toHaveBeenCalledWith('t4')
    await act(() => result.current.resumeProvider(prov))
    expect(m.resume).toHaveBeenCalledWith('claude', 'claude:login')
    await act(() => result.current.retry(gate))
    expect(m.rerun).toHaveBeenCalledWith('t1')
  })

  it('records an error under the entry key and skips onSuccess', async () => {
    m.approve.mockRejectedValue(new Error('nope'))
    const onSuccess = vi.fn()
    const { result } = renderHook(() => useInboxActions({ onSuccess }))
    await act(() => result.current.approve(gate, 'n'))
    expect(result.current.previewProps(gate, undefined, undefined).error).toBe('nope')
    expect(onSuccess).not.toHaveBeenCalled()
  })

  describe('drafts', () => {
    const answer2 = { kind: 'needs_me', item: { task_id: 't3', reason: 'waiting_human', run_id: 'run2', since: '2026-01-01T00:00:00Z' } } as unknown as InboxEntry
    const gateB = { kind: 'needs_me', item: { task_id: 'tB', task_title: 'B', label: 'review', reason: 'human_gate', since: '2026-01-01T00:00:00Z' } } as unknown as InboxEntry

    it('a typed reply survives unmount and remount, but never shows on another run or task', () => {
      const first = renderHook(() => useInboxActions())
      act(() => first.result.current.previewProps(answer, undefined, undefined).setReply('my answer'))
      first.unmount()
      const second = renderHook(() => useInboxActions())
      expect(second.result.current.previewProps(answer, undefined, undefined).reply).toBe('my answer')
      expect(second.result.current.previewProps(answer2, undefined, undefined).reply).toBe('')
      expect(second.result.current.previewProps(gateB, undefined, undefined).reply).toBe('')
    })

    it('a note draft is kept per task and open state comes back', () => {
      const first = renderHook(() => useInboxActions())
      act(() => {
        first.result.current.openNote('t1')
        first.result.current.previewProps(gate, undefined, undefined).setNote('fix it')
      })
      first.unmount()
      const second = renderHook(() => useInboxActions())
      expect(second.result.current.isNoteOpen('t1')).toBe(true)
      expect(second.result.current.previewProps(gate, undefined, undefined).note).toBe('fix it')
      expect(second.result.current.previewProps(gateB, undefined, undefined).note).toBe('')
      expect(second.result.current.isNoteOpen('tB')).toBe(false)
    })

    it('a sent reply is cleared, a failed one is kept', async () => {
      const { result } = renderHook(() => useInboxActions())
      act(() => result.current.previewProps(answer, undefined, undefined).setReply('hello'))
      m.reply.mockRejectedValueOnce(new Error('nope'))
      await act(() => result.current.sendReply(answer))
      expect(result.current.previewProps(answer, undefined, undefined).reply).toBe('hello')
      await act(() => result.current.sendReply(answer))
      expect(m.reply).toHaveBeenLastCalledWith('t3', 'run1', 'hello')
      expect(result.current.previewProps(answer, undefined, undefined).reply).toBe('')
    })

    it('a failed send keeps the note and a successful one clears it', async () => {
      const { result } = renderHook(() => useInboxActions())
      act(() => {
        result.current.openNote('t1')
        result.current.previewProps(gate, undefined, undefined).setNote('fix')
      })
      m.reject.mockRejectedValueOnce(new Error('nope'))
      await act(() => result.current.sendChanges(gate))
      expect(result.current.previewProps(gate, undefined, undefined).note).toBe('fix')
      await act(() => result.current.sendChanges(gate))
      expect(result.current.previewProps(gate, undefined, undefined).note).toBe('')
      expect(result.current.isNoteOpen('t1')).toBe(false)
    })
  })
})
