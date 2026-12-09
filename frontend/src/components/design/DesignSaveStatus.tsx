import { useEffect, useState } from 'react'
import { api, type DesignApproval } from '../../api/client'
import { showToast } from '../../stores/toast'
import { Button } from '../ui'
import { retryDesignSave } from './designApproveApi'

const POLL_MS = 3000
const POLL_MAX_MS = 2 * 60 * 1000

/**
 * Docs PR state for an approved design that was saved to the repo. While the
 * background save is pending it polls GET /design (every 3s, up to ~2 min).
 */
export default function DesignSaveStatus({
  taskId, approval, pollMs = POLL_MS,
}: {
  taskId: string
  approval: DesignApproval
  pollMs?: number
}) {
  const [ap, setAp] = useState(approval)
  const [busy, setBusy] = useState(false)

  const pending = ap.save_status === 'pending'
  useEffect(() => {
    if (!pending) return
    let stopped = false
    const started = Date.now()
    const id = setInterval(() => {
      if (Date.now() - started > POLL_MAX_MS) {
        clearInterval(id)
        return
      }
      api.design.get(taskId).then(
        (v) => {
          if (!stopped && v.approval && v.approval.id === ap.id) setAp(v.approval)
        },
        () => {},
      )
    }, pollMs)
    return () => {
      stopped = true
      clearInterval(id)
    }
  }, [pending, taskId, ap.id, pollMs])

  if (!ap.save_to_repo) return null
  const firstId = ap.created_task_ids?.[0]
  const firstTask = firstId ? <a href={`/tasks/${firstId}`} className="underline">the first task</a> : <>the first task</>

  const retry = async () => {
    setBusy(true)
    try {
      setAp(await retryDesignSave(taskId))
    } catch (e) {
      showToast(e instanceof Error ? e.message : String(e))
    } finally {
      setBusy(false)
    }
  }

  return (
    <div data-testid="design-save-status" className="rounded border border-border px-3 py-2 text-sm flex flex-wrap items-center gap-2">
      {pending && <span role="status">Saving design to repo…</span>}
      {ap.save_status === 'pr_open' && (
        <span>
          <a href={ap.save_pr_url} target="_blank" rel="noopener noreferrer" className="underline">Docs PR open</a>
        </span>
      )}
      {ap.save_status === 'merged' && <span>Docs PR merged</span>}
      {ap.save_status === 'waiting_task' && (
        <span>Design will be committed with {firstTask}'s PR</span>
      )}
      {ap.save_status === 'committed' && (
        <span>Design committed to {firstTask}'s branch; it lands in that task's PR</span>
      )}
      {ap.save_status === 'failed' && (
        <>
          <span role="alert" className="text-danger">Saving design failed: {ap.save_error}</span>
          <Button size="sm" onClick={retry} disabled={busy} title="Retry opens a separate docs PR">Retry</Button>
        </>
      )}
      <span className="text-xs text-fg-muted font-mono">{ap.save_path}</span>
    </div>
  )
}
