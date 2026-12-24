import type { KeyboardEvent, ReactNode, RefObject } from 'react'
import { Link } from 'react-router-dom'
import type { Workflow } from '../../api/client'
import { entryTaskId, itemActions, type InboxEntry } from '../../lib/inbox'
import { designGateText, needsMeOpenPath, needsMeReasonLabel } from '../../lib/needsMe'
import { escalationInfo } from '../../lib/escalation'
import { labelDisplayNameByName } from '../../lib/labelDisplay'
import { formatRelativeAge } from '../../lib/format'
import { sideEffectText } from '../shared/SideEffectBadge'
import { providerLabel } from '../shared/ProviderPausedBanner'
import { signInHref } from '../../lib/providerLogin'
import ReviewBriefCard from '../task-detail/ReviewBriefCard'
import EscalationMessage from '../task-detail/EscalationMessage'
import { rejectDisabled, rejectPlaceholder } from '../task-detail/TaskActions'
import DecisionContext from './DecisionContext'
import AutonomyReasons from './AutonomyReasons'
import AutonomyCountdown from '../home/AutonomyCountdown'
import { gateTarget } from '../home/AutoApprovingRow'
import { PR_STAYS_OPEN_TEXT, undoConfirmText } from '../../lib/homeInbox'
import { UNDO_DISABLED_TITLE } from '../home/PolicyApprovalRow'
import { Badge, Button, Card, Field, buttonClasses, controlClasses } from '../ui'
import { useReposStore } from '../../stores/repos'

/** Repo display name from the repos store, falling back to the raw id. */
function RepoName({ id }: { id: string }) {
  const name = useReposStore((s) => s.repos.find((r) => r.id === id)?.name)
  return <>{name || id}</>
}

const PRIMARY = buttonClasses({ variant: 'primary', size: 'sm' })
const SECONDARY = buttonClasses({ variant: 'secondary', size: 'sm' })
const KBD = 'ml-1.5 px-1 rounded border border-current/40 text-[10px] font-mono opacity-80'
const FIELD = `${controlClasses} text-xs`

export type InboxPreviewProps = {
  /** Changes when the brief must reload (the branch moved under a rejected approve). */
  briefNonce?: number
  /** Head commit of the loaded brief. */
  onBriefHead?: (head: string | undefined) => void
  entry: InboxEntry | undefined
  workflow: Workflow | undefined
  busy: boolean
  error?: string
  noteOpen: boolean
  note: string
  setNote: (v: string) => void
  setNoteOpen: (v: boolean) => void
  noteRef: RefObject<HTMLTextAreaElement | null>
  reply: string
  setReply: (v: string) => void
  replyRef: RefObject<HTMLTextAreaElement | null>
  onApprove: () => void
  onReject: () => void
  onReply: () => void
  onRetry: () => void
  onDismissEffects: () => void
  onRetryEffects: () => void
  onApplySource: () => void
  onDiscardSource: () => void
  onResume: () => void
  onHold: () => void
  /** Hold, then continue as a normal review of the same task. */
  onReviewNow: () => void
  onUndo: () => void
  onShouldHaveAsked?: () => void
  undoConfirmOpen: boolean
  setUndoConfirmOpen: (v: boolean) => void
}

export default function InboxPreview(p: InboxPreviewProps) {
  const { entry, busy } = p
  if (!entry) {
    return (
      <Card data-testid="inbox-preview" padding="none" className="p-6 text-sm text-fg-subtle">
        Select an item
      </Card>
    )
  }
  const taskId = entryTaskId(entry)
  const hasDesign = entry.kind === 'needs_me' && !!entry.item.design
  const openTo = taskId ? needsMeOpenPath(taskId, hasDesign) : '/settings/health'

  let title = ''
  let chips: ReactNode = null
  let age = ''
  let body: ReactNode = null

  // Esc in a field closes it; the global hook ignores typing targets.
  const escClose = (close: () => void) => (e: KeyboardEvent<HTMLTextAreaElement>) => {
    if (e.key !== 'Escape') return
    e.preventDefault()
    close()
    e.currentTarget.blur()
  }

  switch (entry.kind) {
    case 'needs_me': {
      const item = entry.item
      const a = itemActions(item, p.workflow)
      const esc = escalationInfo(item.escalation_reason)
      title = item.task_title
      age = item.since
      chips = (
        <>
          <Badge tone="accent" size="xs">
            {needsMeReasonLabel(item.reason, item.escalation_reason)}
          </Badge>
          {item.label && (
            <Badge tone="neutral" size="xs">
              {item.reason === 'auto_approving' ? gateTarget(item, p.workflow) : labelDisplayNameByName(item.label, p.workflow?.labels)}
            </Badge>
          )}
        </>
      )
      const approveBtn = a.approve && (
        <Button aria-label="Approve" title="Approve (A)" size="sm" variant="primary" disabled={busy} onClick={p.onApprove}>
          Approve<kbd className={KBD}>a</kbd>
        </Button>
      )
      const designBlock = item.design && (
        <>
          <p data-testid="design-gate-headline" className="text-sm text-fg">{designGateText(item.design)}</p>
          <Link to={openTo} data-testid="design-gate-open" className="text-xs text-accent-fg hover:underline">Open design</Link>
        </>
      )
      if (item.reason === 'human_gate') {
        body = (
          <>
            {item.design ? designBlock : <DecisionContext item={item} />}
            {item.design ? <p className="text-xs text-fg-subtle">Approve from the Design tab.</p> : <ReviewBriefCard taskId={item.task_id} refreshKey={`${item.since}:${p.briefNonce ?? 0}`} filesOpen onLoaded={(b) => p.onBriefHead?.(b?.head_sha || undefined)} />}
            <div className="flex flex-wrap gap-2">
              {approveBtn}
              {a.requestChanges && (
                <Button
                  aria-label="Request changes" title="Request changes (R)"
                  size="sm"
                  variant="danger"
                  disabled={busy}
                  onClick={() => p.setNoteOpen(!p.noteOpen)}
                >
                  Request changes<kbd className={KBD}>r</kbd>
                </Button>
              )}
            </div>
            {a.requestChanges && p.noteOpen && (
              <div className="flex gap-2" data-testid="request-changes-form">
                <Field label="Request changes note" labelHidden className="flex-1">
                  <textarea
                    ref={p.noteRef}
                    value={p.note}
                    onChange={(e) => p.setNote(e.target.value)}
                    onKeyDown={escClose(() => p.setNoteOpen(false))}
                    placeholder={rejectPlaceholder(0)}
                    rows={3}
                    className={FIELD}
                  />
                </Field>
                <Button size="sm" variant="danger" disabled={rejectDisabled(p.note, 0, busy)} onClick={p.onReject} className="self-start">
                  Send
                </Button>
              </div>
            )}
          </>
        )
      } else if (item.reason === 'auto_approving') {
        body = (
          <>
            <p className="text-sm text-fg">
              <AutonomyCountdown dueAt={item.due_at} className="text-base font-semibold text-accent-fg" />
              <span className="text-fg-muted"> unless you hold it.</span>
            </p>
            <AutonomyReasons item={item} labels={p.workflow?.labels} />
            {item.design ? designBlock : <DecisionContext item={item} />}
            {!item.design && <ReviewBriefCard taskId={item.task_id} refreshKey={`${item.since}:${p.briefNonce ?? 0}`} filesOpen onLoaded={(b) => p.onBriefHead?.(b?.head_sha || undefined)} />}
            <div className="flex flex-wrap gap-2">
              <Button aria-label="Hold" title="Hold (H)" size="sm" variant="primary" disabled={busy} onClick={p.onHold}>
                Hold<kbd className={KBD}>h</kbd>
              </Button>
              <Button size="sm" variant="secondary" disabled={busy} onClick={p.onReviewNow}>Review now</Button>
            </div>
          </>
        )
      } else if (item.reason === 'change_set_partial') {
        const cs = item.change_set
        const prList = (label: string, prs: NonNullable<typeof cs>['merged']) =>
          prs.length > 0 && (
            <div>
              <p className="text-xs font-semibold text-fg-muted">{label}</p>
              <ul className="text-sm text-fg list-disc pl-5">
                {prs.map((pr) => (
                  <li key={pr.task_id} className="break-words">
                    <Link to={`/tasks/${pr.task_id}`} className="text-accent-fg hover:underline">{pr.title}</Link>
                    <span className="text-fg-muted"> · <RepoName id={pr.repo_id} /></span>
                    {pr.state === 'pr_closed' && <span className="text-danger"> · PR closed</span>}
                    {pr.state === 'land_failed' && <span className="text-danger"> · PR could not be opened</span>}
                    {pr.pr_url && (
                      <>
                        {' '}
                        <a href={pr.pr_url} target="_blank" rel="noreferrer" className="text-xs text-accent-fg hover:underline">PR</a>
                      </>
                    )}
                  </li>
                ))}
              </ul>
            </div>
          )
        body = (
          <>
            <p className="text-sm text-fg">
              Part of this change set merged while another PR did not. ATE never reverts merged work. Rerun the failed child (move it back to work) or archive it.
            </p>
            {cs && prList('Merged', cs.merged)}
            {cs && prList('Not merged', cs.failed)}
            <div className="flex flex-wrap gap-2">
              <Link to={openTo} className={PRIMARY}>Open</Link>
            </div>
          </>
        )
      } else if (item.reason === 'waiting_human' && a.reply) {
        body = (
          <>
            <EscalationMessage text={item.message} reason={item.escalation_reason} logsHref={taskId ? `/tasks/${taskId}?tab=logs` : undefined} />
            {item.run_id ? (
              <div className="flex gap-2">
                <Field label="Reply to agent" labelHidden className="flex-1">
                  <textarea
                    ref={p.replyRef}
                    value={p.reply}
                    onChange={(e) => p.setReply(e.target.value)}
                    onKeyDown={escClose(() => undefined)}
                    placeholder="Reply to the agent…"
                    rows={4}
                    className={FIELD}
                  />
                </Field>
                <Button size="sm" variant="primary" disabled={busy || !p.reply.trim()} onClick={p.onReply} className="self-start">Send</Button>
              </div>
            ) : (
              <Link to={openTo} className={PRIMARY}>Reply on the task page</Link>
            )}
            <div className="flex gap-2">{approveBtn}</div>
          </>
        )
      } else {
        const isConflict = item.reason === 'pr_conflict'
        body = (
          <>
            <p className="text-sm text-fg">
              {isConflict ? 'The pull request has a merge conflict and cannot continue until it is resolved.' : `${esc.explanation} ${esc.nextStep}`}
            </p>
            {item.reason === 'waiting_human' ? (
              <EscalationMessage text={item.message} reason={item.escalation_reason} logsHref={taskId ? `/tasks/${taskId}?tab=logs` : undefined} />
            ) : (
              item.message && <p className="text-xs text-fg-muted whitespace-pre-wrap break-words">{item.message}</p>
            )}
            <div className="flex flex-wrap gap-2">
              {a.fix && <Link to={a.fix.to} className={PRIMARY}>{a.fix.text}</Link>}
              {a.retry && (
                <Button size="sm" variant={a.fix ? 'secondary' : 'primary'} disabled={busy} onClick={p.onRetry}>Retry</Button>
              )}
              {approveBtn}
              {isConflict && <Link to={openTo} className={PRIMARY}>Open</Link>}
            </div>
          </>
        )
      }
      break
    }
    case 'policy_approval': {
      const ap = entry.approval
      const gate = labelDisplayNameByName(ap.gate_label, p.workflow?.labels)
      const current = labelDisplayNameByName(ap.label, p.workflow?.labels)
      title = ap.task_title
      age = ap.approved_at
      chips = (
        <>
          <Badge tone="success" size="xs">Approved by policy</Badge>
          <Badge tone="neutral" size="xs">{gate} → {current}</Badge>
        </>
      )
      body = (
        <>
          {ap.note && <p data-testid="approval-note" className="rounded bg-surface-sunken px-3 py-2 text-xs text-fg-muted break-words">{ap.note}</p>}
          {ap.pr_url && (
            <a href={ap.pr_url} target="_blank" rel="noreferrer" className="text-xs text-accent-fg hover:underline">Pull request</a>
          )}
          {ap.changed && (
            <p className="text-xs font-mono text-fg-muted">+{ap.changed.additions} −{ap.changed.deletions} · {ap.changed.files} {ap.changed.files === 1 ? 'file' : 'files'}</p>
          )}
          {/* The review brief card renders only while the task sits on a gate, so link to the diff instead. */}
          <Link to={`/tasks/${ap.task_id}`} className="text-xs text-accent-fg hover:underline">View diff</Link>
          <div className="flex flex-wrap gap-2">
            <Button
              size="sm"
              variant="secondary"
              aria-label="Undo"
              disabled={busy || !ap.undoable}
              title={ap.undoable ? undefined : UNDO_DISABLED_TITLE}
              onClick={() => p.setUndoConfirmOpen(!p.undoConfirmOpen)}
            >
              Undo
            </Button>
            {p.onShouldHaveAsked && (
              <Button size="sm" variant="secondary" onClick={p.onShouldHaveAsked}>Should have asked</Button>
            )}
          </div>
          {!ap.undoable && <p className="text-xs text-fg-subtle">{UNDO_DISABLED_TITLE}</p>}
          {p.undoConfirmOpen && ap.undoable && (
            <div data-testid="undo-confirm" className="flex flex-col gap-2 rounded-md border border-border bg-surface-sunken p-2 text-xs text-fg">
              <p>{undoConfirmText(ap, { gate, current })}</p>
              {ap.pr_url && <p>{PR_STAYS_OPEN_TEXT}</p>}
              <div className="flex flex-wrap gap-2">
                <Button size="sm" variant="danger" disabled={busy} onClick={p.onUndo}>Undo approval</Button>
                <Button size="sm" variant="secondary" onClick={() => p.setUndoConfirmOpen(false)}>Cancel</Button>
              </div>
            </div>
          )}
        </>
      )
      break
    }
    case 'source_edit': {
      title = entry.edit.task.title
      age = entry.edit.since
      body = (
        <>
          <p className="text-sm text-warning">
            The source issue changed, but this task was approved or edited here. Review the new text before it reaches the agent.
          </p>
          <div className="flex flex-wrap gap-2">
            <Link to={openTo} className={SECONDARY}>Review</Link>
            <Button size="sm" variant="secondary" disabled={busy} onClick={p.onDiscardSource}>Discard</Button>
            <Button size="sm" variant="primary" disabled={busy} onClick={p.onApplySource}>Apply</Button>
          </div>
        </>
      )
      break
    }
    case 'side_effect': {
      title = entry.failed.task.title
      age = entry.failed.since
      body = (
        <>
          {entry.failed.effects.map((ef) => (
            <p key={ef.kind} className="text-sm text-danger break-words">
              {sideEffectText(ef)}
              {ef.last_error ? `: ${ef.last_error}` : ''}
            </p>
          ))}
          <div className="flex flex-wrap gap-2">
            <Button size="sm" variant="secondary" disabled={busy} onClick={p.onDismissEffects}>Dismiss</Button>
            <Button size="sm" variant="primary" disabled={busy} onClick={p.onRetryEffects}>Retry</Button>
          </div>
        </>
      )
      break
    }
    case 'provider': {
      const pv = entry.provider
      title = `${providerLabel(pv.provider)} (${pv.shared_login ? 'server login' : pv.account_label}) dispatch is paused`
      age = pv.paused_at
      body = (
        <>
          <p className="text-sm text-fg">
            {pv.reason || 'The provider failed to authenticate.'} Queued tasks wait until it resumes.
          </p>
          {pv.hint && <p className="text-xs text-fg-subtle">{pv.hint}</p>}
          <div className="flex gap-2">
            <Button size="sm" variant="primary" disabled={busy} onClick={p.onResume}>Resume</Button>
            <Link
              to={pv.shared_login ? signInHref(pv.provider) : '/settings/providers'}
              className={buttonClasses({ variant: 'secondary', size: 'sm' })}
            >
              {pv.shared_login ? 'Sign in' : 'Open provider configs'}
            </Link>
          </div>
        </>
      )
      break
    }
  }

  return (
    <Card data-testid="inbox-preview" padding="md" className="flex flex-col gap-3">
      <div className="flex flex-col gap-1.5 min-w-0">
        <h2 className="text-base font-semibold text-fg break-words">{title}</h2>
        <div className="flex flex-wrap items-center gap-2">
          {chips}
          <span className="text-xs text-fg-subtle">{formatRelativeAge(age)}</span>
          <Link to={openTo} data-testid="inbox-preview-open" className="ml-auto text-xs text-accent-fg hover:underline">
            Open full page<kbd className="ml-1.5 px-1 rounded border border-border text-[10px] font-mono">↵</kbd>
          </Link>
        </div>
      </div>
      {body}
      {p.error && <p role="alert" className="text-xs text-danger">{p.error}</p>}
    </Card>
  )
}
