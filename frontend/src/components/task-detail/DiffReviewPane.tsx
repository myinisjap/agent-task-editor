import { RefreshCw } from 'lucide-react'
import Icon from '../ui/Icon'
import { useCallback, useEffect, useRef, useState } from 'react'
import { api, branchGoneOf } from '../../api/client'
import { parseDiff, type FileDiff } from '../../lib/parseDiff'
import type { DiffComment } from '../../lib/diffComments'
import FileDiffViewer from '../diff/FileDiffViewer'
import VerificationPanel from './VerificationPanel'
import ReviewBriefCard from './ReviewBriefCard'
import PreviewStrip from './PreviewStrip'

export type DiffStatus = 'loading' | 'ok' | 'error' | 'gone' | 'none'
export type DiffViewState = { status: DiffStatus; headSha?: string }

/** How often an open diff checks whether the branch moved (only while the tab is visible). */
const HEAD_POLL_MS = 15000

// DiffReviewPane renders the Diff tab: PR link/Create PR/Refresh header plus
// the file diff viewer wired to review comments. Diff files/loading state are
// owned here (fetched per taskId); diffComments are owned by the caller's
// useDiffComments hook since they're also needed by the parent's approval
// panel banner and reject-validation logic.
export default function DiffReviewPane({
  taskId,
  prUrl,
  onCreatePR,
  creatingPR,
  diffComments,
  onAddComment,
  onRemoveComment,
  onReopenComment,
  verificationRefreshKey,
  showBrief,
  briefRefreshKey,
  hideVerification,
  showPreview,
  reviewOnly,
  previewRefreshKey,
  onDiffState,
  headCheckKey,
}: {
  taskId: string | undefined
  prUrl?: string
  onCreatePR: () => void
  creatingPR: boolean
  diffComments: DiffComment[]
  onAddComment: (draft: DiffComment) => void
  onRemoveComment: (commentId: string) => void
  onReopenComment: (commentId: string) => void
  verificationRefreshKey?: number
  showBrief?: boolean
  briefRefreshKey?: string
  // Review layout: verification lives in the rail; preview strip sits above the diff.
  hideVerification?: boolean
  showPreview?: boolean
  // Review-only PR task: no Create PR action (it never pushes or opens PRs).
  reviewOnly?: boolean
  previewRefreshKey?: string | number
  // Reports what the reviewer is looking at. headSha is the head of the diff
  // that was SHOWN (not the latest), because approve must carry what was seen.
  onDiffState?: (s: DiffViewState) => void
  // Changing this value triggers an immediate branch head check.
  headCheckKey?: number
}) {
  const [diffFiles, setDiffFiles] = useState<FileDiff[]>([])
  const [status, setStatus] = useState<DiffStatus>('loading')
  const [error, setError] = useState('')
  const [shownHead, setShownHead] = useState<string | undefined>()
  const [latestHead, setLatestHead] = useState<string | undefined>()
  const [polledGone, setPolledGone] = useState(false)
  const [gonePrUrl, setGonePrUrl] = useState<string | undefined>()
  const reqRef = useRef(0)

  const loadDiff = useCallback(() => {
    if (!taskId) return
    const req = ++reqRef.current
    setStatus('loading')
    setError('')
    api.tasks.diff(taskId)
      .then((d) => {
        if (req !== reqRef.current) return
        setDiffFiles(parseDiff(d.diff))
        setShownHead(d.head_sha || undefined)
        setLatestHead(d.head_sha || undefined)
        setPolledGone(false)
        setStatus(d.branch ? 'ok' : 'none')
      })
      .catch((e) => {
        if (req !== reqRef.current) return
        // Never show a failure as an empty diff.
        const gone = branchGoneOf(e)
        if (gone) {
          setGonePrUrl(gone.pr_url || undefined)
          setStatus('gone')
          return
        }
        setError(e instanceof Error ? e.message : 'unknown error')
        setStatus('error')
      })
  }, [taskId])

  // Load diff when task is available
  useEffect(() => {
    setDiffFiles([])
    setShownHead(undefined)
    setLatestHead(undefined)
    setPolledGone(false)
    setGonePrUrl(undefined)
    loadDiff()
    return () => {
      reqRef.current++
    }
  }, [loadDiff])

  useEffect(() => {
    onDiffState?.({ status, headSha: shownHead })
  }, [status, shownHead]) // eslint-disable-line react-hooks/exhaustive-deps

  // Cheap rev-parse-only check; never refetches or swaps the diff.
  const checkHead = useCallback(() => {
    if (!taskId) return
    api.tasks.diffHead(taskId)
      .then((h) => {
        if (h.branch_gone) setPolledGone(true)
        else if (h.head_sha) setLatestHead(h.head_sha)
      })
      .catch(() => {})
  }, [taskId])

  useEffect(() => {
    if (status !== 'ok') return
    const visible = () => document.visibilityState === 'visible'
    const tick = () => {
      if (visible()) checkHead()
    }
    const id = window.setInterval(tick, HEAD_POLL_MS)
    window.addEventListener('focus', tick)
    return () => {
      window.clearInterval(id)
      window.removeEventListener('focus', tick)
    }
  }, [status, checkHead])

  // Task updates (new runs, verification) are a good moment to look again.
  useEffect(() => {
    if (status === 'ok' && document.visibilityState === 'visible') checkHead()
  }, [briefRefreshKey, verificationRefreshKey, headCheckKey]) // eslint-disable-line react-hooks/exhaustive-deps

  const branchChanged = status === 'ok' && !!shownHead && !!latestHead && latestHead !== shownHead
  const branchGone = status === 'gone' || (status === 'ok' && polledGone)
  const prLink = prUrl ?? gonePrUrl

  return (
    <div className="h-full overflow-y-auto p-4" data-testid="diff-review-pane">
      {showBrief && (
        <div className="mb-3">
          <ReviewBriefCard taskId={taskId} refreshKey={briefRefreshKey} />
        </div>
      )}
      {showPreview && <PreviewStrip taskId={taskId} refreshKey={previewRefreshKey ?? ''} />}
      {!hideVerification && <VerificationPanel taskId={taskId} refreshKey={verificationRefreshKey} />}
      <div className="flex items-center justify-between mb-3">
        <p className="text-xs text-fg-subtle">Changes on this task's branch</p>
        <div className="flex items-center gap-3">
          {prUrl ? (
            <a
              href={prUrl}
              target="_blank"
              rel="noreferrer"
              className="px-3 py-1.5 text-xs font-medium rounded bg-accent hover:bg-accent/90 text-on-accent"
            >
              View PR ↗
            </a>
          ) : reviewOnly ? null : (
            <button
              onClick={onCreatePR}
              disabled={creatingPR}
              className="px-3 py-1.5 text-xs font-medium rounded bg-accent hover:bg-accent/90 text-on-accent disabled:opacity-50"
              title="Push the branch and open a GitHub pull request"
            >
              {creatingPR ? 'Creating PR…' : 'Create PR'}
            </button>
          )}
          <button
            onClick={loadDiff}
            className="px-3 py-1.5 text-xs font-medium rounded bg-border hover:bg-slate-600 text-fg"
          >
            <Icon icon={RefreshCw} size="sm" className="inline -mt-0.5 mr-1" />Refresh
          </button>
        </div>
      </div>
      {branchChanged && !branchGone && (
        <div
          role="status"
          data-testid="diff-branch-changed"
          className="mb-3 flex items-center justify-between gap-3 rounded border border-yellow-600/40 bg-yellow-500/10 px-3 py-2 text-xs text-fg"
        >
          <span>The branch changed since this diff was loaded.</span>
          <button
            data-testid="diff-reload"
            onClick={loadDiff}
            className="px-3 py-1 text-xs font-medium rounded bg-border hover:bg-slate-600 text-fg"
          >
            Reload
          </button>
        </div>
      )}
      {branchGone && (
        <div
          role="status"
          data-testid="diff-branch-gone"
          className="mb-3 flex items-center justify-between gap-3 rounded border border-yellow-600/40 bg-yellow-500/10 px-3 py-2 text-xs text-fg"
        >
          <span>The branch was removed (the task was probably merged).{status === 'ok' ? ' The diff below is what was loaded earlier.' : ''}</span>
          {prLink && (
            <a href={prLink} target="_blank" rel="noreferrer" className="text-accent hover:underline">
              View PR ↗
            </a>
          )}
        </div>
      )}
      {status === 'error' && (
        <div role="alert" data-testid="diff-load-error" className="mb-3 flex items-center justify-between gap-3 rounded border border-red-600/40 bg-red-500/10 px-3 py-2 text-xs text-fg">
          <span>Couldn't load the changes: {error}</span>
          <button
            data-testid="diff-retry"
            onClick={loadDiff}
            className="px-3 py-1 text-xs font-medium rounded bg-border hover:bg-slate-600 text-fg"
          >
            Retry
          </button>
        </div>
      )}
      {status !== 'error' && status !== 'gone' && (
      <FileDiffViewer
        files={diffFiles}
        loading={status === 'loading'}
        comments={diffComments}
        draftScope={taskId}
        onAddComment={onAddComment}
        onRemoveComment={onRemoveComment}
        onReopenComment={onReopenComment}
      />
      )}
    </div>
  )
}
