import { useEffect, useMemo, useState } from 'react'
import { api, type DesignView, type DesignRevisionListItem } from '../../api/client'
import DesignHeader from './DesignHeader'
import DesignFileList from './DesignFileList'
import DesignViewer from './DesignViewer'
import ProposedTasksTable from './ProposedTasksTable'
import { useDiffComments } from '../task-detail/useDiffComments'
import { compareArtifacts, groupArtifacts, openCommentCounts } from './designFiles'
import DesignSaveStatus from './DesignSaveStatus'
import DesignLinks from './DesignLinks'
import { useDesignThumbs } from './useDesignThumbs'

interface Props {
  taskId: string
  refreshKey?: number
  /** Bumped when preview captures change (thumbnails), without reloading the tab. */
  thumbsKey?: number
  onOpenRun?: (runId: string) => void
  /** The design is approved (terminal label): offers "New design from this". */
  approved?: boolean
  taskTitle?: string
}

function defaultPath(v: DesignView): string | null {
  const g = groupArtifacts(v.artifacts)
  return (g.docs[0] ?? g.mockups[0] ?? g.other[0])?.path ?? null
}

export default function DesignTab({ taskId, refreshKey = 0, thumbsKey = 0, onOpenRun, approved = false, taskTitle = '' }: Props) {
  const [revisions, setRevisions] = useState<DesignRevisionListItem[]>([])
  const [views, setViews] = useState<Record<number, DesignView>>({})
  const [selectedRev, setSelectedRev] = useState<number | null>(null)
  const [compareRev, setCompareRev] = useState<number | null>(null)
  const [selectedPath, setSelectedPath] = useState<string | null>(null)
  const [loading, setLoading] = useState(true)
  const [empty, setEmpty] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const { diffComments, refreshComments, handleAddComment, handleRemoveComment, handleReopenComment } = useDiffComments(taskId)

  // Re-fetch comments when the design changes (new revision, agent resolved some).
  useEffect(() => {
    if (refreshKey > 0) refreshComments()
  }, [refreshKey, refreshComments])

  // Initial / refresh load: revision list + latest view.
  useEffect(() => {
    let cancelled = false
    setLoading(true)
    setError(null)
    Promise.all([api.design.revisions(taskId), api.design.get(taskId)])
      .then(([revs, latest]) => {
        if (cancelled) return
        setRevisions(revs)
        setViews({ [latest.revision.number]: latest })
        setSelectedRev(latest.revision.number)
        setCompareRev(latest.previous_revision_number)
        setSelectedPath((p) => (p && latest.artifacts.some((a) => a.path === p) ? p : defaultPath(latest)))
        setEmpty(false)
        setLoading(false)
      })
      .catch((e: Error) => {
        if (cancelled) return
        if (/no design revisions/i.test(e.message) || /not found/i.test(e.message)) setEmpty(true)
        else setError(e.message)
        setLoading(false)
      })
    return () => {
      cancelled = true
    }
  }, [taskId, refreshKey])

  const cur = selectedRev !== null ? views[selectedRev] : undefined
  const { thumbs } = useDesignThumbs(taskId, selectedRev, thumbsKey + refreshKey)
  // Fetch the compared revision's view when it isn't cached.
  useEffect(() => {
    let cancelled = false
    for (const n of [selectedRev, compareRev]) {
      if (n === null || views[n]) continue
      api.design
        .revision(taskId, n)
        .then((v) => !cancelled && setViews((m) => ({ ...m, [n]: v })))
        .catch((e: Error) => !cancelled && setError(e.message))
    }
    return () => {
      cancelled = true
    }
  }, [taskId, selectedRev, compareRev, views])

  const cmpView = compareRev !== null ? views[compareRev] : undefined
  const cmp = useMemo(
    () => (cur ? compareArtifacts(cur.artifacts, compareRev !== null && cmpView ? cmpView.artifacts : null) : null),
    [cur, compareRev, cmpView],
  )

  const onSelectRev = (n: number) => {
    setSelectedRev(n)
    setCompareRev(n > 1 ? n - 1 : null)
    const v = views[n]
    if (v) setSelectedPath((p) => (p && v.artifacts.some((a) => a.path === p) ? p : defaultPath(v)))
  }

  // Once a newly selected revision loads, make sure the selected path exists.
  useEffect(() => {
    if (!cur) return
    setSelectedPath((p) => (p && cur.artifacts.some((a) => a.path === p) ? p : defaultPath(cur)))
  }, [cur])

  const revNumbers = new Map<string, number>()
  for (const r of revisions) revNumbers.set(r.id, r.number)
  const pathComments = diffComments.filter((c) => c.artifactPath && c.artifactPath === selectedPath)
  if (loading) return <div className="p-4 text-sm text-fg-muted">Loading…</div>
  if (error) return <div className="p-4 text-sm text-danger">{error}</div>
  if (empty) {
    return (
      <div className="p-4 space-y-3">
        <DesignLinks taskId={taskId} approved={approved} taskTitle={taskTitle} />
        <div className="text-sm text-fg-muted">No design yet. The designer's first run will appear here.</div>
      </div>
    )
  }
  const selItem = revisions.find((r) => r.number === selectedRev)
  if (!cur || !selItem || !cmp) return <div className="p-4 text-sm text-fg-muted">Loading…</div>
  const artifact = cur.artifacts.find((a) => a.path === selectedPath)
  // While the compare view loads, show no dots rather than wrong ones.
  const dots = compareRev !== null && !cmpView ? undefined : cmp.dots

  return (
    <div className="h-full overflow-y-auto p-4 space-y-3">
      <DesignLinks taskId={taskId} approved={approved} taskTitle={taskTitle} />
      <DesignHeader
        revisions={revisions}
        selected={selItem}
        compareRev={compareRev}
        onSelectRev={onSelectRev}
        onSelectCompare={setCompareRev}
        fileCount={cur.artifacts.length}
        changed={cmp.changed}
        added={cmp.added}
        proposedCount={cur.proposed_tasks.length}
        onOpenRun={onOpenRun}
      />
      {cur.approval?.save_to_repo && <DesignSaveStatus key={`${cur.approval.id}:${cur.approval.save_status}`} taskId={taskId} approval={cur.approval} />}
      <div className="flex flex-col md:flex-row gap-3">
        <DesignFileList artifacts={cur.artifacts} dots={dots} thumbs={thumbs} selectedPath={selectedPath} onSelect={setSelectedPath}
          commentCounts={openCommentCounts(diffComments)}
        />
        {artifact ? (
          <DesignViewer
            taskId={taskId}
            revNumber={cur.revision.number}
            artifact={artifact}
            revisionId={cur.revision.id}
            comments={pathComments}
            revNumbers={revNumbers}
            onAddComment={handleAddComment}
            onRemoveComment={handleRemoveComment}
            onReopenComment={handleReopenComment}
            compareRev={compareRev}
            compareArtifact={cmpView?.artifacts.find((a) => a.path === artifact.path)}
          />
        ) : (
          <div className="flex-1 text-sm text-fg-muted">No files in this revision.</div>
        )}
      </div>
      <ProposedTasksTable tasks={cur.proposed_tasks} />
    </div>
  )
}
