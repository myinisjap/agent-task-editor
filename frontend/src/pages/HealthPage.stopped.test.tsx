// "Work is stopped" card on the Health page: each stop reason alone, several
// at once, none, and Resume / Sign in.
import { pausedFx } from '../test/paused'
import { describe, it, expect, vi, beforeEach } from 'vitest'
import { render, screen, waitFor } from '@testing-library/react'
import { MemoryRouter } from 'react-router-dom'
import userEvent from '@testing-library/user-event'
import HealthPage from './HealthPage'
import { useHealthStore } from '../stores/health'

vi.mock('@xterm/xterm', async () => (await import('../test/xtermMock')).xtermModule)
vi.mock('@xterm/addon-fit', async () => (await import('../test/xtermMock')).fitModule)
vi.mock('@xterm/addon-web-links', async () => (await import('../test/xtermMock')).linksModule)
vi.mock('@xterm/xterm/css/xterm.css', () => ({}))

vi.mock('../api/client', async () => {
  const actual = await vi.importActual<typeof import('../api/client')>('../api/client')
  return {
    ...actual,
    authedRawFetch: vi.fn(),
    api: {
      health: {
        providers: vi.fn(),
        resumeProvider: vi.fn().mockResolvedValue({ resumed: true }),
      },
      providerLogin: { stop: vi.fn().mockResolvedValue(undefined) },
      backup: {
        url: () => '/api/v1/backup',
        getSettings: vi.fn().mockResolvedValue({ interval_seconds: 86400, keep: 7, updated_at: '2026-01-01T00:00:00Z' }),
        updateSettings: vi.fn(),
      },
      logRetention: {
        getSettings: vi.fn().mockResolvedValue({
          days: 0, interval_seconds: 3600, archive_enabled: false, archive_retention_days: 0,
          design_revisions_keep: 10, archive_dir_configured: true, updated_at: '2026-01-01T00:00:00Z',
        }),
        updateSettings: vi.fn(),
      },
    },
  }
})

import { api } from '../api/client'

const providers = api.health.providers as ReturnType<typeof vi.fn>

const okCheck = { id: 'claude_cli', name: 'Claude CLI', status: 'ok', detail: 'Ready, credentials found' }
const cost = { daily_limit_usd: 10, monthly_limit_usd: 0, daily_spent_usd: 12.5, monthly_spent_usd: 40, tripped: true, tripped_reason: 'daily' }
const pausedClaude = pausedFx({ provider: 'claude', reason: 'Not signed in', paused_at: new Date().toISOString() })
const limit = {
  pool: 'claude:login', provider: 'claude', provider_config_ids: ['1'], provider_config_names: ['Work Claude'],
  kind: 'rate_limit', resets_at: '2030-01-01T10:00:00Z', spent_usd: 0, limit_usd: 0,
}

function renderPage() {
  return render(<MemoryRouter initialEntries={['/settings/health']}><HealthPage /></MemoryRouter>)
}

beforeEach(() => {
  vi.clearAllMocks()
  useHealthStore.setState({ checks: [], paused: [], usageLimits: [], inUseProviders: [], globalCost: undefined, loaded: false })
})

describe('HealthPage work stopped', () => {
  it('shows All checks passing and no card when nothing is wrong', async () => {
    providers.mockResolvedValue({ checks: [okCheck], paused_providers: [], usage_limits: [], in_use_providers: ['claude'] })
    renderPage()
    expect(await screen.findByText('All checks passing.')).toBeInTheDocument()
    expect(screen.queryByTestId('work-stopped')).not.toBeInTheDocument()
  })

  it('spend cap tripped: stopped card with amounts and a Usage link, never "All checks passing"', async () => {
    providers.mockResolvedValue({ checks: [okCheck], global_cost: cost, paused_providers: [], usage_limits: [], in_use_providers: ['claude'] })
    renderPage()
    const card = await screen.findByTestId('work-stopped')
    expect(card).toHaveTextContent('Work is stopped because…')
    expect(card).toHaveTextContent('Daily spend cap reached — $12.50 spent of $10.00 limit')
    expect(screen.getByRole('link', { name: 'Open Usage' })).toHaveAttribute('href', '/dashboard/usage')
    expect(screen.queryByText('All checks passing.')).not.toBeInTheDocument()
    expect(screen.getByText(/work is held up/)).toBeInTheDocument()
  })

  it('one of two providers paused: held-up wording, reason, Resume refetches', async () => {
    providers.mockResolvedValue({
      checks: [{ ...okCheck, status: 'error', detail: 'Paused: Not signed in' }],
      paused_providers: [pausedClaude], usage_limits: [], in_use_providers: ['claude', 'codex_cli'],
    })
    renderPage()
    const card = await screen.findByTestId('work-stopped')
    expect(card).toHaveTextContent('Some work is held up because…')
    expect(card).toHaveTextContent('Claude (server login) is paused: Not signed in')
    const calls = providers.mock.calls.length
    await userEvent.click(screen.getByTestId('resume-claude:login'))
    await waitFor(() => expect(api.health.resumeProvider).toHaveBeenCalledWith('claude', 'claude:login'))
    await waitFor(() => expect(providers.mock.calls.length).toBeGreaterThan(calls))
  })

  it('the paused provider row keeps its own Resume button', async () => {
    providers.mockResolvedValue({
      checks: [{ ...okCheck, status: 'error', detail: 'Paused: Not signed in' }],
      paused_providers: [pausedClaude], usage_limits: [], in_use_providers: ['claude'],
    })
    renderPage()
    await userEvent.click(await screen.findByTestId('row-resume-claude'))
    await waitFor(() => expect(api.health.resumeProvider).toHaveBeenCalledWith('claude', undefined))
  })

  it('every in-use provider paused says work is stopped; Sign in opens the login terminal', async () => {
    providers.mockResolvedValue({
      checks: [okCheck], paused_providers: [pausedClaude], usage_limits: [], in_use_providers: ['claude'],
    })
    renderPage()
    const card = await screen.findByTestId('work-stopped')
    expect(card).toHaveTextContent('Work is stopped because…')
    await userEvent.click(screen.getByTestId('stop-signin-claude'))
    expect(await screen.findByRole('dialog', { name: 'Sign in: Claude' })).toBeInTheDocument()
  })

  it('usage limit with a reset time and with an unknown reset', async () => {
    providers.mockResolvedValue({
      checks: [okCheck], paused_providers: [], in_use_providers: ['claude', 'opencode'],
      usage_limits: [limit, { ...limit, pool: 'x', provider_config_names: ['Other'], resets_at: null }],
    })
    renderPage()
    const card = await screen.findByTestId('work-stopped')
    expect(card).toHaveTextContent('Some work is held up because…')
    expect(card).toHaveTextContent('Work Claude is at its usage limit — resets')
    expect(card).toHaveTextContent('Other is at its usage limit — reset time unknown; checking automatically')
  })

  it('shows several reasons at once', async () => {
    providers.mockResolvedValue({
      checks: [okCheck], global_cost: cost, paused_providers: [pausedClaude], usage_limits: [limit], in_use_providers: ['claude'],
    })
    renderPage()
    await screen.findByTestId('work-stopped')
    expect(screen.getByTestId('stop-spend-cap')).toBeInTheDocument()
    expect(screen.getByTestId('stop-paused-claude:login')).toBeInTheDocument()
    expect(screen.getByTestId('stop-usage-limit')).toBeInTheDocument()
    expect(screen.getByTestId('work-stopped')).toHaveTextContent('Work is stopped because…')
  })

  it('credit limit shows spent and limit', async () => {
    providers.mockResolvedValue({
      checks: [okCheck], paused_providers: [], in_use_providers: ['claude'],
      usage_limits: [{ ...limit, kind: 'credits', spent_usd: 12, limit_usd: 10 }],
    })
    renderPage()
    expect(await screen.findByTestId('work-stopped')).toHaveTextContent('monthly credit limit ($12.00 / $10.00)')
  })
})
