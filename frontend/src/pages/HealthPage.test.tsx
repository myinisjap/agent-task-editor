// HealthPage backup-settings and log-retention-settings form tests: loads
// current interval/keep (and days/interval), validates the client-side
// floors before submitting, and saves valid values via api.backup/
// api.logRetention.updateSettings.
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

function renderPage(entry = '/settings/health') {
  return render(<MemoryRouter initialEntries={[entry]}><HealthPage /></MemoryRouter>)
}

vi.mock('../api/client', async () => {
  const actual = await vi.importActual<typeof import('../api/client')>('../api/client')
  return {
    ...actual,
    authedRawFetch: vi.fn(),
    api: {
      health: {
        providers: vi.fn().mockResolvedValue({ checks: [] }),
        resumeProvider: vi.fn().mockResolvedValue({ resumed: true }),
      },
      providerLogin: { stop: vi.fn().mockResolvedValue(undefined) },
      backup: {
        url: () => '/api/v1/backup',
        getSettings: vi.fn(),
        updateSettings: vi.fn(),
      },
      logRetention: {
        getSettings: vi.fn(),
        updateSettings: vi.fn(),
      },
    },
  }
})

import { api } from '../api/client'

beforeEach(() => {
  vi.clearAllMocks()
  ;(api.backup.getSettings as ReturnType<typeof vi.fn>).mockResolvedValue({
    interval_seconds: 86400,
    keep: 7,
    updated_at: '2026-01-01T00:00:00Z',
  })
  ;(api.backup.updateSettings as ReturnType<typeof vi.fn>).mockImplementation(
    async (body: { interval_seconds: number; keep: number }) => ({
      ...body,
      updated_at: '2026-01-02T00:00:00Z',
    })
  )
  ;(api.logRetention.getSettings as ReturnType<typeof vi.fn>).mockResolvedValue({
    days: 0,
    interval_seconds: 3600,
    archive_enabled: false,
    archive_retention_days: 0, design_revisions_keep: 10,
    archive_dir_configured: true,
    updated_at: '2026-01-01T00:00:00Z',
  })
  ;(api.logRetention.updateSettings as ReturnType<typeof vi.fn>).mockImplementation(
    async (body: { days: number; interval_seconds: number }) => ({
      ...body,
      updated_at: '2026-01-02T00:00:00Z',
    })
  )
})

describe('HealthPage backup settings', () => {
  it('loads and displays the current interval (in minutes) and keep count', async () => {
    renderPage()

    const intervalInput = await screen.findByLabelText(/Backup frequency/i)
    await waitFor(() => expect(intervalInput).toHaveValue(1440)) // 86400s = 1440min = once a day

    const keepInput = screen.getByLabelText(/Backups to keep/i)
    expect(keepInput).toHaveValue(7)
  })

  it('rejects an interval below the 10 minute floor without calling the API', async () => {
    const user = userEvent.setup()
    renderPage()

    const intervalInput = await screen.findByLabelText(/Backup frequency/i)
    await waitFor(() => expect(intervalInput).toHaveValue(1440))

    await user.clear(intervalInput)
    await user.type(intervalInput, '5')
    await user.click(screen.getByRole('button', { name: /Save backup settings/i }))

    expect(await screen.findByText(/at least 10 minutes/i)).toBeInTheDocument()
    expect(api.backup.updateSettings).not.toHaveBeenCalled()
  })

  it('saves valid settings via the API', async () => {
    const user = userEvent.setup()
    renderPage()

    const intervalInput = await screen.findByLabelText(/Backup frequency/i)
    await waitFor(() => expect(intervalInput).toHaveValue(1440))

    await user.clear(intervalInput)
    await user.type(intervalInput, '60')
    const keepInput = screen.getByLabelText(/Backups to keep/i)
    await user.clear(keepInput)
    await user.type(keepInput, '3')
    await user.click(screen.getByRole('button', { name: /Save backup settings/i }))

    await waitFor(() =>
      expect(api.backup.updateSettings).toHaveBeenCalledWith({ interval_seconds: 3600, keep: 3 })
    )
    expect(await screen.findByText(/Backup settings saved/i)).toBeInTheDocument()
  })
})

describe('HealthPage log retention settings', () => {
  it('loads and displays the current retention days and cleanup frequency (in minutes)', async () => {
    renderPage()

    const daysInput = await screen.findByLabelText(/Keep logs in the database for/i)
    await waitFor(() => expect(daysInput).toHaveValue(0))

    const intervalInput = screen.getByLabelText(/Check for old logs every/i)
    expect(intervalInput).toHaveValue(60) // 3600s = 60min
  })

  it('rejects a cleanup frequency below the 1 minute floor without calling the API', async () => {
    const user = userEvent.setup()
    renderPage()

    const intervalInput = await screen.findByLabelText(/Check for old logs every/i)
    await waitFor(() => expect(intervalInput).toHaveValue(60))

    await user.clear(intervalInput)
    await user.type(intervalInput, '0')
    await user.click(screen.getByRole('button', { name: /Save log retention settings/i }))

    expect(await screen.findByText(/at least 1 minute/i)).toBeInTheDocument()
    expect(api.logRetention.updateSettings).not.toHaveBeenCalled()
  })

  it('rejects negative retention days without calling the API', async () => {
    const user = userEvent.setup()
    renderPage()

    const daysInput = await screen.findByLabelText(/Keep logs in the database for/i)
    await waitFor(() => expect(daysInput).toHaveValue(0))

    await user.clear(daysInput)
    await user.type(daysInput, '-5')
    await user.click(screen.getByRole('button', { name: /Save log retention settings/i }))

    expect(await screen.findByText(/0 \(disabled\) or greater/i)).toBeInTheDocument()
    expect(api.logRetention.updateSettings).not.toHaveBeenCalled()
  })

  it('saves valid settings via the API, including days=0 to disable', async () => {
    const user = userEvent.setup()
    renderPage()

    const daysInput = await screen.findByLabelText(/Keep logs in the database for/i)
    await waitFor(() => expect(daysInput).toHaveValue(0))

    await user.clear(daysInput)
    await user.type(daysInput, '30')
    const intervalInput = screen.getByLabelText(/Check for old logs every/i)
    await user.clear(intervalInput)
    await user.type(intervalInput, '120')
    await user.click(screen.getByRole('button', { name: /Save log retention settings/i }))

    await waitFor(() =>
      expect(api.logRetention.updateSettings).toHaveBeenCalledWith({
        days: 30, interval_seconds: 7200, archive_enabled: false, archive_retention_days: 0, design_revisions_keep: 10,
      })
    )
    expect(await screen.findByText(/Log retention settings saved/i)).toBeInTheDocument()
  })
})

describe('HealthPage log archive settings', () => {
  it('shows the archive retention input only when archiving is enabled and saves the fields', async () => {
    const user = userEvent.setup()
    ;(api.logRetention.getSettings as ReturnType<typeof vi.fn>).mockResolvedValue({
      days: 30, interval_seconds: 3600, archive_enabled: true, archive_retention_days: 90, design_revisions_keep: 10,
      archive_dir_configured: true, updated_at: '2026-01-01T00:00:00Z',
    })
    renderPage()
    const keep = await screen.findByLabelText(/Keep archive files for/i)
    await waitFor(() => expect(keep).toHaveValue(90))
    expect(screen.getByLabelText(/Archive logs instead of deleting them/i)).toBeChecked()

    await user.clear(keep)
    await user.type(keep, '10')
    await user.click(screen.getByRole('button', { name: /Save log retention settings/i }))
    await waitFor(() =>
      expect(api.logRetention.updateSettings).toHaveBeenCalledWith({
        days: 30, interval_seconds: 3600, archive_enabled: true, archive_retention_days: 10, design_revisions_keep: 10,
      })
    )

    await user.click(screen.getByLabelText(/Archive logs instead of deleting them/i))
    expect(screen.queryByLabelText(/Keep archive files for/i)).toBeNull()
  })

  it('rejects a negative archive retention and warns when the dir is not configured', async () => {
    const user = userEvent.setup()
    ;(api.logRetention.getSettings as ReturnType<typeof vi.fn>).mockResolvedValue({
      days: 30, interval_seconds: 3600, archive_enabled: true, archive_retention_days: 0, design_revisions_keep: 10,
      archive_dir_configured: false, updated_at: '2026-01-01T00:00:00Z',
    })
    renderPage()
    expect(await screen.findByText(/LOG_ARCHIVE_DIR is not set/i)).toBeInTheDocument()
    const keep = await screen.findByLabelText(/Keep archive files for/i)
    await user.clear(keep)
    await user.type(keep, '-1')
    await user.click(screen.getByRole('button', { name: /Save log retention settings/i }))
    expect(await screen.findByText(/Archived log retention must be 0/i)).toBeInTheDocument()
    expect(api.logRetention.updateSettings).not.toHaveBeenCalled()
  })
})

describe('HealthPage snooze', () => {
  it('snoozes advice (persisted, lowers the count) but offers no toggle for api_auth', async () => {
    localStorage.clear()
    useHealthStore.setState({ snoozed: [] })
    ;(api.health.providers as ReturnType<typeof vi.fn>).mockResolvedValue({
      checks: [
        { id: 'auto_backup', name: 'Automatic local backups', status: 'warn', detail: 'off' },
        { id: 'api_auth', name: 'API authentication', status: 'warn', detail: 'open' },
      ],
    })
    const user = userEvent.setup()
    renderPage()

    expect(await screen.findByText('2 items need attention.')).toBeInTheDocument()
    const boxes = screen.getAllByRole('checkbox', { name: /Don't remind me/ })
    expect(boxes).toHaveLength(1)
    await user.click(boxes[0])

    expect(await screen.findByText('1 item needs attention.')).toBeInTheDocument()
    expect(JSON.parse(localStorage.getItem('ate:health-snoozed') ?? '[]')).toEqual(['auto_backup'])
    expect(screen.getByText('Snoozed')).toBeInTheDocument()
    useHealthStore.setState({ snoozed: [] })
  })

  it('keeps days=0 visible with archiving on, and toggles helper text', async () => {
    const user = userEvent.setup()
    ;(api.logRetention.getSettings as ReturnType<typeof vi.fn>).mockResolvedValue({
      days: 0, interval_seconds: 3600, archive_enabled: true, archive_retention_days: 90, design_revisions_keep: 10,
      archive_dir_configured: true, updated_at: '2026-01-01T00:00:00Z',
    })
    renderPage()
    const days = await screen.findByLabelText(/Keep logs in the database for/i)
    await waitFor(() => expect(days).toHaveValue(0))
    expect(screen.getByText(/logs are moved to an archive file/i)).toBeInTheDocument()
    await user.click(screen.getByRole('button', { name: /Save log retention settings/i }))
    await waitFor(() => expect(api.logRetention.updateSettings).toHaveBeenCalled())
    await waitFor(() => expect(days).toHaveValue(0))
    await user.click(screen.getByLabelText(/Archive logs instead of deleting them/i))
    expect(screen.getByText(/After this, logs are deleted/i)).toBeInTheDocument()
  })
})

describe('HealthPage info rows', () => {
  it('renders an info provider row as neutral "Not in use" without a Needs attention chip', async () => {
    ;(api.health.providers as ReturnType<typeof vi.fn>).mockResolvedValue({
      checks: [
        { id: 'qwen_cli', name: 'Qwen CLI', status: 'info', detail: 'qwen binary not found on PATH; not used by any enabled agent' },
      ],
    })
    renderPage()
    expect(await screen.findByText('Not in use')).toBeInTheDocument()
    expect(screen.queryByText('Needs attention')).not.toBeInTheDocument()
  })
})

describe('HealthPage sign-in actions', () => {
  const mockChecks = (checks: unknown[]) =>
    (api.health.providers as ReturnType<typeof vi.fn>).mockResolvedValue({ checks })

  it('shows a primary Sign in button for an installed CLI with no credentials', async () => {
    mockChecks([{ id: 'claude_cli', name: 'Claude CLI', status: 'warn', detail: 'no credentials detected' }])
    renderPage()
    expect(await screen.findByTestId('signin-claude')).toHaveTextContent('Sign in')
  })

  it('shows Re-authenticate for a healthy CLI', async () => {
    mockChecks([{ id: 'claude_cli', name: 'Claude CLI', status: 'ok', detail: 'logged in' }])
    renderPage()
    expect(await screen.findByTestId('signin-claude')).toHaveTextContent('Re-authenticate')
  })

  it('hides sign-in for qwen and for a CLI that is not installed, but keeps Use API key', async () => {
    mockChecks([
      { id: 'qwen_cli', name: 'Qwen CLI', status: 'ok', detail: 'ok' },
      { id: 'codex_cli', name: 'Codex CLI', status: 'warn', detail: 'codex not found on PATH' },
    ])
    renderPage()
    expect(await screen.findByTestId('apikey-qwen_code')).toBeInTheDocument()
    expect(screen.queryByTestId('signin-qwen_code')).not.toBeInTheDocument()
    expect(screen.queryByTestId('signin-codex_cli')).not.toBeInTheDocument()
    expect(screen.getByTestId('apikey-codex_cli')).toBeInTheDocument()
  })

  it('opens the login modal for ?signin=claude', async () => {
    mockChecks([])
    renderPage('/settings/health?signin=claude')
    expect(await screen.findByRole('dialog', { name: 'Sign in: Claude' })).toBeInTheDocument()
  })
})

describe('HealthPage design revision retention', () => {
  it('loads design_revisions_keep and sends the edited value', async () => {
    const user = userEvent.setup()
    ;(api.logRetention.getSettings as ReturnType<typeof vi.fn>).mockResolvedValue({
      days: 30, interval_seconds: 3600, archive_enabled: false, archive_retention_days: 0,
      design_revisions_keep: 7, archive_dir_configured: true, updated_at: '2026-01-01T00:00:00Z',
    })
    renderPage()
    const keep = await screen.findByLabelText(/Keep design revisions in full/i)
    await waitFor(() => expect(keep).toHaveValue(7))
    await user.clear(keep)
    await user.type(keep, '3')
    await user.click(screen.getByRole('button', { name: /Save log retention settings/i }))
    await waitFor(() =>
      expect(api.logRetention.updateSettings).toHaveBeenCalledWith({
        days: 30, interval_seconds: 3600, archive_enabled: false, archive_retention_days: 0,
        design_revisions_keep: 3,
      })
    )
  })
})
