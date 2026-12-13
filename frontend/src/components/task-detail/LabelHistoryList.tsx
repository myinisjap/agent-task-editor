import { ChevronDown, ChevronRight } from 'lucide-react'
import Icon from '../ui/Icon'
import { labelDisplayNameByName } from '../../lib/labelDisplay'
import { useState } from 'react'
import type { TaskLabelHistoryEntry, WorkflowLabel, RunVerification } from '../../api/client'
import { STATUS_STYLE, formatDuration } from './VerificationPanel'

// formatTimestamp renders a compact, locale-aware date/time for a history entry.
function formatTimestamp(iso: string): string {
  const d = new Date(iso)
  if (Number.isNaN(d.getTime())) return iso
  return d.toLocaleString()
}

// triggerBadgeClass returns the badge color for a transition's trigger type,
// matching the semantic colors used elsewhere for run status (agent = pink
// for waiting-on-agent-like activity, human = emerald for a completed human
// action, subtasks_complete = slate as a neutral system trigger).
const isPolicy = (e: TaskLabelHistoryEntry) => e.actor_id === 'policy'
const isAutoMerge = (e: TaskLabelHistoryEntry) => e.actor_id === 'auto-merge'
const isSync = (e: TaskLabelHistoryEntry) => e.actor_id === 'pr-feedback-sync' || e.actor_id === 'pr-review-sync' || isAutoMerge(e)

function triggerBadgeClass(trigger: string): string {
  switch (trigger) {
    case 'agent':
      return 'bg-purple-900/60 text-purple-200'
    case 'human':
      return 'bg-emerald-900/60 text-emerald-200'
    case 'subtasks_complete':
      return 'bg-border text-fg-muted'
    default:
      return 'bg-border text-fg-muted'
  }
}

function NotePanel({ note, title = 'note' }: { note: string; title?: string }) {
  const [open, setOpen] = useState(false)
  return (
    <div className="ml-2 border-l border-border pl-2">
      <button
        onClick={() => setOpen((o) => !o)}
        className="flex items-center gap-1 text-xs text-fg-subtle hover:text-fg-muted w-full text-left py-0.5"
      >
        <Icon icon={open ? ChevronDown : ChevronRight} size="sm" />
        <span>{title}</span>
      </button>
      {open && (
        <pre className="text-xs text-fg-muted bg-surface-sunken rounded p-2 mt-1 whitespace-pre-wrap max-h-48 overflow-y-auto font-sans">
          {note}
        </pre>
      )}
    </div>
  )
}

// Human-triggered entries show the named API token's actor, or "you" when no
// named tokens (API_TOKENS) are configured and the actor is empty.
export default function LabelHistoryList({
  history,
  verifications,
  labels,
  onRemember,
  onShouldHaveAsked,
}: {
  history: TaskLabelHistoryEntry[]
  verifications?: RunVerification[]
  labels?: WorkflowLabel[]
  onRemember?: (text: string) => void
  onShouldHaveAsked?: () => void
}) {
  const verifs = verifications ?? []
  if (history.length === 0 && verifs.length === 0) return null
  type Item = { kind: 'label'; entry: TaskLabelHistoryEntry; t: number } | { kind: 'verify'; v: RunVerification; t: number }
  const ts = (s: string) => { const n = Date.parse(s); return Number.isNaN(n) ? 0 : n }
  const items: Item[] = [
    ...history.map((entry): Item => ({ kind: 'label', entry, t: ts(entry.created_at) })),
    ...[...verifs].reverse().map((v): Item => ({ kind: 'verify', v, t: ts(v.created_at) })),
  ].sort((a, b) => a.t - b.t || (a.kind === b.kind ? 0 : a.kind === 'verify' ? -1 : 1))

  return (
    <div>
      <p className="text-xs text-fg-subtle mb-2">Label history</p>
      <div className="flex flex-col gap-1">
        {items.map((item) => item.kind === 'verify' ? (
          <VerificationRow key={`verify-${item.v.run_id}`} v={item.v} />
        ) : (
          <div key={item.entry.id} className="text-xs px-2 py-1.5 rounded text-fg-muted">
            <div className="flex items-center justify-between gap-2">
              <span className="truncate">
                {item.entry.from_label ? (
                  <>
                    <span>{labelDisplayNameByName(item.entry.from_label, labels)}</span>
                    <span className="mx-1 text-fg-subtle">→</span>
                  </>
                ) : null}
                <span className="text-fg">{labelDisplayNameByName(item.entry.to_label, labels)}</span>
              </span>
              <span className={`shrink-0 px-1.5 py-0.5 rounded text-[11px] ${isPolicy(item.entry) ? 'bg-teal-900/60 text-teal-200' : isSync(item.entry) ? 'bg-border text-fg-muted' : triggerBadgeClass(item.entry.trigger)}`}>
                {isPolicy(item.entry) ? 'Approved by policy' : isSync(item.entry) ? (isAutoMerge(item.entry) ? 'Auto-merge' : 'PR feedback') : item.entry.trigger}
              </span>
            </div>
            <div className="text-fg-subtle text-[11px] mt-0.5 flex items-center gap-1">
              <span>{formatTimestamp(item.entry.created_at)}</span>
              {item.entry.trigger === 'human' && (
                <span>· {isPolicy(item.entry) ? 'by policy' : isSync(item.entry) ? (isAutoMerge(item.entry) ? 'by auto-merge' : 'by PR feedback sync') : `by ${item.entry.actor_id ? item.entry.actor_id : 'you'}`}</span>
              )}
              {item.entry.trigger !== 'human' && item.entry.actor_id && (
                <span className="font-mono">· {item.entry.actor_id.slice(0, 8)}</span>
              )}
            </div>
            {item.entry.note && (isPolicy(item.entry)
              ? <p data-testid="policy-note" className="ml-2 mt-0.5 text-[11px] text-fg-muted border-l border-border pl-2">{item.entry.note}</p>
              : <NotePanel note={item.entry.note} />)}
            {onShouldHaveAsked && isPolicy(item.entry) && (
              <button
                type="button"
                onClick={onShouldHaveAsked}
                className="ml-2 mt-0.5 text-[11px] text-accent-fg hover:underline"
              >
                Should have asked
              </button>
            )}
            {onRemember && item.entry.trigger === 'human' && item.entry.actor_id !== 'policy' && !isSync(item.entry) && item.entry.note && (
              <button
                onClick={() => onRemember(item.entry.note ?? '')}
                aria-label="Remember for this repo"
                className="ml-2 mt-0.5 text-[11px] text-blue-400 hover:text-blue-300 hover:underline"
              >
                Remember for this repo
              </button>
            )}
          </div>
        ))}
      </div>
    </div>
  )
}

function VerificationRow({ v }: { v: RunVerification }) {
  const style = STATUS_STYLE[v.status] ?? { label: `Verification ${v.status}`, cls: 'bg-border text-fg-muted border-border' }
  return (
    <div data-testid="history-verification" className="text-xs px-2 py-1.5 rounded text-fg-muted">
      <div className="flex items-center justify-between gap-2">
        <span className={`px-1.5 py-0.5 rounded border text-[11px] ${style.cls}`}>{style.label}</span>
        <span className="shrink-0 text-[11px] text-fg-subtle">
          {v.exit_code != null ? `exit ${v.exit_code} · ` : ''}
          {v.reused_from_run_id ? (
            <>reused from earlier run <span className="font-mono">{v.reused_from_run_id.slice(0, 8)}</span></>
          ) : formatDuration(v.duration_ms)}
        </span>
      </div>
      <div className="text-fg-subtle text-[11px] mt-0.5 flex items-center gap-1">
        <span>{formatTimestamp(v.created_at)}</span>
        {v.head_sha && <span className="font-mono">· {v.head_sha.slice(0, 7)}</span>}
      </div>
      <NotePanel title="output" note={v.output || '(no output)'} />
    </div>
  )
}
