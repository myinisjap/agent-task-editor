// TaskDetailPage tab-switching tests: default tab is Overview; clicking
// Logs/Diff mounts RunLogPane/DiffReviewPane (identified via the
// data-testid hooks added to those components for testability) and hides
// the other tabs' content.
import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest'
import { render, screen, waitFor, within, act } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { MemoryRouter, Routes, Route, useNavigate } from 'react-router-dom'
import TaskDetailPage from './TaskDetailPage'
import { ApiError, type Task, type Workflow, type AgentRun } from '../api/client'

vi.mock('../api/client', async () => {
  const actual = await vi.importActual<typeof import('../api/client')>('../api/client')
  return {
    ...actual,
    api: {
      tasks: {
        get: vi.fn(),
        runs: vi.fn(),
        listLabelHistory: vi.fn().mockResolvedValue([]),
        sourceComments: vi.fn().mockResolvedValue([]),
        humanDecisions: vi.fn().mockResolvedValue([]),
        subtasks: vi.fn().mockResolvedValue([]),
        dependencies: vi.fn().mockResolvedValue({ blocked_by: [], blocking: [], blocked_by_count: 0, blocking_count: 0 }),
        reviewComments: vi.fn().mockResolvedValue([]),
        diff: vi.fn().mockResolvedValue({ branch: 'main', diff: '', head_sha: '' }),
        diffHead: vi.fn().mockResolvedValue({ branch: 'main', head_sha: '', branch_gone: false }),
        verifications: vi.fn().mockResolvedValue([]),
        reviewBrief: vi.fn().mockResolvedValue({ human_gate: false }),
        autonomyDecision: vi.fn().mockRejectedValue(new Error('404')),
        setAlwaysAsk: vi.fn(),
        cancelRun: vi.fn().mockResolvedValue({ status: 'cancelled', run_id: 'run-pending' }),
        runLogs: vi.fn().mockResolvedValue({ items: [], hasMore: false, prevCursor: null }),
        approve: vi.fn(),
        reject: vi.fn(),
        previews: vi.fn().mockResolvedValue({ capture: null }),
        intakeCheck: vi.fn().mockRejectedValue(new Error('404')),
      },
      workflows: {
        get: vi.fn(),
      },
      design: {
        get: vi.fn().mockRejectedValue(new Error('no design revisions')),
        revisions: vi.fn().mockResolvedValue([]),
        revision: vi.fn(),
        links: vi.fn().mockResolvedValue({ based_on: [], follow_ups: [] }),
        fetchFileText: vi.fn(),
        fetchFileBlob: vi.fn(),
      },
      intakeAssistant: {
        get: vi.fn().mockResolvedValue({ enabled: false, auto_check: true, provider_config_id: null }),
      },
      repos: {
        list: vi.fn().mockResolvedValue([]),
        createLesson: vi.fn(),
      },
      agents: {
        list: vi.fn().mockResolvedValue([]),
      },
      github: {
        authStatus: vi.fn().mockResolvedValue({ authed: true, note: '' }),
      },
    },
  }
})

// TaskDetailPage renders several child components (SubtasksPanel,
// DependenciesPanel) that also register their own wsClient.on() handlers, so
// capturing only "the last registered handler" (as a single module-level
// variable) is unreliable — whichever component mounts/re-renders last wins,
// not necessarily TaskDetailPage's own handler. Instead, track every
// registered handler and broadcast simulated events to all of them, exactly
// as the real wsClient would. Each handler is expected to ignore events it
// doesn't recognize, so this mirrors production behavior.
const wsHandlers = new Set<(event: { type: string; payload: Record<string, unknown> }) => void>()
const wsUnsubscribe = vi.fn()
const wsSubscribeTask = vi.fn()
const wsUnsubscribeTask = vi.fn()

function fireWsEvent(event: { type: string; payload: Record<string, unknown> }) {
  for (const h of wsHandlers) h(event)
}

vi.mock('../api/ws', () => ({
  wsClient: {
    on: vi.fn((h: (event: { type: string; payload: Record<string, unknown> }) => void) => {
      wsHandlers.add(h)
      return () => {
        wsHandlers.delete(h)
        wsUnsubscribe()
      }
    }),
    subscribeTask: (...args: unknown[]) => wsSubscribeTask(...args),
    unsubscribeTask: (...args: unknown[]) => wsUnsubscribeTask(...args),
  },
}))

import { api } from '../api/client'

function task(overrides: Partial<Task> = {}): Task {
  return {
    id: 'task-1',
    title: 'A detailed task',
    description: 'Some description',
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
    ],
    transitions: [],
    created_at: new Date().toISOString(),
    updated_at: new Date().toISOString(),
  }
}

function run(overrides: Partial<AgentRun> = {}): AgentRun {
  return {
    id: 'run-1',
    task_id: 'task-1',
    agent_config_id: 'a1',
    status: 'completed',
    created_at: new Date().toISOString(),
    ...overrides,
  }
}

function renderPage(taskFixture: Task, runs: AgentRun[] = [], wf: Workflow = workflow()) {
  vi.mocked(api.tasks.get).mockResolvedValue(taskFixture)
  vi.mocked(api.tasks.runs).mockResolvedValue({ items: runs, nextCursor: null })
  vi.mocked(api.workflows.get).mockResolvedValue(wf)

  return render(
    <MemoryRouter initialEntries={[`/tasks/${taskFixture.id}`]}>
      <Routes>
        <Route path="/tasks/:id" element={<TaskDetailPage />} />
      </Routes>
    </MemoryRouter>,
  )
}

describe('TaskDetailPage tab switching', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    wsHandlers.clear()
    wsUnsubscribe.mockClear()
    wsSubscribeTask.mockClear()
    wsUnsubscribeTask.mockClear()
    vi.mocked(api.tasks.listLabelHistory).mockResolvedValue([])
    vi.mocked(api.tasks.sourceComments).mockResolvedValue([])
    vi.mocked(api.tasks.subtasks).mockResolvedValue([])
    vi.mocked(api.tasks.dependencies).mockResolvedValue({ blocked_by: [], blocking: [], blocked_by_count: 0, blocking_count: 0 })
    vi.mocked(api.tasks.reviewComments).mockResolvedValue([])
    vi.mocked(api.tasks.diff).mockResolvedValue({ branch: 'main', diff: '', head_sha: '' })
    vi.mocked(api.tasks.runLogs).mockResolvedValue({ items: [], hasMore: false, prevCursor: null })
    vi.mocked(api.repos.list).mockResolvedValue([])
    vi.mocked(api.agents.list).mockResolvedValue([])
    vi.mocked(api.github.authStatus).mockResolvedValue({ authed: true, note: '' })
  })

  it('defaults to the Overview tab, showing the task title and no log/diff pane', async () => {
    renderPage(task())

    expect(await screen.findByText('A detailed task')).toBeInTheDocument()
    expect(screen.queryByTestId('run-log-pane')).not.toBeInTheDocument()
    expect(screen.queryByTestId('diff-review-pane')).not.toBeInTheDocument()
  })

  it('clicking the Logs tab mounts RunLogPane', async () => {
    const user = userEvent.setup()
    renderPage(task(), [run()])

    await screen.findByText('A detailed task')
    await user.click(screen.getByRole('button', { name: 'Logs' }))

    expect(await screen.findByTestId('run-log-pane')).toBeInTheDocument()
    expect(screen.queryByTestId('diff-review-pane')).not.toBeInTheDocument()
  })

  it('clicking the Diff tab mounts DiffReviewPane', async () => {
    const user = userEvent.setup()
    renderPage(task())

    await screen.findByText('A detailed task')
    await user.click(screen.getByRole('button', { name: 'Diff' }))

    expect(await screen.findByTestId('diff-review-pane')).toBeInTheDocument()
    expect(screen.queryByTestId('run-log-pane')).not.toBeInTheDocument()

    await waitFor(() => {
      expect(api.tasks.diff).toHaveBeenCalledWith('task-1')
    })
  })

  it('shows a Design tab instead of Diff for design workflows', async () => {
    const user = userEvent.setup()
    renderPage(task(), [], { ...workflow(), kind: 'design' })
    await screen.findByText('A detailed task')
    await user.click(await screen.findByRole('button', { name: 'Design' }))
    expect(screen.queryByRole('button', { name: 'Diff' })).not.toBeInTheDocument()
    expect(await screen.findByText(/No design yet/)).toBeInTheDocument()
  })

  it('shows Diff and no Design tab for build workflows', async () => {
    renderPage(task())
    await screen.findByText('A detailed task')
    expect(screen.getByRole('button', { name: 'Diff' })).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: 'Design' })).not.toBeInTheDocument()
  })

  it('clicking the help button opens the About Task Detail modal', async () => {
    const user = userEvent.setup()
    renderPage(task())

    await screen.findByText('A detailed task')
    expect(screen.queryByText('About Task Detail')).not.toBeInTheDocument()

    await user.click(screen.getByRole('button', { name: 'About this task' }))

    expect(await screen.findByText('About Task Detail')).toBeInTheDocument()
  })
})

describe('TaskDetailPage — Remember for this repo', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    wsHandlers.clear()
    vi.mocked(api.tasks.listLabelHistory).mockResolvedValue([])
    vi.mocked(api.tasks.sourceComments).mockResolvedValue([])
    vi.mocked(api.tasks.subtasks).mockResolvedValue([])
    vi.mocked(api.tasks.dependencies).mockResolvedValue({ blocked_by: [], blocking: [], blocked_by_count: 0, blocking_count: 0 })
    vi.mocked(api.tasks.reviewComments).mockResolvedValue([])
    vi.mocked(api.repos.list).mockResolvedValue([])
    vi.mocked(api.agents.list).mockResolvedValue([])
    vi.mocked(api.github.authStatus).mockResolvedValue({ authed: true, note: '' })
    vi.mocked(api.tasks.humanDecisions).mockResolvedValue([
      { run_id: 'run-9', label: 'todo', escalation_reason: 'ask', question: 'Which style?', reply: 'Always use tabs', replied_at: new Date().toISOString(), asked_at: new Date().toISOString(), agent_name: 'coder' },
    ])
  })

  it('opens a prefilled dialog, saves the lesson and shows a toast', async () => {
    const user = userEvent.setup()
    vi.mocked(api.repos.createLesson).mockResolvedValue({} as never)
    renderPage(task())

    await user.click(await screen.findByRole('button', { name: 'Remember for this repo' }))
    const dialog = await screen.findByRole('dialog', { name: 'Remember for this repo' })
    expect(within(dialog).getByLabelText('Lesson')).toHaveValue('Always use tabs')

    await user.click(within(dialog).getByRole('button', { name: 'Save lesson' }))

    await waitFor(() =>
      expect(api.repos.createLesson).toHaveBeenCalledWith('r1', expect.objectContaining({ kind: 'preference', body: 'Always use tabs', source_task_id: 'task-1', status: 'active' })),
    )
    expect(await screen.findByRole('status')).toHaveTextContent('Lesson saved')
    expect(screen.queryByRole('dialog', { name: 'Remember for this repo' })).not.toBeInTheDocument()
  })
})

describe('TaskDetailPage WS-driven state updates', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    wsHandlers.clear()
    wsUnsubscribe.mockClear()
    wsSubscribeTask.mockClear()
    wsUnsubscribeTask.mockClear()
    vi.mocked(api.tasks.listLabelHistory).mockResolvedValue([])
    vi.mocked(api.tasks.sourceComments).mockResolvedValue([])
    vi.mocked(api.tasks.subtasks).mockResolvedValue([])
    vi.mocked(api.tasks.dependencies).mockResolvedValue({ blocked_by: [], blocking: [], blocked_by_count: 0, blocking_count: 0 })
    vi.mocked(api.tasks.reviewComments).mockResolvedValue([])
    vi.mocked(api.tasks.diff).mockResolvedValue({ branch: 'main', diff: '', head_sha: '' })
    vi.mocked(api.tasks.runLogs).mockResolvedValue({ items: [], hasMore: false, prevCursor: null })
    vi.mocked(api.repos.list).mockResolvedValue([])
    vi.mocked(api.agents.list).mockResolvedValue([])
    vi.mocked(api.github.authStatus).mockResolvedValue({ authed: true, note: '' })
  })

  it('subscribes to the task WS channel and registers a handler, cleaned up on unmount', async () => {
    const { unmount } = renderPage(task())
    await screen.findByText('A detailed task')

    expect(wsSubscribeTask).toHaveBeenCalledWith('task-1')
    expect(wsHandlers.size).toBeGreaterThan(0)

    unmount()
    expect(wsHandlers.size).toBe(0)
    expect(wsUnsubscribeTask).toHaveBeenCalledWith('task-1')
  })

  // Regression test for #249: a dead running-indicator caused by wsClient.on
  // being mocked as a permanent no-op in tests, so no WS-driven state update
  // was ever exercised. task.agent_started must refresh runs so a newly
  // running run becomes the active/selected run, and task.agent_done must
  // flip that run's status back off so the "Stop run" indicator disappears.
  it('task.agent_started refreshes runs so the running indicator appears, and task.agent_done clears it', async () => {
    renderPage(task(), [])
    await screen.findByText('A detailed task')

    // No runs yet — no "Stop run" indicator.
    expect(screen.queryByRole('button', { name: /Stop run/i })).not.toBeInTheDocument()

    // Simulate the run starting: refetch returns a running run.
    vi.mocked(api.tasks.runs).mockResolvedValue({ items: [run({ id: 'run-live', status: 'running' })], nextCursor: null })
    fireWsEvent({ type: 'task.agent_started', payload: { task_id: 'task-1', run_id: 'run-live' } })

    expect(await screen.findByRole('button', { name: /Stop run/i })).toBeInTheDocument()

    // Simulate completion: task.agent_done flips the tracked run's status.
    fireWsEvent({ type: 'task.agent_done', payload: { task_id: 'task-1', run_id: 'run-live', status: 'completed' } })

    await waitFor(() => {
      expect(screen.queryByRole('button', { name: /Stop run/i })).not.toBeInTheDocument()
    })
  })

  it('a pending (queued) run shows Stop run and cancels it', async () => {
    renderPage(task(), [run({ id: 'run-pending', status: 'pending' })])
    await screen.findByText('A detailed task')
    const user = userEvent.setup()
    await user.click(await screen.findByRole('button', { name: /Stop run/i }))
    // The confirm dialog's button shares the label; it is rendered last.
    const buttons = await screen.findAllByRole('button', { name: /Stop run/i })
    await user.click(buttons[buttons.length - 1])
    await waitFor(() => expect(api.tasks.cancelRun).toHaveBeenCalledWith('task-1', 'run-pending'))
  })

  it('ignores WS events for a different task id', async () => {
    renderPage(task(), [run({ id: 'run-live', status: 'running' })])
    await screen.findByText('A detailed task')
    expect(await screen.findByRole('button', { name: /Stop run/i })).toBeInTheDocument()

    vi.mocked(api.tasks.get).mockClear()
    vi.mocked(api.tasks.runs).mockClear()
    fireWsEvent({ type: 'task.agent_started', payload: { task_id: 'some-other-task', run_id: 'run-x' } })

    // Give any accidental async handlers a chance to run, then assert no refetch happened.
    await Promise.resolve()
    await Promise.resolve()
    expect(api.tasks.get).not.toHaveBeenCalled()
    expect(api.tasks.runs).not.toHaveBeenCalled()
  })

  it('task.label_changed refetches the task and label history', async () => {
    renderPage(task())
    await screen.findByText('A detailed task')
    vi.mocked(api.tasks.get).mockClear()
    vi.mocked(api.tasks.listLabelHistory).mockClear()

    fireWsEvent({ type: 'task.label_changed', payload: { task_id: 'task-1', from: 'todo', to: 'doing' } })

    await waitFor(() => {
      expect(api.tasks.get).toHaveBeenCalledWith('task-1')
      expect(api.tasks.listLabelHistory).toHaveBeenCalledWith('task-1')
    })
  })

  it('task.git_state_changed updates git_state/pr_url without a refetch', async () => {
    renderPage(task())
    await screen.findByText('A detailed task')
    vi.mocked(api.tasks.get).mockClear()

    fireWsEvent({ type: 'task.git_state_changed', payload: { task_id: 'task-1', git_state: 'dirty', pr_url: 'https://example.com/pr/1' } })

    // This event patches local state directly rather than refetching.
    await Promise.resolve()
    expect(api.tasks.get).not.toHaveBeenCalled()
  })
})

// Regression tests for #341: React Router reuses this component instance
// across `/tasks/:id` navigations, so an in-flight response for the
// previously-viewed task must never be applied once the user has navigated
// to a different task.
describe('TaskDetailPage navigation races', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    wsHandlers.clear()
    wsUnsubscribe.mockClear()
    wsSubscribeTask.mockClear()
    wsUnsubscribeTask.mockClear()
    vi.mocked(api.tasks.listLabelHistory).mockResolvedValue([])
    vi.mocked(api.tasks.sourceComments).mockResolvedValue([])
    vi.mocked(api.tasks.subtasks).mockResolvedValue([])
    vi.mocked(api.tasks.dependencies).mockResolvedValue({ blocked_by: [], blocking: [], blocked_by_count: 0, blocking_count: 0 })
    vi.mocked(api.tasks.reviewComments).mockResolvedValue([])
    vi.mocked(api.tasks.diff).mockResolvedValue({ branch: 'main', diff: '', head_sha: '' })
    vi.mocked(api.tasks.runLogs).mockResolvedValue({ items: [], hasMore: false, prevCursor: null })
    vi.mocked(api.repos.list).mockResolvedValue([])
    vi.mocked(api.agents.list).mockResolvedValue([])
    vi.mocked(api.github.authStatus).mockResolvedValue({ authed: true, note: '' })
  })

  it('never shows task A data (or its runs) after navigating to task B while A is still loading', async () => {
    const taskA = task({ id: 'task-A', title: 'Task A title' })
    const taskB = task({ id: 'task-B', title: 'Task B title' })
    const runA = run({ id: 'run-A', task_id: 'task-A' })
    const runB = run({ id: 'run-B', task_id: 'task-B' })

    // Task A's fetches never resolve until we manually flush them below —
    // this simulates a slow response landing after navigation.
    let resolveTaskA!: (t: Task) => void
    let resolveRunsA!: (r: { items: AgentRun[]; nextCursor: string | null }) => void
    const taskAPromise = new Promise<Task>((res) => { resolveTaskA = res })
    const runsAPromise = new Promise<{ items: AgentRun[]; nextCursor: string | null }>((res) => { resolveRunsA = res })

    vi.mocked(api.tasks.get).mockImplementation((id: string) =>
      id === 'task-A' ? taskAPromise : Promise.resolve(taskB))
    vi.mocked(api.tasks.runs).mockImplementation((id: string) =>
      id === 'task-A' ? runsAPromise : Promise.resolve({ items: [runB], nextCursor: null }))
    vi.mocked(api.workflows.get).mockResolvedValue(workflow())

    // A tiny harness that exposes a button to navigate within the *same*
    // MemoryRouter/history, so TaskDetailPage keeps the same component
    // instance across the navigation (mirroring React Router's real
    // behaviour, which a remounted MemoryRouter would not).
    function Harness() {
      const navigate = useNavigate()
      return (
        <>
          <button onClick={() => navigate('/tasks/task-B')}>go-to-b</button>
          <Routes>
            <Route path="/tasks/:id" element={<TaskDetailPage />} />
          </Routes>
        </>
      )
    }

    render(
      <MemoryRouter initialEntries={['/tasks/task-A']}>
        <Harness />
      </MemoryRouter>,
    )

    // Navigate to task B before A's fetch resolves.
    const user = userEvent.setup()
    await user.click(screen.getByRole('button', { name: 'go-to-b' }))

    expect(await screen.findByText('Task B title')).toBeInTheDocument()

    // Now let task A's stale responses land, and give React a chance to
    // flush any resulting state update.
    resolveTaskA(taskA)
    resolveRunsA({ items: [runA], nextCursor: null })
    await waitFor(() => {
      expect(screen.getByText('Task B title')).toBeInTheDocument()
    })

    // Task A's title must never appear, and task B's data must still be shown.
    expect(screen.queryByText('Task A title')).not.toBeInTheDocument()
  })

  // The initial-load effect already had a `cancelled` closure guard before
  // this fix, so the case above is covered even without currentIdRef. The
  // WS-driven refresh callbacks (refreshTask/refreshRuns/etc.) had no such
  // guard at all: a task.agent_started/task.label_changed/etc. event that
  // arrives for the *previously viewed* task while its refetch is in flight
  // must not overwrite task B's header/run list once the user has navigated
  // away from A. This is the case currentIdRef actually fixes.
  it('does not apply a stale WS-triggered refresh for task A after navigating to task B', async () => {
    const taskA = task({ id: 'task-A', title: 'Task A title' })
    const taskB = task({ id: 'task-B', title: 'Task B title' })
    const runB = run({ id: 'run-B', task_id: 'task-B' })

    // A resolves immediately on first load...
    vi.mocked(api.tasks.get).mockImplementation((id: string) =>
      Promise.resolve(id === 'task-A' ? taskA : taskB))
    vi.mocked(api.tasks.runs).mockImplementation((id: string) =>
      Promise.resolve({ items: id === 'task-A' ? [] : [runB], nextCursor: null }))
    vi.mocked(api.workflows.get).mockResolvedValue(workflow())

    function Harness() {
      const navigate = useNavigate()
      return (
        <>
          <button onClick={() => navigate('/tasks/task-B')}>go-to-b</button>
          <Routes>
            <Route path="/tasks/:id" element={<TaskDetailPage />} />
          </Routes>
        </>
      )
    }

    render(
      <MemoryRouter initialEntries={['/tasks/task-A']}>
        <Harness />
      </MemoryRouter>,
    )

    expect(await screen.findByText('Task A title')).toBeInTheDocument()

    // Now make task A's *next* fetch (triggered by a WS refresh) hang, so it
    // resolves only after we've navigated away.
    let resolveStaleTaskA!: (t: Task) => void
    const staleTaskAPromise = new Promise<Task>((res) => { resolveStaleTaskA = res })
    vi.mocked(api.tasks.get).mockImplementation((id: string) =>
      id === 'task-A' ? staleTaskAPromise : Promise.resolve(taskB))

    // Trigger refreshTask() for task A via a WS event (still viewing A).
    fireWsEvent({ type: 'task.updated', payload: { id: 'task-A' } })

    // Navigate away before that refetch resolves.
    const user = userEvent.setup()
    await user.click(screen.getByRole('button', { name: 'go-to-b' }))
    expect(await screen.findByText('Task B title')).toBeInTheDocument()

    // Now let A's stale refresh response land, and give React a chance to
    // flush any resulting state update (waitFor polls with act() wrapping).
    resolveStaleTaskA({ ...taskA, title: 'Task A title (updated)' })
    await waitFor(() => {
      // The mock has resolved; if the bug were present this would eventually
      // show "Task A title (updated)" instead.
      expect(screen.getByText('Task B title')).toBeInTheDocument()
    })
    expect(screen.queryByText('Task A title (updated)')).not.toBeInTheDocument()
  })

  it('resets run state on navigation so task B never shows task A stale run list while loading', async () => {
    const taskA = task({ id: 'task-A', title: 'Task A title' })
    const taskB = task({ id: 'task-B', title: 'Task B title' })
    const runA = run({ id: 'run-A', task_id: 'task-A', status: 'running' })

    vi.mocked(api.tasks.get).mockImplementation((id: string) =>
      Promise.resolve(id === 'task-A' ? taskA : taskB))
    vi.mocked(api.tasks.runs).mockImplementation((id: string) =>
      Promise.resolve({ items: id === 'task-A' ? [runA] : [], nextCursor: null }))
    vi.mocked(api.workflows.get).mockResolvedValue(workflow())

    function Harness() {
      const navigate = useNavigate()
      return (
        <>
          <button onClick={() => navigate('/tasks/task-B')}>go-to-b</button>
          <Routes>
            <Route path="/tasks/:id" element={<TaskDetailPage />} />
          </Routes>
        </>
      )
    }

    render(
      <MemoryRouter initialEntries={['/tasks/task-A']}>
        <Harness />
      </MemoryRouter>,
    )

    // Task A is running, so its "Stop run" indicator is visible.
    expect(await screen.findByRole('button', { name: /Stop run/i })).toBeInTheDocument()

    // Make task B's task fetch hang so we can inspect the state right after
    // navigation, before B's own data has loaded (runs resolves immediately
    // with an empty list — Promise.all still waits on the task fetch).
    let resolveTaskB!: (t: Task) => void
    const taskBPromise = new Promise<Task>((res) => { resolveTaskB = res })
    vi.mocked(api.tasks.get).mockImplementation((id: string) =>
      id === 'task-B' ? taskBPromise : Promise.resolve(taskA))
    vi.mocked(api.tasks.runs).mockImplementation((id: string) =>
      id === 'task-B' ? Promise.resolve({ items: [], nextCursor: null }) : Promise.resolve({ items: [runA], nextCursor: null }))

    const user = userEvent.setup()
    await user.click(screen.getByRole('button', { name: 'go-to-b' }))

    // While task B's fetch is in flight, the reset effect must already have
    // cleared task A's run state — no stale "Stop run" indicator, and the
    // page falls back to its loading state rather than showing A's data.
    await waitFor(() => {
      expect(screen.queryByRole('button', { name: /Stop run/i })).not.toBeInTheDocument()
    })
    expect(screen.queryByText('Task A title')).not.toBeInTheDocument()

    resolveTaskB(taskB)
    expect(await screen.findByText('Task B title')).toBeInTheDocument()
  })
})

function reviewWorkflow(createPr = 1): Workflow {
  const l = (name: string, i: number, create_pr = 0) => ({ id: name, workflow_id: 'wf', name, color: '#000', sort_order: i, agent_ignore: 0, is_terminal: 0, create_pr, wip_limit: null, wip_limit_hard: 0, verify_mode: 'inherit', verify_command: '' }) as Workflow['labels'][number]
  const t = (from: string, to: string, trigger: 'human' | 'agent', path: 'success' | 'failure') =>
    ({ id: from + to, workflow_id: 'wf', from_label: from, to_label: to, trigger_type: trigger, path }) as unknown as Workflow['transitions'][number]
  return {
    ...workflow(),
    labels: [l('in-progress', 0), l('review-plan', 1), l('review', 2), l('done', 3, createPr)],
    transitions: [
      t('in-progress', 'review', 'agent', 'success'),
      t('review', 'done', 'human', 'success'),
      t('review', 'in-progress', 'human', 'failure'),
      t('review-plan', 'done', 'human', 'success'),
      t('review-plan', 'in-progress', 'human', 'failure'),
    ],
  }
}

const gateBrief = {
  human_gate: true,
  changed: { files: 1, additions: 2, deletions: 1, top_files: [] },
  risk_flags: [],
  verification: null,
  runs: { total: 1, failed: 0, rework_loops: 0, cost_usd: 0.5, cost_unknown: false },
  agent_summary: null,
  diff_available: true,
  head_sha: 'h1',
  truncated: false,
  computed_at: '2026-01-01T00:00:00Z',
}

function stubWidth(px: number): () => void {
  const orig = window.matchMedia
  window.matchMedia = ((q: string) => ({
    matches: (q.includes('min-width: 1280px') && px >= 1280) || (q.includes('max-width: 767px') && px <= 767),
    media: q, addEventListener() {}, removeEventListener() {},
  })) as never
  return () => { window.matchMedia = orig }
}
const stubWide = () => stubWidth(1400)

describe('TaskDetailPage review layout', () => {
  let restore: (() => void) | null = null
  beforeEach(() => {
    vi.clearAllMocks()
    localStorage.clear()
    wsHandlers.clear()
    vi.mocked(api.tasks.listLabelHistory).mockResolvedValue([])
    vi.mocked(api.tasks.sourceComments).mockResolvedValue([])
    vi.mocked(api.tasks.subtasks).mockResolvedValue([])
    vi.mocked(api.tasks.dependencies).mockResolvedValue({ blocked_by: [], blocking: [], blocked_by_count: 0, blocking_count: 0 })
    vi.mocked(api.tasks.reviewComments).mockResolvedValue([])
    vi.mocked(api.tasks.diff).mockResolvedValue({ branch: 'main', diff: '', head_sha: 'h1' })
    vi.mocked(api.tasks.runLogs).mockResolvedValue({ items: [], hasMore: false, prevCursor: null })
    vi.mocked(api.tasks.previews).mockResolvedValue({ capture: null } as never)
    vi.mocked(api.tasks.reviewBrief).mockResolvedValue(gateBrief as never)
    vi.mocked(api.repos.list).mockResolvedValue([])
    vi.mocked(api.agents.list).mockResolvedValue([])
    vi.mocked(api.github.authStatus).mockResolvedValue({ authed: true, note: '' })
  })
  afterEach(() => { restore?.(); restore = null })

  function renderGate(t: Task, wf: Workflow, runs: AgentRun[] = [run()]) {
    vi.mocked(api.tasks.get).mockResolvedValue(t)
    vi.mocked(api.tasks.runs).mockResolvedValue({ items: runs, nextCursor: null })
    vi.mocked(api.workflows.get).mockResolvedValue(wf)
    return render(
      <MemoryRouter initialEntries={['/tasks/task-1']}>
        <Routes><Route path="/tasks/:id" element={<TaskDetailPage />} /></Routes>
      </MemoryRouter>,
    )
  }

  it('renders header actions, diff and brief together on a wide screen', async () => {
    restore = stubWide()
    renderGate(task({ label: 'review' }), reviewWorkflow())
    expect(await screen.findByTestId('review-layout')).toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Approve and open PR' })).toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Request changes' })).toBeInTheDocument()
    expect(screen.getByTestId('review-state-chip')).toHaveTextContent('Waiting for your review')
    expect(await screen.findByTestId('diff-review-pane')).toBeInTheDocument()
    expect(await screen.findByTestId('review-brief')).toBeInTheDocument()
    expect(screen.queryByTestId('task-actions-bar')).not.toBeInTheDocument()
    expect(screen.queryByRole('button', { name: 'Overview' })).not.toBeInTheDocument()
  })

  it('Approve calls the approve endpoint', async () => {
    restore = stubWide()
    const user = userEvent.setup()
    vi.mocked(api.tasks.approve).mockResolvedValue(task({ label: 'done' }))
    renderGate(task({ label: 'review' }), reviewWorkflow())
    await user.click(await screen.findByRole('button', { name: 'Approve and open PR' }))
    await waitFor(() => expect(api.tasks.approve).toHaveBeenCalledWith('task-1', undefined, expect.any(String), 'h1'))
  })

  it('Approve asks first when the changes could not be loaded', async () => {
    restore = stubWide()
    const user = userEvent.setup()
    vi.mocked(api.tasks.diff).mockRejectedValue(new Error('boom'))
    vi.mocked(api.tasks.approve).mockResolvedValue(task({ label: 'done' }))
    renderGate(task({ label: 'review' }), reviewWorkflow())
    expect(await screen.findByTestId('diff-load-error')).toBeInTheDocument()
    expect(screen.queryByText('No changes')).not.toBeInTheDocument()
    await user.click(screen.getByRole('button', { name: 'Approve and open PR' }))
    expect(await screen.findByText('The changes could not be loaded. Approve anyway?')).toBeInTheDocument()
    await user.click(screen.getByRole('button', { name: 'Cancel' }))
    expect(api.tasks.approve).not.toHaveBeenCalled()
    await user.click(screen.getByRole('button', { name: 'Approve and open PR' }))
    await user.click(await screen.findByRole('button', { name: 'Approve anyway' }))
    await waitFor(() => expect(api.tasks.approve).toHaveBeenCalledWith('task-1', undefined, expect.any(String), undefined))
  })

  it('shows the server message when the branch moved since the diff was shown', async () => {
    restore = stubWide()
    const user = userEvent.setup()
    vi.mocked(api.tasks.approve).mockRejectedValue(
      new ApiError('The branch has new commits since you looked (h1 → h2). Reload the changes before approving.', 409, { code: 'head_moved', expected_head: 'h1', current_head: 'h2' }),
    )
    renderGate(task({ label: 'review' }), reviewWorkflow())
    await user.click(await screen.findByRole('button', { name: 'Approve and open PR' }))
    expect(await screen.findByText(/The branch has new commits since you looked/)).toBeInTheDocument()
    await waitFor(() => expect(api.tasks.diffHead).toHaveBeenCalled())
  })

  it('Request changes needs a note, then calls the reject endpoint', async () => {
    restore = stubWide()
    const user = userEvent.setup()
    vi.mocked(api.tasks.reject).mockResolvedValue(task({ label: 'in-progress' }))
    renderGate(task({ label: 'review' }), reviewWorkflow())
    await user.click(await screen.findByRole('button', { name: 'Request changes' }))
    const submit = screen.getByRole('button', { name: 'Send back with changes' })
    expect(submit).toBeDisabled()
    await user.type(screen.getByPlaceholderText(/Rejection note/), 'note')
    expect(submit).toBeEnabled()
    await user.click(submit)
    await waitFor(() => expect(api.tasks.reject).toHaveBeenCalledWith('task-1', 'note', undefined, expect.any(String)))
    await waitFor(() => expect(screen.queryByRole('button', { name: 'Send back with changes' })).not.toBeInTheDocument())
  })

  it('labels Approve plainly when the target label does not open a PR', async () => {
    restore = stubWide()
    renderGate(task({ label: 'review' }), reviewWorkflow(0))
    expect(await screen.findByRole('button', { name: 'Approve' })).toBeInTheDocument()
  })

  it('shows the plan on review-plan with the diff as a secondary tab', async () => {
    restore = stubWide()
    const user = userEvent.setup()
    renderGate(task({ label: 'review-plan', agent_notes: 'PLAN TEXT' }), reviewWorkflow())
    const pane = await screen.findByTestId('review-plan-pane')
    expect(pane).toHaveTextContent('PLAN TEXT')
    expect(screen.queryByTestId('diff-review-pane')).not.toBeInTheDocument()
    await user.click(screen.getByRole('button', { name: 'Diff' }))
    expect(await screen.findByTestId('diff-review-pane')).toBeInTheDocument()
  })

  it('clicking a run in the rail switches to Logs', async () => {
    restore = stubWide()
    const user = userEvent.setup()
    renderGate(task({ label: 'review' }), reviewWorkflow())
    const rail = await screen.findByTestId('review-rail')
    await screen.findByTestId('diff-review-pane')
    const runBtn = await waitFor(() => {
      const b = within(rail).getAllByRole('button').find((x) => /run-1|completed/i.test(x.textContent ?? ''))
      expect(b).toBeTruthy()
      return b!
    })
    await user.click(runBtn)
    expect(await screen.findByTestId('run-log-pane')).toBeInTheDocument()
  })

  it('keeps the existing layout for non-gate tasks on a wide screen', async () => {
    restore = stubWide()
    renderGate(task({ label: 'in-progress' }), reviewWorkflow())
    expect(await screen.findByText('A detailed task')).toBeInTheDocument()
    expect(screen.queryByTestId('review-layout')).not.toBeInTheDocument()
    for (const n of ['Overview', 'Logs', 'Diff']) expect(screen.getByRole('button', { name: n })).toBeInTheDocument()
  })

  it('tablet: stacks the brief above the diff with header buttons', async () => {
    restore = stubWidth(1000)
    renderGate(task({ label: 'review' }), reviewWorkflow())
    const layout = await screen.findByTestId('review-layout')
    expect(layout).toHaveAttribute('data-variant', 'tablet')
    const brief = await screen.findByTestId('review-brief')
    const diff = await screen.findByTestId('diff-review-pane')
    expect(brief.compareDocumentPosition(diff) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
    expect(screen.getByRole('button', { name: 'Approve and open PR' })).toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Request changes' })).toBeInTheDocument()
    expect(screen.queryByTestId('task-actions-bar')).not.toBeInTheDocument()
  })

  it('phone: compact brief above the diff, decisions pinned in the action bar', async () => {
    restore = stubWidth(400)
    const user = userEvent.setup()
    vi.mocked(api.tasks.approve).mockResolvedValue(task({ label: 'done' }))
    vi.mocked(api.tasks.reject).mockResolvedValue(task({ label: 'in-progress' }))
    renderGate(task({ label: 'review' }), reviewWorkflow())
    const layout = await screen.findByTestId('review-layout')
    expect(layout).toHaveAttribute('data-variant', 'phone')
    const bar = screen.getByTestId('review-action-bar')
    const brief = await screen.findByTestId('review-brief')
    const diff = await screen.findByTestId('diff-review-pane')
    expect(brief.compareDocumentPosition(diff) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
    await user.click(within(bar).getByRole('button', { name: 'Request changes' }))
    await user.type(within(bar).getByPlaceholderText(/Rejection note/), 'note')
    await user.click(within(bar).getByRole('button', { name: 'Send back with changes' }))
    await waitFor(() => expect(api.tasks.reject).toHaveBeenCalledWith('task-1', 'note', undefined, expect.any(String)))
  })

  it('phone: Approve in the action bar calls the approve endpoint', async () => {
    restore = stubWidth(400)
    const user = userEvent.setup()
    vi.mocked(api.tasks.approve).mockResolvedValue(task({ label: 'done' }))
    renderGate(task({ label: 'review' }), reviewWorkflow())
    const bar = await screen.findByTestId('review-action-bar')
    await user.click(within(bar).getByRole('button', { name: 'Approve and open PR' }))
    await waitFor(() => expect(api.tasks.approve).toHaveBeenCalledWith('task-1', undefined, expect.any(String), 'h1'))
  })

  it('phone: waiting_human still uses the tabbed layout with task actions', async () => {
    restore = stubWidth(400)
    renderGate(task({ label: 'review' }), reviewWorkflow(), [run({ status: 'waiting_human' })])
    expect(await screen.findByTestId('task-actions-bar')).toBeInTheDocument()
    expect(screen.queryByTestId('review-layout')).not.toBeInTheDocument()
  })

  it('Force move is hidden until the Details disclosure is opened', async () => {
    const user = userEvent.setup()
    renderGate(task({ label: 'in-progress' }), reviewWorkflow())
    await screen.findByText('A detailed task')
    expect(screen.queryByRole('button', { name: /Force move/ })).not.toBeInTheDocument()
    await user.click(screen.getByRole('button', { name: /Details/ }))
    expect(await screen.findByRole('button', { name: /Force move/ })).toBeInTheDocument()
  })

  it('keeps the existing layout on a wide screen when the run is waiting_human', async () => {
    restore = stubWide()
    renderGate(task({ label: 'review' }), reviewWorkflow(), [run({ status: 'waiting_human' })])
    expect(await screen.findByTestId('task-actions-bar')).toBeInTheDocument()
    expect(screen.queryByTestId('review-layout')).not.toBeInTheDocument()
  })
})

describe('TaskDetailPage ?tab deep link', () => {
  it('opens the Diff tab for ?tab=diff', async () => {
    vi.mocked(api.tasks.get).mockResolvedValue(task())
    vi.mocked(api.tasks.runs).mockResolvedValue({ items: [], nextCursor: null })
    vi.mocked(api.workflows.get).mockResolvedValue(workflow())
    render(
      <MemoryRouter initialEntries={['/tasks/task-1?tab=diff']}>
        <Routes>
          <Route path="/tasks/:id" element={<TaskDetailPage />} />
        </Routes>
      </MemoryRouter>,
    )
    expect(await screen.findByTestId('diff-review-pane')).toBeInTheDocument()
  })
})

describe('TaskDetailPage deleted / failed load', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    wsHandlers.clear()
    vi.mocked(api.tasks.listLabelHistory).mockResolvedValue([])
    vi.mocked(api.tasks.sourceComments).mockResolvedValue([])
    vi.mocked(api.repos.list).mockResolvedValue([])
    vi.mocked(api.agents.list).mockResolvedValue([])
  })

  it('task.deleted for the open task shows the deleted message, with no Loading and no inputs', async () => {
    renderPage(task())
    await screen.findByText('A detailed task')
    act(() => fireWsEvent({ type: 'task.deleted', payload: { id: 'task-1' } }))
    expect(await screen.findByText('This task was deleted.')).toBeInTheDocument()
    expect(screen.queryByText('Loading…')).toBeNull()
    expect(screen.queryAllByRole('textbox')).toHaveLength(0)
    expect(screen.getByRole('link', { name: /back to the board/i })).toBeInTheDocument()
  })

  it('task.deleted for another task is ignored', async () => {
    renderPage(task())
    await screen.findByText('A detailed task')
    act(() => fireWsEvent({ type: 'task.deleted', payload: { id: 'other' } }))
    expect(screen.queryByText('This task was deleted.')).toBeNull()
  })

  it('a 404 on load shows the deleted message instead of Loading…', async () => {
    vi.mocked(api.tasks.get).mockRejectedValue(new ApiError('not found', 404, {}))
    vi.mocked(api.tasks.runs).mockResolvedValue({ items: [], nextCursor: null })
    render(
      <MemoryRouter initialEntries={['/tasks/task-1']}>
        <Routes><Route path="/tasks/:id" element={<TaskDetailPage />} /></Routes>
      </MemoryRouter>,
    )
    expect(await screen.findByText('This task was deleted.')).toBeInTheDocument()
  })

  it('a non-404 load failure shows an error with Retry that reloads', async () => {
    vi.mocked(api.tasks.get).mockRejectedValueOnce(new Error('server down'))
    vi.mocked(api.tasks.runs).mockResolvedValue({ items: [], nextCursor: null })
    vi.mocked(api.workflows.get).mockResolvedValue(workflow())
    render(
      <MemoryRouter initialEntries={['/tasks/task-1']}>
        <Routes><Route path="/tasks/:id" element={<TaskDetailPage />} /></Routes>
      </MemoryRouter>,
    )
    expect(await screen.findByRole('alert')).toHaveTextContent(/server down/)
    vi.mocked(api.tasks.get).mockResolvedValue(task())
    await userEvent.click(screen.getByRole('button', { name: 'Retry' }))
    expect(await screen.findByText('A detailed task')).toBeInTheDocument()
  })
})
