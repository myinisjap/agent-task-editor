import { render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { describe, it, expect, vi, beforeEach } from 'vitest'
import AgentGitHubSection from './AgentGitHubSection'
import { api } from '../../api/client'

vi.mock('../../api/client', () => ({
  api: { agentGitHub: { get: vi.fn(), update: vi.fn() } },
}))

const base = { enabled: true, token_available: true, token_source: 'GH_TOKEN env var', updated_at: '' }

describe('AgentGitHubSection', () => {
  beforeEach(() => vi.clearAllMocks())

  it('loads state and toggling calls update', async () => {
    vi.mocked(api.agentGitHub.get).mockResolvedValue(base)
    vi.mocked(api.agentGitHub.update).mockResolvedValue({ ...base, enabled: false })
    render(<AgentGitHubSection />)
    const box = await screen.findByRole('checkbox')
    expect(box).toBeChecked()
    await userEvent.click(box)
    await waitFor(() => expect(api.agentGitHub.update).toHaveBeenCalledWith({ enabled: false }))
    await waitFor(() => expect(box).not.toBeChecked())
    expect(screen.queryByTestId('agent-github-no-token')).toBeNull()
  })

  it('shows the no-token note', async () => {
    vi.mocked(api.agentGitHub.get).mockResolvedValue({ ...base, token_available: false })
    render(<AgentGitHubSection />)
    expect(await screen.findByTestId('agent-github-no-token')).toBeInTheDocument()
  })
})
