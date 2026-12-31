import { useEffect, useState, type ReactNode } from 'react'
import { Navigate, useSearchParams } from 'react-router-dom'
import { api } from '../../api/client'
import { readOnboardingDismissed } from '../../lib/setupStatus'
import { useTasksStore } from '../../stores/tasks'

// Index route: on a first run (no repo, provider or task, and the checklist has not been
// dismissed) land on the Board, where the Get Started checklist lives;
// otherwise show the Home control room.
//
// The decision uses only tiny requests (repos, providers, GET /tasks?limit=1) and is skipped
// entirely when it cannot matter (deep link, dismissed checklist). The Home chunk is preloaded
// while it is pending. The full task list loads in the background once Home shows; Home's scene
// (components/home/useSceneTasks.ts) relies on that, and shows its own loading state until then.
type Decision = 'pending' | 'home' | 'board'

export default function HomeRoute({ children, preload }: { children: ReactNode; preload?: () => Promise<unknown> }) {
  const [params] = useSearchParams()
  const immediate = params.has('task') || params.has('review') || readOnboardingDismissed()
  const [decision, setDecision] = useState<Decision>(immediate ? 'home' : 'pending')

  useState(() => {
    try { void preload?.()?.catch(() => {}) } catch { /* ignore */ }
  })

  useEffect(() => {
    if (immediate) return
    let cancelled = false
    Promise.all([api.repos.list(), api.providerConfigs.list(), api.tasks.list(undefined, { limit: 1 })]).then(
      ([repos, providers, page]) => {
        if (cancelled) return
        const firstRun = !repos?.length || !providers?.length || !page?.items?.length
        setDecision(firstRun ? 'board' : 'home')
      },
      // Any failure: we can't tell, so don't trap the user or redirect an established install.
      () => { if (!cancelled) setDecision('home') },
    )
    return () => { cancelled = true }
  }, [immediate])

  useEffect(() => {
    // Not awaited. Skipped for the Board, which owns its own task fetch.
    if (decision === 'home') void useTasksStore.getState().fetch()
  }, [decision])

  if (decision === 'pending') return <div className="p-6 text-slate-400 text-sm">Loading…</div>
  if (decision === 'board') return <Navigate to="/board" replace />
  return <>{children}</>
}
