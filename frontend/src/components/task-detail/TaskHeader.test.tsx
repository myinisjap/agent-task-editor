import type React from 'react'
import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest'
import { render, screen } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import type { Task, WorkflowLabel } from '../../api/client'
import type TaskHeaderType from './TaskHeader'
import TaskHeader from './TaskHeader'

// Regression test for #145 / #178 — attachment URLs must go through the same
// BASE_URL-aware base that src/api/client.ts's exported `BASE` constant uses,
// not a hardcoded `/api/v1/uploads/...` path (which 404'd under a non-root
// base like the production `/tasks/` base set in vite.config.ts).
//
// As of #178 attachments are fetched through the authed client
// (`authedRawFetch`) and rendered as object (`blob:`) URLs, so they also carry
// the Authorization header when API_TOKEN is set (#138). The regression
// assertion is therefore that `authedRawFetch` is invoked with a
// BASE_URL-prefixed uploads URL; the rendered <img src> is an opaque blob URL.
//
// `BASE` is computed once at module-evaluation time from
// `import.meta.env.BASE_URL`, so exercising a non-default BASE_URL requires
// `vi.stubEnv` + `vi.resetModules()` + a dynamic import *before* any other
// test in this file (or another file) has already imported client.ts/
// TaskHeader.tsx with the default env — see client.test.ts for the same
// pattern applied to client.ts directly. Because of this we deliberately do
// NOT `vi.mock` client.ts (a mock factory runs once and would freeze BASE at
// its first value); instead we stub the global `fetch` that the real
// `authedRawFetch` calls and assert on the URL it receives.

function baseTask(overrides: Partial<Task> = {}): Task {
  return {
    id: 't1',
    title: 'Test task',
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

const noop = () => {}

function renderHeader(
  TaskHeader: typeof TaskHeaderType,
  task: Task,
  extraProps: Partial<React.ComponentProps<typeof TaskHeaderType>> = {},
) {
  return render(
    <TaskHeader
      task={task}
      repos={[]}
      isStartingColumn={false}
      editingTask={false}
      editTitle=""
      setEditTitle={noop}
      editDesc=""
      setEditDesc={noop}
      editType=""
      setEditType={noop}
      editRepoId=""
      setEditRepoId={noop}
      editMaxCostUsd=""
      setEditMaxCostUsd={noop}
      editPriority={0}
      setEditPriority={noop}
      taskSaving={false}
      taskSaveError=""
      onStartEdit={noop}
      onCancelEdit={noop}
      onTaskSave={noop}
      onDelete={noop}
      onTogglePause={noop}
      actionPending={false}
      onCreatePR={noop}
      creatingPR={false}
      onSyncGitState={noop}
      onBack={noop}
      labels={[]}
      onMoveLabel={noop}
      {...extraProps}
    />,
  )
}

describe('TaskHeader attachment URLs (#145 / #178)', () => {
  let fetchSpy: ReturnType<typeof vi.fn>

  beforeEach(() => {
    vi.resetModules()
    // The real authedRawFetch calls global fetch — stub it with a blob response.
    fetchSpy = vi.fn(async () => ({ ok: true, blob: async () => new Blob(['x']) }) as Response)
    vi.stubGlobal('fetch', fetchSpy)
    // jsdom doesn't implement the object-URL API the component relies on.
    URL.createObjectURL = vi.fn(() => 'blob:mock-url')
    URL.revokeObjectURL = vi.fn()
  })

  afterEach(() => {
    vi.unstubAllEnvs()
    vi.unstubAllGlobals()
    vi.restoreAllMocks()
  })

  // The URL passed to fetch is the first positional argument.
  const fetchedUrls = () => fetchSpy.mock.calls.map((c) => c[0])

  // Production builds set `base: '/tasks/'` in vite.config.ts, so BASE_URL is
  // NOT always '/' — simulate that deployment shape here rather than relying
  // on the test runner's (root, '/') default, which would let this
  // regression test pass by accident.
  it('fetches attachments through a non-root BASE_URL via the authed client', async () => {
    vi.stubEnv('BASE_URL', '/tasks/')
    const { default: TaskHeader } = await import('./TaskHeader')

    renderHeader(TaskHeader, baseTask({ attachments: ['foo.png'] }))

    const img = (await screen.findByAltText('attachment')) as HTMLImageElement
    expect(fetchedUrls()).toContain('/tasks/api/v1/uploads/foo.png')
    expect(img.getAttribute('src')).toBe('blob:mock-url')
  })

  it('opens the blob URL in a new tab on click', async () => {
    vi.stubEnv('BASE_URL', '/tasks/')
    const openSpy = vi.spyOn(window, 'open').mockImplementation(() => null)
    const { default: TaskHeader } = await import('./TaskHeader')

    renderHeader(TaskHeader, baseTask({ attachments: ['foo.png'] }))
    ;(await screen.findByAltText('attachment')).click()

    expect(openSpy).toHaveBeenCalledWith('blob:mock-url', '_blank')
  })

  it('resolves attachment URLs correctly at the default (root) BASE_URL', async () => {
    vi.stubEnv('BASE_URL', '/')
    const { default: TaskHeader } = await import('./TaskHeader')

    renderHeader(TaskHeader, baseTask({ attachments: ['foo.png'] }))

    await screen.findByAltText('attachment')
    expect(fetchedUrls()).toContain('/api/v1/uploads/foo.png')
  })

  // Regression test for the attachment-thrash bug: `task.attachments` is a
  // freshly-parsed array on every refetch (e.g. from a WS-driven
  // `refreshTask()`), so a naive `[task.id, attachments]` dependency array
  // would re-run the fetch effect — revoking and re-downloading every
  // attachment — even when the attachment list is unchanged in content.
  it('does not re-fetch attachments when re-rendered with a new-identity but equal attachments array', async () => {
    vi.stubEnv('BASE_URL', '/')
    const { default: TaskHeader } = await import('./TaskHeader')

    const { rerender } = renderHeader(TaskHeader, baseTask({ attachments: ['foo.png'] }))
    await screen.findByAltText('attachment')
    expect(fetchSpy).toHaveBeenCalledTimes(1)

    // Re-render with a brand new array instance containing the same paths,
    // simulating a WS-driven refetch that re-parses the task JSON.
    rerender(
      <TaskHeader
        task={baseTask({ attachments: ['foo.png'] })}
        repos={[]}
        isStartingColumn={false}
        editingTask={false}
        editTitle=""
        setEditTitle={noop}
        editDesc=""
        setEditDesc={noop}
        editType=""
        setEditType={noop}
        editRepoId=""
        setEditRepoId={noop}
        editMaxCostUsd=""
        setEditMaxCostUsd={noop}
        editPriority={0}
        setEditPriority={noop}
        taskSaving={false}
        taskSaveError=""
        onStartEdit={noop}
        onCancelEdit={noop}
        onTaskSave={noop}
        onDelete={noop}
        onTogglePause={noop}
        actionPending={false}
        onCreatePR={noop}
        creatingPR={false}
        onSyncGitState={noop}
        onBack={noop}
        labels={[]}
        onMoveLabel={noop}
      />,
    )

    // Give any (unwanted) async effect a tick to run.
    await new Promise((r) => setTimeout(r, 0))
    expect(fetchSpy).toHaveBeenCalledTimes(1)
  })
})

describe('TaskHeader should-have-asked button', () => {
  it('renders only when the handler is provided', async () => {
    const onSha = vi.fn()
    const { unmount } = renderHeader(TaskHeader, baseTask({}))
    expect(screen.queryByRole('button', { name: /Should have asked/ })).not.toBeInTheDocument()
    unmount()
    renderHeader(TaskHeader, baseTask({}), { onShouldHaveAsked: onSha })
    await userEvent.click(screen.getByRole('button', { name: /Should have asked/ }))
    expect(onSha).toHaveBeenCalledTimes(1)
  })
})

describe('TaskHeader agent notes modal', () => {
  it('opens a modal with the full notes when the preview is clicked, and closes it', async () => {
    const user = userEvent.setup()
    renderHeader(TaskHeader, baseTask({ agent_notes: 'Some detailed agent notes here.' }))

    // Preview button renders the notes text; the modal is not open yet.
    expect(screen.queryByRole('dialog')).not.toBeInTheDocument()

    await user.click(screen.getByTitle('Click to expand'))

    const dialog = await screen.findByRole('dialog', { name: 'Agent Notes' })
    expect(dialog).toBeInTheDocument()

    await user.click(screen.getByTitle('Close'))

    expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
  })

  it('does not render a clickable notes preview when there are no agent notes', () => {
    renderHeader(TaskHeader, baseTask({ agent_notes: '' }))
    expect(screen.queryByTitle('Click to expand')).not.toBeInTheDocument()
  })

  // issue #264 phase 4 — a task whose source issue closed or lost its sync
  // label is flagged (task.source_state === 'gone') rather than silently
  // orphaned; the board/detail view must surface that.
  it('shows a "source issue closed or unlabeled" badge when source_state is gone', () => {
    renderHeader(TaskHeader, baseTask({ source: 'github', source_ref: 'org/repo#7', source_state: 'gone' }))
    expect(screen.getByText(/source issue closed or unlabeled/i)).toBeInTheDocument()
  })

  it('does not show the gone badge for a source task still in sync', () => {
    renderHeader(TaskHeader, baseTask({ source: 'github', source_ref: 'org/repo#7', source_state: '' }))
    expect(screen.queryByText(/source issue closed or unlabeled/i)).not.toBeInTheDocument()
  })
})

describe('TaskHeader description (mobile modal)', () => {
  const longDescription = 'A very long task description that would otherwise force a lot of scrolling on mobile.'

  afterEach(() => {
    vi.unstubAllGlobals()
  })

  function stubMatchMedia(matches: boolean) {
    vi.stubGlobal('matchMedia', (query: string) => ({
      matches,
      media: query,
      onchange: null,
      addListener: vi.fn(),
      removeListener: vi.fn(),
      addEventListener: vi.fn(),
      removeEventListener: vi.fn(),
      dispatchEvent: vi.fn(),
    }))
  }

  it('renders the description inline (not clickable) on desktop', () => {
    stubMatchMedia(false)
    renderHeader(TaskHeader, baseTask({ description: longDescription }))

    expect(screen.getByText(longDescription)).toBeInTheDocument()
    expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
  })

  it('renders a tappable preview that opens a modal with the full description on mobile, and closes it', async () => {
    stubMatchMedia(true)
    const user = userEvent.setup()
    renderHeader(TaskHeader, baseTask({ description: longDescription }))

    expect(screen.queryByRole('dialog')).not.toBeInTheDocument()

    const preview = screen.getByTitle('Click to expand')
    expect(preview).toBeInTheDocument()

    await user.click(preview)

    const dialog = await screen.findByRole('dialog', { name: 'Description' })
    expect(dialog).toBeInTheDocument()
    expect(screen.getAllByText(longDescription).length).toBeGreaterThan(0)

    await user.click(screen.getByTitle('Close'))

    expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
  })

  it('does not render a description preview/modal on mobile when there is no description', () => {
    stubMatchMedia(true)
    renderHeader(TaskHeader, baseTask({ description: '' }))

    expect(screen.queryByTitle('Click to expand')).not.toBeInTheDocument()
    expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
  })
})

describe('TaskHeader duplicate action', () => {
  it('does not render a Duplicate button when onDuplicate is not provided', () => {
    renderHeader(TaskHeader, baseTask())
    expect(screen.queryByText(/Duplicate/)).not.toBeInTheDocument()
  })

  it('renders a Duplicate button and calls onDuplicate when clicked', async () => {
    const user = userEvent.setup()
    const onDuplicate = vi.fn()
    renderHeader(TaskHeader, baseTask(), { onDuplicate })

    const button = screen.getByText(/Duplicate/)
    await user.click(button)

    expect(onDuplicate).toHaveBeenCalledTimes(1)
  })
})

// #353 — a fuller "not dispatching" explanation replaces the plain Paused
// badge once block_reason is present, and links dependency blocks to the
// DependenciesPanel below rather than duplicating its content here.
describe('TaskHeader block_reason banner (#353)', () => {
  it('renders the block reason message and takes precedence over the plain Paused badge', () => {
    renderHeader(
      TaskHeader,
      baseTask({ paused: true, block_reason: { code: 'paused', message: 'task is paused' } }),
    )

    expect(screen.getByText(/Not dispatching/)).toBeInTheDocument()
    expect(screen.getByText('task is paused')).toBeInTheDocument()
    expect(screen.queryByText('Paused — agents will not pick up this task')).not.toBeInTheDocument()
  })

  it('falls back to the plain Paused badge when there is no block_reason', () => {
    renderHeader(TaskHeader, baseTask({ paused: true }))

    expect(screen.queryByText(/Not dispatching/)).not.toBeInTheDocument()
    expect(screen.getByText('Paused — agents will not pick up this task')).toBeInTheDocument()
  })

  it('renders a countdown for a transient reason with clears_at', () => {
    const clearsAt = new Date(Date.now() + 10 * 60 * 1000).toISOString()
    renderHeader(
      TaskHeader,
      baseTask({
        block_reason: { code: 'rate_limited', message: 'all matching configs are rate-limited', clears_at: clearsAt },
      }),
    )

    expect(screen.getByText(/clears in \d+m/)).toBeInTheDocument()
  })

  it('points at the Dependencies panel for a dependency block instead of duplicating blocker details', () => {
    renderHeader(
      TaskHeader,
      baseTask({ block_reason: { code: 'dependency', message: 'blocked on 1 unresolved dependency' } }),
    )

    expect(screen.getByText(/See Dependencies under Details below/)).toBeInTheDocument()
  })
})

describe('TaskHeader "Move to…" filtering', () => {
  const lbl = (name: string, sort_order: number) =>
    ({ id: name, workflow_id: 'w1', name, color: '#000', sort_order, agent_ignore: 0, is_terminal: 0, create_pr: 0 }) as unknown as WorkflowLabel
  const labels = [lbl('todo', 0), lbl('doing', 1), lbl('review', 2), lbl('done', 3)]
  const transitions = [
    { id: 'a', workflow_id: 'w1', from_label: 'todo', to_label: 'doing', trigger_type: 'human' as const },
    { id: 'b', workflow_id: 'w1', from_label: 'todo', to_label: 'review', trigger_type: 'agent' as const },
  ]

  it('lists only labels reachable via a defined transition', () => {
    renderHeader(TaskHeader, baseTask({ label: 'todo' }), { labels, transitions })
    const options = screen.getAllByRole('option').map((o) => o.textContent)
    expect(options).toEqual(['Move to…', 'Doing', 'Review'])
  })

  it('hides the control when there are no legal targets', () => {
    renderHeader(TaskHeader, baseTask({ label: 'done' }), { labels, transitions })
    expect(screen.queryByRole('combobox')).toBeNull()
  })
})

describe('TaskHeader "Move to…" at a design gate', () => {
  const lbl = (name: string, sort_order: number, extra: object = {}) =>
    ({ id: name, workflow_id: 'w1', name, color: '#000', sort_order, agent_ignore: 0, is_terminal: 0, create_pr: 0, ...extra }) as unknown as WorkflowLabel
  const labels = [lbl('draft', 0), lbl('review', 1, { design_gate: 1 }), lbl('approved', 2, { is_terminal: 1 })]
  const transitions = [
    { id: 'a', workflow_id: 'w1', from_label: 'review', to_label: 'approved', trigger_type: 'human' as const, path: 'success' as const },
    { id: 'b', workflow_id: 'w1', from_label: 'review', to_label: 'draft', trigger_type: 'human' as const, path: 'failure' as const },
  ]

  it('does not offer the success target but still offers other moves', () => {
    renderHeader(TaskHeader, baseTask({ label: 'review' }), { labels, transitions })
    const options = screen.getAllByRole('option').map((o) => o.textContent)
    expect(options).toEqual(['Move to…', 'Draft'])
  })
})
