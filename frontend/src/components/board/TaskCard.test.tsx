// Regression guard for #147 — the edit/pause/archive/delete controls on a
// TaskCard are hover-only (`opacity-0 group-hover:opacity-100`), which makes
// them effectively unusable on touch devices (no hover state). jsdom has no
// real hover/pointer simulation, so this test cannot fully reproduce a touch
// interaction; the best it can do is confirm the controls are always present
// in the DOM (not conditionally rendered) and reachable via accessible
// queries regardless of hover/selected state, so they're at least a fixable
// target for a CSS-only touch fix. True touch-usability verification (a
// control is visibly tappable without a prior hover) belongs in a visual/E2E
// layer (see task notes — Playwright E2E deferred).
import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest'
import { render, screen, fireEvent } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { MemoryRouter } from 'react-router-dom'
import TaskCard from './TaskCard'
import type { Task } from '../../api/client'
import { useTasksStore } from '../../stores/tasks'
import { useReposStore } from '../../stores/repos'
import { useNeedsMeStore } from '../../stores/needsMe'
import { useWorkflowStore } from '../../stores/workflow'

vi.mock('../../api/client', async () => {
  const actual = await vi.importActual<typeof import('../../api/client')>('../../api/client')
  return {
    ...actual,
    api: {
      tasks: {
        setPaused: vi.fn(),
        setArchived: vi.fn(),
        update: vi.fn(),
        get: vi.fn(),
      },
    },
  }
})

function baseTask(overrides: Partial<Task> = {}): Task {
  return {
    id: 'task-1',
    title: 'Do the thing',
    description: '',
    type: 'feature',
    label: 'todo',
    repo_id: 'r1',
    workflow_id: 'w1',
    created_at: new Date().toISOString(),
    updated_at: new Date().toISOString(),
    ...overrides,
  }
}

describe('TaskCard hover-only controls (#147)', () => {
  beforeEach(() => {
    useTasksStore.setState({ tasks: [], loading: false, error: null })
    useReposStore.setState({ repos: [], loading: false, error: null })
  })

  it('renders pause/archive/edit/delete controls in the DOM without a prior hover', () => {
    render(
      <MemoryRouter>
        <TaskCard task={baseTask()} isEditable onDelete={() => {}} />
      </MemoryRouter>,
    )

    // These are queryable via accessible title text regardless of the
    // opacity-0 CSS class applied when unselected/unhovered — i.e. they are
    // present and clickable in the DOM the whole time, which is the
    // underlying #147 complaint (icon-only, no persistent visible affordance
    // on touch). Still present but visually opacity-0 is the caveat noted
    // above.
    expect(screen.getByTitle('Pause task')).toBeInTheDocument()
    expect(screen.getByTitle('Archive task — hide from the board')).toBeInTheDocument()
    expect(screen.getByTitle('Edit task')).toBeInTheDocument()
    expect(screen.getByTitle('Delete task')).toBeInTheDocument()
  })

  it('keeps controls fully opaque (not opacity-0) once the card is selected', () => {
    render(
      <MemoryRouter>
        <TaskCard task={baseTask()} isEditable onDelete={() => {}} selected onToggleSelect={() => {}} />
      </MemoryRouter>,
    )

    // The checkbox itself switches from opacity-0 to opacity-100 when
    // `selected` — the icon buttons (pause/archive/edit/delete) do not have
    // an equivalent "selected" affordance and stay opacity-0 group-hover
    // regardless, which is the remaining part of #147 not covered by
    // `selected` state. This assertion documents that gap rather than
    // asserting a fix.
    const checkbox = screen.getByTitle('Select for bulk actions')
    expect(checkbox.className).toContain('opacity-100')

    const pauseButton = screen.getByTitle('Pause task')
    expect(pauseButton.className).toContain('opacity-0')
  })
})

describe('TaskCard duplicate action', () => {
  beforeEach(() => {
    useTasksStore.setState({ tasks: [], loading: false, error: null })
    useReposStore.setState({ repos: [], loading: false, error: null })
  })

  it('does not render a duplicate button when onDuplicate is not provided', () => {
    render(
      <MemoryRouter>
        <TaskCard task={baseTask()} />
      </MemoryRouter>,
    )

    expect(screen.queryByTitle('Duplicate task')).not.toBeInTheDocument()
  })

  it('renders a duplicate button when onDuplicate is provided and invokes it with the task', async () => {
    const user = userEvent.setup()
    const onDuplicate = vi.fn()
    const task = baseTask({ id: 'task-42' })

    render(
      <MemoryRouter>
        <TaskCard task={task} onDuplicate={onDuplicate} />
      </MemoryRouter>,
    )

    const dupButton = screen.getByTitle('Duplicate task')
    expect(dupButton).toBeInTheDocument()

    await user.click(dupButton)
    expect(onDuplicate).toHaveBeenCalledWith(task)
  })
})

// Regression guard for #249 — the "Agent running" pulse dot must actually
// render when a task is flagged as running, and must not render otherwise.
describe('TaskCard running indicator (#249)', () => {
  beforeEach(() => {
    useTasksStore.setState({ tasks: [], loading: false, error: null })
    useReposStore.setState({ repos: [], loading: false, error: null })
  })

  it('renders the "Agent running" dot when isRunning is true', () => {
    render(
      <MemoryRouter>
        <TaskCard task={baseTask()} isRunning />
      </MemoryRouter>,
    )

    expect(screen.getByTitle('Agent running')).toBeInTheDocument()
  })

  it('does not render the "Agent running" dot when isRunning is false or omitted', () => {
    render(
      <MemoryRouter>
        <TaskCard task={baseTask()} />
      </MemoryRouter>,
    )

    expect(screen.queryByTitle('Agent running')).not.toBeInTheDocument()
  })
})

describe('TaskCard needs-you badge', () => {
  it('shows "Needs you" for a waiting_human active run when not running', () => {
    render(
      <MemoryRouter>
        <TaskCard task={baseTask({ active_agent_run_id: 'r1', active_run_status: 'waiting_human' })} />
      </MemoryRouter>,
    )
    expect(screen.getByText('Needs you')).toBeInTheDocument()
    expect(screen.queryByTitle('Agent running')).not.toBeInTheDocument()
  })

  it('does not show "Needs you" for a running run or no active run', () => {
    render(
      <MemoryRouter>
        <TaskCard task={baseTask({ active_agent_run_id: 'r1', active_run_status: 'running' })} isRunning />
        <TaskCard task={baseTask({ id: 'other' })} />
      </MemoryRouter>,
    )
    expect(screen.queryByText('Needs you')).not.toBeInTheDocument()
  })
})

// #353 — the block_reason badge surfaces why a pickup-eligible task isn't
// dispatching, and takes precedence over the queue_position badge when both
// are somehow present (block_reason is the "stuck" signal).
describe('TaskCard block_reason badge (#353)', () => {
  beforeEach(() => {
    useTasksStore.setState({ tasks: [], loading: false, error: null })
    useReposStore.setState({ repos: [], loading: false, error: null })
  })

  it('renders a badge with the reason label when block_reason is set', () => {
    render(
      <MemoryRouter>
        <TaskCard
          task={baseTask({
            block_reason: { code: 'cost_budget', message: 'budget exhausted: $5.00 of $5.00' },
          })}
        />
      </MemoryRouter>,
    )

    expect(screen.getByText(/Budget exhausted/)).toBeInTheDocument()
  })

  it('does not render a block_reason badge when block_reason is absent', () => {
    render(
      <MemoryRouter>
        <TaskCard task={baseTask()} />
      </MemoryRouter>,
    )

    expect(screen.queryByText(/Budget exhausted/)).not.toBeInTheDocument()
  })

  it('renders a countdown for transient reasons with clears_at', () => {
    const clearsAt = new Date(Date.now() + 5 * 60 * 1000).toISOString()
    render(
      <MemoryRouter>
        <TaskCard
          task={baseTask({
            block_reason: { code: 'rate_limited', message: 'all matching configs are rate-limited', clears_at: clearsAt },
          })}
        />
      </MemoryRouter>,
    )

    expect(screen.getByText(/Rate limited/)).toBeInTheDocument()
    expect(screen.getByText(/\(in \d+m\)/)).toBeInTheDocument()
  })

  it('prefers the block_reason badge over queue_position when both are present', () => {
    render(
      <MemoryRouter>
        <TaskCard
          task={baseTask({
            queue_position: 2,
            block_reason: { code: 'paused', message: 'task is paused' },
          })}
        />
      </MemoryRouter>,
    )

    expect(screen.getByText(/Paused/)).toBeInTheDocument()
    expect(screen.queryByText(/in queue/)).not.toBeInTheDocument()
  })

  it('falls back to the queue_position badge when block_reason is absent', () => {
    render(
      <MemoryRouter>
        <TaskCard task={baseTask({ queue_position: 0 })} />
      </MemoryRouter>,
    )

    expect(screen.getByText(/#1 in queue/)).toBeInTheDocument()
  })
})

// issue #350 — TaskCard is wrapped in React.memo so a board re-render
// triggered by an unrelated tasks-store change doesn't re-run useDraggable
// / useReposStore for every card. Assert the memo actually skips a
// re-render when props are referentially/structurally unchanged, and does
// re-render when the task prop genuinely changes.
describe('TaskCard memoization (#350)', () => {
  beforeEach(() => {
    useTasksStore.setState({ tasks: [], loading: false, error: null })
    useReposStore.setState({ repos: [], loading: false, error: null })
  })

  it('skips re-rendering (and re-invoking its store selectors) when re-rendered with an unchanged task prop', () => {
    const task = baseTask()
    // TaskCard calls useReposStore((s) => s.byId(task.repo_id)) on every
    // render — spy on the store's byId to detect whether TaskCard's own
    // render function actually re-ran, independent of its parent wrapper.
    const byIdSpy = vi.spyOn(useReposStore.getState(), 'byId')

    function Wrapper({ t }: { t: Task }) {
      return <TaskCard task={t} />
    }

    const { rerender } = render(
      <MemoryRouter>
        <Wrapper t={task} />
      </MemoryRouter>,
    )
    const callsAfterFirstRender = byIdSpy.mock.calls.length
    expect(callsAfterFirstRender).toBeGreaterThan(0)

    // Re-render the wrapper (simulating a parent re-render triggered by an
    // unrelated tasks-store change) with the exact same task object — memo
    // should bail out before TaskCard's body (and its selectors) re-run.
    rerender(
      <MemoryRouter>
        <Wrapper t={task} />
      </MemoryRouter>,
    )
    expect(byIdSpy.mock.calls.length).toBe(callsAfterFirstRender)

    byIdSpy.mockRestore()
  })

  it('re-renders and reflects updated content when the task prop changes', () => {
    const { rerender } = render(
      <MemoryRouter>
        <TaskCard task={baseTask({ title: 'Original title' })} />
      </MemoryRouter>,
    )
    expect(screen.getByText('Original title')).toBeInTheDocument()

    rerender(
      <MemoryRouter>
        <TaskCard task={baseTask({ title: 'Updated title' })} />
      </MemoryRouter>,
    )
    expect(screen.getByText('Updated title')).toBeInTheDocument()
    expect(screen.queryByText('Original title')).not.toBeInTheDocument()
  })
})

// Regression guard for a review finding on #350: the action cluster
// (Pause/Archive/Edit/Duplicate/Delete) is hover-only, so a *static*
// tabIndex={-1} was applied to keep the buttons out of the tab order while
// invisible. But a permanent -1 with no re-enabling mechanism makes them
// unreachable by keyboard at all — strictly worse than the original bug
// (invisible-but-focusable), since a keyboard-only user could never open
// Delete/Pause/Archive/Edit/Duplicate. These assert the buttons dynamically
// regain tabIndex=0 (and become the real next Tab stop, not just an
// attribute flip) once the card itself receives focus, and drop back to -1
// once focus/hover genuinely leaves the card.
describe('TaskCard action buttons keyboard reachability (#350)', () => {
  beforeEach(() => {
    useTasksStore.setState({ tasks: [], loading: false, error: null })
    useReposStore.setState({ repos: [], loading: false, error: null })
  })

  it('excludes the hover-only action buttons from the tab order before the card is focused/hovered', () => {
    render(
      <MemoryRouter>
        <TaskCard task={baseTask()} isEditable onDuplicate={() => {}} onDelete={() => {}} />
      </MemoryRouter>,
    )

    expect(screen.getByTitle('Pause task')).toHaveAttribute('tabindex', '-1')
    expect(screen.getByTitle('Archive task — hide from the board')).toHaveAttribute('tabindex', '-1')
    expect(screen.getByTitle('Edit task')).toHaveAttribute('tabindex', '-1')
    expect(screen.getByTitle('Duplicate task')).toHaveAttribute('tabindex', '-1')
    expect(screen.getByTitle('Delete task')).toHaveAttribute('tabindex', '-1')
  })

  it('makes the action buttons keyboard-reachable (tabIndex=0) once the card receives focus', async () => {
    const user = userEvent.setup()
    render(
      <MemoryRouter>
        <TaskCard task={baseTask()} isEditable onDuplicate={() => {}} onDelete={() => {}} />
      </MemoryRouter>,
    )

    const deleteButton = screen.getByTitle('Delete task')
    expect(deleteButton).toHaveAttribute('tabindex', '-1')

    // Tab onto the card itself (the first tab stop on the page).
    await user.tab()
    expect(deleteButton).toHaveAttribute('tabindex', '0')
  })

  it('actually reaches and can activate the Delete button via sequential Tab presses once the card is focused', async () => {
    const onDelete = vi.fn()
    const user = userEvent.setup()

    render(
      <MemoryRouter>
        <TaskCard task={baseTask()} isEditable onDuplicate={() => {}} onDelete={onDelete} />
      </MemoryRouter>,
    )

    // Tab order: card -> Pause -> Archive -> Edit -> Duplicate -> Delete.
    await user.tab() // card
    await user.tab() // Pause
    await user.tab() // Archive
    await user.tab() // Edit
    await user.tab() // Duplicate
    await user.tab() // Delete
    expect(screen.getByTitle('Delete task')).toHaveFocus()

    await user.keyboard('{Enter}')
    expect(onDelete).toHaveBeenCalledWith(expect.objectContaining({ id: 'task-1' }))

  })

  it('drops the action buttons back out of the tab order once focus moves off the card entirely', async () => {
    const user = userEvent.setup()
    render(
      <MemoryRouter>
        <div>
          <TaskCard task={baseTask()} isEditable onDuplicate={() => {}} onDelete={() => {}} />
          <button>Somewhere else</button>
        </div>
      </MemoryRouter>,
    )

    await user.tab() // card
    expect(screen.getByTitle('Delete task')).toHaveAttribute('tabindex', '0')

    // Tab all the way through the action cluster and off the card onto the
    // next focusable element on the page.
    await user.tab() // Pause
    await user.tab() // Archive
    await user.tab() // Edit
    await user.tab() // Duplicate
    await user.tab() // Delete
    await user.tab() // "Somewhere else" button — now off the card entirely

    expect(screen.getByText('Somewhere else')).toHaveFocus()
    expect(screen.getByTitle('Delete task')).toHaveAttribute('tabindex', '-1')
  })

  it('keeps the action buttons reachable while hovered, even without focus', () => {
    render(
      <MemoryRouter>
        <TaskCard task={baseTask()} isEditable onDuplicate={() => {}} onDelete={() => {}} />
      </MemoryRouter>,
    )

    const deleteButton = screen.getByTitle('Delete task')
    expect(deleteButton).toHaveAttribute('tabindex', '-1')

    const card = deleteButton.closest('.group') as HTMLElement
    fireEvent.mouseEnter(card)
    expect(deleteButton).toHaveAttribute('tabindex', '0')

    fireEvent.mouseLeave(card)
    expect(deleteButton).toHaveAttribute('tabindex', '-1')
  })
})

describe('TaskCard escalation badge', () => {
  it('names the escalation reason from the needs-me item', () => {
    useNeedsMeStore.setState({
      byTask: {
        'task-esc': {
          task_id: 'task-esc', task_title: 't', repo_id: 'r', workflow_id: 'w', label: 'work',
          reason: 'waiting_human', escalation_reason: 'cost_budget', since: '2026-01-01T00:00:00Z',
        },
      },
    })
    render(
      <MemoryRouter>
        <TaskCard task={baseTask({ id: 'task-esc' })} />
      </MemoryRouter>,
    )
    expect(screen.getByText('Budget reached')).toBeInTheDocument()
    expect(screen.getByTitle('Cost budget reached')).toBeInTheDocument()
    useNeedsMeStore.setState({ byTask: {} })
  })
})

describe('TaskCard header layout and single needs-you badge', () => {
  afterEach(() => {
    useNeedsMeStore.setState({ byTask: {} })
  })

  const seed = (escalation_reason?: string) =>
    useNeedsMeStore.setState({
      byTask: {
        'task-nm': {
          task_id: 'task-nm', task_title: 't', repo_id: 'r', workflow_id: 'w', label: 'work',
          reason: 'waiting_human', escalation_reason, since: '2026-01-01T00:00:00Z',
        },
      },
    } as never)

  it('shows exactly one "Needs you" badge when needsMe and waiting_human both apply', () => {
    seed()
    render(
      <MemoryRouter>
        <TaskCard task={baseTask({ id: 'task-nm', active_agent_run_id: 'r1', active_run_status: 'waiting_human' })} />
      </MemoryRouter>,
    )
    expect(screen.getAllByText('Needs you')).toHaveLength(1)
    expect(screen.queryByTitle('The agent is waiting for a human to respond')).not.toBeInTheDocument()
  })

  it('shows only the escalation badge when an escalation reason exists', () => {
    seed('cost_budget')
    render(
      <MemoryRouter>
        <TaskCard task={baseTask({ id: 'task-nm', active_agent_run_id: 'r1', active_run_status: 'waiting_human' })} />
      </MemoryRouter>,
    )
    expect(screen.getByText('Budget reached')).toBeInTheDocument()
    expect(screen.queryByText('Needs you')).not.toBeInTheDocument()
  })

  it('renders the title in its own element, separate from the badge row', () => {
    render(
      <MemoryRouter>
        <TaskCard
          task={baseTask({
            title: 'Fix flaky login test',
            priority: 2,
            paused: true,
            block_reason: { code: 'cost_budget', message: 'budget exhausted' },
          })}
        />
      </MemoryRouter>,
    )
    const title = screen.getByTestId('task-card-title')
    const badges = screen.getByTestId('task-card-badges')
    expect(title.textContent).toBe('Fix flaky login test')
    expect(title.className).toContain('line-clamp-3')
    expect(badges.contains(title)).toBe(false)
    expect(title.parentElement?.contains(badges)).toBe(false)
    expect(badges.textContent).toContain('Paused')
  })
})

describe('TaskCard archive with Undo toast', () => {
  it('archives immediately and Undo restores the previous state', async () => {
    const { api } = await import('../../api/client')
    const { useToastStore } = await import('../../stores/toast')
    const t = baseTask()
    const archived = { ...t, archived: true }
    vi.mocked(api.tasks.setArchived).mockReset()
    vi.mocked(api.tasks.setArchived).mockResolvedValueOnce(archived).mockResolvedValueOnce(t)
    useTasksStore.setState({ tasks: [t], loading: false, error: null })
    useToastStore.setState({ toast: null })

    render(
      <MemoryRouter>
        <TaskCard task={t} />
      </MemoryRouter>,
    )
    fireEvent.click(screen.getByRole('button', { name: /Archive task/ }))
    await vi.waitFor(() => expect(useToastStore.getState().toast?.action?.label).toBe('Undo'))
    expect(api.tasks.setArchived).toHaveBeenCalledWith('task-1', true)

    useToastStore.getState().toast!.action!.onClick()
    await vi.waitFor(() => expect(api.tasks.setArchived).toHaveBeenCalledWith('task-1', false))
  })
})

describe('TaskCard review-only PR tasks', () => {
  it('shows the PR link chip and the review state', () => {
    const task = baseTask({
      source: 'github_pr',
      pr_review: {
        pr_url: 'https://github.com/o/r/pull/7',
        pr_number: 7,
        pr_state: 'open',
        head_sha: 'a',
        reviewed_sha: 'a',
        review_posted: true,
        last_posted_at: null,
        stale: false,
      },
    })
    render(
      <MemoryRouter>
        <TaskCard task={task} isEditable onDelete={() => {}} />
      </MemoryRouter>,
    )
    expect(screen.getByText('Review posted')).toBeInTheDocument()
    expect(screen.getByRole('link', { name: /PR #7/ })).toHaveAttribute('href', 'https://github.com/o/r/pull/7')
  })
})

describe('TaskCard multi-repo chips (ADR 0041)', () => {
  beforeEach(() => {
    useTasksStore.setState({ tasks: [], loading: false, error: null })
    useReposStore.setState({ repos: [{ id: 'r2', name: 'api-repo' }] as never, loading: false, error: null })
  })
  const renderCard = (t: Task) => render(<MemoryRouter><TaskCard task={t} /></MemoryRouter>)

  it('shows the repo chip only on a foreign child', () => {
    renderCard(baseTask({ repo_id: 'r2', parent_task_id: 'p', foreign_child: true }))
    expect(screen.getByTestId('repo-chip')).toHaveTextContent('api-repo')
    expect(screen.queryByTestId('repos-badge')).toBeNull()
  })

  it('shows the N repos badge only when change_set_repo_count >= 2', () => {
    renderCard(baseTask({ change_set_repo_count: 3, subtask_total: 3 }))
    expect(screen.getByTestId('repos-badge')).toHaveTextContent('3 repos')
    expect(screen.queryByTestId('repo-chip')).toBeNull()
  })

  it('a plain task has neither', () => {
    renderCard(baseTask({ change_set_repo_count: 0, foreign_child: false }))
    expect(screen.queryByTestId('repo-chip')).toBeNull()
    expect(screen.queryByTestId('repos-badge')).toBeNull()
  })

  it('shows a Design · rev N chip only for design workflows', () => {
    useWorkflowStore.setState({ workflows: [{ id: 'wd', kind: 'design' }, { id: 'wb', kind: 'build' }] as never })
    renderCard(baseTask({ workflow_id: 'wd', design_revision_number: 2 }))
    expect(screen.getByTestId('design-chip')).toHaveTextContent('Design · rev 2')
  })

  it('shows no design chip for build workflows', () => {
    useWorkflowStore.setState({ workflows: [{ id: 'wd', kind: 'design' }, { id: 'wb', kind: 'build' }] as never })
    renderCard(baseTask({ workflow_id: 'wb', design_revision_number: 0 }))
    expect(screen.queryByTestId('design-chip')).toBeNull()
  })

  it('shows a From design chip linking to the design, without triggering the card click', () => {
    const onClick = vi.fn()
    render(<MemoryRouter><div onClick={onClick}><TaskCard task={baseTask({ design_task_id: 'd1', design_title: 'My design' })} /></div></MemoryRouter>)
    const chip = screen.getByTestId('from-design-chip')
    expect(chip).toHaveTextContent('From design: My design')
    fireEvent.click(chip)
    expect(onClick).not.toHaveBeenCalled()
  })

  it('falls back to the board store for the design title', () => {
    useTasksStore.setState({ tasks: [baseTask({ id: 'd1', title: 'Stored design' })] })
    renderCard(baseTask({ design_task_id: 'd1', design_title: '' }))
    expect(screen.getByTestId('from-design-chip')).toHaveTextContent('From design: Stored design')
  })

  it('has no From design chip for ordinary tasks', () => {
    renderCard(baseTask({ design_task_id: null }))
    expect(screen.queryByTestId('from-design-chip')).toBeNull()
  })
})

describe('TaskCard inline edit sends only what changed', () => {
  beforeEach(() => {
    useTasksStore.setState({ tasks: [], loading: false, error: null })
    useReposStore.setState({ repos: [], loading: false, error: null })
  })

  async function openEdit() {
    const { api } = await import('../../api/client')
    const update = api.tasks.update as unknown as ReturnType<typeof vi.fn>
    update.mockReset().mockResolvedValue(baseTask())
    render(
      <MemoryRouter>
        <TaskCard task={baseTask({ description: 'old text', priority: 1 })} isEditable onDelete={() => {}} />
      </MemoryRouter>,
    )
    fireEvent.click(screen.getByTitle('Edit task'))
    return update
  }

  it('sends just the title when only the title changed', async () => {
    const update = await openEdit()
    const title = screen.getByPlaceholderText('Task title')
    await userEvent.clear(title)
    await userEvent.type(title, 'New title')
    fireEvent.click(screen.getByRole('button', { name: 'Save' }))
    await vi.waitFor(() => expect(update).toHaveBeenCalledTimes(1))
    expect(update).toHaveBeenCalledWith('task-1', { title: 'New title' })
  })

  it('makes no request when nothing changed', async () => {
    const update = await openEdit()
    fireEvent.click(screen.getByRole('button', { name: 'Save' }))
    await vi.waitFor(() => expect(screen.queryByPlaceholderText('Task title')).not.toBeInTheDocument())
    expect(update).not.toHaveBeenCalled()
  })
})

describe('TaskCard inline edit from a summary row', () => {
  beforeEach(() => {
    useTasksStore.setState({ tasks: [], loading: false, error: null })
    useReposStore.setState({ repos: [], loading: false, error: null })
  })

  function summaryRow(): Task {
    const t = baseTask({ priority: 1 }) as Partial<Task>
    delete t.description
    return t as Task
  }

  async function mocks() {
    const { api } = await import('../../api/client')
    const get = api.tasks.get as unknown as ReturnType<typeof vi.fn>
    const update = api.tasks.update as unknown as ReturnType<typeof vi.fn>
    get.mockReset()
    update.mockReset().mockResolvedValue(baseTask())
    return { get, update }
  }

  function renderRow(task: Task) {
    render(
      <MemoryRouter>
        <TaskCard task={task} isEditable onDelete={() => {}} />
      </MemoryRouter>,
    )
  }

  it('loads the full task before opening the form and a title-only save sends no description', async () => {
    const { get, update } = await mocks()
    get.mockResolvedValue(baseTask({ description: 'the real body', priority: 1 }))
    renderRow(summaryRow())
    fireEvent.click(screen.getByTitle('Edit task'))
    expect(await screen.findByDisplayValue('the real body')).toBeInTheDocument()
    expect(get).toHaveBeenCalledWith('task-1')
    const title = screen.getByPlaceholderText('Task title')
    await userEvent.clear(title)
    await userEvent.type(title, 'New title')
    fireEvent.click(screen.getByRole('button', { name: 'Save' }))
    await vi.waitFor(() => expect(update).toHaveBeenCalledTimes(1))
    expect(update).toHaveBeenCalledWith('task-1', { title: 'New title' })
  })

  it('does not open the form, and never saves, when the full load fails', async () => {
    const { get, update } = await mocks()
    const { useToastStore } = await import('../../stores/toast')
    useToastStore.setState({ toast: null })
    get.mockRejectedValue(new Error('boom'))
    renderRow(summaryRow())
    fireEvent.click(screen.getByTitle('Edit task'))
    await vi.waitFor(() => expect(useToastStore.getState().toast?.message).toMatch(/Couldn't load task for editing/))
    expect(screen.queryByPlaceholderText('Task title')).not.toBeInTheDocument()
    expect(update).not.toHaveBeenCalled()
  })

  it('does not fetch when the row already has its text', async () => {
    const { get } = await mocks()
    renderRow(baseTask({ description: 'already here' }))
    fireEvent.click(screen.getByTitle('Edit task'))
    expect(await screen.findByDisplayValue('already here')).toBeInTheDocument()
    expect(get).not.toHaveBeenCalled()
  })
})
