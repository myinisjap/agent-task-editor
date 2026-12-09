import type { DesignRevisionListItem } from '../../api/client'

interface Props {
  revisions: DesignRevisionListItem[]
  selected: DesignRevisionListItem
  compareRev: number | null
  onSelectRev: (n: number) => void
  onSelectCompare: (n: number | null) => void
  fileCount: number
  changed: number
  added: number
  proposedCount: number
  onOpenRun?: (runId: string) => void
}

export default function DesignHeader(p: Props) {
  const older = p.revisions.filter((r) => r.number < p.selected.number)
  const sel = 'bg-surface-raised border border-border rounded px-2 py-1 text-xs text-fg'
  return (
    <div className="flex flex-wrap items-center gap-3 border border-border rounded bg-surface px-3 py-2 text-xs text-fg-muted">
      <label className="flex items-center gap-1">
        Revision
        <select
          className={sel}
          value={p.selected.number}
          onChange={(e) => p.onSelectRev(Number(e.target.value))}
        >
          {[...p.revisions].reverse().map((r) => (
            <option key={r.number} value={r.number}>
              Rev {r.number} of {p.revisions.length}
            </option>
          ))}
        </select>
      </label>
      <label className="flex items-center gap-1">
        Compare with
        <select
          className={sel}
          value={p.compareRev ?? ''}
          onChange={(e) => p.onSelectCompare(e.target.value === '' ? null : Number(e.target.value))}
        >
          <option value="">None</option>
          {[...older].reverse().map((r) => (
            <option key={r.number} value={r.number}>
              Rev {r.number}
            </option>
          ))}
        </select>
      </label>
      <span>{new Date(p.selected.created_at).toLocaleString()}</span>
      {p.selected.run_id &&
        (p.onOpenRun ? (
          <button type="button" className="text-accent-fg hover:underline" onClick={() => p.onOpenRun!(p.selected.run_id!)}>
            run {p.selected.run_id.slice(0, 4)}
          </button>
        ) : (
          <span>run {p.selected.run_id.slice(0, 4)}</span>
        ))}
      <span className="ml-auto">
        {p.fileCount} files
        {p.compareRev !== null && ` · ${p.changed} changed · ${p.added} new`}
        {` · ${p.proposedCount} proposed tasks`}
      </span>
    </div>
  )
}
