import { describe, it, expect, vi, beforeEach } from 'vitest'
import { render, screen, waitFor, within } from '@testing-library/react'
import { MemoryRouter } from 'react-router-dom'
import BuildProgressPanel from './BuildProgressPanel'
import { api, type DesignBuild, type DesignBuildTask } from '../../api/client'

vi.mock('../../api/client', async (orig) => {
  const mod = await orig<typeof import('../../api/client')>()
  return { ...mod, api: { ...mod.api, design: { build: vi.fn() } } }
})

const bt = (id: string, over: Partial<DesignBuildTask> = {}): DesignBuildTask => ({
  id, title: `Task ${id}`, label: 'todo', workflow_id: 'w', repo_id: 'r', archived: false, done: false,
  pr_url: '', merge_status: '', verify_status: '', blocked_by: [], ...over,
})

function build(tasks: DesignBuildTask[], docsEnabled = false): DesignBuild {
  return {
    approval: {} as never,
    total: 7, done: 3, tasks,
    docs: { enabled: docsEnabled, path: 'docs/', status: 'pr_open', pr_url: 'http://pr/1', error: '' },
  }
}

const renderPanel = () => render(<MemoryRouter><BuildProgressPanel taskId="d1" /></MemoryRouter>)

describe('BuildProgressPanel', () => {
  beforeEach(() => { vi.mocked(api.design.build).mockReset() })

  it('shows n of m and progressbar values', async () => {
    vi.mocked(api.design.build).mockResolvedValue(build([bt('a', { done: true, pr_url: 'http://pr/2', merge_status: 'merged', verify_status: 'pass' })]))
    renderPanel()
    expect(await screen.findByText('3 of 7 done')).toBeInTheDocument()
    const bar = screen.getByRole('progressbar')
    expect(bar).toHaveAttribute('aria-valuenow', '3')
    expect(bar).toHaveAttribute('aria-valuemax', '7')
    expect(screen.getByText('PR merged')).toBeInTheDocument()
    expect(screen.getByText('verify passed')).toBeInTheDocument()
  })

  it('lists a blocked dependent under its blocker', async () => {
    vi.mocked(api.design.build).mockResolvedValue(build([
      bt('a'), bt('b', { blocked_by: [{ task_id: 'a', title: 'Task a', label: 'todo' }] }),
    ]))
    renderPanel()
    const rows = await screen.findAllByTestId('build-task')
    expect(within(rows[0]).getByTestId('build-dependent')).toHaveTextContent('waiting: Task b')
    expect(within(rows[1]).queryByTestId('build-dependent')).toBeNull()
  })

  it('shows the docs row only when enabled', async () => {
    vi.mocked(api.design.build).mockResolvedValue(build([bt('a')], true))
    const { unmount } = renderPanel()
    expect(await screen.findByTestId('build-docs')).toHaveTextContent('Docs PR: pr_open')
    unmount()
    vi.mocked(api.design.build).mockResolvedValue(build([bt('a')], false))
    renderPanel()
    await screen.findByText('3 of 7 done')
    expect(screen.queryByTestId('build-docs')).toBeNull()
  })

  it('renders nothing on 404', async () => {
    vi.mocked(api.design.build).mockImplementation(() => Promise.reject(new Error('design not approved')))
    const { container } = renderPanel()
    await waitFor(() => expect(api.design.build).toHaveBeenCalled())
    expect(container).toBeEmptyDOMElement()
  })
})
