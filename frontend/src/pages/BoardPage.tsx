import { Archive, ArchiveRestore, ChevronDown, Layers, LayoutGrid, Pause, Play, Rows3, Search, SlidersHorizontal } from 'lucide-react'
import { labelDisplayName } from '../lib/labelDisplay'
import { useAgentsStore } from '../stores/agents'
import { useEffect, useMemo, useRef, useState } from 'react'
import { useSearchParams } from 'react-router-dom'
import { useTasksStore } from '../stores/tasks'
import { showError, showUndoToast } from '../stores/toast'
import { errMessage } from '../lib/errMessage'
import { useWorkflowStore } from '../stores/workflow'
import { useReposStore } from '../stores/repos'
import TaskBoard from '../components/board/TaskBoard'
import BoardFilterSheet, { TASK_TYPES, GIT_STATES } from '../components/board/BoardFilterSheet'
import NewTaskModal from '../components/board/NewTaskModal'
import OnboardingChecklist from '../components/board/OnboardingChecklist'
import { api, ApiError, type BulkAction, type BulkResult, type Task, type TaskCost, hasFullText, type TaskRow } from '../api/client'
import { wsClient } from '../api/ws'
import HelpModal from '../components/shared/HelpModal'
import { Button, Icon, PageFrame } from '../components/ui'
import { BoardHelp } from '../components/shared/pageHelp'
import { useDebouncedCallback } from '../lib/useDebouncedCallback'
import { useIsMobile } from '../lib/useIsMobile'
import { shortcutHint } from '../lib/shortcuts'
import { useCommandPaletteStore } from '../stores/commandPalette'

const CONDENSED_STORAGE_KEY = 'board.condensed'


// Trailing debounce window for coalescing WS-driven REST refetches (per-task
// `GET /tasks/{id}` fan-out and the cost rollup) — see task.label_changed /
// task.git_state_changed / task.pr_mergeable_changed / task.created /
// task.agent_done handling below.
const WS_REFETCH_DEBOUNCE_MS = 250

// Above this many distinct task ids pending in a single debounce window, do
// one list refresh (`fetchTasks`) instead of N individual `api.tasks.get`
// calls — keeps the low-latency single-event case fast while avoiding a
// request storm on bulk moves / bursts of simultaneous events.
const REFETCH_COALESCE_THRESHOLD = 3

export default function BoardPage() {
  const tasks = useTasksStore((s) => s.tasks)
  const loaded = useTasksStore((s) => s.loaded)
  const loadError = useTasksStore((s) => s.error)
  const removeTask = useTasksStore((s) => s.remove)
  const fetchTasks = useTasksStore((s) => s.fetch)
  const upsert = useTasksStore((s) => s.upsert)
  const { workflows, fetch: fetchWorkflows, setSelectedId, active } = useWorkflowStore()
  const { repos, fetch: fetchRepos } = useReposStore()
  const isMobile = useIsMobile()
  const [runningTaskIds, setRunningTaskIds] = useState(() => new Set<string>())
  // Tasks whose finished run is still running the repo verify command (WS
  // task.verification status=running until a final status, agent_done or a
  // label change arrives).
  const [verifyingTaskIds, setVerifyingTaskIds] = useState(() => new Set<string>())
  // Per-task cumulative cost ($), keyed by task id — powers the "Filtered
  // cost" badge below. Fetched once on mount and refreshed on agent-done
  // events (the only time a task's recorded cost can change).
  const [costByTask, setCostByTask] = useState<Record<string, number>>({})
  // Map of taskId → ISO unblocked_at string for tasks blocked by API rate limits
  const [rateLimitedTaskIds, setRateLimitedTaskIds] = useState(() => new Map<string, string>())
  // Set of taskIds that have crossed the cost early-warning threshold (see
  // task.cost_warning WS event) — cleared when a task's label changes (a new
  // run/lifecycle stage) or on task.updated (in case cost_warned resets server-side).
  const [costWarnedTaskIds, setCostWarnedTaskIds] = useState(() => new Set<string>())
  const [showNewTask, setShowNewTask] = useState(false)
  const searchRef = useRef<HTMLInputElement>(null)
  const [showFilterSheet, setShowFilterSheet] = useState(false)
  const [searchOpen, setSearchOpen] = useState(false)
  const focusRequested = useCommandPaletteStore((s) => s.boardSearchFocusRequested)
  useEffect(() => {
    if (focusRequested > 0) {
      setSearchOpen(true)
      searchRef.current?.focus()
      useCommandPaletteStore.setState({ boardSearchFocusRequested: 0 })
    }
  }, [focusRequested])
  // Source task for the "Duplicate" flow — when set, the New Task modal opens
  // pre-filled from this task instead of blank. Mutually exclusive with
  // showNewTask so only one modal instance is ever mounted at a time.
  const [duplicateSource, setDuplicateSource] = useState<Task | null>(null)
  const [showHelp, setShowHelp] = useState(false)
  const duplicateReq = useRef(0)
  // Duplicate copies the description, which summary rows in the store don't carry: load the full task first.
  const startDuplicate = async (row: TaskRow) => {
    const req = ++duplicateReq.current
    if (hasFullText(row)) {
      setDuplicateSource(row)
      return
    }
    try {
      const full = await api.tasks.get(row.id)
      if (duplicateReq.current !== req) return
      upsert(full)
      setDuplicateSource(full)
    } catch (err) {
      if (duplicateReq.current !== req) return
      showError(`Couldn't load task to duplicate: ${err instanceof Error ? err.message : String(err)}`)
    }
  }
  const [condensed, setCondensed] = useState<boolean>(() => {
    try {
      return localStorage.getItem(CONDENSED_STORAGE_KEY) === 'true'
    } catch {
      return false
    }
  })

  // Board filters. Search/repo/type/git-state are applied client-side over
  // the fetched list; the archived toggle changes what we fetch (archived
  // tasks are excluded from the default GET /tasks response). All filters
  // live in the URL query string (?q=&repo=&type=&git_state=&archived=1) so a
  // reload or a shared link restores them; changes use `replace` so they
  // don't pile up in browser history.
  const [searchParams, setSearchParams] = useSearchParams()
  const search = searchParams.get('q') ?? ''
  const filterRepo = searchParams.get('repo') ?? ''
  const rawType = searchParams.get('type') ?? ''
  const filterType = TASK_TYPES.includes(rawType) ? rawType : ''
  const rawGitState = searchParams.get('git_state') ?? ''
  const filterGitState = GIT_STATES.includes(rawGitState) ? rawGitState : ''
  const showArchived = searchParams.get('archived') === '1'

  // View option (not a filter): swimlanes per repo. Kept in the URL, but not cleared by "Clear filters".
  const groupByRepo = searchParams.get('group') === 'repo'

  const setFilterParam = (key: string, value: string) => {
    setSearchParams(
      (prev) => {
        const next = new URLSearchParams(prev)
        if (value) next.set(key, value)
        else next.delete(key)
        return next
      },
      { replace: true },
    )
  }
  const setSearch = (v: string) => setFilterParam('q', v)
  const setFilterRepo = (v: string) => setFilterParam('repo', v)
  const setFilterType = (v: string) => setFilterParam('type', v)
  const setFilterGitState = (v: string) => setFilterParam('git_state', v)
  const setShowArchived = (v: boolean) => setFilterParam('archived', v ? '1' : '')

  // Multi-select for bulk actions: ids of selected task cards.
  const [selectedIds, setSelectedIds] = useState<Set<string>>(() => new Set())
  const [bulkBusy, setBulkBusy] = useState(false)
  const [bulkError, setBulkError] = useState('')
  // Anchor for shift-click range selection (last task explicitly clicked).
  const [selectAnchor, setSelectAnchor] = useState<string | null>(null)

  const toggleCondensed = () => {
    setCondensed((prev) => {
      const next = !prev
      try {
        localStorage.setItem(CONDENSED_STORAGE_KEY, String(next))
      } catch {
        // ignore storage errors
      }
      return next
    })
  }

  useEffect(() => {
    fetchTasks(showArchived ? { archived: 'all' } : undefined)
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [showArchived])

  const retryLoad = () => fetchTasks(showArchived ? { archived: 'all' } : undefined)

  useEffect(() => {
    fetchWorkflows()
    fetchRepos()
    useAgentsStore.getState().fetch()
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [])

  const refreshCostByTask = () => {
    api.dashboard.costByTask()
      .then((rows: TaskCost[]) => {
        const map: Record<string, number> = {}
        for (const r of rows) map[r.task_id] = r.cost_usd
        setCostByTask(map)
      })
      .catch(() => {})
  }

  // Debounce the cost rollup so a burst of simultaneous task.agent_done
  // events (several agents finishing together) triggers one
  // GET /dashboard/cost-by-task instead of one per event.
  const debouncedRefreshCostByTask = useDebouncedCallback(refreshCostByTask, WS_REFETCH_DEBOUNCE_MS)

  useEffect(() => {
    refreshCostByTask()
  }, [])

  // Ids accumulated from task.label_changed / task.created /
  // task.git_state_changed / task.pr_mergeable_changed / task.updated while the flush below
  // is debounced. Cleared every time the debounced flush runs.
  const pendingRefetchIdsRef = useRef<Set<string>>(new Set())

  const flushPendingRefetches = useDebouncedCallback(() => {
    const ids = [...pendingRefetchIdsRef.current]
    pendingRefetchIdsRef.current = new Set()
    if (ids.length === 0) return
    if (ids.length <= REFETCH_COALESCE_THRESHOLD) {
      for (const id of ids) {
        api.tasks.get(id).then(upsert).catch((e) => {
          // The task no longer exists (deleted in another tab, or by MCP).
          if (e instanceof ApiError && e.status === 404) removeTask(id)
        })
      }
    } else {
      // Above the threshold, a single list refresh is cheaper than N
      // individual gets — matches what task.created_bulk already does below.
      fetchTasks(showArchived ? { archived: 'all' } : undefined)
    }
  }, WS_REFETCH_DEBOUNCE_MS)

  useEffect(() => {
    const off = wsClient.on((event) => {
      if (event.type === 'task.updated') {
        // task.updated carries only { id } — a "refetch this task" signal —
        // so it must never be upserted directly (that would replace the
        // stored task with a stub). Route it through the same debounced
        // refetch path as the other partial-payload events.
        pendingRefetchIdsRef.current.add(event.payload.id)
        flushPendingRefetches()
      } else if (
        event.type === 'task.label_changed' ||
        event.type === 'task.created' ||
        event.type === 'task.git_state_changed' ||
        event.type === 'task.pr_mergeable_changed' ||
        event.type === 'task.design_revision'
      ) {
        // These payloads carry only partial fields (or, for task.created, a
        // subset the sender says to refetch) — get the full task from the
        // API. Accumulate ids and coalesce the REST refetches behind a
        // trailing debounce so a burst (bulk move, several events at once)
        // doesn't fan out into one GET per task.
        const taskId = event.type === 'task.created' ? event.payload.id : event.payload.task_id
        pendingRefetchIdsRef.current.add(taskId)
        flushPendingRefetches()
      }
      if (event.type === 'task.deleted') {
        const id = event.payload.id
        removeTask(id)
        pendingRefetchIdsRef.current.delete(id)
        const without = <T,>(prev: Set<T>, v: T) => {
          if (!prev.has(v)) return prev
          const next = new Set(prev)
          next.delete(v)
          return next
        }
        setSelectedIds((prev) => without(prev, id))
        setRunningTaskIds((prev) => without(prev, id))
        setVerifyingTaskIds((prev) => without(prev, id))
        setCostWarnedTaskIds((prev) => without(prev, id))
        setRateLimitedTaskIds((prev) => {
          if (!prev.has(id)) return prev
          const next = new Map(prev)
          next.delete(id)
          return next
        })
        setDuplicateSource((prev) => (prev?.id === id ? null : prev))
      }
      if (event.type === 'task.verification') {
        const id = event.payload.task_id
        const on = event.payload.status === 'running'
        setVerifyingTaskIds(prev => {
          if (prev.has(id) === on) return prev
          const next = new Set(prev)
          if (on) next.add(id)
          else next.delete(id)
          return next
        })
      }
      if (event.type === 'task.label_changed' || event.type === 'task.agent_done') {
        const id = event.payload.task_id
        setVerifyingTaskIds(prev => {
          if (!prev.has(id)) return prev
          const next = new Set(prev)
          next.delete(id)
          return next
        })
      }
      if (event.type === 'task.label_changed') {
        // A label change moves the task to a new lifecycle stage — clear any
        // stale budget-warning badge from a prior stage/run.
        setCostWarnedTaskIds(prev => {
          if (!prev.has(event.payload.task_id)) return prev
          const next = new Set(prev)
          next.delete(event.payload.task_id)
          return next
        })
      }
      if (event.type === 'resync') {
        // The server dropped events for this client (send buffer overflow) or
        // we just reconnected: anything derived from WS events may be stale.
        // Refetch the board and cost rollup, and drop the WS-derived running
        // set so the task-list effect below re-seeds it from the fresh data.
        setVerifyingTaskIds(new Set())
        setRunningTaskIds(new Set())
        fetchTasks(showArchived ? { archived: 'all' } : undefined)
        refreshCostByTask()
      }
      if (event.type === 'provider.credits_changed') {
        // A pool ran out of (or regained) monthly credits: every waiting
        // task's block_reason may have changed, so refresh the board.
        fetchTasks(showArchived ? { archived: 'all' } : undefined)
      }
      if (event.type === 'task.created_bulk') {
        // The importer batches an entire sweep's new tasks into one event
        // rather than one task.created per issue — do a single board
        // refresh instead of fetching event.payload.ids one by one, or the
        // batching wouldn't save anything on the frontend.
        fetchTasks(showArchived ? { archived: 'all' } : undefined)
      }
      if (event.type === 'task.label_changed') {
        // A label change — whether from a human drag/Approve/Reject or an
        // agent's own transition — always clears the task's
        // active_agent_run_id server-side (workflow.Engine.Transition), but
        // does NOT publish task.agent_done (that only fires when a run
        // process actually finishes). Without this, dragging a task off its
        // running label left the pulse dot stuck until an unrelated
        // agent_done or a WS reconnect happened to clear it. Clear it
        // directly here rather than waiting on the api.tasks.get() refetch
        // above, so it's immediate and doesn't depend on that request
        // succeeding.
        setRunningTaskIds(prev => {
          if (!prev.has(event.payload.task_id)) return prev
          const next = new Set(prev)
          next.delete(event.payload.task_id)
          return next
        })
      }
      if (event.type === 'task.rate_limited') {
        setRateLimitedTaskIds(prev => {
          const next = new Map(prev)
          next.set(event.payload.task_id, event.payload.unblocked_at)
          return next
        })
      }
      if (event.type === 'task.agent_started') {
        // Clear rate-limit badge when the agent successfully starts again
        setRateLimitedTaskIds(prev => {
          const next = new Map(prev)
          next.delete(event.payload.task_id)
          return next
        })
        // Mark this task as actively running for the board's pulse indicator.
        setRunningTaskIds(prev => {
          const next = new Set(prev)
          next.add(event.payload.task_id)
          return next
        })
      }
      if (event.type === 'task.agent_done') {
        // A run just recorded its cost — refresh the per-task cost map
        // (debounced so a burst of simultaneous agent-done events triggers
        // one rollup fetch instead of one per task).
        debouncedRefreshCostByTask()
        // Run finished (success or failure) — clear the running indicator,
        // and refetch the task so its derived active_run_status is fresh: a
        // run that ended in waiting_human keeps active_agent_run_id set and
        // must flip the card to "Needs you" rather than just going blank.
        pendingRefetchIdsRef.current.add(event.payload.task_id)
        flushPendingRefetches()
        setRunningTaskIds(prev => {
          const next = new Set(prev)
          next.delete(event.payload.task_id)
          return next
        })
      }
      if (event.type === 'task.cost_warning') {
        setCostWarnedTaskIds(prev => {
          if (prev.has(event.payload.task_id)) return prev
          const next = new Set(prev)
          next.add(event.payload.task_id)
          return next
        })
      }
    })
    return off
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [upsert, removeTask, showArchived])

  // Clear the WS-derived "running" set whenever the connection drops so a
  // missed task.agent_done can't leave a permanently-stuck pulse dot. Once
  // the connection re-opens and tasks are refetched, the effect below
  // re-seeds ids from each task's active_run_status.
  useEffect(() => {
    return wsClient.onStatusChange((status) => {
      if (status !== 'open') {
        setRunningTaskIds(new Set())
        setVerifyingTaskIds(new Set())
      }
    })
  }, [])

  // Seed (and re-seed) the running set (pending/running runs only) from the task list itself, so a page
  // refresh — or a task.updated refetch — mid-run still shows the indicator
  // even if the task.agent_started event was missed. This only ADDS ids;
  // removal is handled by the WS task.agent_done and task.label_changed
  // handlers above, and by the reconnect-clear effect, to avoid a stale
  // task record racing with (and wiping out) a just-received
  // task.agent_started.
  useEffect(() => {
    setRunningTaskIds(prev => {
      let changed = false
      const next = new Set(prev)
      for (const t of tasks) {
        // active_agent_run_id also stays set for waiting_human runs (it is the
        // re-dispatch lock), so key off the run's actual status instead.
        const live = t.active_run_status === 'pending' || t.active_run_status === 'running'
        if (t.active_agent_run_id && live && !next.has(t.id)) {
          next.add(t.id)
          changed = true
        }
      }
      return changed ? next : prev
    })
  }, [tasks])

  const workflow = active()
  const labels = workflow?.labels ?? []
  const transitions = workflow?.transitions ?? []

  // Summary rows carry no description, so a description-only match is found
  // server-side (GET /tasks?q=) and its ids are kept here. Titles (and the
  // description of any row that has it) still match instantly in the browser.
  const [serverMatch, setServerMatch] = useState<{ q: string; ids: Set<string> } | null>(null)
  useEffect(() => {
    const term = search.trim()
    if (!term) {
      setServerMatch(null)
      return
    }
    const ctrl = new AbortController()
    const timer = setTimeout(async () => {
      try {
        const ids = new Set<string>()
        let after: string | undefined
        for (let guard = 0; guard < 20; guard++) {
          const page = await api.tasks.list(
            { q: term, view: 'summary', ...(showArchived ? { archived: 'all' as const } : {}) },
            { after, limit: 500, signal: ctrl.signal },
          )
          for (const t of page.items) ids.add(t.id)
          if (!page.nextCursor) break
          after = page.nextCursor
        }
        if (!ctrl.signal.aborted) setServerMatch({ q: term, ids })
      } catch {
        // Keep title-only results; never block typing.
      }
    }, 250)
    return () => {
      clearTimeout(timer)
      ctrl.abort()
    }
  }, [search, showArchived])

  // Filter tasks to the active workflow, then apply the board filters.
  const filteredTasks = useMemo(() => {
    const q = search.trim().toLowerCase()
    const serverIds = serverMatch && serverMatch.q === search.trim() ? serverMatch.ids : null
    return tasks.filter((t) => {
      if (workflow && t.workflow_id !== workflow.id) return false
      if (!showArchived && t.archived) return false
      if (filterRepo && t.repo_id !== filterRepo) return false
      if (filterType && t.type !== filterType) return false
      if (filterGitState && (t.git_state ?? '') !== filterGitState) return false
      if (q && !t.title.toLowerCase().includes(q) && !(t.description ?? '').toLowerCase().includes(q) && !serverIds?.has(t.id)) return false
      return true
    })
  }, [tasks, workflow, search, serverMatch, filterRepo, filterType, filterGitState, showArchived])

  const hasFilters = search !== '' || filterRepo !== '' || filterType !== '' || filterGitState !== '' || showArchived

  // Sum of recorded cost across every currently-visible (filtered) task,
  // using the task_id → cost_usd map from GET /dashboard/cost-by-task.
  const filteredCost = useMemo(
    () => filteredTasks.reduce((sum, t) => sum + (costByTask[t.id] ?? 0), 0),
    [filteredTasks, costByTask]
  )

  const searchExpanded = searchOpen || search !== ''
  const activeFilterCount = [filterRepo, filterType, filterGitState].filter(Boolean).length + (showArchived ? 1 : 0)
  const showMobileCost = isMobile && hasFilters && filteredCost > 0

  const clearFilters = () => {
    setSearchParams(
      (prev) => {
        const next = new URLSearchParams(prev)
        for (const k of ['q', 'repo', 'type', 'git_state', 'archived']) next.delete(k)
        return next
      },
      { replace: true },
    )
  }

  const toggleSelect = (taskId: string, orderedIds: string[], shiftKey?: boolean) => {
    setSelectedIds((prev) => {
      const next = new Set(prev)
      if (shiftKey && selectAnchor) {
        const from = orderedIds.indexOf(selectAnchor)
        const to = orderedIds.indexOf(taskId)
        if (from !== -1 && to !== -1) {
          const [lo, hi] = from < to ? [from, to] : [to, from]
          for (const id of orderedIds.slice(lo, hi + 1)) next.add(id)
          setSelectAnchor(taskId)
          return next
        }
      }
      if (next.has(taskId)) next.delete(taskId)
      else next.add(taskId)
      setSelectAnchor(taskId)
      return next
    })
  }

  const runBulk = async (action: BulkAction, toLabel?: string) => {
    if (selectedIds.size === 0) return
    setBulkBusy(true)
    setBulkError('')
    const refresh = () => fetchTasks(showArchived ? { archived: 'all' } : undefined)
    // Capture the previous state now so Undo restores exactly what was there.
    const prev = new Map(
      useTasksStore
        .getState()
        .tasks.filter((t) => selectedIds.has(t.id))
        .map((t) => [t.id, { label: t.label }] as const),
    )
    try {
      const { results } = await api.tasks.bulk([...selectedIds], action, toLabel ? { to_label: toLabel } : undefined)
      const failed = results.filter((r) => !r.ok)
      const okIds = results.filter((r) => r.ok).map((r) => r.id)
      if (failed.length > 0) {
        setBulkError(`${failed.length} of ${results.length} failed: ${failed[0].error}`)
      } else {
        setSelectedIds(new Set())
      }
      await refresh()
      if (okIds.length > 0) {
        const verb = { move: 'Moved', pause: 'Paused', resume: 'Resumed', archive: 'Archived', unarchive: 'Unarchived' }[action]
        const inverse = { pause: 'resume', resume: 'pause', archive: 'unarchive', unarchive: 'archive' } as const
        showUndoToast(`${verb} ${okIds.length} task${okIds.length === 1 ? '' : 's'}`, async () => {
          const calls: Promise<{ results: BulkResult[] }>[] = []
          if (action === 'move') {
            const byLabel = new Map<string, string[]>()
            for (const id of okIds) {
              const l = prev.get(id)?.label
              if (!l) continue
              byLabel.set(l, [...(byLabel.get(l) ?? []), id])
            }
            for (const [l, ids] of byLabel) calls.push(api.tasks.bulk(ids, 'move', { to_label: l, note: 'Undo bulk move' }))
          } else {
            calls.push(api.tasks.bulk(okIds, inverse[action]))
          }
          const all = (await Promise.all(calls)).flatMap((r) => r.results)
          await refresh()
          const bad = all.filter((r) => !r.ok)
          if (bad.length > 0) {
            throw new Error(`${bad.length} of ${all.length} could not be undone: ${bad[0].error}`)
          }
        })
      }
    } catch (e) {
      setBulkError(errMessage(e))
    } finally {
      setBulkBusy(false)
    }
  }

  const selectCls = 'bg-surface-sunken border border-border rounded px-2 py-1 text-xs text-fg-muted focus:outline-none focus:ring-1 focus:ring-accent cursor-pointer'

  return (
    <PageFrame
      title={isMobile && workflows.length > 0 ? <span className="sr-only">Board</span> : 'Board'}
      titleAdornment={
        isMobile && workflows.length > 0 ? (
          <span className="relative inline-flex items-center min-w-0">
            <select
              aria-label="Workflow"
              value={workflow?.id ?? ''}
              onChange={(e) => setSelectedId(e.target.value)}
              className="appearance-none bg-transparent text-xl font-semibold text-fg pr-5 truncate max-w-[45vw] focus:outline-none focus-visible:ring-1 focus-visible:ring-accent rounded cursor-pointer"
            >
              {workflows.map((wf) => (
                <option key={wf.id} value={wf.id}>
                  {wf.name}
                </option>
              ))}
            </select>
            <Icon icon={ChevronDown} size="sm" className="pointer-events-none absolute right-0" aria-hidden />
          </span>
        ) : undefined
      }
      width="full"
      fill
      headerClassName={isMobile ? 'mb-2 flex-nowrap' : 'mb-4'}
      help={{ onClick: () => setShowHelp(true), title: 'About the board' }}
      actions={
        isMobile ? (
          <div className="flex items-center gap-1.5 min-w-0">
            {searchExpanded ? (
              <input
                ref={searchRef}
                autoFocus
                aria-label="Search tasks"
                title={shortcutHint('focus-search')}
                value={search}
                onChange={(e) => setSearch(e.target.value)}
                onBlur={() => {
                  if (!search) setSearchOpen(false)
                }}
                placeholder="Search tasks…"
                className="bg-surface-sunken border border-border rounded px-2.5 py-1 text-xs text-fg placeholder-slate-600 focus:outline-none focus:ring-1 focus:ring-accent w-32 min-w-0 flex-1"
              />
            ) : (
              <Button
                size="sm"
                variant="ghost"
                className="!px-2"
                aria-label="Search tasks"
                title={shortcutHint('focus-search')}
                onClick={() => setSearchOpen(true)}
              >
                <Icon icon={Search} size="sm" />
              </Button>
            )}
            <Button
              size="sm"
              className={`!px-2 ${activeFilterCount ? '!bg-accent/15 !border-accent !text-accent-fg' : ''}`}
              aria-label={activeFilterCount ? `Filters, ${activeFilterCount} active` : 'Filters'}
              aria-haspopup="dialog"
              aria-expanded={showFilterSheet}
              title="Filters"
              onClick={() => setShowFilterSheet(true)}
            >
              <Icon icon={SlidersHorizontal} size="sm" />
              {activeFilterCount > 0 && (
                <span data-testid="filter-count-badge" className="text-[10px] leading-none">
                  {activeFilterCount}
                </span>
              )}
            </Button>
            <Button
              size="sm"
              onClick={toggleCondensed}
              aria-pressed={condensed}
              aria-label={condensed ? 'Switch to expanded view' : 'Switch to condensed view'}
              title={condensed ? 'Switch to expanded view' : 'Switch to condensed view'}
              className={`!px-2 ${condensed ? '!bg-accent/15 !border-accent !text-accent-fg' : ''}`}
            >
              <Icon icon={condensed ? Rows3 : LayoutGrid} size="sm" />
            </Button>
          </div>
        ) : (
        <div className="flex flex-wrap items-center gap-x-3 gap-y-2">
          {workflows.length > 0 && (
            <div className="flex items-center gap-1.5">
              <span className="text-xs text-fg-subtle whitespace-nowrap">Workflow:</span>
              <select
                value={workflow?.id ?? ''}
                onChange={(e) => setSelectedId(e.target.value)}
                className={selectCls}
              >
                {workflows.map((wf) => (
                  <option key={wf.id} value={wf.id}>
                    {wf.name}
                  </option>
                ))}
              </select>
            </div>
          )}
          <Button
            size="sm"
            onClick={toggleCondensed}
            aria-pressed={condensed}
            title={condensed ? 'Switch to expanded view' : 'Switch to condensed view'}
            className={condensed ? '!bg-accent/15 !border-accent !text-accent-fg' : ''}
          >
            <Icon icon={condensed ? Rows3 : LayoutGrid} size="sm" />
            {condensed ? 'Expanded' : 'Condensed'}
          </Button>
          {!isMobile && (
            <Button
              size="sm"
              onClick={() => setFilterParam('group', groupByRepo ? '' : 'repo')}
              aria-pressed={groupByRepo}
              title={groupByRepo ? 'Show a single board' : 'Group the board into one swimlane per repo'}
              className={groupByRepo ? '!bg-accent/15 !border-accent !text-accent-fg' : ''}
            >
              <Icon icon={Layers} size="sm" />
              Group by repo
            </Button>
          )}
        </div>
        )
      }
    >
      {showHelp && (
        <HelpModal title="About the Board" onClose={() => setShowHelp(false)}>
          <BoardHelp />
        </HelpModal>
      )}

      <OnboardingChecklist />

      {/* Filter bar */}
      {!isMobile && (
      <div className="flex flex-wrap items-center gap-2 mb-4">
        <input
          ref={searchRef}
          aria-label="Search tasks"
          title={shortcutHint("focus-search")}
          value={search}
          onChange={(e) => setSearch(e.target.value)}
          placeholder="Search tasks…"
          className="bg-surface-sunken border border-border rounded px-2.5 py-1 text-xs text-fg placeholder-slate-600 focus:outline-none focus:ring-1 focus:ring-accent w-48"
        />
        <select value={filterRepo} onChange={(e) => setFilterRepo(e.target.value)} className={selectCls}>
          <option value="">All repos</option>
          {repos.map((r) => (
            <option key={r.id} value={r.id}>{r.name}</option>
          ))}
        </select>
        <select value={filterType} onChange={(e) => setFilterType(e.target.value)} className={selectCls}>
          <option value="">All types</option>
          {TASK_TYPES.map((t) => (
            <option key={t} value={t}>{t}</option>
          ))}
        </select>
        <select value={filterGitState} onChange={(e) => setFilterGitState(e.target.value)} className={selectCls}>
          <option value="">Any git state</option>
          {GIT_STATES.map((s) => (
            <option key={s} value={s}>{s}</option>
          ))}
        </select>
        <Button
          size="sm"
          onClick={() => setShowArchived(!showArchived)}
          aria-pressed={showArchived}
          className={showArchived ? '!bg-accent/15 !border-accent !text-accent-fg' : ''}
          title="Show archived tasks on the board"
        >
          <Icon icon={Archive} size="sm" />
          Archived
        </Button>
        {hasFilters && (
          <button
            onClick={clearFilters}
            className="text-xs px-2 py-1 text-fg-subtle hover:text-fg-muted transition-colors"
          >
            Clear filters
          </button>
        )}
        {filteredCost > 0 && (
          <span
            className="text-xs px-2.5 py-1 rounded border border-border bg-surface-sunken text-fg-muted"
            title="Sum of recorded run cost across the currently-visible (filtered) tasks"
          >
            Filtered cost: ${filteredCost.toFixed(2)}
          </span>
        )}
      </div>
      )}

      {isMobile && showFilterSheet && (
        <BoardFilterSheet
          repos={repos}
          filterRepo={filterRepo}
          filterType={filterType}
          filterGitState={filterGitState}
          showArchived={showArchived}
          setFilterRepo={setFilterRepo}
          setFilterType={setFilterType}
          setFilterGitState={setFilterGitState}
          setShowArchived={setShowArchived}
          hasFilters={hasFilters}
          onClear={clearFilters}
          filteredCost={filteredCost}
          onClose={() => setShowFilterSheet(false)}
        />
      )}

      {/* Bulk action toolbar — appears while cards are selected */}
      {selectedIds.size > 0 && (
        <div className="flex flex-wrap items-center gap-2 mb-4 px-3 py-2 bg-surface-sunken/80 border border-border rounded-lg">
          <span className="text-xs font-medium text-fg-muted">{selectedIds.size} selected</span>
          <select
            defaultValue=""
            disabled={bulkBusy}
            onChange={(e) => {
              if (e.target.value) {
                runBulk('move', e.target.value)
                e.target.value = ''
              }
            }}
            className={selectCls}
          >
            <option value="" disabled>Move to…</option>
            {[...labels].sort((a, b) => a.sort_order - b.sort_order).map((l) => (
              <option key={l.id} value={l.name}>{labelDisplayName(l)}</option>
            ))}
          </select>
          <Button size="sm" disabled={bulkBusy} onClick={() => runBulk('pause')}><Icon icon={Pause} size="sm" />Pause</Button>
          <Button size="sm" disabled={bulkBusy} onClick={() => runBulk('resume')}><Icon icon={Play} size="sm" />Resume</Button>
          <Button size="sm" disabled={bulkBusy} onClick={() => runBulk('archive')}><Icon icon={Archive} size="sm" />Archive</Button>
          {showArchived && (
            <Button size="sm" disabled={bulkBusy} onClick={() => runBulk('unarchive')}><Icon icon={ArchiveRestore} size="sm" />Unarchive</Button>
          )}
          <button
            disabled={bulkBusy}
            onClick={() => { setSelectedIds(new Set()); setBulkError('') }}
            className="text-xs px-2 py-1 text-fg-subtle hover:text-fg-muted transition-colors ml-auto"
          >
            Clear selection
          </button>
          {bulkError && <span className="text-xs text-danger w-full">{bulkError}</span>}
        </div>
      )}

      {showNewTask && (
        <NewTaskModal workflow={workflow} onClose={() => setShowNewTask(false)} />
      )}

      {duplicateSource && (
        <NewTaskModal
          workflow={workflow}
          source={duplicateSource}
          onClose={() => setDuplicateSource(null)}
        />
      )}

      {!loaded && loadError ? (
        <div role="alert" className="flex items-center gap-3 text-sm text-danger">
          <span>Couldn't load the board: {loadError}</span>
          <button type="button" className="px-2 py-1 rounded border border-border text-fg" onClick={retryLoad}>Retry</button>
        </div>
      ) : !loaded ? (
        <div className="text-fg-muted text-sm">Loading…</div>
      ) : labels.length === 0 ? (
        <div className="text-fg-subtle text-sm">
          No workflow configured. Add a repo and workflow first.
        </div>
      ) : (
        <div className="flex-1 min-h-0 flex flex-col">
          {loadError && (
            <div role="alert" className="flex items-center gap-3 text-xs text-danger mb-2">
              <span>Couldn't refresh the board</span>
              <button type="button" className="underline" onClick={retryLoad}>Retry</button>
            </div>
          )}
          <TaskBoard
            labels={labels}
            tasks={filteredTasks}
            runningTaskIds={runningTaskIds}
            verifyingTaskIds={verifyingTaskIds}
            rateLimitedTaskIds={rateLimitedTaskIds}
            costWarnedTaskIds={costWarnedTaskIds}
            onAddTask={() => setShowNewTask(true)}
            onDuplicate={startDuplicate}
            condensed={condensed}
            transitions={transitions}
            selectedIds={selectedIds}
            onToggleSelect={toggleSelect}
            workflowId={workflow?.id}
            groupByRepo={groupByRepo}
            repos={repos}
            mobileNavFooter={
              showMobileCost ? (
                <p
                  className="text-[11px] text-fg-subtle mt-0.5"
                  title="Sum of recorded run cost across the currently-visible (filtered) tasks"
                >
                  Filtered cost: ${filteredCost.toFixed(2)}
                </p>
              ) : undefined
            }
          />
        </div>
      )}
    </PageFrame>
  )
}
