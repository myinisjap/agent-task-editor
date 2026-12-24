// issue #350 — the "New Workflow" modal used to be a hand-rolled overlay
// with only a Cancel button: no dialog role, no Escape, and no
// backdrop-click dismissal at all. It's now built on the shared ModalShell.
//
// issue #332 — loadWorkflow() fired two uncancelled/unguarded fetches per
// workflow switch, so a slow response for workflow A could land after the
// user switched to workflow B and overwrite B's YAML / flowchart / error
// banner (and then Save would write A's YAML onto B). The tests below cover
// the request-sequencing fix.
import { describe, it, expect, vi, beforeEach } from 'vitest'
import { renderWithDataRouter } from '../test/renderWithDataRouter'
import { act, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import WorkflowPage from './WorkflowPage'
import { ApiError, type Workflow } from '../api/client'
import { useWorkflowStore } from '../stores/workflow'

const workflowsListMock = vi.fn()
const workflowsGetMock = vi.fn()
const workflowsCreateMock = vi.fn()
const workflowsUpdateYamlMock = vi.fn()
const authedRawFetchMock = vi.fn()

vi.mock('../api/client', async () => {
  const actual = await vi.importActual<typeof import('../api/client')>('../api/client')
  return {
    ...actual,
    api: {
      ...actual.api,
      workflows: {
        ...actual.api.workflows,
        list: (...args: unknown[]) => workflowsListMock(...args),
        get: (...args: unknown[]) => workflowsGetMock(...args),
        create: (...args: unknown[]) => workflowsCreateMock(...args),
        updateYaml: (...args: unknown[]) => workflowsUpdateYamlMock(...args),
      },
    },
    authedRawFetch: (...args: unknown[]) => authedRawFetchMock(...args),
  }
})

function workflow(overrides: Partial<Workflow> = {}): Workflow {
  return {
    id: overrides.id ?? 'wf-1',
    name: overrides.name ?? 'Default',
    description: '',
    labels: [],
    transitions: [],
    created_at: new Date().toISOString(),
    updated_at: new Date().toISOString(),
    ...overrides,
  }
}

describe('NewWorkflowModal dialog semantics (#350)', () => {
  beforeEach(() => {
    workflowsListMock.mockReset().mockResolvedValue([workflow()])
    workflowsGetMock.mockReset().mockResolvedValue(workflow())
    workflowsCreateMock.mockReset()
    workflowsUpdateYamlMock.mockReset()
    authedRawFetchMock.mockReset().mockResolvedValue({ ok: true, text: () => Promise.resolve('') })
    useWorkflowStore.setState({ workflows: [], loading: false, selectedId: null })
  })

  async function openNewWorkflowModal() {
    renderWithDataRouter(<WorkflowPage />)
    const addButton = await screen.findByText('New Workflow')
    await userEvent.click(addButton)
    return screen.findByRole('dialog')
  }

  it('renders with dialog role and an accessible label', async () => {
    const dialog = await openNewWorkflowModal()
    expect(dialog).toHaveAttribute('aria-modal', 'true')
    expect(dialog).toHaveAttribute('aria-label', 'New Workflow')
  })

  it('closes on Escape (previously had no Escape handling at all)', async () => {
    await openNewWorkflowModal()
    await userEvent.keyboard('{Escape}')
    await waitFor(() => {
      expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
    })
  })

  it('closes on backdrop click (previously had no backdrop dismissal at all)', async () => {
    const dialog = await openNewWorkflowModal()
    await userEvent.click(dialog)
    await waitFor(() => {
      expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
    })
  })

  it('focuses the name input on open', async () => {
    await openNewWorkflowModal()
    const nameInput = await screen.findByPlaceholderText('My Workflow')
    expect(nameInput).toHaveFocus()
  })
})

describe('stale load responses (#332)', () => {
  const WF_A = workflow({ id: 'wf-a', name: 'Workflow A' })
  const WF_B = workflow({ id: 'wf-b', name: 'Workflow B' })

  // Minimal, independently valid YAML for each workflow: a start label
  // reachable chain ending in a terminal label with no outgoing transitions
  // (mirrors the FULL_WORKFLOW fixture in parseWorkflowYaml.test.ts).
  const YAML_A = `name: Workflow A\nlabels:\n  - name: todo\n    sort_order: 0\n  - name: done\n    sort_order: 1\n    is_terminal: true\ntransitions:\n  - from: todo\n    to: done\n`
  const YAML_B = `name: Workflow B\nlabels:\n  - name: backlog\n    sort_order: 0\n  - name: shipped\n    sort_order: 1\n    is_terminal: true\ntransitions:\n  - from: backlog\n    to: shipped\n`

  // A deferred promise so the test controls exactly when workflow A's
  // export.yaml response resolves, relative to workflow B's.
  let resolveAExport: (r: { ok: boolean; status?: number; headers?: Headers; text: () => Promise<string> }) => void
  let aExportPromise: Promise<{ ok: boolean; status?: number; text: () => Promise<string> }>

  beforeEach(() => {
    workflowsListMock.mockReset().mockResolvedValue([WF_A, WF_B])
    workflowsGetMock.mockReset().mockImplementation((id: string) =>
      Promise.resolve(id === 'wf-a' ? WF_A : WF_B),
    )
    workflowsCreateMock.mockReset()
    workflowsUpdateYamlMock.mockReset().mockResolvedValue(WF_B)

    aExportPromise = new Promise((resolve) => { resolveAExport = resolve })
    authedRawFetchMock.mockReset().mockImplementation((url: string) => {
      if (url.includes('wf-a')) return aExportPromise
      if (url.includes('wf-b')) return Promise.resolve({ ok: true, text: () => Promise.resolve(YAML_B) })
      return Promise.resolve({ ok: true, text: () => Promise.resolve('') })
    })

    useWorkflowStore.setState({ workflows: [], loading: false, selectedId: null })
  })

  async function selectAThenB() {
    renderWithDataRouter(<WorkflowPage />)
    const tabA = await screen.findByText('Workflow A')
    const tabB = await screen.findByText('Workflow B')

    await userEvent.click(tabA) // starts A's export fetch (deferred)
    await userEvent.click(tabB) // starts + resolves B's export fetch

    // Wait for B's YAML to land in the textarea.
    await waitFor(() => {
      const textarea = screen.getByPlaceholderText('Enter YAML…') as HTMLTextAreaElement
      expect(textarea.value).toBe(YAML_B)
    })
  }

  it('a late response for a previously-selected workflow does not overwrite the editor', async () => {
    await selectAThenB()

    // Now let A's (stale) export resolve.
    resolveAExport({ ok: true, text: () => Promise.resolve(YAML_A) })

    // Give any stray microtasks a chance to run, then assert B's YAML is
    // still shown.
    await new Promise((r) => setTimeout(r, 10))
    const textarea = screen.getByPlaceholderText('Enter YAML…') as HTMLTextAreaElement
    expect(textarea.value).toBe(YAML_B)
  })

  it('Save never submits a stale workflow YAML to the wrong id', async () => {
    await selectAThenB()
    resolveAExport({ ok: true, text: () => Promise.resolve(YAML_A) })
    await new Promise((r) => setTimeout(r, 10))

    const saveButton = await screen.findByText('Save')
    await userEvent.click(saveButton)

    await waitFor(() => {
      expect(workflowsUpdateYamlMock).toHaveBeenCalled()
    })
    expect(workflowsUpdateYamlMock).toHaveBeenCalledWith('wf-b', YAML_B, expect.anything())
    expect(workflowsUpdateYamlMock).not.toHaveBeenCalledWith('wf-b', YAML_A, expect.anything())
  })

  it('a stale save keeps the editor text and offers both choices, using the exported revision', async () => {
    const { ApiError } = await import('../api/client')
    authedRawFetchMock.mockImplementation((url: string) =>
      Promise.resolve({ ok: true, headers: new Headers({ ETag: '"5"' }), text: () => Promise.resolve(url.includes('wf-b') ? YAML_B : YAML_A) }),
    )
    workflowsUpdateYamlMock
      .mockReset()
      .mockRejectedValueOnce(new ApiError('changed', 409, { error: 'changed', code: 'stale_revision', current_revision: 9 }))
      .mockResolvedValue(WF_B)
    await selectAThenB()
    resolveAExport({ ok: true, headers: new Headers({ ETag: '"5"' }), text: () => Promise.resolve(YAML_A) })
    await new Promise((r) => setTimeout(r, 10))
    await userEvent.click(await screen.findByText('Save'))
    expect(await screen.findByText(/changed somewhere else/i)).toBeInTheDocument()
    expect(workflowsUpdateYamlMock.mock.calls[0][2]).toMatchObject({ revision: 5 })
    expect((screen.getByPlaceholderText('Enter YAML…') as HTMLTextAreaElement).value).toBe(YAML_B)

    await userEvent.click(screen.getByRole('button', { name: 'Save anyway' }))
    await waitFor(() => expect(workflowsUpdateYamlMock).toHaveBeenCalledTimes(2))
    expect(workflowsUpdateYamlMock.mock.calls[1][2]).toMatchObject({ revision: 9 })
    await waitFor(() => expect(screen.queryByText(/changed somewhere else/i)).not.toBeInTheDocument())
  })

  it('a late failure for a previously-selected workflow does not show an error banner', async () => {
    await selectAThenB()

    resolveAExport({ ok: false, status: 500, text: () => Promise.resolve('') })
    await new Promise((r) => setTimeout(r, 10))

    expect(screen.queryByText(/Failed to load workflow YAML/)).not.toBeInTheDocument()
  })
})

describe('stage conflicts from the server', () => {
  const WF = workflow({ id: 'wf-1', name: 'Flow' })
  const YAML = `name: Flow\nlabels:\n  - name: todo\n    sort_order: 0\n  - name: done\n    sort_order: 1\n    is_terminal: true\ntransitions:\n  - from: todo\n    to: done\n`

  beforeEach(() => {
    workflowsListMock.mockReset().mockResolvedValue([WF])
    workflowsGetMock.mockReset().mockResolvedValue(WF)
    workflowsUpdateYamlMock.mockReset()
    authedRawFetchMock.mockReset().mockResolvedValue({ ok: true, text: () => Promise.resolve(YAML) })
    useWorkflowStore.setState({ workflows: [], loading: false, selectedId: null })
  })

  async function save() {
    renderWithDataRouter(<WorkflowPage />)
    await waitFor(() => expect((screen.getByPlaceholderText('Enter YAML…') as HTMLTextAreaElement).value).toBe(YAML))
    await userEvent.click(await screen.findByText('Save'))
  }

  it('shows the server explanation when a stage still holds tasks', async () => {
    const msg = 'stage "work" still holds 2 tasks (e.g. "a", "b"); move them first or set renamed_from on the label that replaces it'
    workflowsUpdateYamlMock.mockRejectedValue(new ApiError(msg, 409, { error: msg, code: 'stage_has_tasks', stages: [] }))
    await save()
    expect(await screen.findByText(msg)).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: 'Remove anyway' })).not.toBeInTheDocument()
  })

  it('lists references and re-sends with confirm_remove on "Remove anyway"', async () => {
    const msg = 'stage "work" is still used by agents Coder'
    workflowsUpdateYamlMock.mockRejectedValueOnce(new ApiError(msg, 409, {
      error: msg, code: 'stage_has_references',
      stages: [{ stage: 'work', tasks: 0, archived_tasks: 0, sample_titles: [], agents: ['Coder'], ask_rules: 1, rule_proposals: 0, settings: ['repo foo: pr_review_target_label'] }],
    }))
    workflowsUpdateYamlMock.mockResolvedValue(WF)
    await save()
    const notice = await screen.findByRole('alert', { name: /removed stages still in use/i })
    expect(notice).toHaveTextContent('Coder')
    expect(notice).toHaveTextContent('repo foo: pr_review_target_label')
    await userEvent.click(screen.getByRole('button', { name: 'Remove anyway' }))
    await waitFor(() => expect(workflowsUpdateYamlMock).toHaveBeenCalledTimes(2))
    expect(workflowsUpdateYamlMock).toHaveBeenLastCalledWith('wf-1', YAML, { confirmRemove: true })
  })
})

describe('YAML save: the server is the judge', () => {
  const EXPORTED = `name: Gated\nlabels:\n  - name: review\n    color: '#222222'\n    sort_order: 0\n    verify_mode: custom\n    verify_command: |\n      make lint\n      make test\n    autonomy:\n      mode: on_flags\n      ask_on:\n        - migration\n        - dependencies\n  - name: done\n    color: '#444444'\n    sort_order: 1\n    is_terminal: true\ntransitions:\n  - from: review\n    to: done\n    trigger: human\n    path: success\n`
  const WF = workflow({ id: 'wf-g', name: 'Gated' })

  beforeEach(() => {
    workflowsListMock.mockReset().mockResolvedValue([WF])
    workflowsGetMock.mockReset().mockResolvedValue(WF)
    workflowsUpdateYamlMock.mockReset().mockResolvedValue(WF)
    useWorkflowStore.setState({ workflows: [], loading: false, selectedId: null })
  })

  const open = async (text: string) => {
    authedRawFetchMock.mockReset().mockResolvedValue({ ok: true, text: () => Promise.resolve(text) })
    renderWithDataRouter(<WorkflowPage />)
    await screen.findByText('Gated')
    await waitFor(() => expect((screen.getByPlaceholderText('Enter YAML…') as HTMLTextAreaElement).value).toBe(text))
  }

  it('saves exported YAML with Ask on flags lists and a multi-line verify command byte for byte', async () => {
    await open(EXPORTED)
    await userEvent.click(await screen.findByText('Save'))
    await waitFor(() => expect(workflowsUpdateYamlMock).toHaveBeenCalled())
    expect(workflowsUpdateYamlMock.mock.calls[0][1]).toBe(EXPORTED)
    expect(screen.queryByText(/Could not parse YAML/)).not.toBeInTheDocument()
  })

  it('sends text the client cannot parse and shows the server error with its line', async () => {
    const bad = 'name: [unclosed\nlabels: x\n'
    workflowsUpdateYamlMock.mockRejectedValue(new Error('invalid yaml: yaml: line 2: did not find expected key'))
    await open(bad)
    await userEvent.click(await screen.findByText('Save'))
    await waitFor(() => expect(workflowsUpdateYamlMock).toHaveBeenCalled())
    expect(workflowsUpdateYamlMock.mock.calls[0][1]).toBe(bad)
    expect(await screen.findByText(/^Line 2: invalid yaml/)).toBeInTheDocument()
  })
})

describe('unsaved-changes guard', () => {
  const WF_A = workflow({ id: 'wf-a', name: 'Workflow A' })
  const WF_B = workflow({ id: 'wf-b', name: 'Workflow B' })
  const YAML_A = `name: Workflow A\nlabels:\n  - name: todo\n    sort_order: 0\n  - name: done\n    sort_order: 1\n    is_terminal: true\ntransitions:\n  - from: todo\n    to: done\n`
  const YAML_B = `name: Workflow B\nlabels:\n  - name: backlog\n    sort_order: 0\n  - name: shipped\n    sort_order: 1\n    is_terminal: true\ntransitions:\n  - from: backlog\n    to: shipped\n`

  beforeEach(() => {
    workflowsListMock.mockReset().mockResolvedValue([WF_A, WF_B])
    workflowsGetMock.mockReset().mockImplementation((id: string) => Promise.resolve(id === 'wf-a' ? WF_A : WF_B))
    workflowsUpdateYamlMock.mockReset().mockResolvedValue(WF_A)
    authedRawFetchMock.mockReset().mockImplementation((url: string) =>
      Promise.resolve({ ok: true, text: () => Promise.resolve(url.includes('wf-a') ? YAML_A : YAML_B) }),
    )
    useWorkflowStore.setState({ workflows: [], loading: false, selectedId: null })
  })

  async function loaded() {
    const r = renderWithDataRouter(<WorkflowPage />)
    const area = (await screen.findByPlaceholderText('Enter YAML…')) as HTMLTextAreaElement
    await waitFor(() => expect(area.value).toBe(YAML_A))
    return { ...r, area }
  }

  it('shows no marker or prompt when nothing changed', async () => {
    await loaded()
    expect(screen.queryByTestId('dirty-indicator')).not.toBeInTheDocument()
    await userEvent.click(screen.getByRole('button', { name: 'Workflow B' }))
    expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
    await waitFor(() => expect((screen.getByPlaceholderText('Enter YAML…') as HTMLTextAreaElement).value).toBe(YAML_B))
  })

  it('asks before switching workflow; Stay keeps the edit', async () => {
    const { area } = await loaded()
    await userEvent.type(area, '# note')
    expect(screen.getByTestId('dirty-indicator')).toHaveTextContent('Unsaved changes')
    await userEvent.click(screen.getByRole('button', { name: 'Workflow B' }))
    expect(screen.getByRole('dialog', { name: 'Discard unsaved changes?' })).toBeInTheDocument()
    await userEvent.click(screen.getByRole('button', { name: 'Stay' }))
    expect(area.value).toBe(YAML_A + '# note')
    await userEvent.click(screen.getByRole('button', { name: 'Workflow B' }))
    await userEvent.click(screen.getByRole('button', { name: 'Discard changes' }))
    await waitFor(() => expect((screen.getByPlaceholderText('Enter YAML…') as HTMLTextAreaElement).value).toBe(YAML_B))
    expect(screen.queryByTestId('dirty-indicator')).not.toBeInTheDocument()
  })

  it('asks before a route change, and a save clears the marker', async () => {
    const { area, router } = await loaded()
    await userEvent.type(area, '# note')
    await act(async () => { void router.navigate('/board') })
    expect(await screen.findByRole('dialog')).toBeInTheDocument()
    await userEvent.click(screen.getByRole('button', { name: 'Stay' }))
    await userEvent.click(screen.getByRole('button', { name: 'Save' }))
    await waitFor(() => expect(screen.queryByTestId('dirty-indicator')).not.toBeInTheDocument())
    await act(async () => { await router.navigate('/board') })
    expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
    expect(router.state.location.pathname).toBe('/board')
  })
})
