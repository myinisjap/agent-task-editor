import { describe, it, expect, vi, beforeEach } from 'vitest'
import { render, waitFor } from '@testing-library/react'
import { MemoryRouter } from 'react-router-dom'
import HomePage from './HomePage'
import { useNeedsMeSync } from '../lib/useNeedsMeSync'
import { useInboxSync } from '../lib/useInboxSync'
import { useHealthPolling, useHealthStore } from '../stores/health'
import { useNeedsMeStore } from '../stores/needsMe'
import { useInboxStore } from '../stores/inbox'

const m = vi.hoisted(() => ({ needsMe: vi.fn(), health: vi.fn(), tasks: vi.fn() }))
vi.mock('../lib/useDashboard', () => ({
  useDashboard: () => ({ dash: null, error: null, refresh: () => {} }),
}))
vi.mock('../components/TaskFactory', () => ({ default: () => <div /> }))
vi.mock('../components/FactoryLine', () => ({ default: () => <div /> }))
vi.mock('../api/client', async () => {
  const actual = await vi.importActual<typeof import('../api/client')>('../api/client')
  return {
    ...actual,
    api: {
      needsMe: { get: () => m.needsMe() },
      tasks: { list: () => m.tasks(), reviewBrief: () => Promise.resolve({}), previews: () => Promise.resolve({}) },
      health: { providers: () => m.health() },
      workflows: { list: () => Promise.resolve([]) },
    },
  }
})

function Harness() {
  useNeedsMeSync()
  useInboxSync()
  useHealthPolling()
  return <HomePage />
}

const settle = () => new Promise((r) => setTimeout(r, 20))

beforeEach(() => {
  vi.clearAllMocks()
  useNeedsMeStore.setState({ loaded: false, items: [] } as never)
  useInboxStore.setState({ loaded: false } as never)
  useHealthStore.setState({ loaded: false } as never)
  m.needsMe.mockImplementation(() => settle().then(() => ({ items: [], approved_by_policy: [] })))
  m.health.mockImplementation(() => settle().then(() => ({ checks: [], paused_providers: [] })))
  m.tasks.mockImplementation(() => settle().then(() => ({ items: [], nextCursor: null })))
})

describe('Home startup requests', () => {
  it('sends needs-me, health and the inbox sweep once each', async () => {
    render(<MemoryRouter><Harness /></MemoryRouter>)
    await waitFor(() => {
      expect(useNeedsMeStore.getState().loaded).toBe(true)
      expect(useInboxStore.getState().loaded).toBe(true)
      expect(useHealthStore.getState().loaded).toBe(true)
    })
    expect(m.needsMe).toHaveBeenCalledTimes(1)
    expect(m.health).toHaveBeenCalledTimes(1)
    expect(m.tasks).toHaveBeenCalledTimes(1)
  })

  it('a later explicit refresh fetches fresh data', async () => {
    render(<MemoryRouter><Harness /></MemoryRouter>)
    await waitFor(() => expect(useNeedsMeStore.getState().loaded).toBe(true))
    await useNeedsMeStore.getState().refresh()
    expect(m.needsMe).toHaveBeenCalledTimes(2)
  })

  it('refresh does not join a request that started before it', async () => {
    const a = useNeedsMeStore.getState().refresh()
    const b = useNeedsMeStore.getState().refresh()
    await Promise.all([a, b])
    expect(m.needsMe).toHaveBeenCalledTimes(2)
  })
})
