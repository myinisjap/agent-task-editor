import { pausedFx } from '../../test/paused'
import { describe, it, expect, vi, beforeEach } from 'vitest'
import { render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { MemoryRouter } from 'react-router-dom'
import ProviderPausedBanner from './ProviderPausedBanner'
import { useHealthStore } from '../../stores/health'
import { pausedSignature } from '../../lib/healthTiers'

const healthMock = vi.fn()
const resumeMock = vi.fn()
vi.mock('../../api/client', async () => {
  const actual = await vi.importActual<typeof import('../../api/client')>('../../api/client')
  return {
    ...actual,
    api: {
      health: {
        providers: (...a: unknown[]) => healthMock(...a),
        resumeProvider: (...a: unknown[]) => resumeMock(...a),
      },
    },
  }
})

const renderBanner = () => render(<MemoryRouter><ProviderPausedBanner /></MemoryRouter>)

beforeEach(() => {
  sessionStorage.clear()
  useHealthStore.setState({ checks: [], paused: [], loaded: false })
  healthMock.mockReset()
  resumeMock.mockReset()
})

describe('ProviderPausedBanner', () => {
  it('renders nothing when no provider is paused', () => {
    renderBanner()
    expect(screen.queryByTestId('provider-paused-banner')).not.toBeInTheDocument()
  })

  it('names the paused provider, links to Health and resumes on click', async () => {
    useHealthStore.setState({
      paused: [pausedFx({ provider: 'claude', reason: 'Not logged in', paused_at: '2026-01-01T00:00:00Z' })],
    })
    resumeMock.mockResolvedValue({ resumed: true })
    healthMock.mockResolvedValue({ checks: [], paused_providers: [] })
    renderBanner()

    const banner = screen.getByTestId('provider-paused-banner')
    expect(banner).toHaveTextContent("Claude (server login) isn't logged in — dispatch paused")
    expect(screen.getByRole('link', { name: /View health/ })).toHaveAttribute('href', '/settings/health')

    await userEvent.click(screen.getByRole('button', { name: 'Resume' }))
    expect(resumeMock).toHaveBeenCalledWith('claude', 'claude:login')
    await waitFor(() => expect(screen.queryByTestId('provider-paused-banner')).not.toBeInTheDocument())
  })

  const claude = pausedFx({ provider: 'claude', reason: 'Not logged in', paused_at: '2026-01-01T00:00:00Z' })
  const codex = pausedFx({ provider: 'codex_cli', reason: 'No key', paused_at: '2026-01-02T00:00:00Z' })

  it('shows exactly one alert in the demo state (paused + warnings)', () => {
    useHealthStore.setState({
      paused: [claude],
      checks: ['claude_cli', 'mcp_sidecar', 'api_auth', 'repo_base_dir', 'auto_backup'].map(
        (id) => ({ id, name: id, status: 'warn', detail: 'x' }) as never,
      ),
    })
    renderBanner()
    expect(screen.getAllByRole('alert')).toHaveLength(1)
    expect(screen.queryByTestId('health-warning-banner')).not.toBeInTheDocument()
  })

  it('dismisses for the session and reappears when the paused set changes', async () => {
    useHealthStore.setState({ paused: [claude] })
    const { unmount } = renderBanner()
    await userEvent.click(screen.getByRole('button', { name: 'Dismiss for this session' }))
    expect(screen.queryByTestId('provider-paused-banner')).not.toBeInTheDocument()
    expect(sessionStorage.getItem('ate:status-banner-dismissed')).toBe(pausedSignature([claude]))
    unmount()

    const second = renderBanner()
    expect(screen.queryByTestId('provider-paused-banner')).not.toBeInTheDocument()
    second.unmount()

    useHealthStore.setState({ paused: [claude, codex] })
    renderBanner()
    expect(screen.getByTestId('provider-paused-banner')).toHaveTextContent('Claude (server login), Codex (server login) aren')
  })

  it('reappears for the same provider paused again later', () => {
    sessionStorage.setItem('ate:status-banner-dismissed', pausedSignature([claude]))
    useHealthStore.setState({ paused: [{ ...claude, paused_at: '2026-02-01T00:00:00Z' }] })
    renderBanner()
    expect(screen.getByTestId('provider-paused-banner')).toBeInTheDocument()
  })

  it('toggles details and resumes only the account whose button is clicked', async () => {
    useHealthStore.setState({ paused: [claude, codex] })
    resumeMock.mockResolvedValue({ resumed: true })
    healthMock.mockResolvedValue({ checks: [], paused_providers: [claude, codex] })
    renderBanner()
    const details = screen.getByRole('button', { name: 'Details' })
    expect(details).toHaveAttribute('aria-expanded', 'false')
    await userEvent.click(details)
    expect(details).toHaveAttribute('aria-expanded', 'true')
    expect(screen.getAllByRole('button', { name: /^Resume / })).toHaveLength(2)
    await userEvent.click(screen.getByTestId('resume-codex_cli:login'))
    expect(resumeMock).toHaveBeenCalledTimes(1)
    expect(resumeMock).toHaveBeenCalledWith('codex_cli', 'codex_cli:login')
  })

  it('names own-key accounts by provider config, shows the hint and links to provider configs', () => {
    const a = pausedFx({
      provider: 'claude', account: 'pc-1', shared_login: false, account_label: 'Work key',
      hint: 'Update the API key in this provider config and save it, then press Resume.',
    })
    const b = pausedFx({ provider: 'claude', account: 'pc-2', shared_login: false, account_label: 'Spare key', paused_at: '2026-01-03T00:00:00Z' })
    useHealthStore.setState({ paused: [a, b] })
    renderBanner()
    const banner = screen.getByTestId('provider-paused-banner')
    expect(banner).toHaveTextContent('Claude (Work key)')
    expect(banner).toHaveTextContent('Claude (Spare key)')
    expect(banner).toHaveTextContent('Update the API key in this provider config')
    expect(screen.getByTestId('resume-pc-1')).toBeInTheDocument()
    expect(screen.getByTestId('resume-pc-2')).toBeInTheDocument()
    expect(screen.queryByRole('link', { name: 'Sign in' })).not.toBeInTheDocument()
    expect(screen.getByRole('link', { name: 'Provider configs' })).toHaveAttribute('href', '/settings/providers')
    expect(banner).toHaveTextContent('resumes when the login or provider config changes')
  })
})
