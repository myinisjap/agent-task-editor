import { describe, it, expect, vi, beforeEach } from 'vitest'
import { render, screen } from '@testing-library/react'
import { MemoryRouter, Routes, Route } from 'react-router-dom'
import HomeRoute from './HomeRoute'
import { useReposStore } from '../../stores/repos'
import { useTasksStore } from '../../stores/tasks'
import { useProviderConfigsStore } from '../../stores/providerConfigs'

type ListOpts = { limit?: number } | undefined
const m = {
  repos: vi.fn(), tasks: vi.fn(), providers: vi.fn(), agents: vi.fn(), workflows: vi.fn(),
}
vi.mock('../../api/client', async () => {
  const actual = await vi.importActual<typeof import('../../api/client')>('../../api/client')
  return {
    ...actual,
    api: {
      repos: { list: () => m.repos() },
      tasks: { list: (f: unknown, o: ListOpts) => m.tasks(f, o) },
      providerConfigs: { list: () => m.providers() },
      agents: { list: () => m.agents() },
      workflows: { list: () => m.workflows() },
    },
  }
})

const never = () => new Promise(() => {})

function renderHome(entry = '/', preload?: () => Promise<unknown>) {
  return render(
    <MemoryRouter initialEntries={[entry]}>
      <Routes>
        <Route path="/" element={<HomeRoute preload={preload}><div>DASH</div></HomeRoute>} />
        <Route path="/board" element={<div>BOARD</div>} />
      </Routes>
    </MemoryRouter>,
  )
}

function established() {
  m.repos.mockResolvedValue([{ id: 'r' }])
  m.providers.mockResolvedValue([{ id: 'p' }])
  m.tasks.mockResolvedValue({ items: [{ id: 't' }], nextCursor: null })
}

const probeCalls = () => m.tasks.mock.calls.filter((c) => c[1]?.limit === 1)
const sweepCalls = () => m.tasks.mock.calls.filter((c) => c[1]?.limit === 200)

beforeEach(() => {
  vi.clearAllMocks()
  try { localStorage.clear() } catch { /* ignore */ }
  useReposStore.setState({ repos: [] })
  useTasksStore.setState({ tasks: [], loaded: false })
  useProviderConfigsStore.setState({ configs: [] })
  m.repos.mockResolvedValue([])
  m.tasks.mockResolvedValue({ items: [], nextCursor: null })
  m.providers.mockResolvedValue([])
  m.agents.mockResolvedValue([])
  m.workflows.mockResolvedValue([])
})

describe('HomeRoute', () => {
  it('redirects to the Board while setup is incomplete', async () => {
    renderHome()
    expect(await screen.findByText('BOARD')).toBeInTheDocument()
    expect(sweepCalls()).toHaveLength(0)
  })

  it.each([
    ['no repo', () => { established(); m.repos.mockResolvedValue([]) }],
    ['no provider', () => { established(); m.providers.mockResolvedValue([]) }],
    ['no task', () => { established(); m.tasks.mockResolvedValue({ items: [], nextCursor: null }) }],
  ])('goes to the Board on a first run (%s)', async (_n, setup) => {
    setup()
    renderHome()
    expect(await screen.findByText('BOARD')).toBeInTheDocument()
  })

  it('renders Home while the full task list is still pending, and starts it in the background', async () => {
    established()
    m.tasks.mockImplementation((_f: unknown, o: ListOpts) =>
      o?.limit === 1 ? Promise.resolve({ items: [{ id: 't' }], nextCursor: null }) : never())
    renderHome()
    expect(await screen.findByText('DASH')).toBeInTheDocument()
    expect(probeCalls().length).toBe(1)
    expect(sweepCalls().length).toBeGreaterThan(0)
    expect(m.agents).not.toHaveBeenCalled()
  })

  it('renders Home on an established install with unstaffed labels without fetching agents', async () => {
    established()
    renderHome()
    expect(await screen.findByText('DASH')).toBeInTheDocument()
    expect(m.agents).not.toHaveBeenCalled()
  })

  it('renders Home at once when the checklist was dismissed', () => {
    localStorage.setItem('board.onboarding.dismissed', 'true')
    renderHome()
    expect(screen.getByText('DASH')).toBeInTheDocument()
    expect(m.repos).not.toHaveBeenCalled()
    expect(m.providers).not.toHaveBeenCalled()
    expect(probeCalls()).toHaveLength(0)
  })

  it.each(['/?task=t1', '/?review=1'])('renders Home at once for the deep link %s', (entry) => {
    renderHome(entry)
    expect(screen.getByText('DASH')).toBeInTheDocument()
    expect(m.repos).not.toHaveBeenCalled()
    expect(m.providers).not.toHaveBeenCalled()
    expect(probeCalls()).toHaveLength(0)
  })

  it.each([
    ['repos', () => m.repos.mockRejectedValue(new Error('boom'))],
    ['providers', () => m.providers.mockRejectedValue(new Error('boom'))],
    ['tasks probe', () => m.tasks.mockRejectedValue(new Error('boom'))],
  ])('renders Home when %s fails', async (_n, fail) => {
    established()
    fail()
    renderHome()
    expect(await screen.findByText('DASH')).toBeInTheDocument()
  })

  it('calls preload once at mount, while the decision is pending', () => {
    m.repos.mockImplementation(never)
    const preload = vi.fn().mockResolvedValue({})
    renderHome('/', preload)
    expect(screen.getByText('Loading…')).toBeInTheDocument()
    expect(preload).toHaveBeenCalledTimes(1)
  })
})
