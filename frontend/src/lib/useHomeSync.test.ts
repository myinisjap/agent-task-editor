// Home's sync hooks refetch (debounced) on resync, task.created, task.deleted
// and window focus, so a reconnect or an out-of-band change is picked up.
import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest'
import { renderHook, act } from '@testing-library/react'
import { useNeedsMeSync } from './useNeedsMeSync'
import { useInboxSync } from './useInboxSync'
import { useDashboard } from './useDashboard'
import { useNeedsMeStore } from '../stores/needsMe'
import { useInboxStore } from '../stores/inbox'
import { useHealthStore } from '../stores/health'

type Ev = { type: string; payload: unknown }
let wsHandler: ((e: Ev) => void) | null = null
vi.mock('../api/ws', () => ({
  wsClient: {
    on: vi.fn((h: (e: Ev) => void) => {
      wsHandler = h
      return () => {}
    }),
  },
}))
const dashGet = vi.fn()
vi.mock('../api/client', async () => {
  const actual = await vi.importActual<typeof import('../api/client')>('../api/client')
  return { ...actual, api: { dashboard: { get: (...a: unknown[]) => dashGet(...a) } } }
})

const needsRefresh = vi.fn()
const effectsRefresh = vi.fn()
const healthFetch = vi.fn()

beforeEach(() => {
  vi.useFakeTimers()
  wsHandler = null
  needsRefresh.mockReset().mockResolvedValue(undefined)
  effectsRefresh.mockReset().mockResolvedValue(undefined)
  healthFetch.mockReset().mockResolvedValue(undefined)
  dashGet.mockReset().mockResolvedValue({})
  useNeedsMeStore.setState({ refresh: needsRefresh } as never)
  useInboxStore.setState({ refresh: effectsRefresh } as never)
  useHealthStore.setState({ fetch: healthFetch } as never)
})
afterEach(() => vi.useRealTimers())

describe.each([
  ['resync', () => wsHandler!({ type: 'resync', payload: {} })],
  ['task.created', () => wsHandler!({ type: 'task.created', payload: { id: 'x' } })],
  ['task.deleted', () => wsHandler!({ type: 'task.deleted', payload: { id: 'x' } })],
  ['window focus', () => window.dispatchEvent(new Event('focus'))],
])('trigger: %s', (_name, fire) => {
  it('useNeedsMeSync refetches once for a burst', async () => {
    renderHook(() => useNeedsMeSync())
    expect(needsRefresh).toHaveBeenCalledTimes(1) // mount
    act(() => { fire(); fire(); fire() })
    expect(needsRefresh).toHaveBeenCalledTimes(1)
    await act(async () => { await vi.advanceTimersByTimeAsync(250) })
    expect(needsRefresh).toHaveBeenCalledTimes(2)
  })

  it('useInboxSync refetches effects once for a burst', async () => {
    renderHook(() => useInboxSync())
    expect(effectsRefresh).toHaveBeenCalledTimes(1)
    act(() => { fire(); fire(); fire() })
    await act(async () => { await vi.advanceTimersByTimeAsync(250) })
    expect(effectsRefresh).toHaveBeenCalledTimes(2)
  })
})

describe('useInboxSync health', () => {
  it('refetches health on resync and focus but not on task.created', async () => {
    renderHook(() => useInboxSync())
    expect(healthFetch).toHaveBeenCalledTimes(1)
    act(() => wsHandler!({ type: 'task.created', payload: { id: 'x' } }))
    await act(async () => { await vi.advanceTimersByTimeAsync(250) })
    expect(healthFetch).toHaveBeenCalledTimes(1)
    act(() => { wsHandler!({ type: 'resync', payload: {} }); window.dispatchEvent(new Event('focus')) })
    await act(async () => { await vi.advanceTimersByTimeAsync(250) })
    expect(healthFetch).toHaveBeenCalledTimes(2)
  })
})

describe('useNeedsMeSync task.deleted', () => {
  it('marks the task deleted immediately', () => {
    const markDeleted = vi.fn()
    useNeedsMeStore.setState({ markDeleted } as never)
    renderHook(() => useNeedsMeSync())
    act(() => wsHandler!({ type: 'task.deleted', payload: { id: 'gone' } }))
    expect(markDeleted).toHaveBeenCalledWith('gone')
  })
})

describe('useDashboard', () => {
  it('exposes the error, keeps last data on refetch failure, and refetches on task events', async () => {
    dashGet.mockRejectedValueOnce(new Error('down'))
    const { result } = renderHook(() => useDashboard())
    await act(async () => { await vi.advanceTimersByTimeAsync(0) })
    expect(result.current.dash).toBeNull()
    expect(result.current.error).toBe('down')

    dashGet.mockResolvedValueOnce({ label_counts: {} })
    act(() => wsHandler!({ type: 'task.deleted', payload: { id: 'x' } }))
    await act(async () => { await vi.advanceTimersByTimeAsync(250) })
    expect(result.current.error).toBeNull()
    expect(result.current.dash).not.toBeNull()

    dashGet.mockRejectedValueOnce(new Error('again'))
    act(() => wsHandler!({ type: 'task.created', payload: { id: 'y' } }))
    await act(async () => { await vi.advanceTimersByTimeAsync(250) })
    expect(result.current.error).toBe('again')
    expect(result.current.dash).not.toBeNull()
  })
})
