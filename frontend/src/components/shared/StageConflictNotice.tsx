import type { StageConflict } from '../../api/client'
import { Button } from '../ui'

/**
 * Lists what still points at a stage removed by a workflow save (the server's
 * 409 stage_has_references) and offers to remove it anyway. Only references
 * can be confirmed; a stage that holds tasks is refused outright.
 */
export default function StageConflictNotice({ conflict, busy, onConfirm }: {
  conflict: StageConflict
  busy?: boolean
  onConfirm: () => void
}) {
  if (conflict.code !== 'stage_has_references') return null
  return (
    <div role="alert" aria-label="Removed stages still in use" className="rounded border border-warning/40 bg-warning-soft p-2 text-sm text-warning space-y-1">
      <p>These stages are removed, but are still used. If you remove them anyway, the references stay as they are and do nothing.</p>
      <ul className="list-disc pl-5 text-xs">
        {conflict.stages.map((s) => {
          const parts = [
            ...(s.agents.length > 0 ? [`agents: ${s.agents.join(', ')}`] : []),
            ...(s.ask_rules > 0 ? [`${s.ask_rules} ask rule${s.ask_rules === 1 ? '' : 's'}`] : []),
            ...(s.rule_proposals > 0 ? [`${s.rule_proposals} rule proposal${s.rule_proposals === 1 ? '' : 's'}`] : []),
            ...s.settings,
          ]
          return <li key={s.stage}><span className="font-mono">{s.stage}</span>: {parts.join('; ')}</li>
        })}
      </ul>
      <Button size="sm" variant="danger" disabled={busy} onClick={onConfirm}>Remove anyway</Button>
    </div>
  )
}
