import { describe, it, expect, vi, beforeEach } from 'vitest'
import { render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import DesignApprovePanel from './DesignApprovePanel'
import { useWorkflowStore } from '../../stores/workflow'
import { useReposStore } from '../../stores/repos'
import { useTasksStore } from '../../stores/tasks'

const m = vi.hoisted(() => ({ get: vi.fn(), approve: vi.fn() }))
vi.mock('../../api/client', async () => {
  const actual = await vi.importActual<typeof import('../../api/client')>('../../api/client')
  return { ...actual, api: { design: { get: m.get }, tasks: { get: vi.fn().mockResolvedValue({}) } } }
})
vi.mock('./designApproveApi', () => ({ approveDesign: m.approve }))

const pt = (ordinal: number, depends_on: number[], extra = {}) => ({
  id: `p${ordinal}`, ordinal, title: `Task ${ordinal}`, description: `desc ${ordinal}`, type: 'feature', phase: 'build',
  repo_id: null, related_repo_ids: [], depends_on, file_scope: [], artifact_refs: [], ...extra,
})
const view = {
  revision: { id: 'rv', number: 3 }, proposed_tasks: [pt(1, [], { repo_id: 'r1', related_repo_ids: ['r2'] }), pt(2, [1]), pt(3, [2])],
  approval: null, save_default_path: 'docs/designs/my-design/',
}
const lbl = (name: string, is_terminal = 0) => ({ name, is_terminal })

beforeEach(() => {
  localStorage.clear()
  m.get.mockReset(); m.approve.mockReset()
  m.get.mockResolvedValue(view)
  m.approve.mockResolvedValue({ id: 'a' })
  useReposStore.setState({ repos: [{ id: 'r1', name: 'api' }, { id: 'r2', name: 'web' }] as never, fetch: vi.fn() as never })
  useWorkflowStore.setState({
    workflows: [
      { id: 'd', name: 'Design', kind: 'design', design_target_workflow_id: 'b2', design_target_label: 'ready', labels: [] },
      { id: 'b1', name: 'Build1', kind: 'build', labels: [lbl('work'), lbl('done', 1)] },
      { id: 'b2', name: 'Build2', labels: [lbl('backlog'), lbl('ready'), lbl('merged', 1)] },
    ] as never,
    fetch: vi.fn() as never,
  })
})

const open = async (variant: 'desktop' | 'phone' = 'desktop') => {
  const onClose = vi.fn()
  render(<DesignApprovePanel taskId="t1" workflowId="d" variant={variant} onClose={onClose} />)
  await screen.findAllByTestId('approve-task-row')
  return onClose
}

describe('DesignApprovePanel', () => {
  it('renders rows with chips', async () => {
    await open()
    expect(screen.getByRole('dialog', { name: 'Approve design' })).toBeInTheDocument()
    const rows = screen.getAllByTestId('approve-task-row')
    expect(rows).toHaveLength(3)
    expect(rows[0]).toHaveTextContent('api')
    expect(rows[0]).toHaveTextContent('Also touches: web')
    expect(rows[0]).toHaveTextContent('starts now')
    expect(rows[1]).toHaveTextContent('this repo')
    expect(rows[1]).toHaveTextContent('after T1')
    expect(rows[1]).toHaveTextContent('waits')
  })

  it('uses a bottom sheet on phones', async () => {
    await open('phone')
    expect(screen.getByRole('dialog').firstElementChild!.className).toContain('rounded-t-lg')
  })

  it('offers build workflows only, with settings defaults and non-terminal labels', async () => {
    await open()
    const [wf, lab] = screen.getAllByRole('combobox')
    expect(within(wf).getAllByRole('option').map((o) => o.textContent)).toEqual(['Build1', 'Build2'])
    expect(wf).toHaveValue('b2')
    expect(lab).toHaveValue('ready')
    expect(within(lab).getAllByRole('option').map((o) => o.textContent)).toEqual(['backlog', 'ready'])
    expect(screen.getByTestId('approve-explain')).toHaveTextContent(
      '3 tasks start on ready in Build2. 1 starts now; 2 wait until the tasks they depend on are done (PR merged).')
    await userEvent.selectOptions(wf, 'b1')
    expect(lab).toHaveValue('work')
  })

  it('cascades, confirms start without blocker, and submits the dropped edge', async () => {
    await open()
    await userEvent.click(screen.getByRole('checkbox', { name: /T1 Task 1/ }))
    expect(screen.getByTestId('approve-cascade-note')).toHaveTextContent('Also unticked T2, T3, which depend on T1.')
    expect(screen.getByRole('button', { name: 'Approve without tasks' })).toBeEnabled()
    await userEvent.click(screen.getByRole('checkbox', { name: /T2 Task 2/ }))
    expect(screen.getByText(/T2 depends on T1, which won't be created/)).toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Approve without tasks' })).toBeDisabled()
    await userEvent.click(screen.getByRole('button', { name: 'Start without T1' }))
    const approve = screen.getByRole('button', { name: 'Approve and create 1 task' })
    expect(approve).toBeEnabled()
    expect(screen.getByText(/Starts without T1 \(not created\)/)).toBeInTheDocument()
    await userEvent.click(approve)
    await waitFor(() => expect(m.approve).toHaveBeenCalled())
    const [id, body] = m.approve.mock.calls[0]
    expect(id).toBe('t1')
    expect(body.revision).toBe(3)
    expect(body.tasks).toEqual([
      { ordinal: 1, include: false }, { ordinal: 2, include: true, depends_on: [] }, { ordinal: 3, include: false },
    ])
  })

  it('shows the design repo on tasks without a repo and swaps repo with also-touches', async () => {
    useTasksStore.setState({ tasks: [{ id: 't1', repo_id: 'r2' }] as never })
    await open()
    const rows = screen.getAllByTestId('approve-task-row')
    expect(rows[1]).toHaveTextContent('web')
    expect(rows[1]).not.toHaveTextContent('this repo')
    await userEvent.click(screen.getAllByRole('button', { name: 'Edit' })[0])
    await userEvent.selectOptions(screen.getByLabelText('Repo for T1'), 'r2')
    expect(rows[0]).toHaveTextContent('Also touches: api')
    await userEvent.click(screen.getByRole('button', { name: 'Approve and create 3 tasks' }))
    await waitFor(() => expect(m.approve).toHaveBeenCalled())
    const body = m.approve.mock.calls[0][1]
    expect(body.tasks[0].repo_id).toBe('r2')
    expect(body.tasks[1].repo_id).toBeUndefined()
    useTasksStore.setState({ tasks: [] })
  })

  it('sends edited title and the note; save is off by default', async () => {
    const onClose = await open()
    expect(screen.getByRole('checkbox', { name: /Save design to repo/ })).not.toBeChecked()
    expect(screen.queryByLabelText('Save path')).toBeNull()
    await userEvent.click(screen.getAllByRole('button', { name: 'Edit' })[0])
    const input = screen.getByLabelText('Title for T1')
    await userEvent.clear(input)
    await userEvent.type(input, 'Renamed')
    await userEvent.type(screen.getByPlaceholderText('Recorded in the task history'), 'ship it')
    await userEvent.click(screen.getByRole('button', { name: 'Approve and create 3 tasks' }))
    await waitFor(() => expect(m.approve).toHaveBeenCalled())
    const body = m.approve.mock.calls[0][1]
    expect(body.tasks[0].title).toBe('Renamed')
    expect(body.note).toBe('ship it')
    expect(body.save).toEqual({ enabled: false })
    await waitFor(() => expect(onClose).toHaveBeenCalled())
    expect(localStorage.getItem('ate.designDrafts.t1')).toBeNull()
  })

  it('shows the error and stays open', async () => {
    m.approve.mockRejectedValue(Object.assign(new Error('boom'), { status: 409 }))
    const onClose = await open()
    await userEvent.click(screen.getByRole('button', { name: 'Approve and create 3 tasks' }))
    expect(await screen.findByRole('alert')).toHaveTextContent('boom')
    expect(screen.getByRole('alert')).toHaveTextContent('Reload: the design changed or moved')
    expect(onClose).not.toHaveBeenCalled()
  })
})

describe('DesignApprovePanel save to repo', () => {
  const approveBtn = () => screen.getByRole('button', { name: /^Approve/ })

  it('prefills the path, validates it, and sends save in the request', async () => {
    await open()
    await userEvent.click(screen.getByRole('checkbox', { name: /Save design to repo/ }))
    const path = screen.getByLabelText('Save path')
    expect(path).toHaveValue('docs/designs/my-design/')
    expect(screen.getByRole('radio', { name: /Own docs PR/ })).toBeChecked()
    expect(screen.getByRole('radio', { name: /first task/ })).toBeDisabled()
    expect(approveBtn()).toBeEnabled()

    await userEvent.clear(path)
    await userEvent.type(path, '../x')
    expect(screen.getByText("Path must not contain '..'")).toBeInTheDocument()
    expect(approveBtn()).toBeDisabled()

    await userEvent.clear(path)
    await userEvent.type(path, 'docs/mine')
    await userEvent.click(approveBtn())
    await waitFor(() => expect(m.approve).toHaveBeenCalled())
    expect(m.approve.mock.calls[0][1].save).toEqual({ enabled: true, path: 'docs/mine', mode: 'own_pr' })
  })
})

describe('DesignApprovePanel save with the first task', () => {
  it('enables first_task for a single-repo design and sends the mode', async () => {
    m.get.mockResolvedValue({ ...view, proposed_tasks: [pt(1, []), pt(2, [1])] })
    await open()
    await userEvent.click(screen.getByRole('checkbox', { name: /Save design to repo/ }))
    const radio = screen.getByRole('radio', { name: /first task/ })
    expect(radio).toBeEnabled()
    await userEvent.click(radio)
    expect(screen.getByText(/committed onto T1/)).toBeInTheDocument()
    await userEvent.click(screen.getByRole('button', { name: /^Approve/ }))
    await waitFor(() => expect(m.approve).toHaveBeenCalled())
    expect(m.approve.mock.calls[0][1].save).toMatchObject({ enabled: true, mode: 'first_task' })
  })
})
