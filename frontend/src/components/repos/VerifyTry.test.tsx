import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest'
import { render, screen, act, fireEvent } from '@testing-library/react'
import VerifyTry, { formatDuration } from './VerifyTry'

const tryMock = vi.fn()
const getMock = vi.fn()

vi.mock('../../api/client', async () => {
  const actual = await vi.importActual<typeof import('../../api/client')>('../../api/client')
  return {
    ...actual,
    api: {
      ...actual.api,
      repos: {
        ...actual.api.repos,
        tryVerify: (...a: unknown[]) => tryMock(...a),
        getVerifyTry: (...a: unknown[]) => getMock(...a),
      },
    },
  }
})

const base = {
  id: 'v1',
  repo_id: 'r1',
  command: 'go test ./...',
  timeout_seconds: 600,
  timed_out: false,
  output_tail: '',
  truncated: false,
  started_at: new Date().toISOString(),
  finished_at: null,
}

function setup(command = 'go test ./...') {
  const user = { click: async (el: HTMLElement) => { await act(async () => { fireEvent.click(el) }) } }
  render(<VerifyTry repoId="r1" command={command} timeout="90" />)
  return user
}

describe('VerifyTry', () => {
  beforeEach(() => {
    vi.useFakeTimers()
    tryMock.mockReset()
    getMock.mockReset()
    getMock.mockRejectedValue(new Error('no verify try for this repo'))
  })
  afterEach(() => vi.useRealTimers())

  it('is disabled when the command is empty', async () => {
    setup('   ')
    await act(async () => {})
    expect(screen.getByRole('button', { name: 'Try verify command' })).toBeDisabled()
  })

  it('starts, polls, then shows a pass badge with duration and output', async () => {
    tryMock.mockResolvedValue({ ...base, status: 'running', duration_ms: 0, exit_code: null })
    getMock.mockResolvedValueOnce(Promise.reject(new Error('none')))
    getMock.mockResolvedValue({ ...base, status: 'pass', exit_code: 0, duration_ms: 65000, output_tail: 'ok line' })
    const user = setup()
    await act(async () => {})
    await user.click(screen.getByRole('button', { name: 'Try verify command' }))
    expect(tryMock).toHaveBeenCalledWith('r1', { command: 'go test ./...', timeout_seconds: 90 })
    expect(screen.getByText('Running…')).toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Try verify command' })).toBeDisabled()

    await act(async () => {
      await vi.advanceTimersByTimeAsync(2100)
    })
    expect(screen.getByText('Pass')).toBeInTheDocument()
    expect(screen.getByText('1m 5s')).toBeInTheDocument()
    expect(screen.getByText('exit code 0')).toBeInTheDocument()
    expect(screen.getByText('ok line')).toBeInTheDocument()
  })

  it('shows a fail badge', async () => {
    tryMock.mockResolvedValue({ ...base, status: 'fail', exit_code: 2, duration_ms: 1500, output_tail: 'boom' })
    const user = setup()
    await act(async () => {})
    await user.click(screen.getByRole('button', { name: 'Try verify command' }))
    expect(screen.getByText('Fail')).toBeInTheDocument()
    expect(screen.getByText('exit code 2')).toBeInTheDocument()
    expect(screen.getByText('1.5s')).toBeInTheDocument()
  })

  it('on 409 polls the existing try', async () => {
    tryMock.mockRejectedValue(new Error('a verify try is already running for this repo'))
    getMock.mockResolvedValue({ ...base, status: 'fail', exit_code: 1, duration_ms: 1000 })
    const user = setup()
    await act(async () => {})
    await user.click(screen.getByRole('button', { name: 'Try verify command' }))
    expect(screen.getByText('A try is already running for this repo.')).toBeInTheDocument()
    await act(async () => {
      await vi.advanceTimersByTimeAsync(2100)
    })
    expect(screen.getByText('Fail')).toBeInTheDocument()
  })

  it('formats durations', () => {
    expect(formatDuration(800)).toBe('0.8s')
    expect(formatDuration(125000)).toBe('2m 5s')
  })
})
