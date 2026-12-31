import { useEffect, useMemo, useRef, useState } from 'react'
import { PageFrame } from '../components/ui'
import { useDashboard } from '../lib/useDashboard'
import { useNeedsMeStore } from '../stores/needsMe'
import { useInboxStore, useInboxSections } from '../stores/inbox'
import { inboxCount } from '../lib/inbox'
import { useNeedsYouFlash } from '../lib/useNeedsYouFlash'
import { useWakeLock } from '../lib/useWakeLock'
import { useHomeTicker } from '../lib/useHomeTicker'
import { useRunSteps } from '../lib/useRunSteps'
import RecentTicker from '../components/home/RecentTicker'
import { useHealthStore } from '../stores/health'
import { useWorkflowStore } from '../stores/workflow'
import { useTasksStore } from '../stores/tasks'
import { useIsPhone, useMediaQuery } from '../lib/useMediaQuery'
import { entryKey, entryTaskId, flattenInbox, type InboxEntry } from '../lib/inbox'
import { useReviewSelection } from '../lib/useReviewSelection'
import HelpModal from '../components/shared/HelpModal'
import { HomeHelp } from '../components/shared/pageHelp'
import SceneBand from '../components/home/SceneBand'
import NeedsYouPanel from '../components/home/NeedsYouPanel'
import RunningNowPanel from '../components/home/RunningNowPanel'
import TodayPanel from '../components/home/TodayPanel'
import DispatchPill from '../components/home/DispatchPill'
import ReviewPopup from '../components/home/ReviewPopup'
import ShouldHaveAskedDialog from '../components/shared/ShouldHaveAskedDialog'
import type { PolicyApprovalItem } from '../api/client'
import { useInboxActions } from '../lib/useInboxActions'
import type { RunCounts } from '../components/taskBuckets'

const NO_RUN_COUNTS: RunCounts = {}
const WORKERS_TITLE =
  'Agent runs in progress across all workflows / the global worker limit (MAX_WORKERS). Each task’s run uses one slot; review passes run inside that one run. Per-repo caps are listed under Running now.'

export default function HomePage() {
  const { dash, error: dashError, refresh: refreshDash } = useDashboard()
  const sections = useInboxSections()
  const actions = useInboxActions()
  const flat = useMemo(() => flattenInbox(sections), [sections])
  const needsMeLoaded = useNeedsMeStore((st) => st.loaded)
  const effectsLoaded = useInboxStore((st) => st.loaded)
  const healthLoaded = useHealthStore((st) => st.loaded)
  const { selectedKey, isOpen, openKey, move, close, vanished, vanishedEntry, nextAfterVanished } = useReviewSelection(flat, needsMeLoaded && effectsLoaded && healthLoaded)
  const openerKey = useRef<string | undefined>(undefined)
  const wasOpen = useRef(false)
  const refreshNeedsMe = useNeedsMeStore((st) => st.load)
  const refreshEffects = useInboxStore((st) => st.load)
  const fetchHealth = useHealthStore((st) => st.load)
  const paused = useHealthStore((st) => st.paused)
  const deletedTaskIds = useNeedsMeStore((st) => st.deletedTaskIds)
  const workflows = useWorkflowStore((s) => s.workflows)
  const workflow = useWorkflowStore((s) => s.active())
  const tasks = useTasksStore((s) => s.tasks)
  const isPhone = useIsPhone()
  const [showHelp, setShowHelp] = useState(false)
  const [shaApproval, setShaApproval] = useState<PolicyApprovalItem | null>(null)
  const reduceMotion = useMediaQuery('(prefers-reduced-motion: reduce)')
  const { flashing, flashKey } = useNeedsYouFlash(inboxCount(sections), needsMeLoaded && effectsLoaded && healthLoaded)
  useWakeLock()
  const needsItems = useNeedsMeStore((s) => s.items)
  const ticker = useHomeTicker({
    labels: workflow?.labels,
    titleFor: (id) =>
      tasks.find((t) => t.id === id)?.title ??
      dash?.active_agents.find((a) => a.task_id === id)?.task_title ??
      needsItems.find((n) => n.task_id === id)?.task_title,
  })
  const steps = useRunSteps(dash?.active_agents ?? [])

  // Make sure every input to the shared count is fresh (the nav syncs also keep them live).
  // load() joins a request the nav syncs already started instead of duplicating it.
  useEffect(() => {
    void refreshNeedsMe()
    void refreshEffects()
    void fetchHealth()
  }, [refreshNeedsMe, refreshEffects, fetchHealth])

  useEffect(() => {
    if (workflows.length === 0) useWorkflowStore.getState().fetch()
  }, [workflows.length])

  // The single row-activation hook: opens the review popup (URL: ?task=<entryKey>).
  const onSelect = (e: InboxEntry) => {
    openerKey.current = entryKey(e)
    openKey(entryKey(e))
  }

  // When the popup closes, make sure focus lands on the row that opened it (or a sensible fallback).
  useEffect(() => {
    if (wasOpen.current && !isOpen) {
      const panel = document.querySelector<HTMLElement>('[data-testid="needs-you-panel"]')
      const key = openerKey.current
      const row = key ? Array.from(panel?.querySelectorAll<HTMLElement>('[data-entry-key]') ?? []).find((el) => el.dataset.entryKey === key) : undefined
      const target = row ?? panel?.querySelector<HTMLElement>('[data-entry-key]') ?? panel?.querySelector<HTMLElement>('h2')
      if (target) {
        if (!target.matches('button, a, [tabindex]')) target.tabIndex = -1
        target.focus()
      }
    }
    wasOpen.current = isOpen
  }, [isOpen])

  // Global worker-pool size (MAX_WORKERS) from GET /dashboard; per-repo caps are in repo_concurrency.
  const maxWorkers = dash?.max_workers
  const wfId = workflow?.id
  const runCounts = useMemo(
    () => (dash && wfId ? (dash.workflow_label_run_counts?.[wfId] ?? NO_RUN_COUNTS) : undefined),
    [dash, wfId],
  )
  const counts = dash && workflow ? (dash.workflow_label_counts?.[workflow.id] ?? dash.label_counts) : undefined
  const budget = dash?.global_cost_budget

  const scene = workflow && counts ? <SceneBand workflow={workflow} labelCounts={counts} runCounts={runCounts} /> : null
  const needsYou = <NeedsYouPanel sections={sections} onSelect={onSelect} workflows={workflows} onHold={(e) => void actions.hold(e)} onUndo={(e) => void actions.undoApproval(e)} onShouldHaveAsked={(e) => e.kind === 'policy_approval' && setShaApproval(e.approval)} isBusy={actions.isBusy} highlight={flashing} limit={isPhone ? 2 : undefined} />
  const running = dash ? (
    <RunningNowPanel
      agents={dash.active_agents}
      maxWorkers={maxWorkers}
      repoConcurrency={dash.repo_concurrency}
      workflow={workflow}
      tasks={tasks}
      steps={steps}
    />
  ) : null
  const today = dash ? <TodayPanel dash={dash} /> : null

  return (
    <PageFrame
      width="wide"
      headerClassName="mb-3"
      title="Home"
      testId="home-page"
      help={{ onClick: () => setShowHelp(true), title: 'About this page' }}
      actions={
        <div className="flex items-center gap-3 min-w-0">
          <DispatchPill paused={paused} budgetTripped={budget?.tripped} budgetReason={budget?.tripped_reason} known={!!dash && healthLoaded} />
          {dash && (
            <span data-testid="workers" title={WORKERS_TITLE} className="text-xs text-fg-muted whitespace-nowrap">
              Workers {dash.active_agents.length}{maxWorkers !== undefined ? ` / ${maxWorkers}` : ''}
            </span>
          )}
        </div>
      }
    >
      {showHelp && (
        <HelpModal title="About Home" onClose={() => setShowHelp(false)}>
          <HomeHelp />
        </HelpModal>
      )}

      {flashing && !reduceMotion && (
        <div key={flashKey} aria-hidden data-testid="needs-you-flash" className="home-needs-flash pointer-events-none fixed inset-0 z-40" />
      )}
      {shaApproval && (() => {
        const wf = workflows.find((w) => w.id === shaApproval.workflow_id)
        return (
          <ShouldHaveAskedDialog
            taskId={shaApproval.task_id}
            taskTitle={shaApproval.task_title}
            done={!!wf?.labels.find((l) => l.name === shaApproval.label)?.is_terminal}
            workflow={wf}
            onClose={() => setShaApproval(null)}
            onDone={() => void useNeedsMeStore.getState().refresh()}
          />
        )
      })()}
      {isOpen && (
        <ReviewPopup flat={flat} selectedKey={selectedKey} onMove={move} onClose={close} workflows={workflows} vanished={vanished} vanishedEntry={vanishedEntry} deleted={!!vanishedEntry && deletedTaskIds.has(entryTaskId(vanishedEntry) ?? '')} nextKey={nextAfterVanished} />
      )}

      {!dash ? (
        <div className="flex flex-col gap-4 min-w-0">
          {dashError ? (
            <div role="alert" className="flex items-center gap-3 text-sm text-danger">
              <span>Couldn't load the dashboard: {dashError}</span>
              <button type="button" className="px-2 py-1 rounded border border-border text-fg" onClick={refreshDash}>Retry</button>
            </div>
          ) : (
            <p className="text-sm text-fg-muted">Loading…</p>
          )}
          {needsYou}
        </div>
      ) : isPhone ? (
        <div className="flex flex-col gap-4 min-w-0">
          {dashError && (
            <div role="alert" className="flex items-center gap-3 text-xs text-danger">
              <span>Couldn't refresh the dashboard</span>
              <button type="button" className="underline" onClick={refreshDash}>Retry</button>
            </div>
          )}
          {needsYou}
          {running}
          {scene}
          {today}
          <RecentTicker items={ticker} latestOnly />
        </div>
      ) : (
        <div className="flex flex-col gap-4 min-h-0 min-w-0">
          {dashError && (
            <div role="alert" className="flex items-center gap-3 text-xs text-danger">
              <span>Couldn't refresh the dashboard</span>
              <button type="button" className="underline" onClick={refreshDash}>Retry</button>
            </div>
          )}
          {scene}
          <div className="grid grid-cols-1 md:grid-cols-3 gap-4 min-w-0">
            {needsYou}
            {running}
            {today}
          </div>
          <RecentTicker items={ticker} />
        </div>
      )}
    </PageFrame>
  )
}
