// BoardPage bulk-action tests: select two cards, run a bulk action, assert
// api.tasks.bulk is called with the right (ids, action, opts) shape, and
// that a partial-failure response surfaces the error banner without
// clearing the selection.
import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest'
import { render, screen, waitFor, within, act } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { MemoryRouter, useLocation } from 'react-router-dom'
import BoardPage from './BoardPage'
import type { Task, Workflow } from '../api/client'
import { useTasksStore } from '../stores/tasks'
import { useWorkflowStore } from '../stores/workflow'
import { useReposStore } from '../stores/repos'

const bulkMock = vi.fn()
const costByTaskMock = vi.fn()
const tasksListMock = vi.fn()
const workflowsListMock = vi.fn()
const tasksGetMock = vi.fn()

vi.mock('../api/client', async () => {
  const actual = await vi.importActual<typeof import('../api/client')>('../api/client')
  return {
    ...actual,
    api: {
      tasks: {
        list: (...args: unknown[]) => tasksListMock(...args),
        get: (...args: unknown[]) => tasksGetMock(...args),
        bulk: (...args: unknown[]) => bulkMock(...args),
        setPaused: vi.fn(),
        setArchived: vi.fn(),
        update: vi.fn(),
        delete: vi.fn(),
      },
      workflows: { list: (...args: unknown[]) => workflowsListMock(...args) },
      repos: { list: vi.fn().mockResolvedValue([]) },
      templates: { list: vi.fn().mockResolvedValue([]) },
      dashboard: { costByTask: (...args: unknown[]) => costByTaskMock(...args) },
      // OnboardingChecklist (rendered by BoardPage) calls these on mount.
      providerConfigs: { list: vi.fn().mockResolvedValue([]) },
      agents: { list: vi.fn().mockResolvedValue([]) },
      health: { providers: vi.fn().mockResolvedValue({ checks: [] }) },
    },
  }
})

// wsOnHandler captures the handler BoardPage registers via wsClient.on so
// tests can simulate incoming WS events without a real socket.
let wsOnHandler: ((event: { type: string; payload: unknown }) => void) | null = null
// wsStatusHandler captures the handler BoardPage registers via
// wsClient.onStatusChange so tests can simulate connect/disconnect.
let wsStatusHandler: ((status: 'connecting' | 'open' | 'closed') => void) | null = null

vi.mock('../api/ws', () => ({
  wsClient: {
    on: vi.fn((h: (event: { type: string; payload: unknown }) => void) => {
      wsOnHandler = h
      return () => {}
    }),
    onStatusChange: vi.fn((h: (status: 'connecting' | 'open' | 'closed') => void) => {
      wsStatusHandler = h
      return () => {}
    }),
    getStatus: vi.fn(() => 'open'),
    subscribeTask: vi.fn(),
    unsubscribeTask: vi.fn(),
  },
}))

function task(overrides: Partial<Task> = {}): Task {
  return {
    id: overrides.id ?? 'task-1',
    title: overrides.title ?? 'Task one',
    description: '',
    type: 'feature',
    label: 'todo',
    repo_id: 'r1',
    workflow_id: 'wf',
    created_at: new Date().toISOString(),
    updated_at: new Date().toISOString(),
    ...overrides,
  }
}

function workflow(): Workflow {
  return {
    id: 'wf',
    name: 'Default',
    description: '',
    labels: [
      { id: 'l1', workflow_id: 'wf', name: 'todo', color: '#000', sort_order: 0, agent_ignore: 0, is_terminal: 0, create_pr: 0, wip_limit: null, wip_limit_hard: 0, verify_mode: 'inherit', verify_command: '' },
      { id: 'l2', workflow_id: 'wf', name: 'doing', color: '#000', sort_order: 1, agent_ignore: 0, is_terminal: 0, create_pr: 0, wip_limit: null, wip_limit_hard: 0, verify_mode: 'inherit', verify_command: '' },
    ],
    transitions: [],
    created_at: new Date().toISOString(),
    updated_at: new Date().toISOString(),
  }
}

function seedStores(tasks: Task[]) {
  // BoardPage's mount effects call fetchTasks()/fetchWorkflows()/fetchRepos(),
  // which overwrite any pre-seeded zustand state with whatever the mocked
  // api.* calls resolve — so the fixtures need to flow through those mocks,
  // not just through .setState() before render.
  tasksListMock.mockResolvedValue({ items: tasks, nextCursor: null })
  workflowsListMock.mockResolvedValue([workflow()])
  useTasksStore.setState({ tasks: [], loading: false, error: null })
  useWorkflowStore.setState({
    workflows: [],
    loading: false,
    selectedId: 'wf',
  })
  useReposStore.setState({ repos: [], loading: false, error: null })
}

async function selectTwoCards(user: ReturnType<typeof userEvent.setup>) {
  // BoardPage kicks off tasks.fetch() on mount, which sets loading: true
  // until the mocked api.tasks.list() resolves — wait for the cards to
  // actually mount before trying to select them.
  const checkboxes = await screen.findAllByTitle('Select for bulk actions')
  await user.click(checkboxes[0])
  await user.click(checkboxes[1])
}

describe('BoardPage bulk actions', () => {
  beforeEach(() => {
    bulkMock.mockReset()
    costByTaskMock.mockReset().mockResolvedValue([])
    tasksListMock.mockReset()
    workflowsListMock.mockReset()
    seedStores([task({ id: 'task-1', title: 'Task one' }), task({ id: 'task-2', title: 'Task two' })])
  })

  it('selecting two cards and clicking Pause calls api.tasks.bulk with the selected ids', async () => {
    bulkMock.mockResolvedValue({ results: [{ id: 'task-1', ok: true }, { id: 'task-2', ok: true }] })
    const user = userEvent.setup()

    render(
      <MemoryRouter>
        <BoardPage />
      </MemoryRouter>,
    )

    await selectTwoCards(user)
    expect(screen.getByText('2 selected')).toBeInTheDocument()

    await user.click(screen.getByRole('button', { name: 'Pause' }))

    await waitFor(() => {
      expect(bulkMock).toHaveBeenCalledWith(expect.arrayContaining(['task-1', 'task-2']), 'pause', undefined)
    })
    const [ids] = bulkMock.mock.calls[0]
    expect(ids).toHaveLength(2)
  })

  it('selecting two cards and clicking Archive calls api.tasks.bulk with action "archive"', async () => {
    bulkMock.mockResolvedValue({ results: [{ id: 'task-1', ok: true }, { id: 'task-2', ok: true }] })
    const user = userEvent.setup()

    render(
      <MemoryRouter>
        <BoardPage />
      </MemoryRouter>,
    )

    await selectTwoCards(user)
    // Two buttons match /Archive/: the filter-bar "Archived" toggle and
    // the bulk-toolbar "Archive" action — match the exact bulk-action
    // label to disambiguate.
    await user.click(screen.getByRole('button', { name: 'Archive' }))

    await waitFor(() => {
      expect(bulkMock).toHaveBeenCalledWith(expect.arrayContaining(['task-1', 'task-2']), 'archive', undefined)
    })
  })

  it('shows the server refusal when bulk archive skips a task with a live run', async () => {
    const msg = 'a run is currently active on this task; cancel the run before archiving it'
    bulkMock.mockResolvedValue({
      results: [
        { id: 'task-1', ok: false, error: msg },
        { id: 'task-2', ok: true },
      ],
    })
    const user = userEvent.setup()

    render(
      <MemoryRouter>
        <BoardPage />
      </MemoryRouter>,
    )

    await selectTwoCards(user)
    await user.click(screen.getByRole('button', { name: 'Archive' }))

    await waitFor(() => {
      expect(screen.getByText(new RegExp('1 of 2 failed: ' + msg))).toBeInTheDocument()
    })
  })

  it('using the "Move to…" select calls api.tasks.bulk with action "move" and the chosen label', async () => {
    bulkMock.mockResolvedValue({ results: [{ id: 'task-1', ok: true }, { id: 'task-2', ok: true }] })
    const user = userEvent.setup()

    render(
      <MemoryRouter>
        <BoardPage />
      </MemoryRouter>,
    )

    await selectTwoCards(user)
    const moveSelect = screen.getByDisplayValue('Move to…')
    await user.selectOptions(moveSelect, 'doing')

    await waitFor(() => {
      expect(bulkMock).toHaveBeenCalledWith(expect.arrayContaining(['task-1', 'task-2']), 'move', { to_label: 'doing' })
    })
  })

  it('shows the failure banner and keeps the selection when a bulk result has a failure', async () => {
    bulkMock.mockResolvedValue({
      results: [
        { id: 'task-1', ok: true },
        { id: 'task-2', ok: false, error: 'boom' },
      ],
    })
    const user = userEvent.setup()

    render(
      <MemoryRouter>
        <BoardPage />
      </MemoryRouter>,
    )

    await selectTwoCards(user)
    await user.click(screen.getByRole('button', { name: 'Pause' }))

    await waitFor(() => {
      expect(screen.getByText(/1 of 2 failed: boom/)).toBeInTheDocument()
    })
    // Selection is NOT cleared on partial failure.
    expect(screen.getByText('2 selected')).toBeInTheDocument()
  })
})

describe('BoardPage task.created_bulk handling', () => {
  beforeEach(() => {
    bulkMock.mockReset()
    costByTaskMock.mockReset().mockResolvedValue([])
    tasksListMock.mockReset()
    workflowsListMock.mockReset()
    wsOnHandler = null
    seedStores([task({ id: 'task-1', title: 'Task one' })])
  })

  it('a single task.created_bulk event triggers exactly one task list refresh, not one fetch per id', async () => {
    render(
      <MemoryRouter>
        <BoardPage />
      </MemoryRouter>,
    )

    await waitFor(() => {
      expect(wsOnHandler).not.toBeNull()
    })
    // Mount's own fetchTasks() call.
    const callsAfterMount = tasksListMock.mock.calls.length
    expect(callsAfterMount).toBeGreaterThan(0)

    tasksListMock.mockResolvedValue({
      items: [task({ id: 'task-1' }), task({ id: 'task-2' }), task({ id: 'task-3' })],
      nextCursor: null,
    })

    wsOnHandler!({
      type: 'task.created_bulk',
      payload: { repo_id: 'r1', source: 'github', count: 2, ids: ['task-2', 'task-3'] },
    })

    await waitFor(() => {
      expect(tasksListMock.mock.calls.length).toBe(callsAfterMount + 1)
    })
    await waitFor(() => {
      expect(useTasksStore.getState().tasks.map((t) => t.id)).toEqual(
        expect.arrayContaining(['task-1', 'task-2', 'task-3']),
      )
    })
  })

  it('a resync event (dropped WS events or reconnect) refetches the board once', async () => {
    render(
      <MemoryRouter>
        <BoardPage />
      </MemoryRouter>,
    )

    await waitFor(() => {
      expect(wsOnHandler).not.toBeNull()
    })
    const callsAfterMount = tasksListMock.mock.calls.length

    tasksListMock.mockResolvedValue({
      items: [task({ id: 'task-1' }), task({ id: 'task-9', title: 'Missed' })],
      nextCursor: null,
    })

    wsOnHandler!({ type: 'resync', payload: {} })

    await waitFor(() => {
      expect(tasksListMock.mock.calls.length).toBe(callsAfterMount + 1)
    })
    await waitFor(() => {
      expect(useTasksStore.getState().tasks.map((t) => t.id)).toContain('task-9')
    })
  })
})

// Regression guard for #249 — runningTaskIds was dead state and the "Agent
// running" pulse dot never rendered. These tests drive the board through
// real task.agent_started / task.agent_done WS events (captured via the
// wsClient.on mock) and through the active_agent_run_id seed path.
describe('BoardPage running indicator (#249)', () => {
  beforeEach(() => {
    bulkMock.mockReset()
    costByTaskMock.mockReset().mockResolvedValue([])
    tasksListMock.mockReset()
    workflowsListMock.mockReset()
    tasksGetMock.mockReset()
    wsOnHandler = null
    wsStatusHandler = null
  })

  it('shows the running dot after task.agent_started and clears it after task.agent_done', async () => {
    seedStores([task({ id: 'task-1', title: 'Task one' })])

    render(
      <MemoryRouter>
        <BoardPage />
      </MemoryRouter>,
    )

    await waitFor(() => expect(wsOnHandler).not.toBeNull())
    expect(screen.queryByTitle('Agent running')).not.toBeInTheDocument()

    wsOnHandler!({
      type: 'task.agent_started',
      payload: { task_id: 'task-1', run_id: 'r1', agent_name: 'a' },
    })

    expect(await screen.findByTitle('Agent running')).toBeInTheDocument()

    wsOnHandler!({
      type: 'task.agent_done',
      payload: { task_id: 'task-1', run_id: 'r1', status: 'success' },
    })

    await waitFor(() => {
      expect(screen.queryByTitle('Agent running')).not.toBeInTheDocument()
    })
  })

  it('seeds the running dot from active_agent_run_id on load, without any WS event', async () => {
    seedStores([task({ id: 'task-1', title: 'Task one', active_agent_run_id: 'run-9', active_run_status: 'running' })])

    render(
      <MemoryRouter>
        <BoardPage />
      </MemoryRouter>,
    )

    expect(await screen.findByTitle('Agent running')).toBeInTheDocument()
  })

  it('shows "Needs you" instead of the running dot for a waiting_human active run', async () => {
    seedStores([task({ id: 'task-1', title: 'Task one', active_agent_run_id: 'run-9', active_run_status: 'waiting_human' })])

    render(
      <MemoryRouter>
        <BoardPage />
      </MemoryRouter>,
    )

    expect(await screen.findByText('Needs you')).toBeInTheDocument()
    expect(screen.queryByTitle('Agent running')).not.toBeInTheDocument()
  })

  it('clears the running dot when the WS connection drops', async () => {
    seedStores([task({ id: 'task-1', title: 'Task one' })])

    render(
      <MemoryRouter>
        <BoardPage />
      </MemoryRouter>,
    )

    await waitFor(() => expect(wsOnHandler).not.toBeNull())
    await waitFor(() => expect(wsStatusHandler).not.toBeNull())

    wsOnHandler!({
      type: 'task.agent_started',
      payload: { task_id: 'task-1', run_id: 'r1', agent_name: 'a' },
    })
    expect(await screen.findByTitle('Agent running')).toBeInTheDocument()

    wsStatusHandler!('closed')

    await waitFor(() => {
      expect(screen.queryByTitle('Agent running')).not.toBeInTheDocument()
    })
  })

  // Regression guard for the review finding on #249: human-initiated moves
  // (drag-and-drop, Approve/Reject) go through workflow.Engine.Transition,
  // which clears active_agent_run_id server-side and publishes
  // task.label_changed — but never publishes task.agent_done. Without an
  // explicit handler for task.label_changed, a task dragged off its running
  // label left the pulse dot stuck.
  it('clears the running dot on task.label_changed even without an agent_done event', async () => {
    seedStores([task({ id: 'task-1', title: 'Task one' })])
    // The task.label_changed handler also does an api.tasks.get() refetch —
    // stub it to resolve the moved task with active_agent_run_id cleared,
    // matching what the real server does.
    tasksGetMock.mockResolvedValue(task({ id: 'task-1', label: 'doing', active_agent_run_id: null }))

    render(
      <MemoryRouter>
        <BoardPage />
      </MemoryRouter>,
    )

    await waitFor(() => expect(wsOnHandler).not.toBeNull())

    wsOnHandler!({
      type: 'task.agent_started',
      payload: { task_id: 'task-1', run_id: 'r1', agent_name: 'a' },
    })
    expect(await screen.findByTitle('Agent running')).toBeInTheDocument()

    // Task is dragged/moved to another label while the agent is still
    // "running" from the frontend's point of view — no agent_done fires.
    wsOnHandler!({
      type: 'task.label_changed',
      payload: { task_id: 'task-1', from: 'todo', to: 'doing', note: '' },
    })

    await waitFor(() => {
      expect(screen.queryByTitle('Agent running')).not.toBeInTheDocument()
    })
  })
})

// issue #350 — a burst of task.label_changed/task.created/task.git_state_changed/
// task.pr_mergeable_changed events used to fan out into one `api.tasks.get`
// call per event; these assert the debounce/coalesce behavior instead:
// small bursts (<= threshold) still do individual gets, once the trailing
// debounce window elapses, but larger bursts fall back to a single list
// refresh.
describe('BoardPage WS refetch coalescing (#350)', () => {
  beforeEach(() => {
    vi.useFakeTimers()
    bulkMock.mockReset()
    costByTaskMock.mockReset().mockResolvedValue([])
    tasksListMock.mockReset()
    workflowsListMock.mockReset()
    tasksGetMock.mockReset()
    wsOnHandler = null
  })

  afterEach(() => {
    vi.useRealTimers()
  })

  it('does not call api.tasks.get immediately — it waits for the debounce window', async () => {
    seedStores([task({ id: 'task-1', title: 'Task one' })])
    tasksGetMock.mockResolvedValue(task({ id: 'task-1', label: 'doing' }))

    render(
      <MemoryRouter>
        <BoardPage />
      </MemoryRouter>,
    )

    await vi.waitFor(() => expect(wsOnHandler).not.toBeNull())

    wsOnHandler!({
      type: 'task.label_changed',
      payload: { task_id: 'task-1', from: 'todo', to: 'doing', note: '' },
    })

    expect(tasksGetMock).not.toHaveBeenCalled()

    await vi.advanceTimersByTimeAsync(250)

    expect(tasksGetMock).toHaveBeenCalledWith('task-1')
  })

  it('task.updated with an id-only payload refetches instead of replacing the stored task with a stub', async () => {
    seedStores([task({ id: 'task-1', title: 'Task one', label: 'todo' })])
    tasksGetMock.mockResolvedValue(task({ id: 'task-1', title: 'Task one', label: 'todo' }))

    render(
      <MemoryRouter>
        <BoardPage />
      </MemoryRouter>,
    )

    await vi.waitFor(() => expect(wsOnHandler).not.toBeNull())
    await vi.waitFor(() => expect(useTasksStore.getState().tasks).toHaveLength(1))

    wsOnHandler!({ type: 'task.updated', payload: { id: 'task-1' } })

    // The stored task is untouched synchronously (no stub upsert)...
    const stored = useTasksStore.getState().tasks.find(t => t.id === 'task-1')
    expect(stored?.title).toBe('Task one')
    expect(stored?.label).toBe('todo')
    expect(tasksGetMock).not.toHaveBeenCalled()

    // ...and the debounced refetch fetches the full task.
    await vi.advanceTimersByTimeAsync(250)
    expect(tasksGetMock).toHaveBeenCalledWith('task-1')
    const after = useTasksStore.getState().tasks.find(t => t.id === 'task-1')
    expect(after?.title).toBe('Task one')
  })

  it('a small burst of distinct task ids (at/under the threshold) coalesces into one get per id, not one per event', async () => {
    seedStores([
      task({ id: 'task-1', title: 'Task one' }),
      task({ id: 'task-2', title: 'Task two' }),
    ])
    tasksGetMock.mockImplementation((id: string) => Promise.resolve(task({ id })))

    render(
      <MemoryRouter>
        <BoardPage />
      </MemoryRouter>,
    )

    await vi.waitFor(() => expect(wsOnHandler).not.toBeNull())

    // Two events referencing the same task id within one debounce window —
    // should still only need one get for that id once flushed (Set
    // dedupes), plus one for the second, distinct id.
    wsOnHandler!({
      type: 'task.label_changed',
      payload: { task_id: 'task-1', from: 'todo', to: 'doing', note: '' },
    })
    wsOnHandler!({
      type: 'task.git_state_changed',
      payload: { task_id: 'task-1', git_state: 'pushed' },
    })
    wsOnHandler!({
      type: 'task.pr_mergeable_changed',
      payload: { task_id: 'task-2', pr_mergeable: true },
    })

    await vi.advanceTimersByTimeAsync(250)

    expect(tasksGetMock).toHaveBeenCalledTimes(2)
    expect(tasksGetMock).toHaveBeenCalledWith('task-1')
    expect(tasksGetMock).toHaveBeenCalledWith('task-2')
  })

  it('a burst above the coalesce threshold does one list refresh instead of N individual gets', async () => {
    const tasks = Array.from({ length: 5 }, (_, i) => task({ id: `task-${i}`, title: `Task ${i}` }))
    seedStores(tasks)

    render(
      <MemoryRouter>
        <BoardPage />
      </MemoryRouter>,
    )

    await vi.waitFor(() => expect(wsOnHandler).not.toBeNull())

    const callsAfterMount = tasksListMock.mock.calls.length

    for (const t of tasks) {
      wsOnHandler!({
        type: 'task.label_changed',
        payload: { task_id: t.id, from: 'todo', to: 'doing', note: '' },
      })
    }

    await vi.advanceTimersByTimeAsync(250)

    expect(tasksGetMock).not.toHaveBeenCalled()
    expect(tasksListMock.mock.calls.length).toBe(callsAfterMount + 1)
  })
})

// issue #350 — a burst of simultaneous task.agent_done events used to
// trigger one GET /dashboard/cost-by-task per event; assert it's debounced
// into a single rollup fetch.
describe('BoardPage cost rollup debounce (#350)', () => {
  beforeEach(() => {
    vi.useFakeTimers()
    bulkMock.mockReset()
    costByTaskMock.mockReset().mockResolvedValue([])
    tasksListMock.mockReset()
    workflowsListMock.mockReset()
    tasksGetMock.mockReset().mockResolvedValue(task({ id: 'task-1' }))
    wsOnHandler = null
  })

  afterEach(() => {
    vi.useRealTimers()
  })

  it('coalesces a burst of task.agent_done events into a single cost-by-task refetch', async () => {
    seedStores([
      task({ id: 'task-1', title: 'Task one' }),
      task({ id: 'task-2', title: 'Task two' }),
      task({ id: 'task-3', title: 'Task three' }),
    ])

    render(
      <MemoryRouter>
        <BoardPage />
      </MemoryRouter>,
    )

    await vi.waitFor(() => expect(wsOnHandler).not.toBeNull())

    const callsAfterMount = costByTaskMock.mock.calls.length

    for (const id of ['task-1', 'task-2', 'task-3']) {
      wsOnHandler!({
        type: 'task.agent_done',
        payload: { task_id: id, run_id: `r-${id}`, status: 'success' },
      })
    }

    // Not yet — still within the debounce window.
    expect(costByTaskMock.mock.calls.length).toBe(callsAfterMount)

    await vi.advanceTimersByTimeAsync(250)

    expect(costByTaskMock.mock.calls.length).toBe(callsAfterMount + 1)
  })
})

function LocationProbe() {
  const loc = useLocation()
  return <div data-testid="loc">{loc.pathname + loc.search}</div>
}

describe('BoardPage URL-persisted filters', () => {
  beforeEach(() => {
    costByTaskMock.mockReset().mockResolvedValue([])
    tasksListMock.mockReset()
    workflowsListMock.mockReset()
    seedStores([
      task({ id: 'task-1', title: 'Alpha thing', type: 'feature' }),
      task({ id: 'task-2', title: 'Beta thing', type: 'bug' }),
    ])
  })

  it('restores the search and type filters from the URL', async () => {
    render(
      <MemoryRouter initialEntries={['/board?q=beta&type=bug']}>
        <BoardPage />
      </MemoryRouter>,
    )
    expect(await screen.findByText('Beta thing')).toBeInTheDocument()
    expect(screen.queryByText('Alpha thing')).not.toBeInTheDocument()
    expect(screen.getByPlaceholderText('Search tasks…')).toHaveValue('beta')
    expect(screen.getByDisplayValue('bug')).toBeInTheDocument()
  })

  it('writes filter changes to the URL with replace and clears them', async () => {
    const user = userEvent.setup()
    render(
      <MemoryRouter initialEntries={['/board']}>
        <BoardPage />
        <LocationProbe />
      </MemoryRouter>,
    )
    await screen.findByText('Alpha thing')

    await user.type(screen.getByPlaceholderText('Search tasks…'), 'alp')
    await user.selectOptions(screen.getByDisplayValue('All types'), 'feature')
    expect(screen.getByTestId('loc')).toHaveTextContent('/board?q=alp&type=feature')
    expect(screen.queryByText('Beta thing')).not.toBeInTheDocument()

    await user.click(screen.getByRole('button', { name: 'Clear filters' }))
    expect(screen.getByTestId('loc')).toHaveTextContent(/^\/board$/)
    expect(await screen.findByText('Beta thing')).toBeInTheDocument()
  })
})

describe('BoardPage on phone', () => {
  const origMM = window.matchMedia
  beforeEach(() => {
    window.matchMedia = ((q: string) => ({
      matches: true, media: q, addEventListener: vi.fn(), removeEventListener: vi.fn(),
    })) as unknown as typeof window.matchMedia
    window.innerWidth = 400
    costByTaskMock.mockReset().mockResolvedValue([{ task_id: 'task-1', cost_usd: 1.5 }])
    tasksListMock.mockReset()
    workflowsListMock.mockReset()
    seedStores([
      task({ id: 'task-1', title: 'Alpha thing', type: 'feature' }),
      task({ id: 'task-2', title: 'Beta thing', type: 'bug' }),
    ])
  })
  afterEach(() => {
    window.matchMedia = origMM
    window.innerWidth = 1024
  })

  function renderAt(url: string) {
    return render(
      <MemoryRouter initialEntries={[url]}>
        <BoardPage />
        <LocationProbe />
      </MemoryRouter>,
    )
  }

  it('shows the active filter count on the Filters button', async () => {
    renderAt('/board?type=bug&archived=1')
    const btn = await screen.findByRole('button', { name: 'Filters, 2 active' })
    expect(within(btn).getByTestId('filter-count-badge')).toHaveTextContent('2')
  })

  it('has a plain Filters button without a badge when nothing is active', async () => {
    renderAt('/board')
    expect(await screen.findByRole('button', { name: 'Filters' })).toBeInTheDocument()
    expect(screen.queryByTestId('filter-count-badge')).not.toBeInTheDocument()
  })

  it('filters through the sheet, clears, and closes with Escape', async () => {
    const user = userEvent.setup()
    renderAt('/board')
    await screen.findByText('Alpha thing')
    await user.click(screen.getByRole('button', { name: 'Filters' }))
    const dialog = screen.getByRole('dialog', { name: 'Board filters' })
    await user.selectOptions(within(dialog).getByLabelText('Type'), 'feature')
    expect(screen.getByTestId('loc')).toHaveTextContent('/board?type=feature')
    await user.click(within(dialog).getByRole('button', { name: 'Clear filters' }))
    expect(screen.getByTestId('loc')).toHaveTextContent(/^\/board$/)
    await user.click(screen.getByRole('button', { name: 'Filters' }))
    await user.keyboard('{Escape}')
    expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
  })

  it('makes the workflow picker the heading', async () => {
    renderAt('/board')
    expect(await screen.findByLabelText('Workflow')).toBeInTheDocument()
    expect(screen.queryByText('Workflow:')).not.toBeInTheDocument()
  })

  it('expands search from an icon, collapses on blur when empty', async () => {
    const user = userEvent.setup()
    renderAt('/board')
    await screen.findByText('Alpha thing')
    expect(screen.queryByPlaceholderText('Search tasks…')).not.toBeInTheDocument()
    await user.click(screen.getByRole('button', { name: 'Search tasks' }))
    const input = screen.getByPlaceholderText('Search tasks…')
    expect(input).toHaveFocus()
    await user.tab()
    expect(screen.queryByPlaceholderText('Search tasks…')).not.toBeInTheDocument()
  })

  it('keeps search expanded while a query is set', async () => {
    renderAt('/board?q=alp')
    expect(await screen.findByPlaceholderText('Search tasks…')).toHaveValue('alp')
  })

  it('has an icon-only condensed toggle', async () => {
    const user = userEvent.setup()
    renderAt('/board')
    const btn = await screen.findByRole('button', { name: 'Switch to condensed view' })
    expect(btn).toHaveAttribute('aria-pressed', 'false')
    await user.click(btn)
    expect(screen.getByRole('button', { name: 'Switch to expanded view' })).toHaveAttribute('aria-pressed', 'true')
  })

  it('shows filtered cost only while filters are active', async () => {
    renderAt('/board')
    await screen.findByText('Alpha thing')
    expect(screen.queryByText(/Filtered cost/)).not.toBeInTheDocument()
  })

  it('shows filtered cost as small text under the chips when filtered', async () => {
    renderAt('/board?type=feature')
    expect(await screen.findByText('Filtered cost: $1.50')).toBeInTheDocument()
  })
})

describe('BoardPage repo filter with change-set children (ADR 0041)', () => {
  beforeEach(() => {
    costByTaskMock.mockReset().mockResolvedValue([])
    tasksListMock.mockReset()
    workflowsListMock.mockReset()
    seedStores([
      task({ id: 'p', title: 'Parent task', repo_id: 'r1', change_set_repo_count: 2 }),
      task({ id: 'c', title: 'Foreign child', repo_id: 'r2', parent_task_id: 'p', foreign_child: true }),
    ])
  })

  it('shows the parent under its primary repo only', async () => {
    render(<MemoryRouter initialEntries={['/board?repo=r1']}><BoardPage /></MemoryRouter>)
    expect(await screen.findByText('Parent task')).toBeInTheDocument()
    expect(screen.queryByText('Foreign child')).not.toBeInTheDocument()
  })

  it('shows the foreign child under its own repo only', async () => {
    render(<MemoryRouter initialEntries={['/board?repo=r2']}><BoardPage /></MemoryRouter>)
    expect(await screen.findByText('Foreign child')).toBeInTheDocument()
    expect(screen.queryByText('Parent task')).not.toBeInTheDocument()
  })
})

// Background refetches must not blank the board (discarding inline edits and
// scroll position); only the very first load shows Loading, and a failed first
// load shows the error with Retry.
describe('BoardPage load states', () => {
  beforeEach(() => {
    bulkMock.mockReset()
    costByTaskMock.mockReset().mockResolvedValue([])
    tasksListMock.mockReset()
    workflowsListMock.mockReset()
    tasksGetMock.mockReset()
    wsOnHandler = null
    seedStores([task({ id: 'task-1', title: 'Task one' }), task({ id: 'task-2', title: 'Task two' })])
    useTasksStore.setState({ loaded: false })
  })

  const renderBoard = () => render(<MemoryRouter><BoardPage /></MemoryRouter>)

  it('keeps the same card mounted while a background refetch is in flight', async () => {
    renderBoard()
    const before = await screen.findByText('Task one')
    await waitFor(() => expect(wsOnHandler).not.toBeNull())
    let resolveList: (v: unknown) => void = () => {}
    tasksListMock.mockReturnValue(new Promise((r) => { resolveList = r }))
    wsOnHandler!({ type: 'resync', payload: {} })
    await waitFor(() => expect(useTasksStore.getState().loading).toBe(true))
    expect(screen.queryByText('Loading…')).toBeNull()
    expect(screen.getByText('Task one')).toBe(before)
    resolveList({ items: [task({ id: 'task-1', title: 'Task one' })], nextCursor: null })
    await waitFor(() => expect(useTasksStore.getState().loading).toBe(false))
    expect(screen.getByText('Task one')).toBe(before)
  })

  it('a failed first load shows the error with Retry, and Retry refetches', async () => {
    tasksListMock.mockRejectedValueOnce(new Error('offline'))
    const user = userEvent.setup()
    renderBoard()
    expect(await screen.findByRole('alert')).toHaveTextContent(/offline/)
    expect(screen.queryByText(/No workflow configured/)).toBeNull()
    tasksListMock.mockResolvedValue({ items: [task({ id: 'task-1', title: 'Task one' })], nextCursor: null })
    await user.click(screen.getByRole('button', { name: 'Retry' }))
    expect(await screen.findByText('Task one')).toBeInTheDocument()
  })

  it('a later failed refetch keeps the cards and offers Retry', async () => {
    renderBoard()
    await screen.findByText('Task one')
    await waitFor(() => expect(wsOnHandler).not.toBeNull())
    tasksListMock.mockRejectedValue(new Error('flaky'))
    wsOnHandler!({ type: 'resync', payload: {} })
    expect(await screen.findByRole('button', { name: 'Retry' })).toBeInTheDocument()
    expect(screen.getByText('Task one')).toBeInTheDocument()
  })

  it('task.deleted removes the card', async () => {
    renderBoard()
    await screen.findByText('Task two')
    await waitFor(() => expect(wsOnHandler).not.toBeNull())
    act(() => wsOnHandler!({ type: 'task.deleted', payload: { id: 'task-2' } }))
    await waitFor(() => expect(screen.queryByText('Task two')).toBeNull())
    expect(screen.getByText('Task one')).toBeInTheDocument()
  })
})

// Summary rows (GET /tasks?view=summary) carry no description/agent_notes.
function summaryRow(overrides: Partial<Task> = {}) {
  const t = task(overrides) as Partial<Task>
  delete t.description
  return t as Task
}

describe('BoardPage with summary rows', () => {
  beforeEach(() => {
    costByTaskMock.mockReset().mockResolvedValue([])
    tasksListMock.mockReset()
    workflowsListMock.mockReset()
    tasksGetMock.mockReset()
    workflowsListMock.mockResolvedValue([workflow()])
    useTasksStore.setState({ tasks: [], loading: false, error: null })
    useWorkflowStore.setState({ workflows: [], loading: false, selectedId: 'wf' })
    useReposStore.setState({ repos: [], loading: false, error: null })
  })

  it('requests the summary view for the board sweep', async () => {
    tasksListMock.mockResolvedValue({ items: [summaryRow({ id: 'a', title: 'Alpha' })], nextCursor: null })
    render(<MemoryRouter><BoardPage /></MemoryRouter>)
    await screen.findByText('Alpha')
    expect(tasksListMock.mock.calls[0][0]).toMatchObject({ view: 'summary' })
  })

  it('finds a task by a word that only appears in its description (server-side q)', async () => {
    const rows = [summaryRow({ id: 'a', title: 'Alpha' }), summaryRow({ id: 'b', title: 'Beta' })]
    tasksListMock.mockImplementation(async (filters?: { q?: string }) => {
      if (filters?.q === 'zebra') return { items: [rows[1]], nextCursor: null }
      return { items: rows, nextCursor: null }
    })
    const user = userEvent.setup()
    render(<MemoryRouter><BoardPage /></MemoryRouter>)
    await screen.findByText('Alpha')
    await user.type(screen.getByPlaceholderText('Search tasks…'), 'zebra')
    await waitFor(() => expect(screen.queryByText('Alpha')).not.toBeInTheDocument())
    expect(await screen.findByText('Beta')).toBeInTheDocument()
  })

  it('ignores a late answer for an older search term', async () => {
    const rows = [summaryRow({ id: 'a', title: 'Alpha' }), summaryRow({ id: 'b', title: 'Beta' })]
    let resolveOld: ((v: unknown) => void) | undefined
    tasksListMock.mockImplementation((filters?: { q?: string }) => {
      if (filters?.q === 'zeb') return new Promise((res) => { resolveOld = res })
      if (filters?.q === 'zebr') return Promise.resolve({ items: [rows[1]], nextCursor: null })
      return Promise.resolve({ items: rows, nextCursor: null })
    })
    const user = userEvent.setup()
    render(<MemoryRouter><BoardPage /></MemoryRouter>)
    await screen.findByText('Alpha')
    const input = screen.getByPlaceholderText('Search tasks…')
    await user.type(input, 'zeb')
    await waitFor(() => expect(resolveOld).toBeDefined())
    await user.type(input, 'r')
    expect(await screen.findByText('Beta')).toBeInTheDocument()
    // The stale "zeb" answer (which would match only Alpha) lands late and must not win.
    act(() => resolveOld!({ items: [rows[0]], nextCursor: null }))
    await new Promise((r) => setTimeout(r, 20))
    expect(screen.queryByText('Alpha')).not.toBeInTheDocument()
    expect(screen.getByText('Beta')).toBeInTheDocument()
  })

  it('duplicating a summary card loads the full task and prefills the description', async () => {
    tasksListMock.mockResolvedValue({ items: [summaryRow({ id: 'a', title: 'Alpha' })], nextCursor: null })
    tasksGetMock.mockResolvedValue(task({ id: 'a', title: 'Alpha', description: 'the real body' }))
    const user = userEvent.setup()
    render(<MemoryRouter><BoardPage /></MemoryRouter>)
    await screen.findByText('Alpha')
    await user.click(screen.getAllByTitle(/Duplicate/)[0])
    expect(await screen.findByDisplayValue('the real body')).toBeInTheDocument()
    expect(tasksGetMock).toHaveBeenCalledWith('a')
  })

  it('does not open the duplicate modal when the full load fails', async () => {
    tasksListMock.mockResolvedValue({ items: [summaryRow({ id: 'a', title: 'Alpha' })], nextCursor: null })
    tasksGetMock.mockRejectedValue(new Error('boom'))
    const user = userEvent.setup()
    render(<MemoryRouter><BoardPage /></MemoryRouter>)
    await screen.findByText('Alpha')
    await user.click(screen.getAllByTitle(/Duplicate/)[0])
    await waitFor(() => expect(tasksGetMock).toHaveBeenCalled())
    expect(screen.queryByPlaceholderText('Additional context for the agent (optional)')).not.toBeInTheDocument()
  })
})
