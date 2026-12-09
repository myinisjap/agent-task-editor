import { useEffect, useState } from 'react'
import { Link } from 'react-router-dom'
import { api, type DesignBuild, type DesignBuildTask } from '../../api/client'
import { Badge } from '../ui'

interface Props {
  taskId: string
  /** Bump to refetch (WS-driven by the page; no polling). */
  refreshKey?: number
}

const VERIFY_LABEL: Record<string, { text: string; tone: 'success' | 'danger' | 'warning' | 'neutral' }> = {
  pass: { text: 'verify passed', tone: 'success' },
  fail: { text: 'verify failed', tone: 'danger' },
  timeout: { text: 'verify timed out', tone: 'danger' },
  error: { text: 'verify error', tone: 'danger' },
  running: { text: 'verifying', tone: 'warning' },
}

function PRLink({ task }: { task: DesignBuildTask }) {
  if (!task.pr_url) return null
  const merged = task.merge_status === 'merged'
  return (
    <a href={task.pr_url} target="_blank" rel="noreferrer" className="text-xs text-accent-fg hover:underline">
      PR {merged ? 'merged' : 'open'}
    </a>
  )
}

function TaskRow({ task, all }: { task: DesignBuildTask; all: DesignBuildTask[] }) {
  const dependents = all.filter((t) => t.blocked_by.some((b) => b.task_id === task.id))
  const inSet = new Set(all.map((t) => t.id))
  const outside = task.blocked_by.filter((b) => !inSet.has(b.task_id))
  const verify = task.verify_status ? VERIFY_LABEL[task.verify_status] ?? { text: task.verify_status, tone: 'neutral' as const } : null
  return (
    <li data-testid="build-task" className="py-1.5">
      <div className="flex flex-wrap items-center gap-x-2 gap-y-1">
        <span aria-hidden>{task.done ? '✓' : '○'}</span>
        <Link to={`/tasks/${task.id}`} className="text-sm text-fg hover:underline break-words min-w-0">{task.title}</Link>
        <Badge size="xs" tone="neutral">{task.archived ? 'archived' : task.label}</Badge>
        <PRLink task={task} />
        {verify && <Badge size="xs" tone={verify.tone}>{verify.text}</Badge>}
        {outside.length > 0 && (
          <span className="text-xs text-fg-muted">waiting on {outside.map((b) => b.title).join(', ')}</span>
        )}
      </div>
      {dependents.length > 0 && (
        <ul className="ml-5 mt-1 space-y-0.5">
          {dependents.map((d) => (
            <li key={d.id} data-testid="build-dependent" className="text-xs text-fg-muted break-words">
              waiting: <Link to={`/tasks/${d.id}`} className="hover:underline">{d.title}</Link>
            </li>
          ))}
        </ul>
      )}
    </li>
  )
}

export default function BuildProgressPanel({ taskId, refreshKey = 0 }: Props) {
  const [build, setBuild] = useState<DesignBuild | null>(null)

  useEffect(() => {
    let cancelled = false
    api.design.build(taskId).then(
      (b) => { if (!cancelled) setBuild(b) },
      () => { if (!cancelled) setBuild(null) }, // 404: not approved
    )
    return () => { cancelled = true }
  }, [taskId, refreshKey])

  if (!build) return null
  const pct = build.total > 0 ? Math.round((build.done / build.total) * 100) : 0
  return (
    <section data-testid="build-progress" className="rounded border border-border p-3 space-y-2">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <h3 className="text-sm font-semibold text-fg">Build progress</h3>
        <span className="text-xs text-fg-muted">{build.done} of {build.total} done</span>
      </div>
      <div
        role="progressbar"
        aria-label="Build progress"
        aria-valuemin={0}
        aria-valuemax={build.total}
        aria-valuenow={build.done}
        className="h-1.5 w-full rounded bg-border overflow-hidden"
      >
        <div className="h-full bg-accent" style={{ width: `${pct}%` }} />
      </div>
      <ul className="divide-y divide-border">
        {build.tasks.map((t) => <TaskRow key={t.id} task={t} all={build.tasks} />)}
      </ul>
      {build.docs.enabled && (
        <div data-testid="build-docs" className="flex flex-wrap items-center gap-2 text-xs text-fg-muted">
          <span>Docs PR: {build.docs.status}</span>
          {build.docs.pr_url && <a href={build.docs.pr_url} target="_blank" rel="noreferrer" className="text-accent-fg hover:underline">open</a>}
          {build.docs.error && <span className="text-danger break-words">{build.docs.error}</span>}
        </div>
      )}
    </section>
  )
}
