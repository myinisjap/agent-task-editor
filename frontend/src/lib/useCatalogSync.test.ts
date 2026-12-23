import { describe, it, expect, vi } from 'vitest'
import { renderHook, act } from '@testing-library/react'
import { useCatalogSync } from './useCatalogSync'
import { useWorkflowStore } from '../stores/workflow'
import { useReposStore } from '../stores/repos'

let handler: ((e: { type: string; payload: unknown }) => void) | null = null
vi.mock('../api/ws', () => ({
  wsClient: { on: vi.fn((h: typeof handler) => { handler = h; return () => {} }) },
}))

describe('useCatalogSync', () => {
  it('reloads workflows and repos on resync only', () => {
    const wf = vi.fn().mockResolvedValue(undefined)
    const repos = vi.fn().mockResolvedValue(undefined)
    useWorkflowStore.setState({ fetch: wf } as never)
    useReposStore.setState({ fetch: repos } as never)
    renderHook(() => useCatalogSync())
    act(() => handler!({ type: 'task.updated', payload: { id: 'x' } }))
    expect(wf).not.toHaveBeenCalled()
    act(() => handler!({ type: 'resync', payload: {} }))
    expect(wf).toHaveBeenCalledTimes(1)
    expect(repos).toHaveBeenCalledTimes(1)
  })
})
