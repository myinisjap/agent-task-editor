import { describe, it, expect, vi, beforeEach } from 'vitest'
import { act, fireEvent, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { renderWithDataRouter } from '../test/renderWithDataRouter'
import { ApiError } from '../api/client'
import type { AgentConfig, Workflow } from '../api/client'

const { listWorkflows, listAgents, updateAgent, patchAgent, getWorkflow, updateYaml, listTasks } = vi.hoisted(() => ({
  getWorkflow: vi.fn(),
  updateYaml: vi.fn(),
  listTasks: vi.fn(),
  listWorkflows: vi.fn(),
  listAgents: vi.fn(),
  updateAgent: vi.fn(),
  patchAgent: vi.fn(),
}))

vi.mock('../api/client', async () => {
  const actual = await vi.importActual<typeof import('../api/client')>('../api/client')
  return {
    ...actual,
    api: {
      ...actual.api,
      workflows: { ...actual.api.workflows, list: listWorkflows, get: getWorkflow, updateYaml },
      tasks: { ...actual.api.tasks, list: listTasks },
      agents: { ...actual.api.agents, list: listAgents, update: updateAgent, patch: patchAgent },
    },
  }
})

import PipelineOverviewPage from './PipelineOverviewPage'
import { useWorkflowStore } from '../stores/workflow'
import { useAgentsStore } from '../stores/agents'

const lbl = (name: string, i: number, extra: Record<string, unknown> = {}) =>
  ({ id: name, workflow_id: 'w1', name, color: '#6366f1', sort_order: i, agent_ignore: 0, is_terminal: 0, create_pr: 0, wip_limit_hard: 0, verify_mode: 'inherit', verify_command: '', ...extra })
const tr = (from: string, to: string, trigger: string, path = 'success') =>
  ({ id: `${from}-${to}`, workflow_id: 'w1', from_label: from, to_label: to, trigger_type: trigger, path })

const wf = (id = 'w1', name = 'Main'): Workflow => ({
  id, name, description: '',
  labels: [
    lbl('work', 0), lbl('review', 1, { verify_mode: 'disabled' }), lbl('approve', 2, { agent_ignore: 1 }),
    lbl('done', 3, { is_terminal: 1, create_pr: 1 }),
  ],
  transitions: [tr('work', 'review', 'agent'), tr('review', 'approve', 'agent'), tr('approve', 'done', 'human')],
} as unknown as Workflow)

const agent = (id: string, name: string, labels: string[]): AgentConfig =>
  ({ id, name, labels: JSON.stringify(labels), enabled: true, provider_config_id: 'p', provider_config: { provider: 'claude' }, system_prompt: '' }) as unknown as AgentConfig

function renderPage() {
  return renderWithDataRouter(<PipelineOverviewPage />)
}

describe('PipelineOverviewPage', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    listWorkflows.mockResolvedValue([wf()])
    listAgents.mockResolvedValue([agent('a1', 'Coder', ['work']), agent('a2', 'Reviewer', [])])
    getWorkflow.mockResolvedValue(wf())
    updateYaml.mockResolvedValue(wf())
    listTasks.mockResolvedValue({ items: [], nextCursor: null, prevCursor: null })
    updateAgent.mockImplementation(async (_id: string, body: AgentConfig) => ({ config: body }))
    patchAgent.mockImplementation(async () => ({ config: {} }))
    useWorkflowStore.setState({ workflows: [], selectedId: null })
    useAgentsStore.setState({ configs: [], loaded: false })
  })

  it('renders a node per label with staffing and markers', async () => {
    renderPage()
    await screen.findByTestId('pipeline-node-work')
    expect(screen.getByTestId('pipeline-node-work')).toHaveTextContent('Coder')
    expect(screen.getByTestId('pipeline-node-work')).toHaveTextContent('claude')
    expect(screen.getByTestId('pipeline-node-review')).toHaveTextContent('No agent')
    expect(screen.getByTestId('pipeline-node-review')).toHaveTextContent('Verify: disabled')
    expect(screen.getByTestId('pipeline-node-approve')).toHaveTextContent('Human gate')
    expect(screen.getByTestId('pipeline-node-done')).toHaveTextContent('Opens PR')
    expect(screen.getByTestId('pipeline-node-done')).toHaveTextContent('Terminal')
  })

  it('Assign button on an unstaffed node opens the assign panel', async () => {
    renderPage()
    const node = await screen.findByTestId('pipeline-node-review')
    fireEvent.click(within(node).getByText('Assign'))
    expect(screen.getByRole('complementary', { name: /assign agents to review/i })).toBeInTheDocument()
  })

  it('assigning an agent from the panel updates its labels', async () => {
    const user = userEvent.setup()
    renderPage()
    // fireEvent: user-event's mousedown trips d3-zoom's pan handler in jsdom.
    fireEvent.click(await screen.findByTestId('pipeline-node-review'))
    const panel = screen.getByRole('complementary', { name: /assign agents to review/i })
    await user.click(panel.querySelector('input[type=checkbox]:not(:checked)') as HTMLElement)
    await waitFor(() => expect(patchAgent).toHaveBeenCalledTimes(1))
    // Only the label is sent: never the whole agent.
    expect(patchAgent).toHaveBeenCalledWith('a1', { add_labels: ['review'] })
    expect(updateAgent).not.toHaveBeenCalled()
  })

  it('unassigning removes the label', async () => {
    const user = userEvent.setup()
    renderPage()
    fireEvent.click(await screen.findByTestId('pipeline-node-work'))
    await user.click(screen.getByRole('checkbox', { name: /coder/i }))
    await waitFor(() => expect(patchAgent).toHaveBeenCalled())
    expect(patchAgent).toHaveBeenCalledWith('a1', { remove_labels: ['work'] })
    expect(updateAgent).not.toHaveBeenCalled()
  })

  it('shows a workflow selector only when there are several workflows', async () => {
    renderPage()
    await screen.findByTestId('pipeline-node-work')
    expect(screen.queryByLabelText('Workflow')).not.toBeInTheDocument()
  })

  it('switches workflows from the selector', async () => {
    listWorkflows.mockResolvedValue([wf('w1', 'Main'), { ...wf('w2', 'Hotfix'), labels: [lbl('only', 0)] , transitions: [] } as unknown as Workflow])
    const user = userEvent.setup()
    renderPage()
    await user.selectOptions(await screen.findByLabelText('Workflow'), 'w2')
    expect(await screen.findByTestId('pipeline-node-only')).toBeInTheDocument()
  })

  describe('edit mode', () => {
    const edit = async () => {
      const user = userEvent.setup()
      renderPage()
      await screen.findByTestId('pipeline-node-work')
      await user.click(screen.getByRole('button', { name: 'Edit workflow' }))
      return user
    }
    const addLabelNamed = async (user: ReturnType<typeof userEvent.setup>, name: string) => {
      await user.type(screen.getByLabelText('New label name'), name)
      await user.click(screen.getByRole('button', { name: 'Add label' }))
    }

    it('starts clean, and Save is disabled until something changes', async () => {
      await edit()
      expect(screen.queryByTestId('dirty-indicator')).not.toBeInTheDocument()
      expect(screen.getByRole('button', { name: 'Save' })).toBeDisabled()
    })

    it('adds a label, connects it without dragging, and saves the expected payload', async () => {
      const user = await edit()
      await addLabelNamed(user, 'qa')
      expect(await screen.findByTestId('pipeline-node-qa')).toBeInTheDocument()
      expect(screen.getByTestId('dirty-indicator')).toBeInTheDocument()

      await user.selectOptions(screen.getByLabelText('Transition from'), 'review')
      await user.selectOptions(screen.getByLabelText('Transition to'), 'qa')
      await user.selectOptions(screen.getByLabelText('Transition type'), 'human')
      await user.click(screen.getByRole('button', { name: 'Add transition' }))

      await user.click(screen.getByRole('button', { name: 'Save' }))
      await waitFor(() => expect(updateYaml).toHaveBeenCalledTimes(1))
      const [id, body] = updateYaml.mock.calls[0]
      expect(id).toBe('w1')
      const doc = JSON.parse(body)
      expect(doc.labels.map((l: { name: string }) => l.name)).toEqual(['work', 'review', 'approve', 'done', 'qa'])
      expect(doc.labels[3]).toMatchObject({ is_terminal: true, create_pr: true })
      expect(doc.labels[1]).toMatchObject({ verify_mode: 'disabled' })
      expect(doc.transitions).toContainEqual({ from: 'review', to: 'qa', trigger: 'human' })
      expect(doc.transitions).toHaveLength(4)
      // Leaves edit mode after a successful save.
      expect(await screen.findByRole('button', { name: 'Edit workflow' })).toBeInTheDocument()
    })

    it('rejects a duplicate label name inline', async () => {
      const user = await edit()
      await addLabelNamed(user, 'work')
      expect(screen.getByRole('alert')).toHaveTextContent(/already exists/)
      expect(screen.queryByTestId('dirty-indicator')).not.toBeInTheDocument()
    })

    it('discard restores the original graph', async () => {
      const user = await edit()
      await addLabelNamed(user, 'qa')
      await screen.findByTestId('pipeline-node-qa')
      await user.click(screen.getByRole('button', { name: 'Discard' }))
      await user.click(await screen.findByRole('button', { name: 'Discard changes' }))
      expect(screen.queryByTestId('pipeline-node-qa')).not.toBeInTheDocument()
      expect(updateYaml).not.toHaveBeenCalled()
      expect(screen.getByRole('button', { name: 'Edit workflow' })).toBeInTheDocument()
    })

    it('deletes a transition and toggles agent / terminal / verify settings', async () => {
      const user = await edit()
      await user.click(screen.getByRole('button', { name: /delete transition work to review/i }))
      fireEvent.click(screen.getByTestId('pipeline-node-review'))
      const panel = screen.getByRole('region', { name: /edit label review/i })
      await user.click(within(panel).getByRole('checkbox', { name: /agents work this label/i }))
      await user.selectOptions(within(panel).getByLabelText('Verify'), 'custom')
      // custom verify without a command blocks saving
      expect(screen.getByRole('button', { name: 'Save' })).toBeDisabled()
      await user.type(within(panel).getByLabelText('Verify command'), 'npm test')
      await user.type(within(panel).getByLabelText('WIP limit'), '2')
      await user.click(screen.getByRole('button', { name: 'Save' }))
      await waitFor(() => expect(updateYaml).toHaveBeenCalled())
      const doc = JSON.parse(updateYaml.mock.calls[0][1])
      expect(doc.transitions.map((t: { from: string }) => t.from)).toEqual(['review', 'approve'])
      expect(doc.labels[1]).toMatchObject({ agent_ignore: true, verify_mode: 'custom', verify_command: 'npm test', wip_limit: 2 })
    })

    it('sets a human gate on a label', async () => {
      const user = await edit()
      fireEvent.click(screen.getByTestId('pipeline-node-work'))
      const panel = screen.getByRole('region', { name: /edit label work/i })
      await user.click(within(panel).getByRole('checkbox', { name: /human approval gate/i }))
      await user.click(screen.getByRole('button', { name: 'Save' }))
      await waitFor(() => expect(updateYaml).toHaveBeenCalled())
      const doc = JSON.parse(updateYaml.mock.calls[0][1])
      expect(doc.transitions[0]).toEqual({ from: 'work', to: 'review', trigger: 'human', path: 'success' })
    })

    it('blocks deleting a label that has tasks, but lets it be renamed (tasks move with it)', async () => {
      listTasks.mockResolvedValue({ items: [{ id: 't', workflow_id: 'w1', label: 'work' }], nextCursor: null, prevCursor: null })
      const user = await edit()
      fireEvent.click(screen.getByTestId('pipeline-node-work'))
      const panel = await screen.findByRole('region', { name: /edit label work/i })
      await waitFor(() => expect(within(panel).getByRole('button', { name: /delete label/i })).toBeDisabled())
      expect(panel).toHaveTextContent('1 task on this label')
      expect(panel).toHaveTextContent('will move with it')
      await user.type(within(panel).getByLabelText('Label name'), 'x')
      expect(within(panel).getByRole('button', { name: 'Rename' })).toBeEnabled()
      // an unrelated label is free to delete
      fireEvent.click(screen.getByTestId('pipeline-node-approve'))
      const other = screen.getByRole('region', { name: /edit label approve/i })
      await waitFor(() => expect(within(other).getByRole('button', { name: /delete label/i })).toBeEnabled())
      await user.click(within(other).getByRole('button', { name: /delete label/i }))
      expect(screen.queryByTestId('pipeline-node-approve')).not.toBeInTheDocument()
    })

    it('sends renamed_from for a rename, keeping the original name across two renames', async () => {
      const user = await edit()
      fireEvent.click(screen.getByTestId('pipeline-node-work'))
      for (const name of ['build', 'ship']) {
        const panel = await screen.findByRole('region', { name: /edit label/i })
        const input = within(panel).getByLabelText('Label name')
        await user.clear(input)
        await user.type(input, name)
        await user.click(within(panel).getByRole('button', { name: 'Rename' }))
      }
      await user.click(screen.getByRole('button', { name: 'Save' }))
      await waitFor(() => expect(updateYaml).toHaveBeenCalledTimes(1))
      const doc = JSON.parse(updateYaml.mock.calls[0][1])
      expect(doc.labels[0]).toMatchObject({ name: 'ship', renamed_from: 'work' })
      expect(doc.labels[1].renamed_from).toBeUndefined()
      expect(doc.transitions[0]).toMatchObject({ from: 'ship', to: 'review' })
    })

    it('lists what a removed stage still holds and re-sends with confirm_remove', async () => {
      const conflict = new ApiError('stage "approve" is still used by agents Coder', 409, {
        error: 'stage "approve" is still used by agents Coder',
        code: 'stage_has_references',
        stages: [{ stage: 'approve', tasks: 0, archived_tasks: 0, sample_titles: [], agents: ['Coder'], ask_rules: 2, rule_proposals: 0, settings: [] }],
      })
      updateYaml.mockRejectedValueOnce(conflict)
      const user = await edit()
      fireEvent.click(screen.getByTestId('pipeline-node-approve'))
      const other = await screen.findByRole('region', { name: /edit label approve/i })
      await user.click(within(other).getByRole('button', { name: /delete label/i }))
      await user.click(screen.getByRole('button', { name: 'Save' }))
      const notice = await screen.findByRole('alert', { name: /removed stages still in use/i })
      expect(notice).toHaveTextContent('Coder')
      expect(notice).toHaveTextContent('2 ask rules')
      await user.click(within(notice).getByRole('button', { name: 'Remove anyway' }))
      await waitFor(() => expect(updateYaml).toHaveBeenCalledTimes(2))
      expect(updateYaml.mock.calls[1][2]).toEqual({ confirmRemove: true })
    })

    it('a stale save shows the notice, keeps the edits, and both choices work', async () => {
      updateYaml.mockRejectedValueOnce(new ApiError('changed', 409, { error: 'changed', code: 'stale_revision', current_revision: 7 }))
      const user = await edit()
      await addLabelNamed(user, 'qa')
      await user.click(screen.getByRole('button', { name: 'Save' }))
      expect(await screen.findByText(/changed somewhere else/i)).toBeInTheDocument()
      expect(screen.getByTestId('dirty-indicator')).toBeInTheDocument()
      await user.click(screen.getByRole('button', { name: 'Save anyway' }))
      await waitFor(() => expect(updateYaml).toHaveBeenCalledTimes(2))
      expect(updateYaml.mock.calls[1][2]).toMatchObject({ revision: 7 })
    })

    it('Load the newer version discards the draft and reloads', async () => {
      updateYaml.mockRejectedValueOnce(new ApiError('changed', 409, { error: 'changed', code: 'stale_revision', current_revision: 7 }))
      const user = await edit()
      await addLabelNamed(user, 'qa')
      await user.click(screen.getByRole('button', { name: 'Save' }))
      await user.click(await screen.findByRole('button', { name: 'Load the newer version' }))
      await waitFor(() => expect(screen.queryByTestId('dirty-indicator')).not.toBeInTheDocument())
      expect(updateYaml).toHaveBeenCalledTimes(1)
    })

    it('shows server errors inline and stays in edit mode', async () => {
      updateYaml.mockRejectedValue(new Error('label "qa": boom'))
      const user = await edit()
      await addLabelNamed(user, 'qa')
      await user.click(screen.getByRole('button', { name: 'Save' }))
      expect(await screen.findByText('label "qa": boom')).toBeInTheDocument()
      expect(screen.getByTestId('dirty-indicator')).toBeInTheDocument()
    })
  })

  describe('gate approve routes', () => {
    const brokenGate = () => {
      const w = wf()
      return { ...w, labels: [lbl('work', 0), lbl('review', 1), lbl('approve', 2), lbl('done', 3, { is_terminal: 1 })], transitions: [tr('work', 'review', 'agent'), tr('review', 'approve', 'agent'), { ...tr('approve', 'done', 'human'), path: null }] } as unknown as Workflow
    }

    it('warns about a saved gate with no approve route and repairs it into the draft', async () => {
      listWorkflows.mockResolvedValue([brokenGate()])
      const user = userEvent.setup()
      renderPage()
      const warn = await screen.findByRole('list', { name: 'Gate warnings' })
      expect(warn).toHaveTextContent(/approve.*no approve route/)
      await user.click(within(warn).getByRole('button', { name: 'Repair' }))
      expect(screen.getByTestId('dirty-indicator')).toBeInTheDocument()
      await user.click(screen.getByRole('button', { name: 'Save' }))
      await waitFor(() => expect(updateYaml).toHaveBeenCalledTimes(1))
      const doc = JSON.parse(updateYaml.mock.calls[0][1])
      expect(doc.transitions).toContainEqual({ from: 'approve', to: 'done', trigger: 'human', path: 'success' })
    })

    it('does not warn when the approve route exists', async () => {
      renderPage()
      await screen.findByTestId('pipeline-node-work')
      expect(screen.queryByRole('list', { name: 'Gate warnings' })).not.toBeInTheDocument()
    })

    it('shows the label panel warning and repair button while editing', async () => {
      listWorkflows.mockResolvedValue([brokenGate()])
      const user = userEvent.setup()
      renderPage()
      await screen.findByTestId('pipeline-node-work')
      await user.click(screen.getByRole('button', { name: 'Edit workflow' }))
      fireEvent.click(screen.getByTestId('pipeline-node-approve'))
      const panel = screen.getByRole('region', { name: /edit label approve/i })
      expect(within(panel).getByRole('alert')).toHaveTextContent(/no approve route/)
      await user.click(within(panel).getByRole('button', { name: /approve route/ }))
      expect(within(panel).queryByRole('alert')).not.toBeInTheDocument()
    })

    it('asks which exit approves when a gated stage has several exits', async () => {
      const w = wf()
      const multi = { ...w, transitions: [tr('work', 'review', 'agent', null as unknown as string), { ...tr('work', 'approve', 'agent'), path: null }] } as unknown as Workflow
      listWorkflows.mockResolvedValue([multi])
      const user = userEvent.setup()
      renderPage()
      await screen.findByTestId('pipeline-node-work')
      await user.click(screen.getByRole('button', { name: 'Edit workflow' }))
      fireEvent.click(screen.getByTestId('pipeline-node-work'))
      const panel = screen.getByRole('region', { name: /edit label work/i })
      await user.click(within(panel).getByRole('checkbox', { name: /human approval gate/i }))
      await user.selectOptions(within(panel).getByLabelText('Approve route'), 'approve')
      await user.click(within(panel).getByRole('button', { name: /gate with this approve route/i }))
      await user.click(screen.getByRole('button', { name: 'Save' }))
      await waitFor(() => expect(updateYaml).toHaveBeenCalled())
      const doc = JSON.parse(updateYaml.mock.calls[0][1])
      expect(doc.transitions).toContainEqual({ from: 'work', to: 'approve', trigger: 'human', path: 'success' })
      expect(doc.transitions).toContainEqual({ from: 'work', to: 'review', trigger: 'human' })
    })
  })

  describe('shared stage names', () => {
    it('says which other workflows a stage name also applies to', async () => {
      listWorkflows.mockResolvedValue([wf('w1', 'Main'), { ...wf('w2', 'Hotfix'), labels: [lbl('work', 0)], transitions: [] } as unknown as Workflow, { ...wf('w3', 'Docs'), labels: [lbl('other', 0)], transitions: [] } as unknown as Workflow])
      renderPage()
      fireEvent.click(await screen.findByTestId('pipeline-node-work'))
      const panel = screen.getByRole('complementary', { name: /assign agents to work/i })
      expect(panel).toHaveTextContent('Also applies to Work in: Hotfix')
    })

    it('says nothing when the stage name is unique', async () => {
      renderPage()
      fireEvent.click(await screen.findByTestId('pipeline-node-work'))
      expect(screen.getByRole('complementary', { name: /assign agents to work/i })).not.toHaveTextContent('Also applies to')
    })
  })

  describe('leave guard', () => {
    const editNav = async () => {
      const user = userEvent.setup()
      const { router } = renderPage()
      await screen.findByTestId('pipeline-node-work')
      await user.click(screen.getByRole('button', { name: 'Edit workflow' }))
      return { user, router }
    }

    it('asks before navigating away with unsaved edits; Stay keeps them', async () => {
      const { user, router } = await editNav()
      await user.type(screen.getByLabelText('New label name'), 'qa')
      await user.click(screen.getByRole('button', { name: 'Add label' }))
      await act(async () => { void router.navigate('/board') })
      expect(await screen.findByRole('dialog', { name: 'Discard unsaved changes?' })).toBeInTheDocument()
      await user.click(screen.getByRole('button', { name: 'Stay' }))
      expect(router.state.location.pathname).toBe('/')
      expect(screen.getByTestId('pipeline-node-qa')).toBeInTheDocument()
      await act(async () => { void router.navigate('/board') })
      await user.click(await screen.findByRole('button', { name: 'Discard changes' }))
      expect(router.state.location.pathname).toBe('/board')
    })

    it('does not ask when nothing changed', async () => {
      const { router } = await editNav()
      await act(async () => { await router.navigate('/board') })
      expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
      expect(router.state.location.pathname).toBe('/board')
    })

    it('does not ask after a successful save', async () => {
      const { user, router } = await editNav()
      await user.type(screen.getByLabelText('New label name'), 'qa')
      await user.click(screen.getByRole('button', { name: 'Add label' }))
      await user.click(screen.getByRole('button', { name: 'Save' }))
      await screen.findByRole('button', { name: 'Edit workflow' })
      await act(async () => { await router.navigate('/board') })
      expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
      expect(router.state.location.pathname).toBe('/board')
    })
  })
})
