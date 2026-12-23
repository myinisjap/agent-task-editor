// TaskBoard drag-to-move + rollback tests.
//
// @dnd-kit's sensors listen for real pointer events (pointerdown/move/up);
// this simulates a drag by firing PointerEvent-backed fireEvent calls on the
// draggable TaskCard and the droppable TaskColumn drop zone, following
// dnd-kit's documented Testing-Library recipe. jsdom needs a PointerEvent
// polyfill and stubbed pointer-capture methods for this to work at all — see
// src/test/setup.ts. getBoundingClientRect is stubbed per-element below so
// dnd-kit's collision detection (rectIntersection) can resolve a drop target.
import { describe, it, expect, vi, beforeEach } from 'vitest'
import { render, screen, waitFor, fireEvent, act } from '@testing-library/react'
import { MemoryRouter } from 'react-router-dom'
import TaskBoard from './TaskBoard'
import type { Task, WorkflowLabel } from '../../api/client'
import { useTasksStore } from '../../stores/tasks'

const moveLabelMock = vi.fn()

vi.mock('../../api/client', async () => {
  const actual = await vi.importActual<typeof import('../../api/client')>('../../api/client')
  return {
    ...actual,
    api: {
      tasks: {
        moveLabel: (...args: unknown[]) => moveLabelMock(...args),
        setPaused: vi.fn(),
        setArchived: vi.fn(),
        update: vi.fn(),
        delete: vi.fn(),
      },
    },
  }
})

function label(name: string, sortOrder: number, overrides: Partial<WorkflowLabel> = {}): WorkflowLabel {
  return {
    id: name,
    workflow_id: 'wf',
    name,
    color: '#000',
    sort_order: sortOrder,
    agent_ignore: 0,
    is_terminal: 0,
    create_pr: 0,
    wip_limit: null,
    wip_limit_hard: 0, verify_mode: 'inherit', verify_command: '',
    ...overrides,
  }
}

function task(overrides: Partial<Task> = {}): Task {
  return {
    id: 'task-1',
    title: 'Move me',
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

// Stub an element's bounding rect so dnd-kit's rectIntersection collision
// detection has real geometry to compare against.
function stubRect(el: Element, rect: { left: number; top: number; width: number; height: number }) {
  const domRect = {
    ...rect,
    right: rect.left + rect.width,
    bottom: rect.top + rect.height,
    x: rect.left,
    y: rect.top,
    toJSON: () => rect,
  } as DOMRect
  vi.spyOn(el, 'getBoundingClientRect').mockReturnValue(domRect)
}

// Find the draggable card's outer element (the one with the dnd-kit pointer
// listeners) by walking up from its title text.
function findCardEl(title: string): HTMLElement {
  const titleEl = screen.getByText(title)
  const cardEl = titleEl.closest('.group') as HTMLElement | null
  if (!cardEl) throw new Error(`could not find card container for "${title}"`)
  return cardEl
}

// Find a column's droppable drop-zone element by its label header text.
function findColumnDropZone(labelName: string): HTMLElement {
  const header = screen.getByText(labelName)
  const columnRoot = header.closest('.flex.flex-col.shrink-0') as HTMLElement | null
  if (!columnRoot) throw new Error(`could not find column for "${labelName}"`)
  const dropZone = columnRoot.querySelector('.flex-1.flex.flex-col') as HTMLElement | null
  if (!dropZone) throw new Error(`could not find drop zone for "${labelName}"`)
  return dropZone
}

async function dragCardToColumn(cardTitle: string, targetLabel: string) {
  const cardEl = findCardEl(cardTitle)
  const dropZone = findColumnDropZone(targetLabel)

  // Card starts inside the "from" column, drop zone is the "to" column.
  stubRect(cardEl, { left: 10, top: 10, width: 200, height: 80 })
  stubRect(dropZone, { left: 400, top: 0, width: 300, height: 600 })

  // TaskBoard configures @dnd-kit's MouseSensor (activationConstraint:
  // 5px) for pointer-driven drags: it activates via the React
  // `onMouseDown` handler, then listens for native `mousemove`/`mouseup`
  // events on the document to track and end the drag.
  // Yield between steps so dnd-kit's async state updates commit before the
  // next event; without this the drop is flaky when the machine is loaded.
  const tick = () => act(async () => { await new Promise((r) => setTimeout(r, 0)) })
  fireEvent.mouseDown(cardEl, { clientX: 20, clientY: 20, button: 0 })
  // MouseSensor requires 5px movement before a drag "activates".
  fireEvent.mouseMove(document, { clientX: 30, clientY: 20 })
  await tick()
  // Move over the destination column so dnd-kit's collision detection picks
  // it as the active droppable.
  fireEvent.mouseMove(document, { clientX: 500, clientY: 100 })
  await tick()
  fireEvent.mouseUp(document, { clientX: 500, clientY: 100 })
  await tick()
  // dnd-kit keeps a capture-phase document click-swallower for ~50ms after a
  // drop; wait it out so it can't eat the next click (in this or a later test).
  await act(async () => { await new Promise((r) => setTimeout(r, 80)) })
}

describe('TaskBoard drag-to-move', () => {
  const labels = [label('todo', 0), label('doing', 1), label('done', 2)]

  beforeEach(() => {
    moveLabelMock.mockReset()
    useTasksStore.setState({ tasks: [task()], loading: false, error: null })
  })

  it('dragging a card to another column calls api.tasks.moveLabel', async () => {
    moveLabelMock.mockResolvedValue(task({ label: 'doing' }))

    render(
      <MemoryRouter>
        <TaskBoard
          labels={labels}
          tasks={[task()]}
          runningTaskIds={new Set()}
        />
      </MemoryRouter>,
    )

    await dragCardToColumn('Move me', 'Doing')

    await waitFor(() => {
      expect(moveLabelMock).toHaveBeenCalledWith('task-1', 'doing')
    })
  })

  it('rolls back the optimistic move when moveLabel rejects', async () => {
    moveLabelMock.mockRejectedValue(new Error('server rejected'))
    useTasksStore.setState({ tasks: [task()], loading: false, error: null })

    function Wrapper() {
      const tasks = useTasksStore((s) => s.tasks)
      return <TaskBoard labels={labels} tasks={tasks} runningTaskIds={new Set()} />
    }

    render(
      <MemoryRouter>
        <Wrapper />
      </MemoryRouter>,
    )

    await dragCardToColumn('Move me', 'Doing')

    await waitFor(() => {
      expect(moveLabelMock).toHaveBeenCalledWith('task-1', 'doing')
    })

    // After the optimistic upsert, the store briefly reflects 'doing'; once
    // the rejected promise settles, TaskBoard's handleDragEnd snaps it back.
    await waitFor(() => {
      expect(useTasksStore.getState().tasks[0].label).toBe('todo')
    })
  })

  it('confirms before moving a blocked task into an agent-triggerable column, and skips the move if declined', async () => {
    const blockedTask = task({ blocked_by_count: 2 })
    useTasksStore.setState({ tasks: [blockedTask], loading: false, error: null })

    const transitions = [
      { id: 't1', workflow_id: 'wf', from_label: 'doing', to_label: 'done', trigger_type: 'agent' as const },
    ]

    render(
      <MemoryRouter>
        <TaskBoard
          labels={labels}
          tasks={[blockedTask]}
          runningTaskIds={new Set()}
          transitions={transitions}
        />
      </MemoryRouter>,
    )

    await dragCardToColumn('Move me', 'Doing')

    expect(await screen.findByRole('dialog', { name: 'Move blocked task?' })).toBeInTheDocument()
    expect(moveLabelMock).not.toHaveBeenCalled()

    fireEvent.click(screen.getByRole('button', { name: 'Cancel' }))
    expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
    expect(moveLabelMock).not.toHaveBeenCalled()
  })

  it('moves a blocked task once "Move anyway" is clicked', async () => {
    const blockedTask = task({ blocked_by_count: 2 })
    useTasksStore.setState({ tasks: [blockedTask], loading: false, error: null })

    const transitions = [
      { id: 't0', workflow_id: 'wf', from_label: 'todo', to_label: 'doing', trigger_type: 'human' as const },
      { id: 't1', workflow_id: 'wf', from_label: 'doing', to_label: 'done', trigger_type: 'agent' as const },
    ]

    render(
      <MemoryRouter>
        <TaskBoard labels={labels} tasks={[blockedTask]} runningTaskIds={new Set()} transitions={transitions} />
      </MemoryRouter>,
    )

    await dragCardToColumn('Move me', 'Doing')
    fireEvent.click(await screen.findByRole('button', { name: 'Move anyway' }))

    await waitFor(() => {
      expect(moveLabelMock).toHaveBeenCalledWith('task-1', 'doing')
    })
  })

  it('surfaces the server error when a move is rejected', async () => {
    moveLabelMock.mockRejectedValue(new Error('a run is currently active on this task'))
    const transitions = [
      { id: 't1', workflow_id: 'wf', from_label: 'todo', to_label: 'doing', trigger_type: 'human' as const },
    ]

    render(
      <MemoryRouter>
        <TaskBoard labels={labels} tasks={[task()]} runningTaskIds={new Set()} transitions={transitions} />
      </MemoryRouter>,
    )

    await dragCardToColumn('Move me', 'Doing')

    expect(await screen.findByRole('alert')).toHaveTextContent('a run is currently active on this task')
  })

  it('does not move optimistically or call the API when dropping on a column with no transition', async () => {
    useTasksStore.setState({ tasks: [task()], loading: false, error: null })
    const transitions = [
      { id: 't1', workflow_id: 'wf', from_label: 'todo', to_label: 'doing', trigger_type: 'human' as const },
    ]

    render(
      <MemoryRouter>
        <TaskBoard labels={labels} tasks={[task()]} runningTaskIds={new Set()} transitions={transitions} />
      </MemoryRouter>,
    )

    await dragCardToColumn('Move me', 'Done')

    expect(await screen.findByRole('alert')).toHaveTextContent(/no transition defined/i)
    expect(moveLabelMock).not.toHaveBeenCalled()
    expect(useTasksStore.getState().tasks[0].label).toBe('todo')
  })
})

// Regression guard for #249 — every other case above passes an empty
// runningTaskIds set, which is why the dead-state bug went uncaught.
describe('TaskBoard running indicator (#249)', () => {
  const labels = [label('todo', 0), label('doing', 1), label('done', 2)]

  beforeEach(() => {
    moveLabelMock.mockReset()
    useTasksStore.setState({ tasks: [task()], loading: false, error: null })
  })

  it('renders the "Agent running" dot for a task id present in runningTaskIds', () => {
    render(
      <MemoryRouter>
        <TaskBoard labels={labels} tasks={[task()]} runningTaskIds={new Set(['task-1'])} />
      </MemoryRouter>,
    )

    expect(screen.getByTitle('Agent running')).toBeInTheDocument()
  })

  it('shows a Verifying chip instead of the running dot while the verify command runs', () => {
    render(
      <MemoryRouter>
        <TaskBoard labels={labels} tasks={[task()]} runningTaskIds={new Set(['task-1'])} verifyingTaskIds={new Set(['task-1'])} />
      </MemoryRouter>,
    )

    expect(screen.getByTitle('Running the repo verify command')).toHaveTextContent('Verifying')
    expect(screen.queryByTitle('Agent running')).not.toBeInTheDocument()
  })
})

describe('TaskBoard fit-to-screen layout', () => {
  const labels = [label('todo', 0), label('doing', 1), label('review', 2), label('done', 3, { is_terminal: 1 })]
  const modeOf = (name: string) => findColumnDropZone(name).closest('[data-column-mode]')?.getAttribute('data-column-mode')

  beforeEach(() => {
    moveLabelMock.mockReset()
    localStorage.clear()
  })

  it('narrows empty non-starting columns and keeps populated ones full', () => {
    render(
      <MemoryRouter>
        <TaskBoard labels={labels} tasks={[task({ label: 'review' })]} runningTaskIds={new Set()} workflowId="wf" />
      </MemoryRouter>,
    )
    expect(modeOf('Todo')).toBe('full')
    expect(modeOf('Doing')).toBe('narrow')
    expect(modeOf('Review')).toBe('full')
  })

  it('collapses terminal columns, expands on click, and persists per workflow', () => {
    const { unmount } = render(
      <MemoryRouter>
        <TaskBoard labels={labels} tasks={[task()]} runningTaskIds={new Set()} workflowId="wf" />
      </MemoryRouter>,
    )
    expect(modeOf('Done')).toBe('collapsed')
    fireEvent.click(screen.getByRole('button', { name: 'Expand Done column' }))
    expect(modeOf('Done')).toBe('full')
    expect(JSON.parse(localStorage.getItem('board.expandedTerminals.wf') ?? '[]')).toEqual(['done'])
    unmount()
    render(
      <MemoryRouter>
        <TaskBoard labels={labels} tasks={[task()]} runningTaskIds={new Set()} workflowId="wf" />
      </MemoryRouter>,
    )
    expect(modeOf('Done')).toBe('full')
  })

  it('groups into per-repo swimlanes in name order and drag still moves by label', async () => {
    moveLabelMock.mockResolvedValue(task({ label: 'doing' }))
    const tasks = [
      task({ id: 'a', title: 'Alpha task', repo_id: 'r2' }),
      task({ id: 'b', title: 'Beta task', repo_id: 'r1' }),
    ]
    useTasksStore.setState({ tasks, loading: false, error: null })
    render(
      <MemoryRouter>
        <TaskBoard
          labels={labels}
          tasks={tasks}
          runningTaskIds={new Set()}
          workflowId="wf"
          groupByRepo
          repos={[{ id: 'r1', name: 'zebra' }, { id: 'r2', name: 'apple' }]}
        />
      </MemoryRouter>,
    )
    const lanes = screen.getAllByTestId('repo-lane')
    expect(lanes).toHaveLength(2)
    expect(lanes[0].textContent).toContain('apple')
    expect(lanes[1].textContent).toContain('zebra')

    const cardEl = findCardEl('Alpha task')
    const dropZone = lanes[0].querySelectorAll('.flex.flex-col.shrink-0')[1].querySelector('.flex-1.flex.flex-col') as HTMLElement
    stubRect(cardEl, { left: 10, top: 10, width: 200, height: 80 })
    stubRect(dropZone, { left: 400, top: 0, width: 300, height: 600 })
    fireEvent.mouseDown(cardEl, { clientX: 20, clientY: 20, button: 0 })
    fireEvent.mouseMove(document, { clientX: 30, clientY: 20 })
    fireEvent.mouseMove(document, { clientX: 500, clientY: 100 })
    fireEvent.mouseUp(document, { clientX: 500, clientY: 100 })
    await waitFor(() => expect(moveLabelMock).toHaveBeenCalledWith('a', 'doing'))
  })
})

describe('condensed board group drops', () => {
  const labels = [
    label('todo', 0, { agent_ignore: 1 }),
    label('work', 1),
    label('testing', 2),
    label('review', 3),
    label('done', 4, { is_terminal: 1 }),
  ]
  const transitions = [
    { id: 't0', workflow_id: 'wf', from_label: 'todo', to_label: 'work', trigger_type: 'agent' as const },
    { id: 't1', workflow_id: 'wf', from_label: 'work', to_label: 'testing', trigger_type: 'agent' as const },
    { id: 't2', workflow_id: 'wf', from_label: 'testing', to_label: 'review', trigger_type: 'agent' as const },
    { id: 't3', workflow_id: 'wf', from_label: 'review', to_label: 'done', trigger_type: 'agent' as const },
  ]
  const GROUP = 'Work · Testing · Review'
  const tick = () => act(async () => { await new Promise((r) => setTimeout(r, 0)) })

  function setup(t: Task) {
    useTasksStore.setState({ tasks: [t], loading: false, error: null })
    moveLabelMock.mockReset()
    moveLabelMock.mockResolvedValue(t)
    render(
      <MemoryRouter>
        <TaskBoard condensed labels={labels} tasks={[t]} runningTaskIds={new Set()} transitions={transitions} />
      </MemoryRouter>,
    )
  }

  it.each(['testing', 'review'])('a card on %s dropped on its own group does nothing', async (lbl) => {
    setup(task({ label: lbl, blocked_by_count: 2 }))
    await dragCardToColumn('Move me', GROUP)
    expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
    expect(screen.queryByRole('alert')).not.toBeInTheDocument()
    expect(moveLabelMock).not.toHaveBeenCalled()
    expect(useTasksStore.getState().tasks[0].label).toBe(lbl)
  })

  it('a card from outside the group still moves to the first stage', async () => {
    setup(task({ label: 'todo' }))
    await dragCardToColumn('Move me', GROUP)
    await waitFor(() => expect(moveLabelMock).toHaveBeenCalledWith('task-1', 'work'))
  })

  it('own group has neutral drop state while dragging; outside card sees it as legal', async () => {
    setup(task({ label: 'testing' }))
    const cardEl = findCardEl('Move me')
    fireEvent.mouseDown(cardEl, { clientX: 20, clientY: 20, button: 0 })
    fireEvent.mouseMove(document, { clientX: 30, clientY: 20 })
    await tick()
    const zone = findColumnDropZone(GROUP)
    expect(zone.className).not.toMatch(/ring-2|opacity-40/)
    fireEvent.mouseUp(document, { clientX: 30, clientY: 20 })
    await act(async () => { await new Promise((r) => setTimeout(r, 80)) })
  })

  it('a card from todo sees the group as a legal target while dragging', async () => {
    setup(task({ label: 'todo' }))
    const cardEl = findCardEl('Move me')
    fireEvent.mouseDown(cardEl, { clientX: 20, clientY: 20, button: 0 })
    fireEvent.mouseMove(document, { clientX: 30, clientY: 20 })
    await tick()
    expect(findColumnDropZone(GROUP).className).toMatch(/ring-2/)
    fireEvent.mouseUp(document, { clientX: 30, clientY: 20 })
    await act(async () => { await new Promise((r) => setTimeout(r, 80)) })
  })
})
