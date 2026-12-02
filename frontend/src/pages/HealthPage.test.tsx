// HealthPage backup-settings and log-retention-settings form tests: loads
// current interval/keep (and days/interval), validates the client-side
// floors before submitting, and saves valid values via api.backup/
// api.logRetention.updateSettings.
import { describe, it, expect, vi, beforeEach } from 'vitest'
import { render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import HealthPage from './HealthPage'
import { useHealthStore } from '../stores/health'

vi.mock('../api/client', async () => {
  const actual = await vi.importActual<typeof import('../api/client')>('../api/client')
  return {
    ...actual,
    authedRawFetch: vi.fn(),
    api: {
      health: {
        providers: vi.fn().mockResolvedValue({ checks: [] }),
      },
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
    archive_retention_days: 0,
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
    render(<HealthPage />)

    const intervalInput = await screen.findByLabelText(/Backup frequency/i)
    await waitFor(() => expect(intervalInput).toHaveValue(1440)) // 86400s = 1440min = once a day

    const keepInput = screen.getByLabelText(/Backups to keep/i)
    expect(keepInput).toHaveValue(7)
  })

  it('rejects an interval below the 10 minute floor without calling the API', async () => {
    const user = userEvent.setup()
    render(<HealthPage />)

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
    render(<HealthPage />)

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
    render(<HealthPage />)

    const daysInput = await screen.findByLabelText(/Keep logs in the database for/i)
    await waitFor(() => expect(daysInput).toHaveValue(0))

    const intervalInput = screen.getByLabelText(/Check for old logs every/i)
    expect(intervalInput).toHaveValue(60) // 3600s = 60min
  })

  it('rejects a cleanup frequency below the 1 minute floor without calling the API', async () => {
    const user = userEvent.setup()
    render(<HealthPage />)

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
    render(<HealthPage />)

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
    render(<HealthPage />)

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
        days: 30, interval_seconds: 7200, archive_enabled: false, archive_retention_days: 0,
      })
    )
    expect(await screen.findByText(/Log retention settings saved/i)).toBeInTheDocument()
  })
})

describe('HealthPage log archive settings', () => {
  it('shows the archive retention input only when archiving is enabled and saves the fields', async () => {
    const user = userEvent.setup()
    ;(api.logRetention.getSettings as ReturnType<typeof vi.fn>).mockResolvedValue({
      days: 30, interval_seconds: 3600, archive_enabled: true, archive_retention_days: 90,
      archive_dir_configured: true, updated_at: '2026-01-01T00:00:00Z',
    })
    render(<HealthPage />)
    const keep = await screen.findByLabelText(/Keep archive files for/i)
    await waitFor(() => expect(keep).toHaveValue(90))
    expect(screen.getByLabelText(/Archive logs instead of deleting them/i)).toBeChecked()

    await user.clear(keep)
    await user.type(keep, '10')
    await user.click(screen.getByRole('button', { name: /Save log retention settings/i }))
    await waitFor(() =>
      expect(api.logRetention.updateSettings).toHaveBeenCalledWith({
        days: 30, interval_seconds: 3600, archive_enabled: true, archive_retention_days: 10,
      })
    )

    await user.click(screen.getByLabelText(/Archive logs instead of deleting them/i))
    expect(screen.queryByLabelText(/Keep archive files for/i)).toBeNull()
  })

  it('rejects a negative archive retention and warns when the dir is not configured', async () => {
    const user = userEvent.setup()
    ;(api.logRetention.getSettings as ReturnType<typeof vi.fn>).mockResolvedValue({
      days: 30, interval_seconds: 3600, archive_enabled: true, archive_retention_days: 0,
      archive_dir_configured: false, updated_at: '2026-01-01T00:00:00Z',
    })
    render(<HealthPage />)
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
    render(<HealthPage />)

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
      days: 0, interval_seconds: 3600, archive_enabled: true, archive_retention_days: 90,
      archive_dir_configured: true, updated_at: '2026-01-01T00:00:00Z',
    })
    render(<HealthPage />)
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
    render(<HealthPage />)
    expect(await screen.findByText('Not in use')).toBeInTheDocument()
    expect(screen.queryByText('Needs attention')).not.toBeInTheDocument()
  })
})
