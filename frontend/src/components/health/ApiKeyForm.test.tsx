import { describe, it, expect, vi, beforeEach } from 'vitest'
import { render, screen } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { MemoryRouter } from 'react-router-dom'
import ApiKeyForm from './ApiKeyForm'
import { useProviderConfigsStore } from '../../stores/providerConfigs'

vi.mock('../../api/client', () => ({ api: { providerConfigs: { list: vi.fn().mockResolvedValue([]) } } }))

const cfg = (id: string, provider: string, env = '{}') =>
  ({ id, name: `cfg-${id}`, provider, model: 'm', env, created_at: 'a', updated_at: 'b' })

let update: ReturnType<typeof vi.fn>
beforeEach(() => {
  update = vi.fn().mockResolvedValue({})
  useProviderConfigsStore.setState({ configs: [cfg('1', 'claude', '{"EXISTING":"***"}'), cfg('2', 'opencode'), cfg('3', 'opencode')], update } as never)
})

const renderForm = (p: string) => render(<MemoryRouter><ApiKeyForm provider={p} onDone={() => {}} /></MemoryRouter>)

describe('ApiKeyForm', () => {
  it('masks the input, starts empty, and saves the key keeping existing env keys', async () => {
    const user = userEvent.setup()
    renderForm('claude')
    const input = screen.getByLabelText('API key')
    expect(input).toHaveAttribute('type', 'password')
    expect(input).toHaveValue('')
    await user.type(input, 'sk-secret')
    await user.click(screen.getByRole('button', { name: 'Save key' }))
    expect(update).toHaveBeenCalledTimes(1)
    const [id, body] = update.mock.calls[0]
    expect(id).toBe('1')
    expect(JSON.parse(body.env)).toEqual({ EXISTING: '***', ANTHROPIC_API_KEY: 'sk-secret' })
    expect(body).not.toHaveProperty('created_at')
    expect(input).toHaveValue('')
  })

  it('lets the user choose a config and variable for opencode', async () => {
    const user = userEvent.setup()
    renderForm('opencode')
    await user.selectOptions(screen.getByLabelText('Provider config'), '3')
    await user.selectOptions(screen.getByLabelText('Variable'), 'GOOGLE_API_KEY')
    expect(screen.getAllByRole('option').map((o) => o.textContent)).toContain('OPENAI_API_KEY')
    await user.type(screen.getByLabelText('API key'), 'k')
    await user.click(screen.getByRole('button', { name: 'Save key' }))
    expect(update.mock.calls[0][0]).toBe('3')
    expect(JSON.parse(update.mock.calls[0][1].env)).toEqual({ GOOGLE_API_KEY: 'k' })
  })

  it('points to provider settings when no config exists', () => {
    renderForm('codex_cli')
    expect(screen.getByRole('link', { name: /Settings/ })).toHaveAttribute('href', '/settings/providers')
  })
})
