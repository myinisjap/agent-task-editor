import { describe, it, expect, vi, beforeEach } from 'vitest'
import { act, render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import ReposPage from './ReposPage'
import { ApiError, type Repo, type Workflow } from '../api/client'

const listMock = vi.fn()
const createMock = vi.fn()
const updateMock = vi.fn()
const getMock = vi.fn()
const deleteMock = vi.fn()
const detectRuntimeMock = vi.fn()
const ciCheckMock = vi.fn()
const getVerifyTryMock = vi.fn()
const suggestVerifyMock = vi.fn()
const suggestVerifyAIMock = vi.fn()
const providerConfigsListMock = vi.fn()
const workflowsListMock = vi.fn()
const lessonsMock = vi.fn()
const skillsListMock = vi.fn()
const repoSkillsMock = vi.fn()
const setSkillsMock = vi.fn()
const retryCloneMock = vi.fn()

// Captures the handler ReposPage registers via wsClient.on so tests can push events.
let wsHandler: ((event: { type: string; payload: unknown }) => void) | null = null
vi.mock('../api/ws', () => ({
  wsClient: {
    on: vi.fn((h: (event: { type: string; payload: unknown }) => void) => {
      wsHandler = h
      return () => {
        wsHandler = null
      }
    }),
  },
}))

vi.mock('../api/client', async () => {
  const actual = await vi.importActual<typeof import('../api/client')>('../api/client')
  return {
    ...actual,
    api: {
      ...actual.api,
      repos: {
        ...actual.api.repos,
        list: (...args: unknown[]) => listMock(...args),
        create: (...args: unknown[]) => createMock(...args),
        update: (...args: unknown[]) => updateMock(...args),
        get: (...args: unknown[]) => getMock(...args),
        delete: (...args: unknown[]) => deleteMock(...args),
        retryClone: (...args: unknown[]) => retryCloneMock(...args),
        lessons: (...args: unknown[]) => lessonsMock(...args),
        detectRuntime: (...args: unknown[]) => detectRuntimeMock(...args),
        runtimeCICheck: (...args: unknown[]) => ciCheckMock(...args),
        getVerifyTry: (...args: unknown[]) => getVerifyTryMock(...args),
        suggestVerify: (...args: unknown[]) => suggestVerifyMock(...args),
        suggestVerifyAI: (...args: unknown[]) => suggestVerifyAIMock(...args),
        skills: (...args: unknown[]) => repoSkillsMock(...args),
        setSkills: (...args: unknown[]) => setSkillsMock(...args),
      },
      providerConfigs: { ...actual.api.providerConfigs, list: (...args: unknown[]) => providerConfigsListMock(...args) },
      skills: { ...actual.api.skills, list: (...args: unknown[]) => skillsListMock(...args) },
      workflows: { ...actual.api.workflows, list: (...args: unknown[]) => workflowsListMock(...args) },
    },
  }
})

function repo(overrides: Partial<Repo> = {}): Repo {
  return {
    id: 'repo-1',
    name: 'acme/widgets',
    path: '/tmp/widgets',
    created_at: new Date().toISOString(),
    ...overrides,
  }
}

function workflow(overrides: Partial<Workflow> = {}): Workflow {
  return {
    id: 'wf-1',
    name: 'Default',
    description: '',
    labels: [],
    transitions: [],
    created_at: new Date().toISOString(),
    updated_at: new Date().toISOString(),
    ...overrides,
  }
}

describe('ReposPage — Agent runtime section', () => {
  beforeEach(() => {
    listMock.mockReset().mockResolvedValue([repo()])
    workflowsListMock.mockReset().mockResolvedValue([workflow()])
    createMock.mockReset()
    updateMock.mockReset()
    deleteMock.mockReset()
    detectRuntimeMock.mockReset()
    getVerifyTryMock.mockReset().mockRejectedValue(new Error('no verify try'))
    ciCheckMock.mockReset().mockResolvedValue({ status: 'not_applicable', langs: [] })
    skillsListMock.mockReset().mockResolvedValue([])
    repoSkillsMock.mockReset().mockResolvedValue([])
    setSkillsMock.mockReset().mockResolvedValue([])
  })

  it('renders the Agent runtime section on the create form with add/remove rows', async () => {
    render(<ReposPage />)
    await screen.findByText('acme/widgets')

    await userEvent.click(screen.getByText('+ Add Repo'))
    expect(screen.getByText('Agent runtime')).toBeInTheDocument()
    expect(screen.getByText(/Tasks and chat sessions on this repo run with these toolchains/)).toBeInTheDocument()

    await userEvent.click(screen.getByText('+ Add language'))
    const versionInput = screen.getByPlaceholderText('e.g. 1.21')
    expect(versionInput).toBeInTheDocument()

    const removeButton = within(versionInput.closest('.flex.items-center.gap-2') as HTMLElement).getByText('Remove')
    await userEvent.click(removeButton)
    expect(screen.queryByPlaceholderText('e.g. 1.21')).not.toBeInTheDocument()
  })

  it('prevents adding duplicate languages by disabling already-used options', async () => {
    render(<ReposPage />)
    await screen.findByText('acme/widgets')
    await userEvent.click(screen.getByText('+ Add Repo'))

    await userEvent.click(screen.getByText('+ Add language'))
    const select = screen.getByPlaceholderText('e.g. 1.21').closest('div')!.querySelector('select') as HTMLSelectElement
    expect(select.value).toBe('go')

    await userEvent.click(screen.getByText('+ Add language'))
    const selects = screen.getAllByPlaceholderText('e.g. 1.21').map((input) =>
      input.closest('div')!.querySelector('select') as HTMLSelectElement,
    )
    expect(selects[0].value).toBe('go')
    expect(selects[1].value).toBe('node')
    // The "go" option is disabled in the second row's select.
    const goOption = within(selects[1]).getByRole('option', { name: 'go' }) as HTMLOptionElement
    expect(goOption.disabled).toBe(true)
  })

  it('blocks save on an invalid version and shows an inline error', async () => {
    render(<ReposPage />)
    await screen.findByText('acme/widgets')
    await userEvent.click(screen.getByText('+ Add Repo'))

    await userEvent.type(screen.getByPlaceholderText('org/repo'), 'acme/new')
    await userEvent.type(screen.getByPlaceholderText(/Leave blank to auto-clone/), '/tmp/new')
    await userEvent.click(screen.getByText('+ Add language'))
    await userEvent.type(screen.getByPlaceholderText('e.g. 1.21'), '-bad')

    await userEvent.click(screen.getByText('Add Repo'))

    expect((await screen.findAllByText(/Invalid version for go/)).length).toBeGreaterThan(0)
    expect(createMock).not.toHaveBeenCalled()
  })

  it('includes runtime_languages pins in the create payload', async () => {
    createMock.mockResolvedValue(repo({ id: 'repo-2', name: 'acme/new' }))
    render(<ReposPage />)
    await screen.findByText('acme/widgets')
    await userEvent.click(screen.getByText('+ Add Repo'))

    await userEvent.type(screen.getByPlaceholderText('org/repo'), 'acme/new')
    await userEvent.type(screen.getByPlaceholderText(/Leave blank to auto-clone/), '/tmp/new')
    await userEvent.click(screen.getByText('+ Add language'))
    await userEvent.type(screen.getByPlaceholderText('e.g. 1.21'), '1.21')

    await userEvent.click(screen.getByText('Add Repo'))

    await waitFor(() => expect(createMock).toHaveBeenCalled())
    const body = createMock.mock.calls[0][0]
    expect(body.runtime_languages).toEqual([{ id: 'go', version: '1.21' }])
  })

  it('shows Try it on the edit form only, disabled until a command is typed', async () => {
    render(<ReposPage />)
    await screen.findByText('acme/widgets')

    await userEvent.click(screen.getByText('+ Add Repo'))
    expect(screen.queryByRole('button', { name: 'Try verify command' })).not.toBeInTheDocument()
    await userEvent.click(screen.getByText('Cancel'))

    await userEvent.click(screen.getByText('Edit'))
    const btn = await screen.findByRole('button', { name: 'Try verify command' })
    expect(btn).toBeDisabled()
    await userEvent.type(screen.getByLabelText('Verify command'), 'make test')
    expect(btn).toBeEnabled()
  })

  it('detect fills rows from the mocked response and shows the source hint', async () => {
    detectRuntimeMock.mockResolvedValue({
      suggestions: [{ id: 'go', version: '1.21', source: 'go.mod' }],
    })
    render(<ReposPage />)
    await screen.findByText('acme/widgets')

    await userEvent.click(screen.getByText('Edit'))
    await userEvent.click(screen.getByText('Detect from repo'))

    await waitFor(() => expect(detectRuntimeMock).toHaveBeenCalledWith('repo-1'))
    expect(await screen.findByText('from go.mod')).toBeInTheDocument()
  })

  it('warns when runtime pins mismatch CI and spells out the fix', async () => {
    ciCheckMock.mockResolvedValue({
      status: 'mismatch',
      langs: [{
        lang: 'node', pinned: '26', status: 'mismatch', ci_versions: ['22'],
        message: 'node: pinned 26, CI uses 22 (ci.yml: Frontend job)',
        fix: 'Change the node pin to 22 or update CI to 26.',
      }],
    })
    render(<ReposPage />)
    await screen.findByText('acme/widgets')

    await userEvent.click(screen.getByText('Edit'))

    expect(await screen.findByText('node: pinned 26, CI uses 22 (ci.yml: Frontend job)')).toBeInTheDocument()
    expect(screen.getByText(/Change the node pin to 22/)).toBeInTheDocument()
    expect(ciCheckMock).toHaveBeenCalledWith('repo-1')
  })

  it('shows "Nothing detected." when detection returns no suggestions', async () => {
    detectRuntimeMock.mockResolvedValue({ suggestions: [] })
    render(<ReposPage />)
    await screen.findByText('acme/widgets')

    await userEvent.click(screen.getByText('Edit'))
    await userEvent.click(screen.getByText('Detect from repo'))

    expect(await screen.findByText('Nothing detected.')).toBeInTheDocument()
  })
})

describe('ReposPage — Preview screenshots section', () => {
  beforeEach(() => {
    listMock.mockReset().mockResolvedValue([repo()])
    workflowsListMock.mockReset().mockResolvedValue([workflow()])
    createMock.mockReset()
    updateMock.mockReset()
  })

  it('sends the preview fields in the create payload', async () => {
    createMock.mockResolvedValue(repo({ id: 'repo-2', name: 'acme/new' }))
    render(<ReposPage />)
    await screen.findByText('acme/widgets')
    await userEvent.click(screen.getByText('+ Add Repo'))
    await userEvent.type(screen.getByPlaceholderText('org/repo'), 'acme/new')
    await userEvent.type(screen.getByPlaceholderText(/Leave blank to auto-clone/), '/tmp/new')
    await userEvent.type(screen.getByLabelText('Preview command'), 'npm run dev')
    await userEvent.type(screen.getByLabelText('Preview routes'), '/{enter}/inbox')
    await userEvent.click(screen.getByText('Add Repo'))

    await waitFor(() => expect(createMock).toHaveBeenCalled())
    const body = createMock.mock.calls[0][0]
    expect(body.preview_command).toBe('npm run dev')
    expect(body.preview_routes).toBe('/\n/inbox')
  })
})

describe('ReposPage — Design kit section', () => {
  beforeEach(() => {
    listMock.mockReset().mockResolvedValue([repo()])
    workflowsListMock.mockReset().mockResolvedValue([workflow()])
    createMock.mockReset()
    updateMock.mockReset()
  })

  it('sends design_kit_paths in the create payload', async () => {
    createMock.mockResolvedValue(repo({ id: 'repo-2', name: 'acme/new' }))
    render(<ReposPage />)
    await screen.findByText('acme/widgets')
    await userEvent.click(screen.getByText('+ Add Repo'))
    await userEvent.type(screen.getByPlaceholderText('org/repo'), 'acme/new')
    await userEvent.type(screen.getByPlaceholderText(/Leave blank to auto-clone/), '/tmp/new')
    await userEvent.type(screen.getByLabelText('Design kit paths'), 'frontend/src/index.css')
    await userEvent.click(screen.getByText('Add Repo'))

    await waitFor(() => expect(createMock).toHaveBeenCalled())
    expect(createMock.mock.calls[0][0].design_kit_paths).toBe('frontend/src/index.css')
  })
})

describe('ReposPage — Lessons panel', () => {
  it('opens a per-repo lessons panel via the Lessons button', async () => {
    listMock.mockReset().mockResolvedValue([repo()])
    workflowsListMock.mockReset().mockResolvedValue([workflow()])
    lessonsMock.mockReset().mockResolvedValue([])
    render(<ReposPage />)
    await screen.findByText('acme/widgets')

    await userEvent.click(screen.getByRole('button', { name: 'Lessons' }))

    await waitFor(() => expect(lessonsMock).toHaveBeenCalledWith('repo-1', undefined))
    expect(await screen.findByText('No lessons yet.')).toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Hide lessons' })).toHaveAttribute('aria-expanded', 'true')
  })
})

describe('ReposPage — Skills', () => {
  it('attaches skills on save via setSkills', async () => {
    const sk = (id: string, name: string) => ({ id, name, description: 'd', enabled: true, created_at: '', updated_at: '' })
    listMock.mockReset().mockResolvedValue([repo()])
    workflowsListMock.mockReset().mockResolvedValue([workflow()])
    skillsListMock.mockReset().mockResolvedValue([sk('s1', 'alpha'), sk('s2', 'beta')])
    repoSkillsMock.mockReset().mockResolvedValue([sk('s1', 'alpha')])
    setSkillsMock.mockReset().mockResolvedValue([])
    updateMock.mockReset().mockResolvedValue(repo())
    render(<ReposPage />)
    await screen.findByText('acme/widgets')
    await userEvent.click(screen.getByText('Edit'))
    await userEvent.click(await screen.findByRole('button', { name: 'beta' }))
    await userEvent.click(screen.getByRole('button', { name: /^save/i }))
    await waitFor(() => expect(setSkillsMock).toHaveBeenCalledWith('repo-1', ['s1', 's2']))
  })
})

describe('ReposPage — PR review', () => {
  async function openEdit(r: Repo) {
    listMock.mockReset().mockResolvedValue([r])
    workflowsListMock.mockReset().mockResolvedValue([
      workflow(),
      workflow({
        id: 'wf-pr',
        name: 'PR review',
        labels: [
          { name: 'pr-review', is_terminal: false, agent_ignore: false },
          { name: 'done', is_terminal: true, agent_ignore: false },
        ] as unknown as Workflow['labels'],
      }),
    ])
    skillsListMock.mockReset().mockResolvedValue([])
    repoSkillsMock.mockReset().mockResolvedValue([])
    updateMock.mockReset().mockResolvedValue(r)
    render(<ReposPage />)
    await screen.findByText('acme/widgets')
    await userEvent.click(screen.getByText('Edit'))
    return screen.findByTestId('pr-review-section')
  }

  it('hides the filters until enabled, then saves the policy', async () => {
    const section = await openEdit(repo({ remote_url: 'https://github.com/acme/widgets' }))
    expect(within(section).queryByLabelText(/label filter/i)).toBeNull()
    await userEvent.click(within(section).getByRole('checkbox', { name: /review pull requests/i }))
    // Defaults: OWNER, MEMBER, COLLABORATOR checked.
    expect(within(section).getByRole('checkbox', { name: 'OWNER' })).toBeChecked()
    expect(within(section).getByRole('checkbox', { name: 'CONTRIBUTOR' })).not.toBeChecked()
    await userEvent.type(within(section).getByLabelText(/label filter/i), 'agent-review')
    await userEvent.click(within(section).getByRole('checkbox', { name: 'CONTRIBUTOR' }))
    await userEvent.selectOptions(within(section).getByLabelText(/review workflow/i), 'wf-pr')
    await userEvent.selectOptions(within(section).getByLabelText(/starting label/i), 'pr-review')
    await userEvent.click(screen.getByRole('button', { name: /^save/i }))
    await waitFor(() => expect(updateMock).toHaveBeenCalled())
    expect(updateMock.mock.calls[0][1]).toMatchObject({
      pr_review_enabled: true,
      pr_review_label: 'agent-review',
      pr_review_workflow_id: 'wf-pr',
      pr_review_target_label: 'pr-review',
      pr_review_author_assocs: ['OWNER', 'MEMBER', 'COLLABORATOR', 'CONTRIBUTOR'],
    })
  })
})

describe('ReposPage — Suggest verify command', () => {
  beforeEach(() => {
    listMock.mockReset().mockResolvedValue([repo()])
    workflowsListMock.mockReset().mockResolvedValue([workflow()])
    createMock.mockReset()
    updateMock.mockReset()
    ciCheckMock.mockReset().mockResolvedValue({ status: 'not_applicable', langs: [] })
    skillsListMock.mockReset().mockResolvedValue([])
    repoSkillsMock.mockReset().mockResolvedValue([])
    suggestVerifyMock.mockReset()
    suggestVerifyAIMock.mockReset()
    providerConfigsListMock.mockReset().mockResolvedValue([{ id: 'pc-1', name: 'Claude' }])
  })

  it('fills the field unsaved, shows the note, and chips swap the value', async () => {
    suggestVerifyMock.mockResolvedValue({
      suggestions: [
        { command: './scripts/ci-check.sh --fast', source: 'scripts/ci-check.sh', reason: 'CI helper script' },
        { command: 'make check', source: 'Makefile', reason: 'Makefile target' },
        { command: 'go test ./...', source: 'go.mod', reason: 'default' },
      ],
    })
    render(<ReposPage />)
    await screen.findByText('acme/widgets')
    await userEvent.click(screen.getByText('Edit'))
    await userEvent.click(screen.getByRole('button', { name: 'Suggest verify command' }))

    await waitFor(() => expect(suggestVerifyMock).toHaveBeenCalledWith('repo-1'))
    const input = screen.getByLabelText('Verify command') as HTMLInputElement
    await waitFor(() => expect(input.value).toBe('./scripts/ci-check.sh --fast'))
    expect(screen.getByText(/from scripts\/ci-check.sh — CI helper script/)).toBeInTheDocument()
    expect(updateMock).not.toHaveBeenCalled()

    await userEvent.click(screen.getByRole('button', { name: 'Use make check' }))
    expect(input.value).toBe('make check')
    expect(screen.getByText(/from Makefile — Makefile target/)).toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Use ./scripts/ci-check.sh --fast' })).toBeInTheDocument()
    expect(updateMock).not.toHaveBeenCalled()
  })

  it('offers Ask AI when nothing is found and calls the AI endpoint', async () => {
    suggestVerifyMock.mockResolvedValue({ suggestions: [] })
    suggestVerifyAIMock.mockResolvedValue({
      suggestions: [{ command: 'npm test', source: 'ai', reason: 'has a test script' }],
    })
    render(<ReposPage />)
    await screen.findByText('acme/widgets')
    await userEvent.click(screen.getByText('Edit'))
    await userEvent.click(screen.getByRole('button', { name: 'Suggest verify command' }))

    expect(await screen.findByText('Nothing found.')).toBeInTheDocument()
    expect(suggestVerifyAIMock).not.toHaveBeenCalled()
    await userEvent.click(screen.getByRole('button', { name: 'Ask AI for verify command' }))

    await waitFor(() => expect(suggestVerifyAIMock).toHaveBeenCalledWith('repo-1', undefined))
    const input = screen.getByLabelText('Verify command') as HTMLInputElement
    await waitFor(() => expect(input.value).toBe('npm test'))
    expect(screen.getByText(/from ai — has a test script/)).toBeInTheDocument()
  })

  it('shows an inline error when Ask AI fails', async () => {
    suggestVerifyMock.mockResolvedValue({ suggestions: [] })
    suggestVerifyAIMock.mockRejectedValue(new Error('choose a provider'))
    render(<ReposPage />)
    await screen.findByText('acme/widgets')
    await userEvent.click(screen.getByText('Edit'))
    await userEvent.click(screen.getByRole('button', { name: 'Suggest verify command' }))
    await userEvent.click(await screen.findByRole('button', { name: 'Ask AI for verify command' }))
    expect(await screen.findByRole('alert')).toHaveTextContent(/Ask AI failed.*choose a provider/)
  })

  it('shows a hint instead of the button on the add form', async () => {
    render(<ReposPage />)
    await screen.findByText('acme/widgets')
    await userEvent.click(screen.getByText('+ Add Repo'))
    expect(screen.queryByRole('button', { name: 'Suggest verify command' })).not.toBeInTheDocument()
    expect(screen.getByText(/Suggest is available after the repo is added/)).toBeInTheDocument()
  })
})

describe('ReposPage — clone status', () => {
  beforeEach(() => {
    workflowsListMock.mockReset().mockResolvedValue([workflow()])
    ciCheckMock.mockReset().mockResolvedValue({ status: 'not_applicable', langs: [] })
    skillsListMock.mockReset().mockResolvedValue([])
    repoSkillsMock.mockReset().mockResolvedValue([])
    detectRuntimeMock.mockReset()
    suggestVerifyMock.mockReset()
    retryCloneMock.mockReset()
  })

  it('shows Cloning, Failed with git message, and nothing extra when ready', async () => {
    listMock.mockReset().mockResolvedValue([
      repo({ id: 'a', name: 'cloning/one', clone_status: 'cloning' }),
      repo({ id: 'b', name: 'failed/two', clone_status: 'error', clone_error: 'git clone failed: repository not found' }),
      repo({ id: 'c', name: 'ready/three', clone_status: 'ready' }),
    ])
    render(<ReposPage />)
    await screen.findByText('ready/three')
    expect(screen.getByText('Cloning…')).toBeInTheDocument()
    expect(screen.getByText('Clone failed')).toBeInTheDocument()
    expect(screen.getByText('git clone failed: repository not found')).toBeInTheDocument()
    expect(screen.getAllByText(/Cloning…|Clone failed/)).toHaveLength(2)
  })

  it('flips Cloning to Ready on repo.clone_done and to Failed on repo.clone_failed', async () => {
    listMock.mockReset().mockResolvedValue([
      repo({ id: 'a', name: 'cloning/one', clone_status: 'cloning' }),
      repo({ id: 'b', name: 'cloning/two', clone_status: 'cloning' }),
    ])
    render(<ReposPage />)
    await screen.findByText('cloning/one')
    expect(screen.getAllByText('Cloning…')).toHaveLength(2)

    act(() => {
      wsHandler?.({ type: 'repo.clone_done', payload: { repo_id: 'a', clone_status: 'ready', clone_error: '' } })
      wsHandler?.({ type: 'repo.clone_failed', payload: { repo_id: 'b', clone_status: 'error', clone_error: 'git clone failed: nope' } })
    })
    expect(await screen.findByText('git clone failed: nope')).toBeInTheDocument()
    expect(screen.queryByText('Cloning…')).not.toBeInTheDocument()
  })

  it('refetches the list on resync (after a reconnect)', async () => {
    listMock.mockReset().mockResolvedValueOnce([repo({ id: 'a', name: 'cloning/one', clone_status: 'cloning' })])
    render(<ReposPage />)
    await screen.findByText('Cloning…')
    listMock.mockResolvedValue([repo({ id: 'a', name: 'cloning/one', clone_status: 'ready' })])
    act(() => wsHandler?.({ type: 'resync', payload: {} }))
    await waitFor(() => expect(screen.queryByText('Cloning…')).not.toBeInTheDocument())
  })

  it('Retry clone sends the corrected address and shows Cloning', async () => {
    const failed = repo({ id: 'b', name: 'failed/two', remote_url: 'https://example.com/wrong.git', clone_status: 'error', clone_error: 'nope' })
    listMock.mockReset().mockResolvedValue([failed])
    retryCloneMock.mockResolvedValue({ ...failed, remote_url: 'https://example.com/right.git', clone_status: 'cloning', clone_error: '' })
    render(<ReposPage />)
    await userEvent.click(await screen.findByRole('button', { name: 'Retry clone' }))
    const input = screen.getByLabelText('Remote URL to clone') as HTMLInputElement
    expect(input.value).toBe('https://example.com/wrong.git')
    await userEvent.clear(input)
    await userEvent.type(input, 'https://example.com/right.git')
    await userEvent.click(screen.getByRole('button', { name: 'Retry' }))
    await waitFor(() => expect(retryCloneMock).toHaveBeenCalledWith('b', { remote_url: 'https://example.com/right.git' }))
    expect(await screen.findByText('Cloning…')).toBeInTheDocument()
  })

  it('shows a Retry error inline', async () => {
    const failed = repo({ id: 'b', name: 'failed/two', remote_url: 'https://example.com/x.git', clone_status: 'error', clone_error: 'nope' })
    listMock.mockReset().mockResolvedValue([failed])
    retryCloneMock.mockRejectedValue(new Error('clone destination already exists: /x'))
    render(<ReposPage />)
    await userEvent.click(await screen.findByRole('button', { name: 'Retry clone' }))
    await userEvent.click(screen.getByRole('button', { name: 'Retry' }))
    expect(await screen.findByText('clone destination already exists: /x')).toBeInTheDocument()
    expect(retryCloneMock).toHaveBeenCalledWith('b', {})
  })

  it('disables Detect and Suggest for a repo that is not ready, but the form stays editable', async () => {
    listMock.mockReset().mockResolvedValue([repo({ clone_status: 'error', clone_error: 'nope' })])
    render(<ReposPage />)
    await screen.findByText('acme/widgets')
    await userEvent.click(screen.getByText('Edit'))
    expect(screen.getByText('Detect from repo')).toBeDisabled()
    expect(screen.getByRole('button', { name: 'Suggest verify command' })).toBeDisabled()
    expect(screen.getByLabelText('Verify command')).toBeEnabled()
  })
})

describe('ReposPage — only changed fields, conflict check', () => {
  async function openEditRepo() {
    listMock.mockReset().mockResolvedValue([repo({ revision: 4, verify_command: 'make test' })])
    workflowsListMock.mockReset().mockResolvedValue([workflow()])
    skillsListMock.mockReset().mockResolvedValue([])
    repoSkillsMock.mockReset().mockResolvedValue([])
    updateMock.mockReset().mockResolvedValue(repo({ revision: 5 }))
    getMock.mockReset()
    render(<ReposPage />)
    await screen.findByText('acme/widgets')
    await userEvent.click(screen.getByText('Edit'))
    await screen.findByTestId('pr-review-section')
  }
  const stale = () => new ApiError('changed', 409, { error: 'changed', code: 'stale_revision', current_revision: 8 })

  it('sends only the changed field with the loaded revision', async () => {
    await openEditRepo()
    const name = screen.getByDisplayValue('acme/widgets')
    await userEvent.clear(name)
    await userEvent.type(name, 'acme/gadgets')
    await userEvent.click(screen.getByRole('button', { name: /^save/i }))
    await waitFor(() => expect(updateMock).toHaveBeenCalledTimes(1))
    expect(updateMock).toHaveBeenCalledWith('repo-1', { name: 'acme/gadgets' }, { revision: 4 })
  })

  it('sends no request when nothing changed', async () => {
    await openEditRepo()
    await userEvent.click(screen.getByRole('button', { name: /^save/i }))
    await waitFor(() => expect(screen.queryByTestId('pr-review-section')).not.toBeInTheDocument())
    expect(updateMock).not.toHaveBeenCalled()
  })

  it('a 409 keeps the edit and Save anyway re-sends it with the current revision', async () => {
    await openEditRepo()
    updateMock.mockRejectedValueOnce(stale())
    const name = screen.getByDisplayValue('acme/widgets')
    await userEvent.clear(name)
    await userEvent.type(name, 'mine')
    await userEvent.click(screen.getByRole('button', { name: /^save/i }))
    expect(await screen.findByText(/changed somewhere else/i)).toBeInTheDocument()
    expect(screen.getByDisplayValue('mine')).toBeInTheDocument()
    await userEvent.click(screen.getByRole('button', { name: 'Save anyway' }))
    await waitFor(() => expect(updateMock).toHaveBeenCalledTimes(2))
    expect(updateMock).toHaveBeenLastCalledWith('repo-1', { name: 'mine' }, { revision: 8 })
  })

  it('Load the newer version reopens the form with the stored repo', async () => {
    await openEditRepo()
    updateMock.mockRejectedValueOnce(stale())
    getMock.mockResolvedValue(repo({ revision: 8, name: 'renamed-elsewhere' }))
    const name = screen.getByDisplayValue('acme/widgets')
    await userEvent.clear(name)
    await userEvent.type(name, 'mine')
    await userEvent.click(screen.getByRole('button', { name: /^save/i }))
    await userEvent.click(await screen.findByRole('button', { name: 'Load the newer version' }))
    expect(await screen.findByDisplayValue('renamed-elsewhere')).toBeInTheDocument()
    expect(screen.queryByText(/changed somewhere else/i)).not.toBeInTheDocument()
  })
})
