import { describe, it, expect, vi, beforeEach } from 'vitest'
import { render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { MemoryRouter } from 'react-router-dom'
import ReviewLayout from './ReviewLayout'
import type { AgentRun, Task } from '../../api/client'

const m = vi.hoisted(() => ({ revisions: vi.fn() }))
vi.mock('../../api/client', async () => {
  const actual = await vi.importActual<typeof import('../../api/client')>('../../api/client')
  return { ...actual, api: { design: { revisions: m.revisions } } }
})
vi.mock('../design/DesignTab', () => ({ default: () => <div data-testid="design-tab" /> }))
vi.mock('../design/DesignApprovePanel', () => ({ default: ({ variant }: { variant: string }) => <div role="dialog" aria-label="Approve design" data-variant={variant} /> }))
vi.mock('./AutonomyDecisionBanner', () => ({ default: () => null }))
vi.mock('./ReviewBriefCard', () => ({
  default: ({ onLoaded }: { onLoaded?: (b: unknown) => void }) => (
    <button data-testid="review-brief" onClick={() => onLoaded?.({ verification: null, head_sha: 'abc1234' })} />
  ),
}))
vi.mock('./VerificationPanel', () => ({ default: () => <div data-testid="verification" /> }))
vi.mock('./DiffReviewPane', () => ({ default: () => <div data-testid="diff-pane" /> }))
vi.mock('./RunLogPane', () => ({ default: () => <div data-testid="log-pane" /> }))
vi.mock('./RunHistoryList', () => ({ default: () => <div data-testid="run-history" /> }))

const task = { id: 't1', title: 'Design it', label: 'design-review', repo_id: 'r', workflow_id: 'w', cumulative_cost_usd: 1.2 } as unknown as Task
const runs = [
  { id: 'run-rev', task_id: 't1', status: 'completed', created_at: '2026-01-01T00:00:00Z', cost_usd: 0.84, stored_info: 'designer notes' },
  { id: 'run-critic', task_id: 't1', status: 'completed', created_at: '2026-01-01T01:00:00Z', cost_usd: 0.36, stored_info: 'Critic says: **two problems**' },
] as unknown as AgentRun[]

function renderLayout(over: Record<string, unknown> = {}) {
  return render(
    <MemoryRouter>
      <ReviewLayout
        task={task} runs={runs} agentConfigs={[]} providerConfigs={[]} selectedRun={null} onSelectRun={vi.fn()}
        isRunning={false} canRerun={false} onStop={vi.fn()} onRerun={vi.fn()} canApprove canReject approveLabel="Approve"
        onApprove={vi.fn()} rejectNote="" setRejectNote={vi.fn()} onReject={vi.fn()} openCommentsCount={0} actionPending={false}
        diffComments={[]} onAddComment={vi.fn()} onRemoveComment={vi.fn()} onReopenComment={vi.fn()} onCreatePR={vi.fn()}
        creatingPR={false} verificationKey={0} briefKey="k" mode="diff" onBack={vi.fn()} details={<div />} {...over}
      />
    </MemoryRouter>,
  )
}

beforeEach(() => {
  m.revisions.mockReset()
  m.revisions.mockResolvedValue([{ id: 'rv1', number: 1, summary: 'First draft', run_id: 'run-rev', base_sha: '', total_bytes: 0, created_at: '', artifact_count: 1, proposed_task_count: 0 }])
})

describe('ReviewLayout at a design gate', () => {
  it.each(['desktop', 'phone'] as const)('%s: opens on the Design tab without Diff', async (variant) => {
    renderLayout({ isDesignGate: true, variant })
    expect(screen.getByTestId('design-tab')).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: 'Diff' })).toBeNull()
    expect(screen.queryByTestId('diff-pane')).toBeNull()
    expect(screen.queryByTestId('review-brief')).toBeNull()
    await waitFor(() => expect(m.revisions).toHaveBeenCalledWith('t1'))
  })

  it('rail shows the critic notes, revisions with cost and a total', async () => {
    renderLayout({ isDesignGate: true })
    expect(await screen.findByTestId('design-critic')).toHaveTextContent('Critic says: two problems')
    const rows = await screen.findAllByTestId('design-run-row')
    expect(rows).toHaveLength(2)
    await waitFor(() => expect(rows[1]).toHaveTextContent('Rev 1 · First draft'))
    expect(rows[1]).toHaveTextContent('$0.84')
    expect(rows[0]).toHaveTextContent('$0.36')
    expect(screen.getByTestId('design-total-cost')).toHaveTextContent('$1.20')
  })

  it('clicking a run row opens it in Logs', async () => {
    renderLayout({ isDesignGate: true })
    await userEvent.click((await screen.findAllByTestId('design-run-row'))[0])
    expect(screen.getByTestId('log-pane')).toBeInTheDocument()
  })

  it('forwards the head of the loaded brief', async () => {
    const onBriefHead = vi.fn()
    renderLayout({ onBriefHead })
    await userEvent.click(screen.getAllByTestId('review-brief')[0])
    expect(onBriefHead).toHaveBeenCalledWith('abc1234')
  })

  it('non-design gates are unchanged', () => {
    renderLayout()
    expect(screen.getByTestId('diff-pane')).toBeInTheDocument()
    expect(screen.queryByTestId('design-tab')).toBeNull()
    expect(screen.queryByTestId('design-critic')).toBeNull()
    expect(m.revisions).not.toHaveBeenCalled()
  })
})

describe('auto-merge state in the review header', () => {
  it('shows that auto-merge is waiting for approval', () => {
    const t = { ...task, auto_merge: { state: 'waiting', reason: 'awaiting_approval', message: 'waiting for your approval' } } as unknown as Task
    renderLayout({ task: t })
    expect(screen.getByTestId('review-header')).toHaveTextContent(/Auto-merge when green · waiting for your approval/)
  })
  it('shows nothing when auto-merge does not apply', () => {
    renderLayout()
    expect(screen.getByTestId('review-header')).not.toHaveTextContent(/Auto-merge/)
  })
})

describe('Approve at a design gate', () => {
  it.each(['desktop', 'phone'] as const)('%s: opens the approval panel instead of calling onApprove', async (variant) => {
    const onApprove = vi.fn()
    renderLayout({ isDesignGate: true, variant, onApprove })
    expect(screen.queryByRole('dialog', { name: 'Approve design' })).toBeNull()
    await userEvent.click(screen.getByRole('button', { name: /Approve and create tasks/ }))
    expect(screen.getByRole('dialog', { name: 'Approve design' })).toHaveAttribute('data-variant', variant)
    expect(onApprove).not.toHaveBeenCalled()
    await waitFor(() => expect(m.revisions).toHaveBeenCalled())
  })

  it('non-design gates still call onApprove', async () => {
    const onApprove = vi.fn()
    renderLayout({ onApprove })
    await userEvent.click(screen.getByRole('button', { name: 'Approve' }))
    expect(onApprove).toHaveBeenCalled()
  })
})
