import { useEffect, useState } from 'react'
import ReactMarkdown from 'react-markdown'
import { api, type AgentConfig, type AgentRun, type DesignRevisionListItem } from '../../api/client'
import { Card } from '../ui'

/** Loads the task's design revisions (empty until loaded or on error). */
export function useDesignRevisions(taskId: string | undefined, refreshKey = 0): DesignRevisionListItem[] {
  const [revs, setRevs] = useState<DesignRevisionListItem[]>([])
  useEffect(() => {
    if (!taskId) return
    let cancelled = false
    api.design
      .revisions(taskId)
      .then((r) => !cancelled && setRevs(r))
      .catch(() => !cancelled && setRevs([]))
    return () => {
      cancelled = true
    }
  }, [taskId, refreshKey])
  return revs
}

const byNewest = (a: AgentRun, b: AgentRun) => (a.created_at < b.created_at ? 1 : a.created_at > b.created_at ? -1 : 0)

function revisionRunIds(revs: DesignRevisionListItem[]): Set<string> {
  return new Set(revs.map((r) => r.run_id).filter((x): x is string => !!x))
}

// DesignCriticCard shows the newest non-revision run's stored_info (the
// critic's notes) at the design gate.
export function DesignCriticCard({ runs, revisions, compact = false }: { runs: AgentRun[]; revisions: DesignRevisionListItem[]; compact?: boolean }) {
  const revRuns = revisionRunIds(revisions)
  const critic = [...runs].sort(byNewest).find((r) => !revRuns.has(r.id) && !!r.stored_info?.trim())
  return (
    <Card padding="sm" className="flex flex-col gap-1.5" data-testid="design-critic">
      <h3 className="text-xs font-semibold text-fg-muted">Design critic</h3>
      {critic ? (
        <div className={`text-sm text-fg break-words [&_p]:my-1 [&_ul]:list-disc [&_ul]:pl-5 [&_ol]:list-decimal [&_ol]:pl-5 [&_code]:font-mono [&_pre]:overflow-x-auto ${compact ? 'max-h-40 overflow-y-auto' : ''}`}>
          <ReactMarkdown>{critic.stored_info as string}</ReactMarkdown>
        </div>
      ) : (
        <p className="text-xs text-fg-subtle">No critic notes for this revision.</p>
      )}
    </Card>
  )
}

function truncate(s: string, n = 60): string {
  return s.length > n ? `${s.slice(0, n - 1)}…` : s
}

// DesignRevisionRunsCard lists design revisions and the other runs, newest
// first, with per-run cost and a total.
export function DesignRevisionRunsCard({
  runs, revisions, agentConfigs, totalCost, onOpenRun,
}: {
  runs: AgentRun[]
  revisions: DesignRevisionListItem[]
  agentConfigs: AgentConfig[]
  totalCost?: number | null
  onOpenRun: (runId: string) => void
}) {
  const revByRun = new Map<string, DesignRevisionListItem>()
  for (const r of revisions) if (r.run_id) revByRun.set(r.run_id, r)
  const rows = [...runs].sort(byNewest)
  const sum = rows.reduce((acc, r) => acc + (r.cost_usd ?? 0), 0)
  const total = totalCost ?? sum
  return (
    <Card padding="sm" className="flex flex-col gap-1.5" data-testid="design-revisions-card">
      <h3 className="text-xs font-semibold text-fg-muted">Revisions</h3>
      {rows.length === 0 && <p className="text-xs text-fg-subtle">No runs yet.</p>}
      <ul className="flex flex-col">
        {rows.map((run) => {
          const rev = revByRun.get(run.id)
          const cfg = agentConfigs.find((c) => c.id === run.agent_config_id)
          const label = rev
            ? `Rev ${rev.number}${rev.summary ? ` · ${truncate(rev.summary)}` : ''}`
            : `${cfg?.name ?? 'Critic'} · ${run.status}`
          return (
            <li key={run.id}>
              <button
                type="button"
                data-testid="design-run-row"
                onClick={() => onOpenRun(run.id)}
                className="w-full flex items-center justify-between gap-2 py-1 text-left text-xs text-fg hover:text-accent-fg"
              >
                <span className="min-w-0 truncate">{label}</span>
                <span className="shrink-0 text-fg-muted">${(run.cost_usd ?? 0).toFixed(2)}</span>
              </button>
            </li>
          )
        })}
      </ul>
      <div className="flex items-center justify-between border-t border-border pt-1.5 text-xs font-semibold text-fg" data-testid="design-total-cost">
        <span>Total</span>
        <span>${total.toFixed(2)}</span>
      </div>
    </Card>
  )
}
