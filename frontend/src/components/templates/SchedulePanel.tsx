import { TriangleAlert } from 'lucide-react'
import Icon from '../ui/Icon'
import { useEffect, useState } from 'react'
import { api, type TaskSchedule, type Repo, type Workflow } from '../../api/client'
import ConfirmDialog from '../shared/ConfirmDialog'
import { inputCls } from '../../pages/TemplatesPage'

// Cron presets shown in the schedule editor. "custom" reveals a raw cron
// text input; the others resolve to a fixed expression.
const CRON_PRESETS: { key: string; label: string; expr: string | null }[] = [
  { key: 'hourly', label: 'Hourly', expr: '0 * * * *' },
  { key: 'daily', label: 'Daily at 06:00', expr: '0 6 * * *' },
  { key: 'weekly-monday', label: 'Weekly on Monday at 06:00', expr: '0 6 * * 1' },
  { key: 'custom', label: 'Custom (raw cron)', expr: null },
]

function presetForExpr(expr: string): string {
  const found = CRON_PRESETS.find((p) => p.expr === expr)
  return found ? found.key : 'custom'
}

export default function SchedulePanel({
  templateId,
  templateWorkflowId,
  repos,
  workflows,
  schedules,
  onChange,
}: {
  templateId: string
  // The template's own workflow; wins over the repo's when set.
  templateWorkflowId?: string
  repos: Repo[]
  workflows: Workflow[]
  schedules: TaskSchedule[]
  onChange: () => void
}) {
  const [repoId, setRepoId] = useState(repos[0]?.id ?? '')
  const [preset, setPreset] = useState('daily')
  const [cronExpr, setCronExpr] = useState('0 6 * * *')
  // Seeded empty; the repo-select effect fills in the workflow's gate label.
  const [targetLabel, setTargetLabel] = useState('')
  const [enabled, setEnabled] = useState(true)
  const [saving, setSaving] = useState(false)
  const [error, setError] = useState('')
  const [toDelete, setToDelete] = useState<TaskSchedule | null>(null)

  // target_label must be one of the selected repo's workflow's labels (the
  // API rejects anything else with a 400) — drive the picker off that
  // repo's actual labels rather than free text.
  const selectedRepo = repos.find((r) => r.id === repoId)
  const effectiveWorkflowId = templateWorkflowId || selectedRepo?.workflow_id
  const workflowLabels = effectiveWorkflowId
    ? (workflows.find((w) => w.id === effectiveWorkflowId)?.labels ?? [])
    : []

  // The workflow's human-gate label — the default a schedule targets, mirroring
  // the backend: lowest sort_order agent_ignore label, else the first label.
  // "not_ready" for the default workflow, the equivalent gate for a custom one.
  const gateLabel = (() => {
    const sorted = workflowLabels.slice().sort((a, b) => a.sort_order - b.sort_order)
    return sorted.find((l) => l.agent_ignore !== 0)?.name ?? sorted[0]?.name ?? ''
  })()

  useEffect(() => {
    if (workflowLabels.length === 0) return
    if (!workflowLabels.some((l) => l.name === targetLabel)) {
      setTargetLabel(gateLabel)
    }
    // Also keyed on gateLabel so a late-loading workflows fetch still populates
    // the default once labels arrive (repoId alone wouldn't re-fire).
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [repoId, gateLabel])

  function handlePresetChange(key: string) {
    setPreset(key)
    const found = CRON_PRESETS.find((p) => p.key === key)
    if (found?.expr) setCronExpr(found.expr)
  }

  async function handleAdd(e: React.FormEvent) {
    e.preventDefault()
    if (!repoId) {
      setError('Select a repo')
      return
    }
    setSaving(true)
    setError('')
    try {
      await api.schedules.create({
        template_id: templateId,
        repo_id: repoId,
        cron_expr: cronExpr.trim(),
        // Empty lets the backend resolve the workflow's human-gate label.
        target_label: targetLabel.trim(),
        enabled,
      })
      onChange()
    } catch (e) {
      setError(String(e))
    } finally {
      setSaving(false)
    }
  }

  async function handleToggle(sched: TaskSchedule) {
    await api.schedules.update(sched.id, {
      cron_expr: sched.cron_expr,
      target_label: sched.target_label,
      enabled: !sched.enabled,
    })
    onChange()
  }

  async function performDelete(sched: TaskSchedule) {
    await api.schedules.delete(sched.id)
    setToDelete(null)
    onChange()
  }

  function repoName(id: string) {
    return repos.find((r) => r.id === id)?.name ?? id
  }

  return (
    <div className="border-t border-border bg-surface/50 px-5 py-4 flex flex-col gap-4">
      <h3 className="text-xs font-semibold text-fg-muted uppercase tracking-wide">Schedules</h3>

      {schedules.length === 0 ? (
        <p className="text-xs text-fg-subtle">No schedules for this template yet.</p>
      ) : (
        <div className="flex flex-col gap-2">
          {schedules.map((s) => (
            <div key={s.id} className="flex items-center gap-3 text-xs bg-surface-raised border border-border rounded-lg px-3 py-2">
              <div className="flex-1 min-w-0">
                <div className="text-fg font-mono">{s.cron_expr}</div>
                <div className="text-fg-subtle mt-0.5">
                  {repoName(s.repo_id)} → <span className="text-fg-muted">{s.target_label}</span>
                  {s.last_run_at && <span className="ml-2 text-fg-subtle">last run {new Date(s.last_run_at).toLocaleString()}</span>}
                </div>
              </div>
              <label className="flex items-center gap-1.5 text-fg-muted cursor-pointer shrink-0">
                <input type="checkbox" checked={s.enabled} onChange={() => handleToggle(s)} className="accent-indigo-500" />
                Enabled
              </label>
              <button onClick={() => setToDelete(s)} className="text-fg-subtle hover:text-danger transition-colors shrink-0">
                Delete
              </button>
            </div>
          ))}
        </div>
      )}

      <form onSubmit={handleAdd} className="flex flex-col gap-3 border-t border-border pt-4">
        <div className="grid grid-cols-1 sm:grid-cols-2 gap-3">
          <div className="flex flex-col gap-1.5">
            <label className="text-xs font-medium text-fg-muted">Repo</label>
            <select value={repoId} onChange={(e) => setRepoId(e.target.value)} className={inputCls}>
              <option value="">Select a repo…</option>
              {repos.map((r) => (
                <option key={r.id} value={r.id}>{r.name}</option>
              ))}
            </select>
          </div>
          <div className="flex flex-col gap-1.5">
            <label className="text-xs font-medium text-fg-muted">Repeat</label>
            <select value={preset} onChange={(e) => handlePresetChange(e.target.value)} className={inputCls}>
              {CRON_PRESETS.map((p) => (
                <option key={p.key} value={p.key}>{p.label}</option>
              ))}
            </select>
          </div>
          <div className="flex flex-col gap-1.5 sm:col-span-2">
            <label className="text-xs font-medium text-fg-muted">
              Cron expression <span className="text-fg-subtle">(minute hour day-of-month month day-of-week)</span>
            </label>
            <input
              value={cronExpr}
              onChange={(e) => {
                setCronExpr(e.target.value)
                setPreset(presetForExpr(e.target.value))
              }}
              disabled={preset !== 'custom' && CRON_PRESETS.find((p) => p.key === preset)?.expr === cronExpr}
              placeholder="0 6 * * 1"
              className={inputCls + ' font-mono'}
            />
          </div>
          <div className="flex flex-col gap-1.5">
            <label className="text-xs font-medium text-fg-muted">
              Target label <span className="text-fg-subtle">(default {gateLabel || 'human-gate label'})</span>
            </label>
            {workflowLabels.length > 0 ? (
              <select value={targetLabel} onChange={(e) => setTargetLabel(e.target.value)} className={inputCls}>
                {workflowLabels
                  .slice()
                  .sort((a, b) => a.sort_order - b.sort_order)
                  .map((l) => (
                    <option key={l.id} value={l.name}>{l.name}</option>
                  ))}
              </select>
            ) : (
              <input
                value={targetLabel}
                disabled
                placeholder="pick a workflow on the template or repo first"
                className={inputCls + ' opacity-50 cursor-not-allowed'}
              />
            )}
          </div>
          <label className="flex items-center gap-2 text-xs font-medium text-fg-muted cursor-pointer self-end">
            <input type="checkbox" checked={enabled} onChange={(e) => setEnabled(e.target.checked)} className="accent-indigo-500" />
            Enabled
          </label>
        </div>

        {targetLabel.trim() !== '' && gateLabel !== '' && targetLabel.trim() !== gateLabel && (
          <p className="text-[11px] text-warning/90 bg-amber-500/5 border border-amber-500/20 rounded-lg px-3 py-2">
            <Icon icon={TriangleAlert} size="sm" className="inline -mt-0.5 mr-1" />Starting on label <span className="font-mono">{targetLabel.trim()}</span> instead of{' '}
            <span className="font-mono">{gateLabel}</span> skips human review — the created task goes straight to an
            agent. This enables fully unattended maintenance loops; pair it with a cost budget on the target agent
            config as a safety net.
          </p>
        )}

        {error && <p className="text-xs text-danger">{error}</p>}

        <div className="flex justify-end">
          <button
            type="submit"
            disabled={saving || !repoId || !cronExpr.trim() || workflowLabels.length === 0}
            className="px-4 py-1.5 text-sm bg-indigo-600 hover:bg-indigo-500 disabled:opacity-50 disabled:cursor-not-allowed text-white rounded-lg transition-colors"
          >
            {saving ? 'Adding…' : 'Add Schedule'}
          </button>
        </div>
      </form>

      {toDelete && (
        <ConfirmDialog
          destructive
          title="Delete schedule?"
          confirmLabel="Delete schedule"
          onCancel={() => setToDelete(null)}
          onConfirm={() => performDelete(toDelete)}
        >
          <p>
            The schedule <span className="font-mono text-fg">{toDelete.cron_expr}</span> ({repoName(toDelete.repo_id)} →{' '}
            {toDelete.target_label}) will be deleted and no more tasks will be created from it.
          </p>
        </ConfirmDialog>
      )}
    </div>
  )
}
