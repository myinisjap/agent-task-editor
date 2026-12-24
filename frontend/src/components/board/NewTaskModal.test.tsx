// NewTaskModal tests: workflow is now chosen per-task rather than pinned to
// the board. Verify the workflow <select> renders sorted alphabetically,
// defaults to "Default" when present, shows all repos (not filtered by
// workflow), and submits the chosen workflow_id.
import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest'
import { render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import NewTaskModal from './NewTaskModal'
import type { Repo, Task, Workflow } from '../../api/client'
import { useTasksStore } from '../../stores/tasks'

const reposListMock = vi.fn()
const workflowsListMock = vi.fn()
const templatesListMock = vi.fn()
const createMock = vi.fn()

vi.mock('../../api/client', async () => {
  const actual = await vi.importActual<typeof import('../../api/client')>('../../api/client')
  return {
    ...actual,
    api: {
      repos: { list: (...args: unknown[]) => reposListMock(...args) },
      workflows: { list: (...args: unknown[]) => workflowsListMock(...args) },
      templates: { list: (...args: unknown[]) => templatesListMock(...args) },
      tasks: { create: (...args: unknown[]) => createMock(...args) },
    },
  }
})

function repo(overrides: Partial<Repo> = {}): Repo {
  return {
    id: overrides.id ?? 'repo-1',
    name: overrides.name ?? 'repo-one',
    path: '/tmp/repo-one',
    created_at: new Date().toISOString(),
    ...overrides,
  }
}

function task(overrides: Partial<Task> = {}): Task {
  return {
    id: overrides.id ?? 'source-task-1',
    title: overrides.title ?? 'Fix the flaky test',
    description: overrides.description ?? 'It fails about 1 in 10 runs on CI',
    type: overrides.type ?? 'bug',
    priority: overrides.priority ?? 1,
    label: overrides.label ?? 'in_progress',
    repo_id: overrides.repo_id ?? 'repo-1',
    workflow_id: overrides.workflow_id ?? 'wf-default',
    created_at: overrides.created_at ?? new Date().toISOString(),
    updated_at: overrides.updated_at ?? new Date().toISOString(),
    ...overrides,
  }
}

function workflow(overrides: Partial<Workflow> = {}): Workflow {
  return {
    id: overrides.id ?? 'wf-default',
    name: overrides.name ?? 'Default',
    description: '',
    labels: [],
    transitions: [],
    is_default: (overrides.name ?? 'Default') === 'Default',
    created_at: new Date().toISOString(),
    updated_at: new Date().toISOString(),
    ...overrides,
  }
}

describe('NewTaskModal', () => {
  beforeEach(() => {
    reposListMock.mockReset().mockResolvedValue([repo({ id: 'repo-1', name: 'repo-one' }), repo({ id: 'repo-2', name: 'repo-two' })])
    workflowsListMock.mockReset().mockResolvedValue([
      workflow({ id: 'wf-zebra', name: 'Zebra' }),
      workflow({ id: 'wf-default', name: 'Default' }),
      workflow({ id: 'wf-alpha', name: 'Alpha' }),
    ])
    templatesListMock.mockReset().mockResolvedValue([])
    createMock.mockReset().mockResolvedValue({
      id: 'task-1',
      title: 'New task',
      description: '',
      type: 'feature',
      label: 'not_ready',
      repo_id: 'repo-1',
      workflow_id: 'wf-default',
      created_at: new Date().toISOString(),
      updated_at: new Date().toISOString(),
    })
    useTasksStore.setState({ tasks: [], loading: false, error: null })
  })

  it('shows all repos regardless of their workflow (repos are no longer workflow-scoped)', async () => {
    render(<NewTaskModal onClose={() => {}} />)

    const repoSelect = await screen.findByTestId('new-task-repo-select')
    await waitFor(() => {
      expect(repoSelect.querySelectorAll('option')).toHaveLength(2)
    })
  })

  it('renders the workflow select sorted alphabetically and defaults to "Default"', async () => {
    render(<NewTaskModal onClose={() => {}} />)

    const workflowSelect = await screen.findByTestId('new-task-workflow-select') as HTMLSelectElement
    await waitFor(() => {
      const options = Array.from(workflowSelect.querySelectorAll('option')).map((o) => o.textContent)
      expect(options).toEqual(['Alpha', 'Default', 'Zebra'])
    })
    expect(workflowSelect.value).toBe('wf-default')
  })

  it('falls back to the alphabetically-first workflow when none is named "Default"', async () => {
    workflowsListMock.mockResolvedValue([
      workflow({ id: 'wf-zebra', name: 'Zebra' }),
      workflow({ id: 'wf-alpha', name: 'Alpha' }),
    ])
    render(<NewTaskModal onClose={() => {}} />)

    const workflowSelect = await screen.findByTestId('new-task-workflow-select') as HTMLSelectElement
    await waitFor(() => {
      expect(workflowSelect.value).toBe('wf-alpha')
    })
  })

  it('submits the chosen workflow_id, not the board-hinted one, when the user changes the select', async () => {
    const user = userEvent.setup()
    // Board hints at "Zebra" (e.g. the currently active board workflow).
    render(<NewTaskModal workflow={workflow({ id: 'wf-zebra', name: 'Zebra' })} onClose={() => {}} />)

    const workflowSelect = await screen.findByTestId('new-task-workflow-select') as HTMLSelectElement
    await waitFor(() => expect(workflowSelect.value).toBe('wf-zebra'))

    await user.selectOptions(workflowSelect, 'wf-alpha')

    const titleInput = screen.getByPlaceholderText('Short task description')
    await user.type(titleInput, 'Do the thing')

    await user.click(screen.getByRole('button', { name: 'Create' }))

    await waitFor(() => expect(createMock).toHaveBeenCalled())
    const [body] = createMock.mock.calls[0]
    expect(body).toBeInstanceOf(FormData)
    expect((body as FormData).get('workflow_id')).toBe('wf-alpha')
  })

  it('uses the board-hinted workflow as the initial selection when present in the list', async () => {
    render(<NewTaskModal workflow={workflow({ id: 'wf-zebra', name: 'Zebra' })} onClose={() => {}} />)

    const workflowSelect = await screen.findByTestId('new-task-workflow-select') as HTMLSelectElement
    await waitFor(() => expect(workflowSelect.value).toBe('wf-zebra'))
  })

  describe('templates with a workflow', () => {
    const tpl = (overrides: Record<string, unknown>) => ({
      id: 'tpl-1', name: 'T1', title: 'From template', description: '', type: 'chore',
      created_at: '', updated_at: '', workflow_id: null, ...overrides,
    })

    it('applying a template with a workflow switches the workflow select and submits it', async () => {
      const user = userEvent.setup()
      templatesListMock.mockResolvedValue([tpl({ workflow_id: 'wf-zebra' })])
      render(<NewTaskModal onClose={() => {}} />)

      const workflowSelect = await screen.findByTestId('new-task-workflow-select') as HTMLSelectElement
      await waitFor(() => expect(workflowSelect.value).toBe('wf-default'))
      const templateSelect = await screen.findByRole('option', { name: 'T1' }).then((o) => o.closest('select') as HTMLSelectElement)
      await user.selectOptions(templateSelect, 'tpl-1')
      expect(workflowSelect.value).toBe('wf-zebra')

      await user.click(screen.getByRole('button', { name: 'Create' }))
      await waitFor(() => expect(createMock).toHaveBeenCalled())
      expect((createMock.mock.calls[0][0] as FormData).get('workflow_id')).toBe('wf-zebra')
    })

    it('applying a template without a workflow keeps the current selection', async () => {
      const user = userEvent.setup()
      templatesListMock.mockResolvedValue([tpl({})])
      render(<NewTaskModal onClose={() => {}} />)

      const workflowSelect = await screen.findByTestId('new-task-workflow-select') as HTMLSelectElement
      await waitFor(() => expect(workflowSelect.value).toBe('wf-default'))
      await user.selectOptions(workflowSelect, 'wf-alpha')
      const templateSelect = await screen.findByRole('option', { name: 'T1' }).then((o) => o.closest('select') as HTMLSelectElement)
      await user.selectOptions(templateSelect, 'tpl-1')
      expect(workflowSelect.value).toBe('wf-alpha')
    })
  })

  describe('duplicate mode (source prop)', () => {
    it('pre-fills title (suffixed "(copy)"), description, type, priority, repo, and workflow from the source task, and shows "Duplicate Task" as the heading', async () => {
      const source = task({
        title: 'Fix the flaky test',
        description: 'It fails about 1 in 10 runs on CI',
        type: 'bug',
        priority: 2,
        repo_id: 'repo-2',
        workflow_id: 'wf-alpha',
      })

      render(<NewTaskModal source={source} onClose={() => {}} />)

      expect(screen.getByText('Duplicate Task')).toBeInTheDocument()

      const titleInput = screen.getByPlaceholderText('Short task description') as HTMLInputElement
      expect(titleInput.value).toBe('Fix the flaky test (copy)')

      const descInput = screen.getByPlaceholderText('Additional context for the agent (optional)') as HTMLTextAreaElement
      expect(descInput.value).toBe('It fails about 1 in 10 runs on CI')

      const repoSelect = await screen.findByTestId('new-task-repo-select') as HTMLSelectElement
      await waitFor(() => expect(repoSelect.value).toBe('repo-2'))

      const workflowSelect = await screen.findByTestId('new-task-workflow-select') as HTMLSelectElement
      await waitFor(() => expect(workflowSelect.value).toBe('wf-alpha'))
    })

    it('falls back to the first repo when the source repo no longer exists', async () => {
      const source = task({ repo_id: 'repo-does-not-exist' })
      render(<NewTaskModal source={source} onClose={() => {}} />)

      const repoSelect = await screen.findByTestId('new-task-repo-select') as HTMLSelectElement
      await waitFor(() => expect(repoSelect.value).toBe('repo-1'))
    })

    it('falls back to the default workflow-resolution logic when the source workflow no longer exists', async () => {
      const source = task({ workflow_id: 'wf-does-not-exist' })
      render(<NewTaskModal source={source} onClose={() => {}} />)

      const workflowSelect = await screen.findByTestId('new-task-workflow-select') as HTMLSelectElement
      await waitFor(() => expect(workflowSelect.value).toBe('wf-default'))
    })

    it('starts with no attachments even though the source task may have had some', async () => {
      const source = task({ attachments: ['uploads/foo.png'] })
      render(<NewTaskModal source={source} onClose={() => {}} />)

      // No attachment thumbnails are rendered.
      expect(screen.queryByAltText('foo.png')).not.toBeInTheDocument()
      expect(screen.queryAllByRole('img')).toHaveLength(0)
    })

    it('submits the copied fields via api.tasks.create without mutating the source task', async () => {
      const user = userEvent.setup()
      const source = task({
        title: 'Fix the flaky test',
        description: 'It fails about 1 in 10 runs on CI',
        type: 'bug',
        priority: 2,
        repo_id: 'repo-1',
        workflow_id: 'wf-default',
      })
      const sourceSnapshot = JSON.parse(JSON.stringify(source))

      render(<NewTaskModal source={source} onClose={() => {}} />)

      const titleInput = await screen.findByDisplayValue('Fix the flaky test (copy)')
      await user.click(screen.getByRole('button', { name: 'Create' }))

      await waitFor(() => expect(createMock).toHaveBeenCalled())
      const [body] = createMock.mock.calls[0]
      expect(body).toBeInstanceOf(FormData)
      const fd = body as FormData
      expect(fd.get('title')).toBe('Fix the flaky test (copy)')
      expect(fd.get('description')).toBe('It fails about 1 in 10 runs on CI')
      expect(fd.get('type')).toBe('bug')
      expect(fd.get('priority')).toBe('2')
      expect(fd.get('repo_id')).toBe('repo-1')
      expect(fd.get('workflow_id')).toBe('wf-default')
      expect(fd.getAll('attachments')).toHaveLength(0)

      // The source task object passed in is untouched.
      expect(source).toEqual(sourceSnapshot)
      expect(titleInput).toBeInTheDocument()
    })
  })
})

// issue #350 — NewTaskModal used to be a hand-rolled overlay with no dialog
// role, no Escape handling, and no focus containment. It's now built on the
// shared ModalShell.
describe('NewTaskModal dialog semantics (#350)', () => {
  beforeEach(() => {
    reposListMock.mockReset().mockResolvedValue([repo({ id: 'repo-1', name: 'repo-one' })])
    workflowsListMock.mockReset().mockResolvedValue([workflow({ id: 'wf-default', name: 'Default' })])
    templatesListMock.mockReset().mockResolvedValue([])
    useTasksStore.setState({ tasks: [], loading: false, error: null })
  })

  it('renders with dialog role and an accessible label', async () => {
    render(<NewTaskModal onClose={() => {}} />)
    const dialog = await screen.findByRole('dialog')
    expect(dialog).toHaveAttribute('aria-modal', 'true')
    expect(dialog).toHaveAttribute('aria-label', 'New Task')
  })

  it('uses "Duplicate Task" as the aria-label when duplicating', async () => {
    const source = task({ id: 'src-1' })
    render(<NewTaskModal source={source} onClose={() => {}} />)
    const dialog = await screen.findByRole('dialog')
    expect(dialog).toHaveAttribute('aria-label', 'Duplicate Task')
  })

  it('calls onClose when Escape is pressed', async () => {
    const onClose = vi.fn()
    const user = userEvent.setup()
    render(<NewTaskModal onClose={onClose} />)
    await screen.findByRole('dialog')
    await user.keyboard('{Escape}')
    expect(onClose).toHaveBeenCalledTimes(1)
  })

  it('calls onClose when the backdrop is clicked', async () => {
    const onClose = vi.fn()
    const user = userEvent.setup()
    render(<NewTaskModal onClose={onClose} />)
    const dialog = await screen.findByRole('dialog')
    await user.click(dialog)
    expect(onClose).toHaveBeenCalledTimes(1)
  })

  it('focuses the title input on open', async () => {
    render(<NewTaskModal onClose={() => {}} />)
    const titleInput = await screen.findByPlaceholderText('Short task description')
    expect(titleInput).toHaveFocus()
  })
})

// issue #350 — the unmount-cleanup effect used to list `attachmentPreviews`
// in its deps, so its cleanup ran before every array change (not just
// unmount), revoking still-mounted preview URLs. Attaching a second image
// used to revoke the first's URL while its <img> was still rendered.
describe('NewTaskModal attachment preview revocation (#350)', () => {
  let createSpy: ReturnType<typeof vi.spyOn>
  let revokeSpy: ReturnType<typeof vi.spyOn>

  beforeEach(() => {
    reposListMock.mockReset().mockResolvedValue([repo({ id: 'repo-1', name: 'repo-one' })])
    workflowsListMock.mockReset().mockResolvedValue([workflow({ id: 'wf-default', name: 'Default' })])
    templatesListMock.mockReset().mockResolvedValue([])
    useTasksStore.setState({ tasks: [], loading: false, error: null })

    let n = 0
    createSpy = vi.spyOn(URL, 'createObjectURL').mockImplementation(() => `blob:preview-${++n}`)
    revokeSpy = vi.spyOn(URL, 'revokeObjectURL').mockImplementation(() => {})
  })

  afterEach(() => {
    // Use afterEach (not an in-test mockRestore()) so a failed assertion
    // mid-test can't leak these spies into the next test.
    createSpy.mockRestore()
    revokeSpy.mockRestore()
  })

  function makeImageFile(name: string): File {
    return new File(['fake-image-bytes'], name, { type: 'image/png' })
  }

  it('attaching a second image does not revoke the first preview URL', async () => {
    const user = userEvent.setup()
    render(<NewTaskModal onClose={() => {}} />)
    await screen.findByTestId('new-task-repo-select')

    const fileInput = document.querySelector('input[type="file"]') as HTMLInputElement
    expect(fileInput).toBeTruthy()

    await user.upload(fileInput, makeImageFile('a.png'))
    expect(await screen.findByAltText('a.png')).toBeInTheDocument()
    expect(revokeSpy).not.toHaveBeenCalled()

    await user.upload(fileInput, makeImageFile('b.png'))
    await screen.findByAltText('b.png')

    // Attaching the second file must not have revoked the first's URL —
    // both thumbnails should still be backed by live object URLs.
    expect(revokeSpy).not.toHaveBeenCalled()
    expect(screen.getByAltText('a.png')).toHaveAttribute('src', 'blob:preview-1')
    expect(screen.getByAltText('b.png')).toHaveAttribute('src', 'blob:preview-2')
  })

  it('removeAttachment revokes exactly the removed URL, not survivors', async () => {
    const user = userEvent.setup()
    render(<NewTaskModal onClose={() => {}} />)
    await screen.findByTestId('new-task-repo-select')

    const fileInput = document.querySelector('input[type="file"]') as HTMLInputElement
    await user.upload(fileInput, [makeImageFile('a.png'), makeImageFile('b.png')])
    await screen.findByAltText('a.png')
    await screen.findByAltText('b.png')

    // Remove the first attachment (a.png) — its "Remove" button is the first
    // of the two.
    await user.click(screen.getAllByTitle('Remove')[0])

    expect(revokeSpy).toHaveBeenCalledTimes(1)
    expect(revokeSpy).toHaveBeenCalledWith('blob:preview-1')
    // The survivor's preview is untouched.
    expect(screen.getByAltText('b.png')).toHaveAttribute('src', 'blob:preview-2')
  })

  it('revokes remaining preview URLs on unmount', async () => {
    const user = userEvent.setup()
    const { unmount } = render(<NewTaskModal onClose={() => {}} />)
    await screen.findByTestId('new-task-repo-select')

    const fileInput = document.querySelector('input[type="file"]') as HTMLInputElement
    await user.upload(fileInput, makeImageFile('a.png'))
    await screen.findByAltText('a.png')

    expect(revokeSpy).not.toHaveBeenCalled()
    unmount()
    expect(revokeSpy).toHaveBeenCalledWith('blob:preview-1')
  })

  // Defensive check (see `toSafePreviewSrc` in NewTaskModal.tsx): the
  // attachment thumbnail's `src` must only ever be a `blob:` URL created by
  // this component itself. If `URL.createObjectURL` is ever stubbed/replaced
  // with something that doesn't return a `blob:` string (accidentally or via
  // a future refactor), the guard must blank the `src` rather than pass an
  // untrusted string straight into the DOM.
  it('never renders a preview src that is not a blob: URL', async () => {
    createSpy.mockRestore()
    createSpy = vi.spyOn(URL, 'createObjectURL').mockImplementation(() => 'https://evil.example/x')

    const user = userEvent.setup()
    render(<NewTaskModal onClose={() => {}} />)
    await screen.findByTestId('new-task-repo-select')

    const fileInput = document.querySelector('input[type="file"]') as HTMLInputElement
    await user.upload(fileInput, makeImageFile('a.png'))

    const img = await screen.findByAltText('a.png')
    // React omits the `src` attribute entirely for an empty string rather
    // than rendering `src=""` — either way, the untrusted URL never reaches
    // the DOM.
    expect(img.getAttribute('src')).not.toBe('https://evil.example/x')
    expect(img).not.toHaveAttribute('src', 'https://evil.example/x')
  })

  // `toSafePreviewSrc` reconstructs the URL from `new URL(src).pathname`
  // rather than returning `src` itself (see its comment for why: CodeQL's
  // js/xss-through-dom taint tracking follows a plain `.startsWith()` guard
  // straight through, since the "safe" branch still returns the original
  // tainted string). A real browser blob URL's `pathname` is the full
  // `origin/uuid` opaque-path portion, so the reconstruction must round-trip
  // that exactly for genuine attachments to keep rendering correctly.
  it('renders a realistic browser-shaped blob: URL unchanged', async () => {
    createSpy.mockRestore()
    const realistic = 'blob:http://localhost:3000/8b1d6e2a-9c3f-4a1e-9b0f-1234567890ab'
    createSpy = vi.spyOn(URL, 'createObjectURL').mockImplementation(() => realistic)

    const user = userEvent.setup()
    render(<NewTaskModal onClose={() => {}} />)
    await screen.findByTestId('new-task-repo-select')

    const fileInput = document.querySelector('input[type="file"]') as HTMLInputElement
    await user.upload(fileInput, makeImageFile('a.png'))

    const img = await screen.findByAltText('a.png')
    expect(img).toHaveAttribute('src', realistic)
  })
})

describe('NewTaskModal multi-repo (ADR 0041 stage 4)', () => {
  const gateWf = workflow({
    id: 'wf-default',
    name: 'Default',
    labels: [
      { id: 'l1', workflow_id: 'wf-default', name: 'not_ready', sort_order: 0, agent_ignore: 1, is_terminal: 0 },
      { id: 'l2', workflow_id: 'wf-default', name: 'work', sort_order: 1, agent_ignore: 0, is_terminal: 0 },
    ] as Workflow['labels'],
  })

  async function openList(user: ReturnType<typeof userEvent.setup>) {
    await user.click(await screen.findByTestId('new-task-related-input'))
  }

  beforeEach(() => {
    reposListMock.mockReset().mockResolvedValue([
      repo({ id: 'repo-1', name: 'repo-one' }),
      repo({ id: 'repo-2', name: 'repo-two' }),
      repo({ id: 'repo-3', name: 'repo-three' }),
    ])
    workflowsListMock.mockReset().mockResolvedValue([gateWf])
    templatesListMock.mockReset().mockResolvedValue([])
    createMock.mockReset().mockResolvedValue(task({ id: 'new-1' }))
    useTasksStore.setState({ tasks: [], loading: false, error: null })
  })

  it('hides the picker when only one repo is registered', async () => {
    reposListMock.mockResolvedValue([repo({ id: 'repo-1' })])
    render(<NewTaskModal onClose={() => {}} />)
    await screen.findByTestId('new-task-repo-select')
    expect(screen.queryByTestId('new-task-related-repos')).toBeNull()
  })

  it('excludes the primary repo and drops it from the selection when it becomes primary', async () => {
    const user = userEvent.setup()
    render(<NewTaskModal onClose={() => {}} />)
    await screen.findByTestId('new-task-related-repos')
    await openList(user)
    expect(screen.queryByTestId('new-task-related-option-repo-1')).toBeNull()
    await user.click(screen.getByTestId('new-task-related-option-repo-2'))
    expect(screen.getByTestId('new-task-related-chip-repo-2')).toBeInTheDocument()
    await user.selectOptions(screen.getByTestId('new-task-repo-select'), 'repo-2')
    expect(screen.queryByTestId('new-task-related-chip-repo-2')).toBeNull()
    expect(screen.getByTestId('new-task-repo-notice')).toHaveTextContent('repo-two is now the primary repo')
    await openList(user)
    expect(screen.queryByTestId('new-task-related-option-repo-2')).toBeNull()
    expect(screen.getByTestId('new-task-related-option-repo-1')).toHaveAttribute('aria-selected', 'false')
  })

  it('picks via keyboard', async () => {
    const user = userEvent.setup()
    render(<NewTaskModal onClose={() => {}} />)
    await user.type(await screen.findByPlaceholderText('Short task description'), 'Kb')
    await user.type(await screen.findByTestId('new-task-related-input'), 'three{Enter}')
    await user.click(screen.getByRole('button', { name: 'Create' }))
    await waitFor(() => expect(createMock).toHaveBeenCalled())
    const fd = createMock.mock.calls[0][0] as FormData
    expect(fd.getAll('related_repo_ids')).toEqual(['repo-3'])
  })

  it('Escape closes the list first and the dialog only once the list is closed', async () => {
    const user = userEvent.setup()
    const onClose = vi.fn()
    render(<NewTaskModal onClose={onClose} />)
    await openList(user)
    expect(screen.getByTestId('new-task-related-option-repo-2')).toBeInTheDocument()
    await user.keyboard('{Escape}')
    expect(onClose).not.toHaveBeenCalled()
    expect(screen.queryByTestId('new-task-related-option-repo-2')).toBeNull()
    await user.keyboard('{Escape}')
    expect(onClose).toHaveBeenCalled()
  })

  it('sends repeated related_repo_ids and a children JSON, with the auto-start warning', async () => {
    const user = userEvent.setup()
    render(<NewTaskModal onClose={() => {}} />)
    await screen.findByTestId('new-task-related-repos')
    await user.type(screen.getByPlaceholderText('Short task description'), 'Cross repo')
    await openList(user)
    await user.click(screen.getByTestId('new-task-related-option-repo-2'))
    await user.click(screen.getByTestId('new-task-related-option-repo-3'))
    await user.click(screen.getByTestId('new-task-create-children'))
    await user.type(screen.getByLabelText('Child title for repo-two'), 'Two half')
    expect(await screen.findByTestId('new-task-children-warning')).toHaveTextContent('not_ready')
    await user.click(screen.getByRole('button', { name: 'Create' }))
    await waitFor(() => expect(createMock).toHaveBeenCalled())
    const fd = createMock.mock.calls[0][0] as FormData
    expect(fd.getAll('related_repo_ids')).toEqual(['repo-2', 'repo-3'])
    expect(JSON.parse(fd.get('children') as string)).toEqual([{ repo_id: 'repo-2', title: 'Two half', description: '' }])
  })

  it('sends nothing extra when the feature is unused', async () => {
    const user = userEvent.setup()
    render(<NewTaskModal onClose={() => {}} />)
    await screen.findByTestId('new-task-related-repos')
    await user.type(screen.getByPlaceholderText('Short task description'), 'Plain')
    await user.click(screen.getByRole('button', { name: 'Create' }))
    await waitFor(() => expect(createMock).toHaveBeenCalled())
    const fd = createMock.mock.calls[0][0] as FormData
    expect(fd.has('related_repo_ids')).toBe(false)
    expect(fd.has('children')).toBe(false)
  })

  it('blocks Create when children have no human-gate label to land on', async () => {
    const user = userEvent.setup()
    workflowsListMock.mockResolvedValue([workflow({ id: 'wf-default', name: 'Default', labels: [] })])
    render(<NewTaskModal onClose={() => {}} />)
    await screen.findByTestId('new-task-related-repos')
    await user.type(screen.getByPlaceholderText('Short task description'), 'X')
    await openList(user)
    await user.click(screen.getByTestId('new-task-related-option-repo-2'))
    await user.click(screen.getByTestId('new-task-create-children'))
    await user.type(screen.getByLabelText('Child title for repo-two'), 'c')
    expect(await screen.findByTestId('new-task-children-nogate')).toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Create' })).toBeDisabled()
  })

  it("keeps typed values and shows the limit when the server answers 413", async () => {
    const { ApiError, TOO_LARGE_MESSAGE } = await import("../../api/client")
    createMock.mockReset().mockRejectedValue(new ApiError(TOO_LARGE_MESSAGE, 413, {}))
    const user = userEvent.setup()
    render(<NewTaskModal onClose={() => {}} />)
    await screen.findByTestId("new-task-repo-select")
    const titleInput = screen.getByPlaceholderText("Short task description") as HTMLInputElement
    await user.type(titleInput, "Big upload")
    await user.click(screen.getByRole("button", { name: "Create" }))
    expect(await screen.findByText(/Upload too large.*50 MB per task/)).toBeInTheDocument()
    expect(titleInput.value).toBe("Big upload")
  })
})

describe('NewTaskModal — repos that are not ready', () => {
  beforeEach(() => {
    workflowsListMock.mockReset().mockResolvedValue([workflow()])
    templatesListMock.mockReset().mockResolvedValue([])
    createMock.mockReset()
    useTasksStore.setState({ tasks: [], loading: false, error: null })
  })

  it('does not preselect a repo that is still cloning, marks it, and warns when chosen', async () => {
    reposListMock.mockReset().mockResolvedValue([
      repo({ id: 'repo-1', name: 'repo-one', clone_status: 'cloning' }),
      repo({ id: 'repo-2', name: 'repo-two', clone_status: 'error' }),
      repo({ id: 'repo-3', name: 'repo-three', clone_status: 'ready' }),
    ])
    render(<NewTaskModal onClose={() => {}} />)
    const select = (await screen.findByTestId('new-task-repo-select')) as HTMLSelectElement
    await waitFor(() => expect(select.value).toBe('repo-3'))
    const labels = Array.from(select.querySelectorAll('option')).map((o) => o.textContent)
    expect(labels).toEqual(['repo-one (cloning)', 'repo-two (clone failed)', 'repo-three'])
    expect(screen.queryByTestId('new-task-repo-not-ready')).not.toBeInTheDocument()

    await userEvent.selectOptions(select, 'repo-2')
    expect(screen.getByTestId('new-task-repo-not-ready')).toHaveTextContent(/won't start until the clone succeeds/)
  })

  it('preselects nothing when no repo is ready', async () => {
    reposListMock.mockReset().mockResolvedValue([repo({ id: 'repo-1', name: 'repo-one', clone_status: 'cloning' })])
    render(<NewTaskModal onClose={() => {}} />)
    const select = (await screen.findByTestId('new-task-repo-select')) as HTMLSelectElement
    await waitFor(() => expect(select.querySelectorAll('option')).toHaveLength(2))
    expect(select.value).toBe('')
  })
})

describe('NewTaskModal discard guard', () => {
  beforeEach(() => {
    reposListMock.mockReset().mockResolvedValue([repo({ id: 'repo-1', name: 'repo-one' })])
    workflowsListMock.mockReset().mockResolvedValue([workflow({ id: 'wf-default', name: 'Default' })])
    templatesListMock.mockReset().mockResolvedValue([])
    createMock.mockReset().mockResolvedValue({ id: 't1', title: 'x', description: '', type: 'feature', label: 'not_ready', repo_id: 'repo-1', workflow_id: 'wf-default', created_at: '', updated_at: '' })
    useTasksStore.setState({ tasks: [], loading: false, error: null })
  })
  const title = () => screen.findByPlaceholderText('Short task description')

  it('closes on Escape without asking when nothing was typed', async () => {
    const onClose = vi.fn()
    render(<NewTaskModal onClose={onClose} />)
    await title()
    await userEvent.keyboard('{Escape}')
    expect(onClose).toHaveBeenCalledTimes(1)
  })

  it('asks when text was typed; Keep editing keeps it, Esc on the prompt only closes the prompt', async () => {
    const onClose = vi.fn()
    render(<NewTaskModal onClose={onClose} />)
    await userEvent.type(await title(), 'half done')
    await userEvent.keyboard('{Escape}')
    expect(onClose).not.toHaveBeenCalled()
    expect(screen.getByRole('dialog', { name: 'Discard this task?' })).toBeInTheDocument()
    await userEvent.keyboard('{Escape}')
    expect(screen.queryByRole('dialog', { name: 'Discard this task?' })).not.toBeInTheDocument()
    expect(onClose).not.toHaveBeenCalled()
    expect(screen.getByPlaceholderText('Short task description')).toHaveValue('half done')
  })

  it('Cancel asks too, and Discard closes', async () => {
    const onClose = vi.fn()
    render(<NewTaskModal onClose={onClose} />)
    await userEvent.type(await title(), 'x')
    await userEvent.click(screen.getByRole('button', { name: 'Cancel' }))
    expect(onClose).not.toHaveBeenCalled()
    await userEvent.click(screen.getByRole('button', { name: 'Discard' }))
    expect(onClose).toHaveBeenCalledTimes(1)
  })

  it('asks when a file is attached', async () => {
    const onClose = vi.fn()
    vi.spyOn(URL, 'createObjectURL').mockImplementation(() => 'blob:preview-1')
    const { container } = render(<NewTaskModal onClose={onClose} />)
    await title()
    const input = container.querySelector('input[type="file"]') as HTMLInputElement
    await userEvent.upload(input, new File(['a'], 'a.png', { type: 'image/png' }))
    await userEvent.click(screen.getByRole('button', { name: 'Cancel' }))
    expect(onClose).not.toHaveBeenCalled()
    expect(screen.getByRole('dialog', { name: 'Discard this task?' })).toBeInTheDocument()
  })

  it('a duplicate that is left unchanged closes without asking', async () => {
    const onClose = vi.fn()
    render(<NewTaskModal source={task()} onClose={onClose} />)
    await title()
    await userEvent.click(screen.getByRole('button', { name: 'Cancel' }))
    expect(onClose).toHaveBeenCalledTimes(1)
  })

  it('does not ask after a successful create', async () => {
    const onClose = vi.fn()
    render(<NewTaskModal onClose={onClose} />)
    await userEvent.type(await title(), 'Ship it')
    await waitFor(() => expect(screen.getByRole('button', { name: 'Create' })).toBeEnabled())
    await userEvent.click(screen.getByRole('button', { name: 'Create' }))
    await waitFor(() => expect(onClose).toHaveBeenCalledTimes(1))
    expect(screen.queryByRole('dialog', { name: 'Discard this task?' })).not.toBeInTheDocument()
  })
})
