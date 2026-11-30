import { describe, it, expect, vi, beforeEach } from 'vitest'
import { render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import TemplatesPage from './TemplatesPage'
import type { TaskTemplate, Workflow } from '../api/client'

const templatesListMock = vi.fn()
const createMock = vi.fn()
const updateMock = vi.fn()
const workflowsListMock = vi.fn()

vi.mock('../api/client', async () => {
  const actual = await vi.importActual<typeof import('../api/client')>('../api/client')
  return {
    ...actual,
    api: {
      ...actual.api,
      templates: {
        ...actual.api.templates,
        list: (...a: unknown[]) => templatesListMock(...a),
        create: (...a: unknown[]) => createMock(...a),
        update: (...a: unknown[]) => updateMock(...a),
      },
      repos: { ...actual.api.repos, list: () => Promise.resolve([]) },
      schedules: { ...actual.api.schedules, list: () => Promise.resolve([]) },
      workflows: { ...actual.api.workflows, list: (...a: unknown[]) => workflowsListMock(...a) },
    },
  }
})

function wf(id: string, name: string): Workflow {
  return { id, name, description: '', labels: [], transitions: [], created_at: '', updated_at: '' } as unknown as Workflow
}

function tpl(overrides: Partial<TaskTemplate> = {}): TaskTemplate {
  return {
    id: 't1', name: 'Upgrade', title: 'Upgrade dep', description: '', type: 'chore',
    created_at: '', updated_at: '', workflow_id: null, ...overrides,
  }
}

describe('TemplatesPage workflow selector', () => {
  beforeEach(() => {
    templatesListMock.mockReset().mockResolvedValue([])
    workflowsListMock.mockReset().mockResolvedValue([wf('wf-b', 'Beta'), wf('wf-a', 'Alpha')])
    createMock.mockReset().mockImplementation((body) => Promise.resolve(tpl({ ...body, id: 't-new' })))
    updateMock.mockReset().mockImplementation((_id, body) => Promise.resolve(tpl({ ...body })))
  })

  async function openCreateForm() {
    const user = userEvent.setup()
    render(<TemplatesPage />)
    await user.click(await screen.findByRole('button', { name: '+ Add Template' }))
    const select = (await screen.findByLabelText('Workflow')) as HTMLSelectElement
    await waitFor(() => expect(select.querySelectorAll('option')).toHaveLength(3))
    return { user, select }
  }

  it('lists the default option plus workflows sorted by name', async () => {
    const { select } = await openCreateForm()
    expect(Array.from(select.querySelectorAll('option')).map((o) => o.textContent)).toEqual([
      'Default (repo / board default)', 'Alpha', 'Beta',
    ])
    expect(select.value).toBe('')
  })

  it('create sends the chosen workflow_id', async () => {
    const { user, select } = await openCreateForm()
    await user.type(screen.getByPlaceholderText('Upgrade dependency'), 'My tpl')
    await user.selectOptions(select, 'wf-b')
    await user.click(screen.getByRole('button', { name: 'Add Template' }))
    await waitFor(() => expect(createMock).toHaveBeenCalled())
    expect(createMock.mock.calls[0][0].workflow_id).toBe('wf-b')
  })

  it('create sends null for the default option', async () => {
    const { user } = await openCreateForm()
    await user.type(screen.getByPlaceholderText('Upgrade dependency'), 'My tpl')
    await user.click(screen.getByRole('button', { name: 'Add Template' }))
    await waitFor(() => expect(createMock).toHaveBeenCalled())
    expect(createMock.mock.calls[0][0].workflow_id).toBeNull()
  })

  it('edit pre-selects the stored workflow', async () => {
    templatesListMock.mockResolvedValue([tpl({ workflow_id: 'wf-a' })])
    const user = userEvent.setup()
    render(<TemplatesPage />)
    await screen.findByText('Upgrade')
    await user.click(screen.getByRole('button', { name: /edit/i }))
    const select = (await screen.findByLabelText('Workflow')) as HTMLSelectElement
    await waitFor(() => expect(select.value).toBe('wf-a'))
  })
})
