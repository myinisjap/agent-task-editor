import { useCallback, useEffect, useMemo, useState } from 'react'
import type { Drafts } from './approvalModel'

// Per-browser drafts. The frontend has no user identity; the token-gated
// browser stands in for "per-user" (spec §7.2).
const key = (taskId: string) => `ate.designDrafts.${taskId}`

type Edit = { title?: string; description?: string; repo_id?: string; originalTitle: string }
type Stored = { revision: number; edits: Record<number, Edit> }

function load(taskId: string): Stored | null {
  try {
    const raw = localStorage.getItem(key(taskId))
    if (!raw) return null
    const v = JSON.parse(raw) as Stored
    return v && typeof v.revision === 'number' && v.edits ? v : null
  } catch {
    return null
  }
}

function save(taskId: string, v: Stored | null) {
  try {
    if (v && Object.keys(v.edits).length) localStorage.setItem(key(taskId), JSON.stringify(v))
    else localStorage.removeItem(key(taskId))
  } catch {
    /* storage unavailable: drafts live in memory only */
  }
}

type T = { ordinal: number; title: string }

export function useProposedTaskDrafts(taskId: string, revisionNumber: number | undefined, tasks: T[]) {
  const [stored, setStored] = useState<Stored | null>(() => load(taskId))

  useEffect(() => {
    setStored(load(taskId))
  }, [taskId])

  const staleWarning = useMemo(() => {
    if (!stored || revisionNumber === undefined || stored.revision === revisionNumber) return null
    const mismatch = Object.entries(stored.edits).some(([o, e]) => {
      const t = tasks.find((x) => x.ordinal === Number(o))
      return !t || t.title !== e.originalTitle
    })
    return mismatch
      ? `Some draft edits were made on rev ${stored.revision} and may not match this revision's tasks.`
      : null
  }, [stored, revisionNumber, tasks])

  const drafts: Drafts = useMemo(() => {
    const out: Drafts = {}
    for (const [o, e] of Object.entries(stored?.edits ?? {})) out[Number(o)] = { title: e.title, description: e.description, repo_id: e.repo_id }
    return out
  }, [stored])

  const setDraft = useCallback(
    (ordinal: number, patch: { title?: string; description?: string; repo_id?: string }) => {
      setStored((prev) => {
        const base: Stored = prev ?? { revision: revisionNumber ?? 0, edits: {} }
        const t = tasks.find((x) => x.ordinal === ordinal)
        const cur = base.edits[ordinal] ?? { originalTitle: t?.title ?? '' }
        const next: Stored = {
          revision: revisionNumber ?? base.revision,
          edits: { ...base.edits, [ordinal]: { ...cur, ...patch } },
        }
        save(taskId, next)
        return next
      })
    },
    [taskId, revisionNumber, tasks],
  )

  const clear = useCallback(() => {
    save(taskId, null)
    setStored(null)
  }, [taskId])

  return { drafts, setDraft, clear, staleWarning }
}
