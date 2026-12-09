import { describe, it, expect, vi, beforeEach } from 'vitest'
import { render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import DesignSaveStatus from './DesignSaveStatus'

const m = vi.hoisted(() => ({ get: vi.fn(), retry: vi.fn() }))
vi.mock('../../api/client', async () => {
  const actual = await vi.importActual<typeof import('../../api/client')>('../../api/client')
  return { ...actual, api: { design: { get: m.get } } }
})
vi.mock('./designApproveApi', () => ({ retryDesignSave: m.retry }))

const ap = (over = {}) => ({
  id: 'a1', save_to_repo: true, save_path: 'docs/x', save_status: 'pending', save_pr_url: '', save_error: '', ...over,
}) as never

beforeEach(() => {
  m.get.mockReset(); m.retry.mockReset()
})

describe('DesignSaveStatus', () => {
  it('renders nothing when saving is off', () => {
    const { container } = render(<DesignSaveStatus taskId="t" approval={ap({ save_to_repo: false })} />)
    expect(container).toBeEmptyDOMElement()
  })

  it('shows pending and updates to a PR link by polling', async () => {
    m.get.mockResolvedValue({ approval: { ...(ap() as object), save_status: 'pr_open', save_pr_url: 'https://x/pr/1' } })
    render(<DesignSaveStatus taskId="t" approval={ap()} pollMs={10} />)
    expect(screen.getByText('Saving design to repo…')).toBeInTheDocument()
    const link = await screen.findByRole('link', { name: 'Docs PR open' })
    expect(link).toHaveAttribute('href', 'https://x/pr/1')
    expect(link).toHaveAttribute('rel', 'noopener noreferrer')
    expect(screen.getByText('docs/x')).toBeInTheDocument()
  })

  it('shows merged', () => {
    render(<DesignSaveStatus taskId="t" approval={ap({ save_status: 'merged' })} />)
    expect(screen.getByText('Docs PR merged')).toBeInTheDocument()
  })

  it('shows the error and retries', async () => {
    m.retry.mockResolvedValue(ap({ save_status: 'pending' }))
    m.get.mockResolvedValue({ approval: ap() })
    render(<DesignSaveStatus taskId="t" approval={ap({ save_status: 'failed', save_error: 'push rejected' })} />)
    expect(screen.getByRole('alert')).toHaveTextContent('Saving design failed: push rejected')
    await userEvent.click(screen.getByRole('button', { name: 'Retry' }))
    await waitFor(() => expect(m.retry).toHaveBeenCalledWith('t'))
    expect(await screen.findByText('Saving design to repo…')).toBeInTheDocument()
  })
})

describe('DesignSaveStatus first_task', () => {
  it('shows waiting_task linked to the first task, without polling', () => {
    render(<DesignSaveStatus taskId="t" approval={ap({ save_status: 'waiting_task', created_task_ids: ['t1', 't2'] })} pollMs={5} />)
    expect(screen.getByText(/Design will be committed with/)).toBeInTheDocument()
    expect(screen.getByRole('link', { name: 'the first task' })).toHaveAttribute('href', '/tasks/t1')
    expect(m.get).not.toHaveBeenCalled()
  })
  it('shows committed', () => {
    render(<DesignSaveStatus taskId="t" approval={ap({ save_status: 'committed', created_task_ids: ['t1'] })} />)
    expect(screen.getByText(/Design committed to/)).toBeInTheDocument()
  })
})
