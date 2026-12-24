import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest'
import { render, screen, waitFor, act } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { MemoryRouter, Routes, Route, useLocation } from 'react-router-dom'
import { useEffect, useRef, useState } from 'react'
import ReviewPopup from './ReviewPopup'
import { ApiError } from '../../api/client'
import { useNeedsMeStore } from '../../stores/needsMe'
import { useInboxStore, useInboxSections } from '../../stores/inbox'
import { useHealthStore } from '../../stores/health'
import { useToastStore } from '../../stores/toast'
import { entryKey, flattenInbox, type InboxEntry } from '../../lib/inbox'
import { __resetInboxKeyGuards, SELECTION_GRACE_MS, TYPING_GRACE_MS } from '../../lib/inboxKeys'

const m = { previews: vi.fn(), suggestions: vi.fn(), hold: vi.fn(), undo: vi.fn(), needsMe: vi.fn(), approve: vi.fn(), reject: vi.fn(), list: vi.fn(), health: vi.fn(), reply: vi.fn() }
const popupBriefHead: { value: string | undefined } = { value: undefined }
vi.mock('../../api/client', async () => {
  const actual = await vi.importActual<typeof import('../../api/client')>('../../api/client')
  return {
    ...actual,
    authedRawFetch: () => Promise.resolve(new Response('x')),
    api: {
      needsMe: { get: (...a: unknown[]) => m.needsMe(...a).then((r: unknown) => (Array.isArray(r) ? { items: r, approved_by_policy: [] } : r)) },
      autonomy: { suggestions: (...a: unknown[]) => m.suggestions(...a), backtest: () => new Promise(() => undefined), hold: (...a: unknown[]) => m.hold(...a), undo: (...a: unknown[]) => m.undo(...a) },
      tasks: {
        list: (...a: unknown[]) => m.list(...a),
        approve: (...a: unknown[]) => m.approve(...a),
        reject: (...a: unknown[]) => m.reject(...a),
        replyRun: (...a: unknown[]) => m.reply(...a),
        reviewBrief: () =>
        Promise.resolve(
          popupBriefHead.value
            ? {
                human_gate: true, changed: { files: 1, additions: 2, deletions: 1, top_files: [] }, risk_flags: [], verification: null,
                runs: { total: 1, failed: 0, rework_loops: 0, cost_usd: 0.5, cost_unknown: false }, agent_summary: null,
                diff_available: true, head_sha: popupBriefHead.value, truncated: false, computed_at: '2026-01-01T00:00:00Z',
              }
            : { human_gate: false },
        ),
        previews: (...a: unknown[]) => m.previews(...a),
        autonomyDecision: () => Promise.resolve(null),
      },
      uploads: { downloadUrl: (s: string) => s },
      health: { providers: (...a: unknown[]) => m.health(...a) },
    },
  }
})

const gate = (id: string, title: string) => ({
  task_id: id, task_title: title, repo_id: 'r', workflow_id: 'w', label: 'review', reason: 'human_gate',
  since: new Date(Date.now() - 3 * 3600_000).toISOString(),
})
const workflow = {
  id: 'w', name: 'W', labels: [],
  transitions: [
    { from_label: 'review', to_label: 'done', trigger_type: 'human', path: 'success' },
    { from_label: 'review', to_label: 'dev', trigger_type: 'human', path: 'failure' },
  ],
}
const answer = {
  ...gate('t3', 'Asked'), reason: 'waiting_human', escalation_reason: 'agent_question', label: 'dev', run_id: 'run1', message: 'Which database?',
}

function Detail() {
  const loc = useLocation()
  return <div data-testid="detail">{loc.pathname + loc.search}</div>
}

function Harness({ initial, onClose, wf }: { initial: string; onClose?: () => void; wf?: unknown }) {
  const sections = useInboxSections()
  const flat = flattenInbox(sections)
  const [key, setKey] = useState<string | undefined>(initial)
  const loc = useLocation()
  // Mirrors useReviewSelection: stay on an entry that disappeared.
  const vanished = key !== undefined && !flat.some((x) => entryKey(x) === key)
  const lastEntry = useRef<InboxEntry | undefined>(undefined)
  const cur = flat.find((x) => entryKey(x) === key)
  useEffect(() => { if (cur) lastEntry.current = cur })
  return (
    <>
      <div data-testid="loc">{loc.pathname}</div>
      <ReviewPopup flat={flat} selectedKey={key} onMove={setKey} onClose={onClose ?? (() => undefined)} workflows={[wf ?? workflow] as never} vanished={vanished} vanishedEntry={lastEntry.current} nextKey={flat[0] ? entryKey(flat[0]) : undefined} />
    </>
  )
}
const renderPopup = (initial = 't1', onClose?: () => void, wf?: unknown) =>
  render(
    <MemoryRouter>
      <Routes>
        <Route path="/" element={<Harness initial={initial} onClose={onClose} wf={wf} />} />
        <Route path="/tasks/:id" element={<Detail />} />
      </Routes>
    </MemoryRouter>,
  )
const load = async () => {
  await useNeedsMeStore.getState().refresh()
}

beforeEach(() => {
  __resetInboxKeyGuards()
  Object.values(m).forEach((f) => f.mockReset())
  m.needsMe.mockResolvedValue([gate('t1', 'Ship it'), gate('t2', 'Second')])
  m.list.mockResolvedValue({ items: [], nextCursor: null })
  m.previews.mockResolvedValue({ capture: null })
  m.health.mockResolvedValue({ checks: [], paused_providers: [] })
  useNeedsMeStore.setState({ items: [], byTask: {}, loaded: false })
  useInboxStore.setState({ failedEffects: [], sourceEdits: [], loaded: false })
  useHealthStore.setState({ checks: [], paused: [], loaded: false })
})
afterEach(() => vi.useRealTimers())

const title = () => screen.getByTestId('inbox-preview').querySelector('h2')?.textContent

describe('ReviewPopup', () => {
  it('is a modal dialog with "i of n" header and traps Tab', async () => {
    await load()
    renderPopup()
    const dialog = screen.getByRole('dialog', { name: 'Needs you review' })
    expect(dialog).toHaveAttribute('aria-modal', 'true')
    expect(screen.getByRole('heading', { name: 'Needs you · 1 of 2' })).toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Previous item' })).toBeDisabled()
    // Tab from the last focusable wraps to the first.
    const focusable = dialog.querySelectorAll<HTMLElement>('a[href], button:not([disabled]), textarea, [tabindex]:not([tabindex="-1"])')
    focusable[focusable.length - 1].focus()
    await userEvent.tab()
    expect(dialog.contains(document.activeElement)).toBe(true)
    expect(document.activeElement).toBe(focusable[0])
  })

  it('moves with j/k and arrows, clamped, and with the buttons', async () => {
    await load()
    renderPopup()
    await userEvent.keyboard('k')
    expect(title()).toBe('Ship it')
    await userEvent.keyboard('j')
    await waitFor(() => expect(title()).toBe('Second'))
    expect(screen.getByRole('heading', { name: 'Needs you · 2 of 2' })).toBeInTheDocument()
    await userEvent.keyboard('{ArrowDown}')
    expect(title()).toBe('Second')
    await userEvent.keyboard('{ArrowUp}')
    await waitFor(() => expect(title()).toBe('Ship it'))
    await userEvent.click(screen.getByRole('button', { name: 'Next item' }))
    await waitFor(() => expect(title()).toBe('Second'))
  })

  it('approves with a and advances to the next item', async () => {
    await load()
    m.approve.mockResolvedValue({})
    renderPopup()
    m.needsMe.mockResolvedValue([gate('t2', 'Second')])
    await userEvent.keyboard('a')
    expect(m.approve).toHaveBeenCalledWith('t1', undefined, 'review', undefined)
    await waitFor(() => expect(title()).toBe('Second'))
  })

  it('r opens and focuses the note; Esc closes only the note, then the popup', async () => {
    await load()
    const onClose = vi.fn()
    renderPopup('t1', onClose)
    await userEvent.keyboard('r')
    const ta = await screen.findByLabelText('Request changes note')
    await waitFor(() => expect(ta).toHaveFocus())
    await userEvent.keyboard('j')
    expect(ta).toHaveValue('j')
    expect(title()).toBe('Ship it')
    await userEvent.keyboard('{Escape}')
    expect(screen.queryByLabelText('Request changes note')).toBeNull()
    expect(onClose).not.toHaveBeenCalled()
    await userEvent.keyboard('{Escape}')
    expect(onClose).toHaveBeenCalledTimes(1)
  })

  it('request changes sends the note', async () => {
    await load()
    m.reject.mockResolvedValue({})
    renderPopup()
    await userEvent.click(screen.getByRole('button', { name: 'Request changes' }))
    const send = screen.getByRole('button', { name: 'Send' })
    expect(send).toBeDisabled()
    await userEvent.type(screen.getByLabelText('Request changes note'), '  tighten it ')
    await userEvent.click(send)
    expect(m.reject).toHaveBeenCalledWith('t1', 'tighten it', undefined, 'review')
  })

  it('r on an answer item focuses the reply box, and reply sends', async () => {
    m.needsMe.mockResolvedValue([answer])
    m.reply.mockResolvedValue({})
    await load()
    renderPopup('t3')
    await userEvent.keyboard('r')
    const box = screen.getByLabelText('Reply to agent')
    expect(box).toHaveFocus()
    await userEvent.type(box, 'Postgres')
    await userEvent.click(screen.getByRole('button', { name: 'Send' }))
    expect(m.reply).toHaveBeenCalledWith('t3', 'run1', 'Postgres')
  })

  it('shows the open question and the log link in the popup', async () => {
    m.needsMe.mockResolvedValue([{ ...answer, message: 'Which DB?\nPostgres or SQLite?' }])
    await load()
    renderPopup('t3')
    expect(screen.getByTestId('open-question')).toHaveTextContent('Which DB?')
    expect(screen.getByTestId('open-question')).toHaveTextContent('The agent asked:')
  })

  it('says when the agent gave no question text and links to the log', async () => {
    m.needsMe.mockResolvedValue([{ ...answer, message: undefined }])
    await load()
    renderPopup('t3')
    expect(screen.getByTestId('open-question')).toHaveTextContent("didn't include its question")
    expect(screen.getByRole('link', { name: 'Open the log' })).toHaveAttribute('href', '/tasks/t3?tab=logs')
  })

  it('labels a system escalation with its reason', async () => {
    m.needsMe.mockResolvedValue([{ ...answer, escalation_reason: 'cost_budget', message: 'Budget hit' }])
    await load()
    renderPopup('t3')
    expect(screen.getByTestId('open-question')).toHaveTextContent('Why it stopped')
    expect(screen.getByTestId('open-question')).not.toHaveTextContent('The agent asked')
  })

  it('shows an action error inline', async () => {
    await load()
    m.approve.mockRejectedValue(new Error('nope'))
    renderPopup()
    await userEvent.click(screen.getByRole('button', { name: 'Approve' }))
    expect(await screen.findByRole('alert')).toHaveTextContent('nope')
  })

  it('Enter opens the full task page', async () => {
    await load()
    renderPopup()
    await userEvent.keyboard('{Enter}')
    expect(await screen.findByTestId('detail')).toBeInTheDocument()
  })

  it('design gate: shows the headline, an Open design link and opens the Design tab', async () => {
    const dg = { ...gate('t1', 'Design it'), design: { revision: 3, docs: 4, mockups: 3, proposed_tasks: 7 } }
    m.needsMe.mockResolvedValue([dg])
    await load()
    renderPopup()
    expect(screen.getByTestId('design-gate-headline')).toHaveTextContent('Design ready for review: rev 3, 4 docs, 3 mockups, 7 proposed tasks')
    expect(screen.getByTestId('design-gate-open')).toHaveAttribute('href', '/tasks/t1?tab=design')
    expect(screen.queryByRole('button', { name: 'Approve' })).toBeNull()
    await userEvent.keyboard('{Enter}')
    expect(await screen.findByTestId('detail')).toHaveTextContent('/tasks/t1?tab=design')
  })

  describe('resolved elsewhere', () => {
    const sleep = (ms: number) => act(() => new Promise<void>((r) => setTimeout(r, ms)))

    it('stays on the vanished item, keeps typed text, and a stray "a" approves nothing; Next moves on', async () => {
      await load()
      m.approve.mockResolvedValue({})
      renderPopup()
      await userEvent.keyboard('r')
      const ta = await screen.findByLabelText('Request changes note')
      await userEvent.type(ta, 'please change X')
      // Alpha is approved elsewhere while typing.
      m.needsMe.mockResolvedValue([gate('t2', 'Second')])
      await act(async () => { await useNeedsMeStore.getState().refresh() })
      const panel = await screen.findByTestId('review-resolved-elsewhere')
      expect(panel).toHaveTextContent('resolved elsewhere')
      expect(screen.getByLabelText('Your unsent text')).toHaveValue('please change X')
      expect(screen.getByLabelText('Your unsent text')).toHaveAttribute('readonly')
      expect(screen.getByRole('button', { name: 'Copy' })).toBeInTheDocument()
      await userEvent.keyboard('a')
      await userEvent.keyboard('r')
      expect(m.approve).not.toHaveBeenCalled()
      expect(m.reject).not.toHaveBeenCalled()
      await userEvent.click(screen.getByRole('button', { name: 'Next' }))
      await waitFor(() => expect(title()).toBe('Second'))
    })

    it('ignores "a" right after the selection changes, then approves with the expected label', async () => {
      await load()
      m.approve.mockResolvedValue({})
      renderPopup()
      await userEvent.keyboard('j')
      await waitFor(() => expect(title()).toBe('Second'))
      await userEvent.keyboard('a')
      expect(m.approve).not.toHaveBeenCalled()
      await sleep(SELECTION_GRACE_MS + 50)
      await userEvent.keyboard('a')
      expect(m.approve).toHaveBeenCalledWith('t2', undefined, 'review', undefined)
    })

    it('ignores "a" shortly after typing in a text field', async () => {
      await load()
      renderPopup()
      await userEvent.keyboard('r')
      await userEvent.type(await screen.findByLabelText('Request changes note'), 'x')
      ;(document.activeElement as HTMLElement).blur()
      await userEvent.keyboard('a')
      expect(m.approve).not.toHaveBeenCalled()
      expect(TYPING_GRACE_MS).toBeGreaterThan(0)
    })

    it('shows a server 409 message when approve is stale', async () => {
      await load()
      m.approve.mockRejectedValue(new Error('task is no longer on "review"; nothing was approved.'))
      renderPopup()
      await userEvent.click(screen.getByRole('button', { name: 'Approve' }))
      expect(await screen.findByRole('alert')).toHaveTextContent('nothing was approved')
      expect(m.approve).toHaveBeenCalledWith('t1', undefined, 'review', undefined)
    })

    it('approves only the commit whose brief was shown, and shows a 409 head_moved', async () => {
      popupBriefHead.value = 'abc1234'
      try {
        await load()
        m.approve.mockRejectedValue(new ApiError('The branch has new commits since you looked.', 409, { code: 'head_moved' }))
        renderPopup()
        await waitFor(() => expect(screen.getByRole('button', { name: 'Approve' })).toBeEnabled())
        await screen.findByTestId('review-brief')
        await userEvent.click(screen.getByRole('button', { name: 'Approve' }))
        expect(await screen.findByRole('alert')).toHaveTextContent('new commits')
        expect(m.approve).toHaveBeenCalledWith('t1', undefined, 'review', 'abc1234')
      } finally {
        popupBriefHead.value = undefined
      }
    })

    it('a reply typed on a vanished question is kept and never sent to another task', async () => {
      m.needsMe.mockResolvedValue([answer, gate('t2', 'Second')])
      await load()
      renderPopup('t3')
      await userEvent.keyboard('r')
      await userEvent.type(screen.getByLabelText('Reply to agent'), 'Postgres')
      m.needsMe.mockResolvedValue([gate('t2', 'Second')])
      await act(async () => { await useNeedsMeStore.getState().refresh() })
      expect(await screen.findByTestId('review-resolved-elsewhere')).toBeInTheDocument()
      expect(screen.getByLabelText('Your unsent text')).toHaveValue('Postgres')
      await userEvent.keyboard('r')
      await userEvent.keyboard('a')
      expect(m.reply).not.toHaveBeenCalled()
      expect(m.approve).not.toHaveBeenCalled()
    })
  })

  it('shows All clear after the last item and closes after ~1.5s', async () => {
    m.needsMe.mockResolvedValue([gate('t1', 'Only')])
    await load()
    m.approve.mockResolvedValue({})
    const onClose = vi.fn()
    renderPopup('t1', onClose)
    m.needsMe.mockResolvedValue([])
    vi.useFakeTimers({ shouldAdvanceTime: true })
    await userEvent.setup({ advanceTimers: vi.advanceTimersByTime }).click(screen.getByRole('button', { name: 'Approve' }))
    expect(await screen.findByTestId('review-all-clear')).toHaveTextContent('All clear')
    expect(onClose).not.toHaveBeenCalled()
    await act(async () => { vi.advanceTimersByTime(1600) })
    expect(onClose).toHaveBeenCalledTimes(1)
  })

  describe('autonomy entries', () => {
    const pending = {
      ...gate('p1', 'Pending task'), reason: 'auto_approving', decision_id: 'd1', verification: 'pass', risk_flags: [],
      due_at: new Date(Date.now() + 120_000).toISOString(),
    }
    const approval = {
      task_id: 'a1', task_title: 'Approved task', workflow_id: 'w', label: 'done', gate_label: 'review',
      approved_at: new Date(Date.now() - 600_000).toISOString(), note: 'Auto-approved: no flags', decision_id: 'd2', undoable: true,
    }

    it('shows the pending body and Hold moves it to Decide', async () => {
      m.needsMe.mockResolvedValue([pending])
      await load()
      m.hold.mockResolvedValue({})
      renderPopup('p1')
      expect(screen.getByTestId('autonomy-countdown')).toHaveTextContent(/approves in/)
      m.needsMe.mockResolvedValue([gate('p1', 'Pending task')])
      await userEvent.click(screen.getByRole('button', { name: 'Hold' }))
      expect(m.hold).toHaveBeenCalledWith('p1')
      expect(await screen.findByRole('button', { name: 'Approve' })).toBeInTheDocument()
      expect(title()).toBe('Pending task')
      expect(useToastStore.getState().toast?.message).toMatch(/Held "Pending task"/)
      expect(useToastStore.getState().toast?.action?.label).toBe('Undo')
    })

    it('h holds the selected pending entry', async () => {
      m.needsMe.mockResolvedValue([pending])
      await load()
      m.hold.mockResolvedValue({})
      renderPopup('p1')
      await userEvent.keyboard('h')
      expect(m.hold).toHaveBeenCalledWith('p1')
    })

    it('Review now holds too', async () => {
      m.needsMe.mockResolvedValue([pending])
      await load()
      m.hold.mockResolvedValue({})
      renderPopup('p1')
      await userEvent.click(screen.getByRole('button', { name: 'Review now' }))
      expect(m.hold).toHaveBeenCalledWith('p1')
    })

    it('approved body shows the note; Undo confirms then calls the API', async () => {
      m.needsMe.mockResolvedValue({ items: [], approved_by_policy: [approval] })
      await load()
      m.undo.mockResolvedValue({ message: 'Moved back', pr_left_open: false })
      renderPopup('a1:approved')
      expect(screen.getByText('Auto-approved: no flags')).toBeInTheDocument()
      await userEvent.click(screen.getByRole('button', { name: 'Undo' }))
      expect(m.undo).not.toHaveBeenCalled()
      await userEvent.click(screen.getByRole('button', { name: 'Undo approval' }))
      expect(m.undo).toHaveBeenCalledWith('a1')
    })

    it('Should have asked opens the dialog over the popup; Escape closes only the dialog', async () => {
      m.needsMe.mockResolvedValue({ items: [], approved_by_policy: [approval] })
      m.suggestions.mockResolvedValue({ task_id: 'a1', workflow_id: 'w', repo_id: 'r', label: 'review', policy_approved: true, decision_id: 'd', diff_available: true, changed_files: 2, changed_lines: 10, path_globs: [], task_type: null, min_changed_lines: null })
      await load()
      const onClose = vi.fn()
      renderPopup('a1:approved', onClose)
      await userEvent.click(screen.getByRole('button', { name: 'Should have asked' }))
      expect(await screen.findByTestId('should-have-asked-dialog')).toBeInTheDocument()
      await userEvent.keyboard('{Escape}')
      expect(screen.queryByTestId('should-have-asked-dialog')).toBeNull()
      expect(onClose).not.toHaveBeenCalled()
      expect(screen.getByTestId('review-popup')).toBeInTheDocument()
    })
  })

})

describe('ReviewPopup design thumbnails', () => {
  const designCapture = {
    capture: {
      id: 'c', status: 'ok', error: '', created_at: '', finished_at: null,
      images: [{ id: 'i1', route: 'design/r1/a.html', variant: 'after', width: 1280, height: 800, url: '/uploads/t1/p.png' }],
    },
  }
  const renderWith = async (wf: unknown) => {
    m.previews.mockResolvedValue(designCapture)
    URL.createObjectURL = vi.fn(() => 'blob:x')
    URL.revokeObjectURL = vi.fn()
    await load()
    renderPopup('t1', undefined, wf)
  }
  it('shows thumbnails for a design gate', async () => {
    await renderWith({ ...workflow, kind: 'design' })
    expect(await screen.findByTestId('design-thumb-strip')).toBeInTheDocument()
  })
  it('does not for a build workflow', async () => {
    await renderWith({ ...workflow, kind: 'build' })
    await screen.findByTestId('inbox-preview')
    expect(screen.queryByTestId('design-thumb-strip')).toBeNull()
  })
})
