import { describe, it, expect, vi } from 'vitest'
import { render, screen, fireEvent } from '@testing-library/react'
import LabelHistoryList from './LabelHistoryList'
import type { TaskLabelHistoryEntry, RunVerification } from '../../api/client'

function entry(overrides: Partial<TaskLabelHistoryEntry>): TaskLabelHistoryEntry {
  return {
    id: 'h1',
    task_id: 't1',
    from_label: 'todo',
    to_label: 'work',
    trigger: 'human',
    actor_id: '',
    note: '',
    created_at: new Date().toISOString(),
    ...overrides,
  } as TaskLabelHistoryEntry
}

describe('LabelHistoryList should have asked', () => {
  it('shows the button on policy entries only', () => {
    const onSha = vi.fn()
    render(<LabelHistoryList history={[entry({ id: 'a', actor_id: 'policy' }), entry({ id: 'b', actor_id: 'alice' })]} onShouldHaveAsked={onSha} />)
    const btns = screen.getAllByRole('button', { name: 'Should have asked' })
    expect(btns).toHaveLength(1)
    fireEvent.click(btns[0])
    expect(onSha).toHaveBeenCalledTimes(1)
  })

  it('hides the button without a handler', () => {
    render(<LabelHistoryList history={[entry({ actor_id: 'policy' })]} />)
    expect(screen.queryByRole('button', { name: 'Should have asked' })).toBeNull()
  })
})

describe('LabelHistoryList', () => {
  it('shows "by you" for a human move with no actor', () => {
    render(<LabelHistoryList history={[entry({})]} />)
    expect(screen.getByText(/by you/)).toBeInTheDocument()
    expect(screen.queryByText(/unknown/)).not.toBeInTheDocument()
  })

  it('shows the named actor for a human move', () => {
    render(<LabelHistoryList history={[entry({ actor_id: 'alice' })]} />)
    expect(screen.getByText(/by alice/)).toBeInTheDocument()
  })

  it('keeps the short run id for agent entries and no "by" text', () => {
    render(<LabelHistoryList history={[entry({ trigger: 'agent', actor_id: 'abcdef1234567890' })]} />)
    expect(screen.getByText(/abcdef12/)).toBeInTheDocument()
    expect(screen.queryByText(/by /)).not.toBeInTheDocument()
  })
})

describe('LabelHistoryList — Remember for this repo', () => {
  it('offers Remember only on human entries with a note', () => {
    const onRemember = vi.fn()
    render(
      <LabelHistoryList
        onRemember={onRemember}
        history={[
          entry({ id: 'a', note: 'needs tests' }),
          entry({ id: 'b', note: '' }),
          entry({ id: 'c', trigger: 'agent', note: 'agent note' }),
        ]}
      />,
    )
    const buttons = screen.getAllByRole('button', { name: 'Remember for this repo' })
    expect(buttons).toHaveLength(1)
    fireEvent.click(buttons[0])
    expect(onRemember).toHaveBeenCalledWith('needs tests')
  })

  it('hides Remember without the callback', () => {
    render(<LabelHistoryList history={[entry({ note: 'needs tests' })]} />)
    expect(screen.queryByRole('button', { name: 'Remember for this repo' })).not.toBeInTheDocument()
  })
})

describe('LabelHistoryList policy approvals', () => {
  it('shows "Approved by policy" with the reason inline and no Remember button', () => {
    render(<LabelHistoryList onRemember={vi.fn()} history={[entry({ actor_id: 'policy', note: 'Auto-approved: no flags' })]} />)
    expect(screen.getByText('Approved by policy')).toBeInTheDocument()
    expect(screen.getByText('Auto-approved: no flags')).toBeInTheDocument()
    expect(screen.getByText('· by policy')).toBeInTheDocument()
    expect(screen.queryByLabelText('Remember for this repo')).not.toBeInTheDocument()
  })
})

describe('LabelHistoryList PR feedback sync', () => {
  it('shows "PR feedback" and no Remember button', () => {
    render(<LabelHistoryList onRemember={vi.fn()} history={[entry({ actor_id: 'pr-feedback-sync', note: 'GitHub PR review feedback ingested' })]} />)
    expect(screen.getByText('PR feedback')).toBeInTheDocument()
    expect(screen.getByText('· by PR feedback sync')).toBeInTheDocument()
    expect(screen.queryByLabelText('Remember for this repo')).not.toBeInTheDocument()
  })
})

function verification(overrides: Partial<RunVerification>): RunVerification {
  return {
    run_id: 'run-aaaaaaaa',
    task_id: 't1',
    command: 'make test',
    status: 'pass',
    exit_code: 0,
    output: '',
    truncated: false,
    head_sha: 'abcdef1234',
    reused_from_run_id: null,
    duration_ms: 1500,
    created_at: '2024-01-01T00:00:00Z',
    ...overrides,
  } as RunVerification
}

describe('LabelHistoryList verifications', () => {
  it('merges verifications chronologically with label entries', () => {
    const history = [
      entry({ id: 'l1', from_label: 'alpha', to_label: 'beta', created_at: '2024-01-01T00:00:01Z' }),
      entry({ id: 'l2', from_label: 'beta', to_label: 'gamma', created_at: '2024-01-01T00:00:03Z' }),
    ]
    const verifs = [
      verification({ run_id: 'r2', status: 'fail', created_at: '2024-01-01T00:00:04Z' }),
      verification({ run_id: 'r1', status: 'pass', created_at: '2024-01-01T00:00:02Z' }),
    ]
    const { container } = render(<LabelHistoryList history={history} verifications={verifs} />)
    const text = container.textContent ?? ''
    const order = [text.indexOf('Beta'), text.indexOf('Verification passed'), text.indexOf('Gamma'), text.indexOf('Verification failed')]
    expect(order.every((i) => i >= 0)).toBe(true)
    expect([...order].sort((a, b) => a - b)).toEqual(order)
  })

  it('renders each status label', () => {
    const verifs = (['pass', 'fail', 'timeout', 'error'] as const).map((s) => verification({ run_id: s, status: s }))
    render(<LabelHistoryList history={[]} verifications={verifs} />)
    expect(screen.getByText('Label history')).toBeInTheDocument()
    expect(screen.getByText('Verification passed')).toBeInTheDocument()
    expect(screen.getByText('Verification failed')).toBeInTheDocument()
    expect(screen.getByText('Verification timed out')).toBeInTheDocument()
    expect(screen.getByText('Verification could not run')).toBeInTheDocument()
  })

  it('shows exit code, duration and short sha', () => {
    render(<LabelHistoryList history={[]} verifications={[verification({ status: 'fail', exit_code: 1, duration_ms: 250 })]} />)
    const row = screen.getByTestId('history-verification')
    expect(row.textContent).toContain('exit 1')
    expect(row.textContent).toContain('250ms')
    expect(row.textContent).toContain('abcdef1')
    expect(row.textContent).not.toContain('abcdef12')
  })

  it('omits exit code when null and formats seconds', () => {
    render(<LabelHistoryList history={[]} verifications={[verification({ status: 'error', exit_code: null })]} />)
    const row = screen.getByTestId('history-verification')
    expect(row.textContent).not.toContain('exit')
    expect(row.textContent).toContain('1.5s')
  })

  it('shows reused runs without a duration', () => {
    render(<LabelHistoryList history={[]} verifications={[verification({ reused_from_run_id: 'earlier123456', duration_ms: 0 })]} />)
    const row = screen.getByTestId('history-verification')
    expect(row.textContent).toContain('reused from earlier run')
    expect(row.textContent).toContain('earlier1')
    expect(row.textContent).not.toContain('0ms')
  })

  it('renders no verification rows without verifications', () => {
    const { container, rerender } = render(<LabelHistoryList history={[entry({})]} />)
    const before = container.innerHTML
    expect(screen.queryByTestId('history-verification')).toBeNull()
    rerender(<LabelHistoryList history={[entry({})]} verifications={[]} />)
    expect(container.innerHTML).toBe(before)
  })
})
