import { useMemo } from 'react'
import { create } from 'zustand'
import { api } from '../api/client'
import { buildInbox, failedEffectTasks, inboxCount, sourceEditTasks, type FailedEffectTask, type InboxSections, type SourceEditTask } from '../lib/inbox'
import { useNeedsMeStore } from './needsMe'
import { useHealthStore } from './health'

const PAGE_SIZE = 200
const MAX_PAGES = 50

type InboxState = {
  /** Tasks with a permanently failed side-effect (push / PR / write-back). */
  failedEffects: FailedEffectTask[]
  /** Tasks holding a source-issue edit made after approval. */
  sourceEdits: SourceEditTask[]
  loaded: boolean
  /** Always fetches fresh data. */
  refresh: () => Promise<void>
  /** Like refresh, but joins a request already in flight (startup dedupe). */
  load: () => Promise<void>
}

let inFlight: Promise<void> | null = null
/** Registers a request so load() can join it. */
function track(p: Promise<void>): Promise<void> {
  const q: Promise<void> = p.finally(() => { if (inFlight === q) inFlight = null })
  inFlight = q
  return q
}

/**
 * The part of the inbox that has no dedicated endpoint: failed outbox rows are
 * read off GET /tasks?attention=true&view=summary (each task carries its outstanding side_effects and any held source_pending_update). Needs-me
 * items and paused providers live in their own stores.
 */
export const useInboxStore = create<InboxState>((set, get) => ({
  failedEffects: [],
  sourceEdits: [],
  loaded: false,
  load: () => inFlight ?? get().refresh(),
  refresh: () => track((async () => {
    try {
      const tasks = []
      let after: string | undefined
      for (let i = 0; i < MAX_PAGES; i++) {
        const page = await api.tasks.list({ attention: true, view: 'summary' }, { after, limit: PAGE_SIZE })
        tasks.push(...page.items)
        if (!page.nextCursor) break
        after = page.nextCursor
      }
      set({ failedEffects: failedEffectTasks(tasks), sourceEdits: sourceEditTasks(tasks), loaded: true })
    } catch {
      /* keep the previous set on transient failures */
      set({ loaded: true })
    }
  })()),
}))

/** The inbox bucketed into Decide / Answer / Fix setup. Selectors stay primitive-stable; the object is memoised. */
export function useInboxSections(): InboxSections {
  const needsMe = useNeedsMeStore((s) => s.items)
  const autoApproving = useNeedsMeStore((s) => s.autoApproving)
  const approved = useNeedsMeStore((s) => s.approvedByPolicy)
  const failed = useInboxStore((s) => s.failedEffects)
  const sourceEdits = useInboxStore((s) => s.sourceEdits)
  const paused = useHealthStore((s) => s.paused)
  return useMemo(
    () => buildInbox(needsMe, failed, paused, sourceEdits, { autoApproving, approved }),
    [needsMe, failed, paused, sourceEdits, autoApproving, approved],
  )
}

/** Total number of things waiting on the human: nav badge, tab badge, Home and Inbox heading. */
export function useInboxCount(): number {
  return inboxCount(useInboxSections())
}
