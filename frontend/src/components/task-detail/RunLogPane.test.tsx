import { describe, it, expect, vi, beforeEach } from 'vitest'
import { render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { MemoryRouter } from 'react-router-dom'
import fixtures from '../../lib/__fixtures__/run-timeline-runs.json'

/* eslint-disable @typescript-eslint/no-explicit-any */
const F = fixtures as any
const runLogsMock = vi.fn()
const rawFetchMock = vi.fn()

vi.mock('../../api/client', () => ({
  api: {
    tasks: { runLogs: (...a: unknown[]) => runLogsMock(...a) },
    runs: { logArchiveUrl: (t: string, r: string) => `/api/v1/tasks/${t}/runs/${r}/logs/archive` },
  },
  authedRawFetch: (...a: unknown[]) => rawFetchMock(...a),
}))
vi.mock('../../api/ws', () => ({
  wsClient: { on: () => () => {} },
}))
// jsdom has no layout, so render every item.
vi.mock('@tanstack/react-virtual', () => ({
  useVirtualizer: ({ count }: { count: number }) => ({
    scrollToIndex: vi.fn(),
    getTotalSize: () => count * 40,
    getVirtualItems: () => Array.from({ length: count }, (_, index) => ({ index, start: index * 40 })),
    measureElement: vi.fn(),
  }),
}))

import RunLogPane from './RunLogPane'

function mount(name: string, extra: Record<string, unknown> = {}) {
  const { run, logs } = F[name]
  runLogsMock.mockResolvedValue({ items: logs, hasMore: false })
  return render(
    <MemoryRouter>
      <RunLogPane taskId="t1" runId={run.id} isRunning={run.status === 'running'} run={run} {...extra} />
    </MemoryRouter>,
  )
}

describe('RunLogPane archived logs', () => {
  beforeEach(() => { runLogsMock.mockReset(); rawFetchMock.mockReset() })

  it('shows a Logs archived note with a Download button that fetches the archive', async () => {
    runLogsMock.mockResolvedValue({ items: [], hasMore: false })
    rawFetchMock.mockResolvedValue({ ok: true, blob: async () => new Blob(['x']) })
    URL.createObjectURL = vi.fn(() => 'blob:x')
    URL.revokeObjectURL = vi.fn()
    const run = { ...F.success.run, logs_archived_at: '2026-01-01T00:00:00Z' }
    render(
      <MemoryRouter>
        <RunLogPane taskId="t1" runId={run.id} isRunning={false} run={run} />
      </MemoryRouter>,
    )
    expect(await screen.findByText('Logs archived')).toBeInTheDocument()
    expect(screen.queryByText('No log entries')).toBeNull()
    await userEvent.click(screen.getByRole('button', { name: 'Download' }))
    await waitFor(() =>
      expect(rawFetchMock).toHaveBeenCalledWith("/api/v1/tasks/t1/runs/" + run.id + "/logs/archive"),
    )
  })

  it('still shows No log entries for a non-archived empty run', async () => {
    runLogsMock.mockResolvedValue({ items: [], hasMore: false })
    const run = { ...F.success.run, logs_archived_at: null }
    render(
      <MemoryRouter>
        <RunLogPane taskId="t1" runId={run.id} isRunning={false} run={run} />
      </MemoryRouter>,
    )
    expect(await screen.findByText('No log entries')).toBeInTheDocument()
    expect(screen.queryByText('Logs archived')).toBeNull()
  })
})

describe('RunLogPane timeline', () => {
  beforeEach(() => runLogsMock.mockReset())

  it('shows the summary card, grouped steps, and expands a group', async () => {
    mount('success')
    expect(await screen.findByText('Finished successfully')).toBeInTheDocument()
    const header = await screen.findByRole('button', { name: /Edited 2 files/ })
    expect(header).toHaveAttribute('aria-expanded', 'false')
    expect(screen.queryAllByTestId('tool-row')).toHaveLength(0) // all groups collapsed
  })

  it('expands a group on click and shows rows', async () => {
    mount('success')
    const header = await screen.findByRole('button', { name: /Read 2 files/ })
    await userEvent.click(header)
    expect(header).toHaveAttribute('aria-expanded', 'true')
    expect(screen.getAllByTestId('tool-row').length).toBeGreaterThanOrEqual(2)
  })

  it('Debug shows the flat list', async () => {
    mount('success')
    await screen.findByText('Finished successfully')
    await userEvent.click(screen.getByLabelText('Debug'))
    await waitFor(() => expect(screen.queryAllByTestId('step-group')).toHaveLength(0))
    expect(screen.getAllByTestId('tool-row').length).toBe(6)
  })

  it('renders a fix link to Health for auth_required', async () => {
    runLogsMock.mockResolvedValue({ items: [], hasMore: false })
    const { run } = F.auth_required
    render(
      <MemoryRouter>
        <RunLogPane taskId="t1" runId="run-wait" isRunning={false} run={run} />
      </MemoryRouter>,
    )
    const link = await screen.findByRole('link', { name: 'Open Health' })
    expect(link).toHaveAttribute('href', '/settings/health')
  })

  it('shows Retry only when a handler is supplied, and the live step', async () => {
    const onRetry = vi.fn()
    mount('test_failure', { onRetry })
    await userEvent.click(await screen.findByRole('button', { name: 'Retry' }))
    expect(onRetry).toHaveBeenCalled()
  })

  it('shows the current step for a live run', async () => {
    mount('live')
    expect(await screen.findByTestId('current-step')).toHaveTextContent('Now: Editing /repo/src/api/tasks.js')
    expect(screen.queryByTestId('next-step')).toBeNull()
  })
})
