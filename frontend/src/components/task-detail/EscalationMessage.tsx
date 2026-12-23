import { Link } from 'react-router-dom'
import { escalationInfo } from '../../lib/escalation'

// EscalationMessage shows the open question of a waiting_human run: the agent's
// own question (escalation_reason agent_question, or none recorded) or the
// system's reason text for any other escalation. The text is rendered as a
// plain text node (escaped, line breaks kept, long text scrolls).
export default function EscalationMessage({
  text,
  reason,
  logsHref,
  onOpenLogs,
  className = '',
}: {
  text: string | null | undefined
  reason?: string | null
  logsHref?: string
  onOpenLogs?: () => void
  className?: string
}) {
  const isAgent = !reason || reason === 'agent_question'
  const esc = escalationInfo(reason as Parameters<typeof escalationInfo>[0])
  const heading = isAgent ? 'The agent asked:' : `Why it stopped: ${esc.short}`
  const logLink = logsHref ? (
    <Link to={logsHref} className="underline hover:text-fg">Open the log</Link>
  ) : onOpenLogs ? (
    <button type="button" onClick={onOpenLogs} className="underline hover:text-fg">Open the log</button>
  ) : null
  const trimmed = text?.trim() ?? ''
  return (
    <div data-testid="open-question" className={`min-w-0 ${className}`}>
      <p className="text-xs font-medium text-fg-muted mb-1">{heading}</p>
      {trimmed ? (
        <div className="max-h-60 overflow-y-auto rounded bg-surface-sunken p-2 text-sm text-fg whitespace-pre-wrap break-words">
          {text}
        </div>
      ) : (
        <p className="text-xs text-fg-muted">
          {isAgent ? "The agent didn't include its question." : esc.explanation}
          {logLink && <> {logLink}</>}
        </p>
      )}
    </div>
  )
}
