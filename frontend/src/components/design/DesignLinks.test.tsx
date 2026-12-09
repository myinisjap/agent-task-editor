import { describe, it, expect, vi, beforeEach } from 'vitest'
import { render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { MemoryRouter, Route, Routes } from 'react-router-dom'
import DesignLinks from './DesignLinks'
import { api } from '../../api/client'

vi.mock('../../api/client', async (orig) => {
  const mod = await orig<typeof import('../../api/client')>()
  return { ...mod, api: { ...mod.api, design: { links: vi.fn(), followUp: vi.fn() } } }
})

const links = vi.mocked(api.design.links)
const followUp = vi.mocked(api.design.followUp)

function renderIt(approved: boolean) {
  return render(
    <MemoryRouter initialEntries={['/tasks/t1']}>
      <Routes>
        <Route path="/tasks/:id" element={<DesignLinks taskId="t1" approved={approved} taskTitle="Auth" />} />
      </Routes>
    </MemoryRouter>,
  )
}

describe('DesignLinks', () => {
  beforeEach(() => vi.clearAllMocks())

  it('renders Based on and Follow-up links', async () => {
    links.mockResolvedValue({
      based_on: [{ task_id: 'a', title: 'Old', label: 'approved', revision_number: 2 }],
      follow_ups: [{ task_id: 'b', title: 'Next', label: 'idea' }],
    })
    renderIt(false)
    expect(await screen.findByRole('link', { name: 'Old' })).toHaveAttribute('href', '/tasks/a')
    expect(screen.getByRole('link', { name: 'Next' })).toHaveAttribute('href', '/tasks/b')
    expect(screen.queryByText('New design from this')).toBeNull()
  })

  it('renders nothing for an unapproved design without links', async () => {
    links.mockResolvedValue({ based_on: [], follow_ups: [] })
    renderIt(false)
    await waitFor(() => expect(links).toHaveBeenCalled())
    expect(screen.queryByTestId('design-links')).toBeNull()
  })

  it('creates a follow-up with the prefilled title', async () => {
    links.mockResolvedValue({ based_on: [], follow_ups: [] })
    followUp.mockResolvedValue({ id: 'new' } as never)
    renderIt(true)
    await userEvent.click(await screen.findByText('New design from this'))
    expect(screen.getByLabelText('Follow-up title')).toHaveValue('Follow-up: Auth')
    await userEvent.type(screen.getByLabelText('Follow-up description'), 'more')
    await userEvent.click(screen.getByText('Create follow-up'))
    await waitFor(() => expect(followUp).toHaveBeenCalledWith('t1', { title: 'Follow-up: Auth', description: 'more' }))
  })

  it('shows the error inline', async () => {
    links.mockResolvedValue({ based_on: [], follow_ups: [] })
    followUp.mockRejectedValue(new Error('boom'))
    renderIt(true)
    await userEvent.click(await screen.findByText('New design from this'))
    await userEvent.click(screen.getByText('Create follow-up'))
    expect(await screen.findByText('boom')).toBeInTheDocument()
  })
})
