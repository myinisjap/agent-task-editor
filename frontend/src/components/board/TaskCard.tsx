import { Archive, ArchiveRestore, Ban, Check, CircleDollarSign, Copy, CornerDownRight, GitFork, Hourglass, ListTree, Lock, Pause, Pencil, Play, RefreshCw, Trash2, TriangleAlert } from 'lucide-react'
import { memo, useEffect, useRef, useState } from 'react'
import { useNavigate } from 'react-router-dom'
import { useDraggable } from '@dnd-kit/core'
import { CSS } from '@dnd-kit/utilities'
import type { Task, TaskRow } from '../../api/client'
import { api, hasFullText } from '../../api/client'
import { useTasksStore } from '../../stores/tasks'
import { showError, showUndoToast } from '../../stores/toast'
import { errMessage } from '../../lib/errMessage'
import { useReposStore } from '../../stores/repos'
import { Badge, Icon } from '../ui'
import GitStateBadge from './GitStateBadge'
import { prReviewBadge } from '../../lib/prReview'
import SideEffectBadge from '../shared/SideEffectBadge'
import AutoMergeBadge from '../shared/AutoMergeBadge'
import MergeOrderBadge from '../shared/MergeOrderBadge'
import { PRIORITY_LEVELS, priorityLabel, toPriority, type PriorityValue } from '../../lib/priority'
import { useNeedsMeStore } from '../../stores/needsMe'
import { useWorkflowStore } from '../../stores/workflow'
import { needsMeReasonLabel } from '../../lib/needsMe'
import { escalationInfo } from '../../lib/escalation'
import { blockReasonLabel, isTransientBlockReason } from '../../lib/blockReason'
import { formatRelativeCountdown } from '../../lib/format'

const TYPE_COLORS: Record<string, string> = {
  feature: 'bg-blue-900 text-blue-300',
  bug:     'bg-red-900 text-danger',
  chore:   'bg-border text-fg-muted',
  spike:   'bg-purple-900 text-purple-300',
}

const TASK_TYPES = ['feature', 'bug', 'chore', 'spike']

function TaskCard({
  task,
  isRunning,
  isVerifying,
  rateLimitedUntil,
  costWarned,
  onDelete,
  onDuplicate,
  isEditable,
  showColumnLabel,
  selected,
  onToggleSelect,
}: {
  task: TaskRow
  isRunning?: boolean
  /** The run finished but the repo verify command is still running. */
  isVerifying?: boolean
  rateLimitedUntil?: string
  /** True once this task has crossed the cost early-warning threshold (see task.cost_warning WS event) */
  costWarned?: boolean
  onDelete?: (task: TaskRow) => void
  /** When set, renders a "Duplicate task" button that opens a pre-filled New Task modal for this task. */
  onDuplicate?: (task: TaskRow) => void
  isEditable?: boolean
  /** When set, renders a muted column-name badge on the card (used in condensed view) */
  showColumnLabel?: string
  /** Multi-select state for bulk actions; checkbox is shown on hover or while selected */
  selected?: boolean
  onToggleSelect?: (taskId: string, shiftKey: boolean) => void
}) {
  const navigate = useNavigate()
  const designTitle = useTasksStore((s) =>
    task.design_title || (task.design_task_id ? s.tasks.find((t) => t.id === task.design_task_id)?.title : undefined) || 'design')
  const needsMe = useNeedsMeStore((st) => st.byTask[task.id])
  const upsert = useTasksStore((s) => s.upsert)
  const isDesign = useWorkflowStore((s) => s.workflows.find((w) => w.id === task.workflow_id)?.kind === 'design')
  const repoName = useReposStore((s) => s.byId(task.repo_id))?.name
  // A task with any unsatisfied blocker is gated from dispatch; mute it and show
  // a badge so an idle-looking card isn't mysterious.
  const blocked = (task.blocked_by_count ?? 0) > 0
  const isChild = !!task.parent_task_id
  const subtaskTotal = task.subtask_total ?? 0
  const subtaskConflicts = task.subtask_conflicts ?? 0
  const [editing, setEditing] = useState(false)
  const [editTitle, setEditTitle] = useState(task.title)
  const [editDesc, setEditDesc] = useState(task.description ?? '')
  const [editType, setEditType] = useState(task.type)
  const [editPriority, setEditPriority] = useState<PriorityValue>(task.priority ?? 0)
  // The values shown when Edit was clicked; only fields that differ are sent on save.
  const [editBase, setEditBase] = useState({ title: task.title, description: task.description ?? '', type: task.type, priority: (task.priority ?? 0) as number })
  const [saving, setSaving] = useState(false)
  const [saveError, setSaveError] = useState('')
  // True while the full task is being fetched for a card loaded from a summary row.
  const [loadingEdit, setLoadingEdit] = useState(false)
  const editReq = useRef(0)
  useEffect(() => () => { editReq.current++ }, [])
  // Whether editBase.description is the real stored text (never saved over otherwise).
  const [descLoaded, setDescLoaded] = useState(hasFullText(task))

  // The Pause/Archive/Edit/Duplicate/Delete action cluster is visually
  // hover-only (opacity-0 until :hover) to avoid cluttering the card, but a
  // *static* tabIndex={-1} on those buttons would make them permanently
  // keyboard-unreachable — strictly worse than the original bug (invisible
  // but focusable). Instead, track hover/focus in JS (`cardActive`, set via
  // onMouseEnter/Leave + onFocus/Blur on the card below) and use it to
  // drive both the buttons' opacity *and* their tabIndex (0 when visible,
  // -1 when not), so a keyboard user can Tab onto the card, see the buttons
  // become visible, and continue tabbing into them — CSS-only `:hover`/
  // `:focus-within` can't drive `tabIndex` (a DOM attribute, not a style),
  // hence the JS state. Touch devices (which can't hover) always show them
  // via `isTouchDevice`, matching the existing `no-hover:opacity-100` class.
  const [cardActive, setCardActive] = useState(false)
  const [isTouchDevice] = useState(() => {
    if (typeof window === 'undefined' || !window.matchMedia) return false
    return window.matchMedia('(hover: none)').matches
  })
  const controlsVisible = cardActive || isTouchDevice
  const actionTabIndex = controlsVisible ? 0 : -1

  const { attributes, listeners, setNodeRef, transform, isDragging } = useDraggable({
    id: task.id,
    disabled: editing,
  })

  const style = {
    transform: CSS.Translate.toString(transform),
    opacity: isDragging ? 0.4 : 1,
    cursor: editing ? 'default' : isDragging ? 'grabbing' : 'grab',
  }

  const openEdit = (src: TaskRow, withText: boolean) => {
    setEditTitle(src.title)
    setEditBase({ title: src.title, description: src.description ?? '', type: src.type, priority: src.priority ?? 0 })
    setEditDesc(src.description ?? '')
    setEditType(src.type)
    setEditPriority(src.priority ?? 0)
    setDescLoaded(withText)
    setSaveError('')
    setEditing(true)
  }

  const handleEditClick = async (e: React.MouseEvent) => {
    e.stopPropagation()
    if (loadingEdit) return
    if (hasFullText(task)) {
      openEdit(task, true)
      return
    }
    // Summary row: the description is not loaded, so fetch the full task first.
    // Never open the form from a missing description (it would look empty and
    // could be saved over the real one).
    const req = ++editReq.current
    setLoadingEdit(true)
    try {
      const full = await api.tasks.get(task.id)
      if (editReq.current !== req) return
      upsert(full)
      openEdit(full, true)
    } catch (err) {
      if (editReq.current !== req) return
      showError(`Couldn't load task for editing: ${errMessage(err)}`)
    } finally {
      if (editReq.current === req) setLoadingEdit(false)
    }
  }

  const handleCancel = (e: React.MouseEvent) => {
    e.stopPropagation()
    setEditing(false)
    setSaveError('')
  }

  const handleSave = async (e: React.MouseEvent) => {
    e.stopPropagation()
    if (!editTitle.trim()) return
    setSaving(true)
    setSaveError('')
    try {
      const next = { title: editTitle.trim(), description: editDesc.trim(), type: editType, priority: editPriority as number }
      const changes: { title?: string; description?: string; type?: string; priority?: number } = {}
      if (next.title !== editBase.title) changes.title = next.title
      if (descLoaded && next.description !== editBase.description.trim()) changes.description = next.description
      if (next.type !== editBase.type) changes.type = next.type
      if (next.priority !== editBase.priority) changes.priority = next.priority
      if (Object.keys(changes).length === 0) {
        setEditing(false)
        return
      }
      const updated = await api.tasks.update(task.id, changes)
      upsert(updated)
      setEditing(false)
    } catch (err) {
      setSaveError(String(err))
    } finally {
      setSaving(false)
    }
  }

  // While in edit mode, render the edit form inside the card
  if (editing) {
    return (
      <div
        ref={setNodeRef}
        style={{ ...style, cursor: 'default' }}
        className="group bg-surface-sunken border border-indigo-500 rounded-lg p-3 transition-colors select-none"
        onClick={(e) => e.stopPropagation()}
      >
        <div className="flex flex-col gap-2">
          <input
            autoFocus
            value={editTitle}
            onChange={(e) => setEditTitle(e.target.value)}
            onPointerDown={(e) => e.stopPropagation()}
            onClick={(e) => e.stopPropagation()}
            placeholder="Task title"
            className="w-full text-sm bg-border border border-border rounded px-2 py-1.5 text-fg placeholder-slate-500 focus:outline-none focus:border-indigo-400"
          />
          <textarea
            value={editDesc}
            onChange={(e) => setEditDesc(e.target.value)}
            onPointerDown={(e) => e.stopPropagation()}
            onClick={(e) => e.stopPropagation()}
            placeholder="Description (optional)"
            rows={3}
            className="w-full text-xs bg-border border border-border rounded px-2 py-1.5 text-fg placeholder-slate-500 focus:outline-none focus:border-indigo-400 resize-none"
          />
          <select
            value={editType}
            onChange={(e) => setEditType(e.target.value as Task['type'])}
            onPointerDown={(e) => e.stopPropagation()}
            onClick={(e) => e.stopPropagation()}
            className="w-full text-xs bg-border border border-border rounded px-2 py-1.5 text-fg focus:outline-none focus:border-indigo-400"
          >
            {TASK_TYPES.map((t) => (
              <option key={t} value={t}>{t}</option>
            ))}
          </select>
          <select
            value={editPriority}
            onChange={(e) => setEditPriority(toPriority(e.target.value))}
            onPointerDown={(e) => e.stopPropagation()}
            onClick={(e) => e.stopPropagation()}
            className="w-full text-xs bg-border border border-border rounded px-2 py-1.5 text-fg focus:outline-none focus:border-indigo-400"
          >
            {PRIORITY_LEVELS.map((p) => (
              <option key={p.value} value={p.value}>{p.label}</option>
            ))}
          </select>

          {saveError && (
            <p className="text-xs text-danger">{saveError}</p>
          )}

          <div className="flex gap-2 justify-end mt-1">
            <button
              onClick={handleCancel}
              onPointerDown={(e) => e.stopPropagation()}
              disabled={saving}
              className="px-3 py-1 text-xs rounded bg-border hover:bg-slate-600 text-fg-muted disabled:opacity-50 transition-colors"
            >
              Cancel
            </button>
            <button
              onClick={handleSave}
              onPointerDown={(e) => e.stopPropagation()}
              disabled={saving || !editTitle.trim()}
              className="px-3 py-1 text-xs rounded bg-indigo-600 hover:bg-indigo-500 text-white disabled:opacity-50 transition-colors"
            >
              {saving ? 'Saving…' : 'Save'}
            </button>
          </div>
        </div>
      </div>
    )
  }

  // dnd-kit's `attributes` includes `role="button"` + `tabIndex=0` (its
  // `defaultRole`), intended for a single focusable/interactive drag
  // surface. The card renders several real <button>s inside it (Pause/
  // Archive/Edit/Duplicate/Delete below), so applying `role="button"` to the
  // card would nest interactive controls inside an interactive ancestor —
  // invalid ARIA that screen readers flatten (see issue #350). Drop dnd-kit's
  // role/aria-pressed/roledescription from the card (destructured out below)
  // but keep `tabIndex` and the drag *listeners* (pointer/touch/keyboard
  // activation) so the card stays keyboard-focusable, draggable, and
  // Enter-openable — it's just no longer announced as a "button" itself,
  // which is accurate: it's a generic container whose real interactive
  // children (the action buttons) are its accessible controls, plus a
  // click-to-navigate affordance exposed via onClick/onKeyDown+aria-label.
  const { role: _dndRole, 'aria-pressed': _ariaPressed, 'aria-roledescription': _ariaRoleDescription, ...cardAttributes } = attributes

  return (
    <div
      ref={setNodeRef}
      style={style}
      {...listeners}
      {...cardAttributes}
      aria-label={`${task.title} — ${task.label}`}
      onClick={(e) => {
        if (!isDragging) navigate(`/tasks/${task.id}`)
        e.stopPropagation()
      }}
      onKeyDown={(e) => {
        // Enter opens the task; Space is reserved for dnd-kit's
        // pick-up/drop (see TaskBoard's KeyboardSensor keyboardCodes, which
        // restricts drag start/end to Space so the two keys don't collide).
        // Guard on `e.target === e.currentTarget`: this handler is on the
        // card, but React's synthetic onKeyDown bubbles from whichever
        // descendant is actually focused — now that the action buttons are
        // keyboard-reachable (tabIndex 0 while visible, see `cardActive`
        // above), pressing Enter on e.g. the focused Delete button must
        // trigger *that button's* own click, not hijack the keypress to
        // navigate away instead (which previously masked this bug, since
        // the buttons were never reachable to begin with — see issue #350).
        if (e.key === 'Enter' && e.target === e.currentTarget) {
          e.preventDefault()
          navigate(`/tasks/${task.id}`)
        }
      }}
      onMouseEnter={() => setCardActive(true)}
      onMouseLeave={() => setCardActive(false)}
      onFocus={() => setCardActive(true)}
      onBlur={(e) => {
        // React's onBlur fires (via the underlying focusout) for every
        // focus change within the card, including moving focus from the
        // card itself onto one of its own action buttons — only treat this
        // as "left the card" once focus actually moves outside it, or the
        // buttons would flicker `tabIndex={-1}` right as the user tries to
        // Tab into them.
        if (!e.currentTarget.contains(e.relatedTarget)) setCardActive(false)
      }}
      className={`group bg-surface-sunken border rounded-lg p-3 hover:border-slate-500 transition-colors select-none ${
        selected ? 'border-indigo-500' : blocked ? 'border-amber-700/60' : 'border-border'
      } ${task.archived || blocked ? 'opacity-60' : ''}`}
    >
      <div className="flex items-start gap-2 mb-1.5">
          {onToggleSelect && (
            <input
              type="checkbox"
              checked={!!selected}
              onChange={() => {}}
              onClick={(e) => {
                e.stopPropagation()
                onToggleSelect(task.id, e.shiftKey)
              }}
              onPointerDown={(e) => e.stopPropagation()}
              className={`mt-0.5 shrink-0 accent-indigo-500 cursor-pointer transition-opacity ${
                selected ? 'opacity-100' : 'opacity-0 group-hover:opacity-100 no-hover:opacity-100'
              }`}
              title="Select for bulk actions"
            />
          )}
          <span
            data-testid="task-card-title"
            className="flex-1 min-w-0 text-sm text-fg font-medium leading-snug line-clamp-3 break-words"
            title={task.title}
          >
            {task.title}
          </span>
          <div className="flex items-center gap-1.5 shrink-0">
          <button
            onClick={async (e) => {
              e.stopPropagation()
              try {
                const prev = !!task.paused
                const updated = await api.tasks.setPaused(task.id, !prev)
                upsert(updated)
                showUndoToast(`${prev ? 'Resumed' : 'Paused'} "${task.title}"`, async () =>
                  upsert(await api.tasks.setPaused(task.id, prev)),
                )
              } catch (err) {
                showError(errMessage(err))
              }
            }}
            onPointerDown={(e) => e.stopPropagation()}
            // Visually hidden until the card is hovered/focused or the
            // device can't hover (touch) — see `controlsVisible` above.
            // tabIndex tracks the same condition dynamically (0 when
            // visible, -1 when not) rather than a permanent -1, so the
            // button stays reachable via keyboard once the card is focused,
            // instead of being unreachable outright (see issue #350).
            tabIndex={actionTabIndex}
            className={`${controlsVisible ? 'opacity-100' : 'opacity-0'} group-hover:opacity-100 no-hover:opacity-100 text-fg-subtle hover:text-warning transition-opacity leading-none`}
            title={task.paused ? 'Resume task' : 'Pause task'}
            aria-label={task.paused ? 'Resume task' : 'Pause task'}
          >
            <Icon icon={task.paused ? Play : Pause} size="md" />
          </button>
          <button
            onClick={async (e) => {
              e.stopPropagation()
              try {
                const prev = !!task.archived
                const updated = await api.tasks.setArchived(task.id, !prev)
                upsert(updated)
                showUndoToast(`${prev ? 'Unarchived' : 'Archived'} "${task.title}"`, async () =>
                  upsert(await api.tasks.setArchived(task.id, prev)),
                )
              } catch (err) {
                showError(errMessage(err))
              }
            }}
            onPointerDown={(e) => e.stopPropagation()}
            tabIndex={actionTabIndex}
            className={`${controlsVisible ? 'opacity-100' : 'opacity-0'} group-hover:opacity-100 no-hover:opacity-100 text-fg-subtle hover:text-accent-fg transition-opacity leading-none`}
            title={task.archived ? 'Unarchive task' : 'Archive task — hide from the board'}
            aria-label={task.archived ? 'Unarchive task' : 'Archive task — hide from the board'}
          >
            <Icon icon={task.archived ? ArchiveRestore : Archive} size="md" />
          </button>
          {isEditable && (
            <button
              onClick={handleEditClick}
              disabled={loadingEdit}
              aria-busy={loadingEdit}
              onPointerDown={(e) => e.stopPropagation()}
              tabIndex={actionTabIndex}
              className={`${controlsVisible ? 'opacity-100' : 'opacity-0'} group-hover:opacity-100 no-hover:opacity-100 text-fg-subtle hover:text-accent-fg transition-opacity leading-none`}
              title="Edit task"
              aria-label="Edit task"
            >
              <Icon icon={Pencil} size="md" />
            </button>
          )}
          {onDuplicate && (
            <button
              onClick={(e) => {
                e.stopPropagation()
                onDuplicate(task)
              }}
              onPointerDown={(e) => e.stopPropagation()}
              tabIndex={actionTabIndex}
              className={`${controlsVisible ? 'opacity-100' : 'opacity-0'} group-hover:opacity-100 no-hover:opacity-100 text-fg-subtle hover:text-accent-fg transition-opacity leading-none`}
              title="Duplicate task"
              aria-label="Duplicate task"
            >
              <Icon icon={Copy} size="md" />
            </button>
          )}
          {onDelete && (
            <button
              onClick={(e) => {
                e.stopPropagation()
                onDelete(task)
              }}
              onPointerDown={(e) => e.stopPropagation()}
              tabIndex={actionTabIndex}
              className={`${controlsVisible ? 'opacity-100' : 'opacity-0'} group-hover:opacity-100 no-hover:opacity-100 text-fg-subtle hover:text-danger transition-opacity leading-none`}
              title="Delete task"
              aria-label="Delete task"
            >
              <Icon icon={Trash2} size="md" />
            </button>
          )}
          </div>
      </div>
      <div data-testid="task-card-badges" className="flex flex-wrap items-center gap-1.5 mb-2 empty:hidden">
          {isChild && (
            <button
              onClick={(e) => { e.stopPropagation(); navigate(`/tasks/${task.parent_task_id}`) }}
              onPointerDown={(e) => e.stopPropagation()}
              className="inline-flex items-center gap-1 text-[10px] px-1.5 py-0.5 rounded border border-accent/30 bg-accent/15 text-accent-fg font-medium hover:bg-accent/25"
              title="Subtask — click to open its parent"
            >
              <Icon icon={CornerDownRight} size="xs" />subtask
            </button>
          )}
          {task.design_task_id && (
            <button
              data-testid="from-design-chip"
              onClick={(e) => { e.stopPropagation(); navigate(`/tasks/${task.design_task_id}`) }}
              onPointerDown={(e) => e.stopPropagation()}
              className="inline-flex items-center max-w-full text-[10px] px-1.5 py-0.5 rounded border border-border bg-surface-2 text-fg-muted font-medium hover:text-fg"
              title={`From design: ${designTitle}`}
            >
              <span className="truncate">From design: {designTitle}</span>
            </button>
          )}
          {isDesign && (
            <Badge size="xs" tone="neutral" data-testid="design-chip">
              Design{task.design_revision_number ? ` · rev ${task.design_revision_number}` : ''}
            </Badge>
          )}
          {(() => {
            const b = prReviewBadge(task)
            if (!b) return null
            return (
              <>
                {task.pr_review?.pr_url && (
                  <a
                    href={task.pr_review.pr_url}
                    target="_blank"
                    rel="noreferrer"
                    onClick={(e) => e.stopPropagation()}
                    className="inline-flex items-center text-[10px] px-1.5 py-0.5 rounded border border-line text-accent-fg hover:bg-surface-sunken"
                    title="Open the pull request under review"
                  >
                    PR #{task.pr_review.pr_number} ↗
                  </a>
                )}
                <Badge size="xs" tone={b.tone} title={b.title}>{b.label}</Badge>
              </>
            )
          })()}
          {isChild && task.merge_status === 'merge_conflict' && (
            <Badge size="xs"
              tone="danger"
              title="Merge-back into the parent's branch conflicted — the parent's agent will resolve it"
            >
              <Icon icon={TriangleAlert} size="xs" />conflict
            </Badge>
          )}
          {isChild && task.merge_status === 'merged' && (
            <Badge size="xs" tone="success" title="Merged back into the parent's branch">
              <Icon icon={Check} size="xs" />merged
            </Badge>
          )}
          {task.foreign_child && (
            <span
              data-testid="repo-chip"
              className="inline-flex items-center gap-1 text-[10px] px-1.5 py-0.5 rounded border border-accent/30 bg-accent/15 text-accent-fg font-medium max-w-[120px]"
              title={`Change-set child in repo ${repoName ?? task.repo_id} — part of a multi-repo task`}
            >
              <Icon icon={GitFork} size="xs" /><span className="truncate">{repoName ?? task.repo_id.slice(0, 8)}</span>
            </span>
          )}
          {subtaskTotal > 0 && (
            <span
              className={`inline-flex items-center gap-1 text-[10px] px-1.5 py-0.5 rounded font-semibold ${subtaskConflicts > 0 ? 'bg-danger-soft text-danger' : 'bg-surface-sunken text-fg-muted'}`}
              title={`${task.subtask_done ?? 0} of ${subtaskTotal} subtasks done${subtaskConflicts > 0 ? `, ${subtaskConflicts} in conflict` : ''}`}
            >
              <Icon icon={ListTree} size="xs" />{task.subtask_done ?? 0}/{subtaskTotal}{subtaskConflicts > 0 && <Icon icon={TriangleAlert} size="xs" />}
            </span>
          )}
          {(task.change_set_repo_count ?? 0) >= 2 && (
            <Badge size="xs" data-testid="repos-badge" title="Multi-repo task: its children span these repos">
              {task.change_set_repo_count} repos
            </Badge>
          )}
          {blocked && (
            <Badge size="xs"
              tone="warning"
              title={`Waiting on ${task.blocked_by_count} unfinished dependency${(task.blocked_by_count ?? 0) === 1 ? '' : ' tasks'} — not dispatched until they finish`}
            >
              <Icon icon={Lock} size="xs" />Blocked by {task.blocked_by_count}
            </Badge>
          )}
          {!!task.priority && (
            <span
              className={`text-[10px] px-1.5 py-0.5 rounded font-semibold ${
                task.priority >= 2
                  ? 'bg-danger-soft text-danger'
                  : task.priority === 1
                    ? 'bg-warning-soft text-warning'
                    : 'bg-border text-fg-muted'
              }`}
              title={`Dispatch priority: ${priorityLabel(task.priority)}`}
            >
              {priorityLabel(task.priority)}
            </span>
          )}
          {task.block_reason ? (
            <Badge size="xs"
              tone="danger"
              title={
                task.block_reason.message +
                (task.block_reason.clears_at && isTransientBlockReason(task.block_reason)
                  ? ` — clears ${formatRelativeCountdown(task.block_reason.clears_at)}`
                  : '')
              }
            >
              <Icon icon={Ban} size="xs" />{blockReasonLabel(task.block_reason)}
              {task.block_reason.clears_at && isTransientBlockReason(task.block_reason)
                ? ` (${formatRelativeCountdown(task.block_reason.clears_at)})`
                : ''}
            </Badge>
          ) : (
            task.queue_position != null && (
              <span
                className="text-[10px] px-1.5 py-0.5 rounded bg-border text-fg-muted font-medium"
                title="Position in the current agent-pickup queue (priority order), waiting for a free worker"
              >
                #{task.queue_position + 1} in queue
              </span>
            )
          )}
          {task.archived && (
            <span
              className="inline-flex items-center gap-1 text-[10px] px-1.5 py-0.5 rounded bg-border text-fg-muted font-semibold"
              title="Task is archived — hidden from the default board view"
            >
              <Icon icon={Archive} size="xs" />Archived
            </span>
          )}
          {task.paused && (
            <Badge size="xs"
              tone="warning"
              title="Task is paused — will not be picked up by an agent"
            >
              <Icon icon={Pause} size="xs" />Paused
            </Badge>
          )}
          {needsMe && (
            <Badge size="xs"
              tone="accent"
              title={needsMeReasonLabel(needsMe.reason, needsMe.escalation_reason)}
            >
              {needsMe.escalation_reason ? escalationInfo(needsMe.escalation_reason).short : 'Needs you'}
            </Badge>
          )}
          {/* Advisory intake-assistant chip; deliberately not part of the needs-you count. */}
          {task.intake_verdict === 'needs_detail' && (
            <Badge size="xs" tone="neutral" title="The intake assistant thinks this task needs more detail">
              needs detail
            </Badge>
          )}
          {isVerifying && !needsMe && (
            <span className="inline-flex items-center gap-1 text-[10px] text-amber-300" title="Running the repo verify command">
              <span className="w-2 h-2 rounded-full bg-amber-400 animate-pulse" />
              Verifying
            </span>
          )}
          {isRunning && !isVerifying && !needsMe && (
            <span className="w-2 h-2 rounded-full bg-emerald-400 animate-pulse" title="Agent running" />
          )}
          {/* The needs-me entry already carries the reason; this is the fallback
              for when the needs-me store hasn't loaded or has no entry. */}
          {!isRunning && !needsMe && task.active_run_status === 'waiting_human' && (
            <Badge size="xs"
              tone="warning"
              title="The agent is waiting for a human to respond"
            >
              Needs you
            </Badge>
          )}
          {rateLimitedUntil && !isRunning && (
            <Badge size="xs"
              tone="warning"
              title={`Rate limited by API. Retrying after ${new Date(rateLimitedUntil).toLocaleTimeString()}`}
            >
              <Icon icon={Pause} size="xs" />API limit
            </Badge>
          )}
          <SideEffectBadge effects={task.side_effects} />
          <AutoMergeBadge autoMerge={task.auto_merge} />
          {costWarned && (
            <Badge size="xs"
              tone="warning"
              title="Cumulative cost has crossed the early-warning threshold of its budget. See GET/PUT /settings/cost-warning for the threshold."
            >
              <Icon icon={CircleDollarSign} size="xs" />Budget warning
            </Badge>
          )}
          {task.next_retry_at && !isRunning && (
            <Badge size="xs"
              tone="warning"
              title={
                task.transient_retry_count
                  ? `Auto-retrying after a transient error (attempt ${task.transient_retry_count}). Next attempt ~${new Date(task.next_retry_at).toLocaleTimeString()}`
                  : `Run was stopped for low memory; next attempt ~${new Date(task.next_retry_at).toLocaleTimeString()}`
              }
            >
              {task.transient_retry_count ? <><Icon icon={RefreshCw} size="xs" />Retrying ({task.transient_retry_count})</> : <><Icon icon={Hourglass} size="xs" />Cooling down</>}
            </Badge>
          )}
      </div>
      {showColumnLabel && (
        <div className="mb-1.5">
          <span className="text-[10px] px-1.5 py-0.5 rounded bg-border text-fg-muted font-medium tracking-wide">
            {showColumnLabel}
          </span>
        </div>
      )}
      <div className="flex items-center gap-2">
        <span className={`text-xs px-1.5 py-0.5 rounded font-medium ${TYPE_COLORS[task.type] ?? TYPE_COLORS.feature}`}>
          {task.type}
        </span>
        <span className="text-xs text-fg-subtle truncate">{task.id.slice(0, 8)}</span>
        <GitStateBadge branch={task.branch} gitState={task.git_state} prMergeable={task.pr_mergeable} />
        <MergeOrderBadge task={task} />
        {repoName && (
          <span className="text-xs text-fg-muted truncate max-w-[80px] ml-auto" title={repoName}>
            {repoName}
          </span>
        )}
      </div>
    </div>
  )
}

// Board renders can involve hundreds of cards; memoize so an unrelated
// tasks-store change (a different task's upsert) doesn't re-run useDraggable
// / useReposStore for every card. Effective when zustand's upsert() replaces
// only the changed task's array entry, leaving unaffected tasks' object
// identity intact — see TaskColumn/TaskBoard for the narrowed selectors that
// make this worthwhile.
export default memo(TaskCard)
