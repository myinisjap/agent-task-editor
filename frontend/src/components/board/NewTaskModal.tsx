import { X } from 'lucide-react'
import Icon from '../ui/Icon'
import { useEffect, useRef, useState } from 'react'
import { errMessage } from '../../lib/errMessage'
import { defaultWorkflow } from '../../lib/defaultWorkflow'
import { api, MAX_IMAGE_MB, MAX_REQUEST_MB, TOO_LARGE_MESSAGE } from '../../api/client'
import type { PossibleDuplicate, Repo, Task, TaskTemplate, Workflow } from '../../api/client'
import { useTasksStore } from '../../stores/tasks'
import { PRIORITY_LEVELS } from '../../lib/priority'
import ModalShell from '../shared/ModalShell'
import ConfirmDialog from '../shared/ConfirmDialog'
import MultiSelect from '../shared/MultiSelect'
import { repoLocation } from '../../lib/repoLocation'
import { repoNotReady, repoStatusSuffix } from '../repos/RepoCloneStatus'

type Props = {
  // Optional hint for the initially-selected workflow (e.g. the board's
  // currently active workflow). The modal always lets the user change it;
  // if omitted (or the hinted workflow no longer exists) it falls back to
  // the workflow named "Default", else the alphabetically-first workflow —
  // matching the backend's own default-resolution behavior.
  workflow?: Workflow
  // When set, the modal opens in "Duplicate" mode: title/description/type/
  // priority/repo/workflow are pre-filled from this task, and the heading
  // reads "Duplicate Task". The source task itself is never mutated — this
  // only seeds the form's initial state. Deliberately NOT copied: run
  // history, label history, diff comments, PR link, worktree/git state,
  // subtasks, and attachments (we don't have the source files client-side).
  // The clone always starts fresh via the normal POST /tasks create path,
  // landing on the workflow's starting label.
  source?: Task
  onClose: () => void
}

// sortWorkflowsAlphabetically returns a new array of workflows sorted by
// name (case-insensitive), for consistent dropdown ordering.
function sortWorkflowsAlphabetically(list: Workflow[]): Workflow[] {
  return [...list].sort((a, b) => a.name.localeCompare(b.name))
}

// pickDefaultWorkflowId chooses the initial workflow selection: the hinted
// workflow id if still present, else the server-flagged default
// workflow (see lib/defaultWorkflow).
function pickDefaultWorkflowId(sorted: Workflow[], hintId?: string): string {
  if (hintId && sorted.some((w) => w.id === hintId)) return hintId
  return defaultWorkflow(sorted)?.id ?? ''
}

// toSafePreviewSrc guards the attachment-preview <img src>: every value in
// `attachmentPreviews` is created by this component itself via
// `URL.createObjectURL(file)` (see `handleFilesSelected` below) and is never
// derived from user text, a server response, or file *contents* — so it's
// not attacker-controllable HTML/script. Even so, CodeQL's js/xss-through-dom
// query flags the `<input type="file">` -> `URL.createObjectURL` -> `<img
// src>` flow because a plain string check (e.g. `src.startsWith('blob:') ?
// src : ''`) still returns the *same* tainted value on the "safe" branch, so
// its dataflow analysis doesn't treat that as breaking the taint.
//
// To produce a value CodeQL's taint tracking actually recognizes as
// sanitized, re-derive the URL from the browser's own `URL` parser instead
// of handing the original string back: we parse `src`, hard-reject anything
// whose protocol isn't literally `blob:`, and rebuild the final string from
// a hardcoded `blob:` scheme plus the parsed pathname rather than returning
// the parsed object's own `.href`/`.toString()` (still a pass-through of
// the input as far as static dataflow analysis is concerned).
function toSafePreviewSrc(src: string): string {
  try {
    const parsed = new URL(src)
    if (parsed.protocol !== 'blob:') return ''
    // Rebuild from a hardcoded scheme + the parsed pathname rather than
    // returning `parsed.href` (still derived from the tainted input),
    // so the final string has no residual dataflow dependency on `src`.
    return `blob:${parsed.pathname}`
  } catch {
    return ''
  }
}

export default function NewTaskModal({ workflow, source, onClose }: Props) {
  const { upsert } = useTasksStore()
  const [repos, setRepos] = useState<Repo[]>([])
  const [title, setTitle] = useState(() => (source ? `${source.title} (copy)` : ''))
  const [description, setDescription] = useState(() => source?.description ?? '')
  const [type, setType] = useState<'feature' | 'bug' | 'chore' | 'spike'>(() => source?.type ?? 'feature')
  const [priority, setPriority] = useState<number>(() => source?.priority ?? 0)
  const [repoId, setRepoId] = useState('')
  const selectedRepoNotReady = repoNotReady(repos.find((r) => r.id === repoId) ?? {})
  const [workflows, setWorkflows] = useState<Workflow[]>([])
  const [workflowId, setWorkflowId] = useState('')
  const [attachments, setAttachments] = useState<File[]>([])
  const [attachmentPreviews, setAttachmentPreviews] = useState<string[]>([])
  const [submitting, setSubmitting] = useState(false)
  const [error, setError] = useState('')
  const [similar, setSimilar] = useState<PossibleDuplicate[]>([])
  const [templates, setTemplates] = useState<TaskTemplate[]>([])
  // Inline (non-modal) replacements for the browser prompt and confirm dialogs: a nested ModalShell
  // would double-register Escape + focus traps.
  const [savingTemplateName, setSavingTemplateName] = useState<string | null>(null)
  const [confirmingDeleteTemplate, setConfirmingDeleteTemplate] = useState(false)
  const [templateError, setTemplateError] = useState('')
  const [templateId, setTemplateId] = useState('')
  // Multi-repo (ADR 0041 stage 4): extra repos the change touches, and optional
  // children created together with the task (one editor row per repo).
  const [relatedRepoIds, setRelatedRepoIds] = useState<string[]>([])
  const [repoNotice, setRepoNotice] = useState('')
  const [confirmClose, setConfirmClose] = useState(false)
  const [createChildren, setCreateChildren] = useState(false)
  const [childDrafts, setChildDrafts] = useState<Record<string, { title: string; description: string }>>({})
  const titleRef = useRef<HTMLInputElement>(null)
  const fileInputRef = useRef<HTMLInputElement>(null)
  // Mirrors `attachmentPreviews` so the unmount-only cleanup effect below can
  // revoke the *current* set of preview URLs without re-subscribing to the
  // array (which would otherwise revoke still-mounted previews on every
  // attach/remove — see issue #350).
  const attachmentPreviewsRef = useRef<string[]>([])

  useEffect(() => {
    // Repos are no longer scoped to a workflow for task creation — a task's
    // workflow is now chosen independently, so show every repo.
    api.repos.list().then((r) => {
      setRepos(r)
      // When duplicating, prefer the source task's repo if it still exists and
      // is ready; otherwise the first ready repo. A repo that is still cloning
      // (or whose clone failed) is never preselected.
      const ready = r.filter((repo) => !repoNotReady(repo))
      const preferred = source && ready.some((repo) => repo.id === source.repo_id) ? source.repo_id : ready[0]?.id
      if (preferred) setRepoId(preferred)
    })
    api.workflows.list().then((w) => {
      const sorted = sortWorkflowsAlphabetically(w)
      setWorkflows(sorted)
      setWorkflowId(pickDefaultWorkflowId(sorted, source?.workflow_id ?? workflow?.id))
    })
    api.templates.list().then(setTemplates).catch(() => {})
    // Initial focus is handled by ModalShell (via titleRef as initialFocusRef).
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [])

  // Deterministic duplicate hint (no model call), debounced; never blocks creating.
  useEffect(() => {
    const q = title.trim()
    if (!repoId || q.length < 3) {
      setSimilar([])
      return
    }
    const ctrl = new AbortController()
    const timer = setTimeout(() => {
      api.tasks
        .similar(repoId, q, ctrl.signal)
        .then(setSimilar)
        .catch(() => {})
    }, 350)
    return () => {
      clearTimeout(timer)
      ctrl.abort()
    }
  }, [title, repoId])

  // Repos the change spans: the primary plus every "Also touches" pick.
  const spanRepoIds = repoId ? [repoId, ...relatedRepoIds] : []
  const childRows = createChildren
    ? spanRepoIds
        .map((id) => ({ id, name: repos.find((r) => r.id === id)?.name ?? id, ...(childDrafts[id] ?? { title: '', description: '' }) }))
    : []
  const childrenToSend = childRows.filter((c) => c.title.trim() !== '')
  const gateLabel = (workflows.find((w) => w.id === workflowId)?.labels ?? [])
    .filter((l) => l.agent_ignore)
    .sort((a, b) => a.sort_order - b.sort_order)[0]
  const noGate = childrenToSend.length > 0 && workflows.length > 0 && !gateLabel

  function changePrimaryRepo(id: string) {
    setRepoId(id)
    if (relatedRepoIds.includes(id)) {
      const name = repos.find((r) => r.id === id)?.name ?? id
      setRepoNotice(`${name} is now the primary repo and was removed from Also touches.`)
    } else {
      setRepoNotice('')
    }
    setRelatedRepoIds((prev) => prev.filter((r) => r !== id))
  }

  function setChildDraft(id: string, patch: Partial<{ title: string; description: string }>) {
    setChildDrafts((prev) => ({ ...prev, [id]: { ...(prev[id] ?? { title: '', description: '' }), ...patch } }))
  }

  function applyTemplate(id: string) {
    setTemplateId(id)
    const tpl = templates.find((t) => t.id === id)
    if (!tpl) return
    setTitle(tpl.title)
    setDescription(tpl.description)
    if (tpl.type === 'feature' || tpl.type === 'bug' || tpl.type === 'chore' || tpl.type === 'spike') {
      setType(tpl.type)
    }
    if (tpl.workflow_id && workflows.some((w) => w.id === tpl.workflow_id)) {
      setWorkflowId(tpl.workflow_id)
    }
  }

  async function saveAsTemplate() {
    const name = (savingTemplateName ?? '').trim()
    if (!name) return
    setTemplateError('')
    try {
      const tpl = await api.templates.create({
        name,
        title: title.trim(),
        description: description.trim(),
        type,
        workflow_id: workflowId || null,
      })
      setTemplates((prev) => [...prev, tpl].sort((a, b) => a.name.localeCompare(b.name)))
      setTemplateId(tpl.id)
      setSavingTemplateName(null)
    } catch (e) {
      setTemplateError(errMessage(e))
    }
  }

  async function deleteTemplate() {
    const tpl = templates.find((t) => t.id === templateId)
    if (!tpl) return
    setTemplateError('')
    try {
      await api.templates.delete(tpl.id)
      setTemplates((prev) => prev.filter((t) => t.id !== tpl.id))
      setTemplateId('')
      setConfirmingDeleteTemplate(false)
    } catch (e) {
      setTemplateError(errMessage(e))
    }
  }

  // Keep the ref in sync with the latest previews so the unmount cleanup
  // below can access them without depending on the array itself.
  useEffect(() => {
    attachmentPreviewsRef.current = attachmentPreviews
  }, [attachmentPreviews])

  // Revoke object URLs when the component unmounts to avoid memory leaks.
  // Empty deps: this must run its cleanup ONLY on unmount, not on every
  // `attachmentPreviews` change, or it would revoke URLs still rendered by
  // the preview <img> elements (see issue #350).
  useEffect(() => {
    return () => {
      attachmentPreviewsRef.current.forEach((url) => URL.revokeObjectURL(url))
    }
  }, [])

  function handleFilesSelected(files: FileList | null) {
    if (!files) return
    const newFiles: File[] = []
    const newPreviews: string[] = []
    for (let i = 0; i < files.length; i++) {
      const f = files[i]
      if (!f.type.startsWith('image/')) continue
      if (f.size > MAX_IMAGE_MB * 1024 * 1024) {
        setError(TOO_LARGE_MESSAGE)
        continue
      }
      newFiles.push(f)
      newPreviews.push(URL.createObjectURL(f))
    }
    setAttachments((prev) => [...prev, ...newFiles])
    setAttachmentPreviews((prev) => [...prev, ...newPreviews])
  }

  function removeAttachment(index: number) {
    URL.revokeObjectURL(attachmentPreviews[index])
    setAttachments((prev) => prev.filter((_, i) => i !== index))
    setAttachmentPreviews((prev) => prev.filter((_, i) => i !== index))
  }

  async function handleSubmit(e: React.FormEvent) {
    e.preventDefault()
    if (!title.trim() || !repoId) return
    setSubmitting(true)
    setError('')
    try {
      const fd = new FormData()
      fd.append('title', title.trim())
      fd.append('description', description.trim())
      fd.append('type', type)
      fd.append('priority', String(priority))
      fd.append('repo_id', repoId)
      if (workflowId) fd.append('workflow_id', workflowId)
      relatedRepoIds.forEach((id) => fd.append('related_repo_ids', id))
      if (childrenToSend.length > 0) {
        fd.append(
          'children',
          JSON.stringify(childrenToSend.map((c) => ({ repo_id: c.id, title: c.title.trim(), description: c.description.trim() }))),
        )
      }
      attachments.forEach((f) => fd.append('attachments', f))

      const task = await api.tasks.create(fd)
      upsert(task)
      onClose()
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e))
      setSubmitting(false)
    }
  }

  function handleDrop(e: React.DragEvent) {
    e.preventDefault()
    handleFilesSelected(e.dataTransfer.files)
  }

  // Something was typed or attached (relative to what a duplicate pre-fills).
  const dirty =
    title.trim() !== (source ? `${source.title} (copy)` : '').trim() ||
    description.trim() !== (source?.description ?? '').trim() ||
    type !== (source?.type ?? 'feature') ||
    priority !== (source?.priority ?? 0) ||
    attachments.length > 0 ||
    Object.values(childDrafts).some((d) => d.title.trim() !== '' || d.description.trim() !== '')
  // Esc, backdrop, × and Cancel all come through here; a successful create
  // calls onClose directly and never asks.
  const requestClose = () => (dirty && !submitting ? setConfirmClose(true) : onClose())

  function handleDragOver(e: React.DragEvent) {
    e.preventDefault()
  }

  return (
    <ModalShell
      onClose={requestClose}
      ariaLabel={source ? 'Duplicate Task' : 'New Task'}
      initialFocusRef={titleRef}
      className="bg-surface-raised border border-border rounded-xl shadow-2xl w-full max-w-md mx-4 max-h-[90vh] flex flex-col"
    >
      <div className="flex items-center justify-between px-5 py-4 border-b border-border">
        <h2 className="text-sm font-semibold text-fg">{source ? 'Duplicate Task' : 'New Task'}</h2>
        <button
          onClick={requestClose}
          className="text-fg-subtle hover:text-fg-muted transition-colors text-lg leading-none"
        >
          ×
        </button>
      </div>

      <form onSubmit={handleSubmit} className="p-5 flex flex-col gap-4 overflow-y-auto overflow-x-hidden">
        {templates.length > 0 && (
          <div className="flex flex-col gap-1.5">
            <label className="text-xs font-medium text-fg-muted">Template</label>
            <div className="flex items-center gap-2">
              <select
                value={templateId}
                onChange={(e) => applyTemplate(e.target.value)}
                className="flex-1 bg-surface-sunken border border-border rounded-lg px-3 py-2 text-sm text-fg focus:outline-none focus:ring-1 focus:ring-accent"
              >
                <option value="">— none —</option>
                {templates.map((t) => (
                  <option key={t.id} value={t.id}>{t.name}</option>
                ))}
              </select>
              {templateId && (
                <button
                  type="button"
                  onClick={() => {
                    setTemplateError('')
                    setConfirmingDeleteTemplate(true)
                  }}
                  className="text-fg-subtle hover:text-danger transition-colors text-sm"
                  title="Delete this template"
                  aria-label="Delete this template"
                >
                  <Icon icon={X} size="sm" />
                </button>
              )}
            </div>
            {confirmingDeleteTemplate && templateId && (
              <div className="flex items-center gap-2 text-xs text-fg-muted" role="group" aria-label="Confirm delete template">
                <span className="flex-1">
                  Delete template &quot;{templates.find((t) => t.id === templateId)?.name}&quot;? This can&apos;t be undone.
                </span>
                <button type="button" onClick={deleteTemplate} className="px-2 py-1 rounded bg-danger-solid text-on-accent hover:bg-danger-solid/90">
                  Delete
                </button>
                <button type="button" onClick={() => setConfirmingDeleteTemplate(false)} className="px-2 py-1 text-fg-muted hover:text-fg">
                  Keep
                </button>
              </div>
            )}
          </div>
        )}

        <div className="flex flex-col gap-1.5">
          <label className="text-xs font-medium text-fg-muted">Title</label>
          <input
            ref={titleRef}
            value={title}
            onChange={(e) => setTitle(e.target.value)}
            placeholder="Short task description"
            required
            className="bg-surface-sunken border border-border rounded-lg px-3 py-2 text-sm text-fg placeholder-slate-600 focus:outline-none focus:ring-1 focus:ring-accent"
          />
          {similar.length > 0 && (
            <p className="text-xs text-fg-muted" data-testid="similar-tasks">
              Possibly the same as:{' '}
              {similar.map((s, i) => (
                <span key={s.id}>
                  {i > 0 && ', '}
                  <a href={`/tasks/${s.id}`} target="_blank" rel="noreferrer" className="text-accent-fg hover:underline">
                    {s.title}
                  </a>
                </span>
              ))}
            </p>
          )}
        </div>

        <div className="flex flex-col gap-1.5">
          <label className="text-xs font-medium text-fg-muted">Description</label>
          <textarea
            value={description}
            onChange={(e) => setDescription(e.target.value)}
            placeholder="Additional context for the agent (optional)"
            rows={3}
            className="bg-surface-sunken border border-border rounded-lg px-3 py-2 text-sm text-fg placeholder-slate-600 focus:outline-none focus:ring-1 focus:ring-accent resize-none"
          />
        </div>

        <div className="flex flex-wrap gap-3">
          <div className="flex flex-col gap-1.5 flex-1 min-w-[45%]">
            <label className="text-xs font-medium text-fg-muted">Type</label>
            <select
              value={type}
              onChange={(e) => setType(e.target.value as typeof type)}
              className="w-full min-w-0 bg-surface-sunken border border-border rounded-lg px-3 py-2 text-sm text-fg focus:outline-none focus:ring-1 focus:ring-accent"
            >
              <option value="feature">Feature</option>
              <option value="bug">Bug</option>
              <option value="chore">Chore</option>
              <option value="spike">Spike</option>
            </select>
          </div>

          <div className="flex flex-col gap-1.5 flex-1 min-w-[45%]">
            <label className="text-xs font-medium text-fg-muted">Priority</label>
            <select
              value={priority}
              onChange={(e) => setPriority(Number(e.target.value))}
              className="w-full min-w-0 bg-surface-sunken border border-border rounded-lg px-3 py-2 text-sm text-fg focus:outline-none focus:ring-1 focus:ring-accent"
            >
              {PRIORITY_LEVELS.map((p) => (
                <option key={p.value} value={p.value}>{p.label}</option>
              ))}
            </select>
          </div>

          <div className="flex flex-col gap-1.5 flex-1 min-w-[45%]">
            <label className="text-xs font-medium text-fg-muted">Repo</label>
            {repos.length === 0 ? (
              <div className="text-xs text-fg-subtle py-2">No repos configured</div>
            ) : (
              <select
                data-testid="new-task-repo-select"
                value={repoId}
                onChange={(e) => changePrimaryRepo(e.target.value)}
                className="w-full min-w-0 bg-surface-sunken border border-border rounded-lg px-3 py-2 text-sm text-fg focus:outline-none focus:ring-1 focus:ring-accent"
              >
                {repoId === '' && <option value="" disabled>Select a repo…</option>}
                {repos.map((r) => (
                  <option key={r.id} value={r.id}>{r.name}{repoStatusSuffix(r)}</option>
                ))}
              </select>
            )}
            {selectedRepoNotReady && (
              <p role="status" className="text-xs text-warning" data-testid="new-task-repo-not-ready">
                Tasks on this repo won&apos;t start until the clone succeeds.
              </p>
            )}
          </div>

          <div className="flex flex-col gap-1.5 flex-1 min-w-[45%]">
            <label className="text-xs font-medium text-fg-muted">Workflow</label>
            {workflows.length === 0 ? (
              <div className="text-xs text-fg-subtle py-2">No workflows configured</div>
            ) : (
              <select
                data-testid="new-task-workflow-select"
                value={workflowId}
                onChange={(e) => setWorkflowId(e.target.value)}
                className="w-full min-w-0 bg-surface-sunken border border-border rounded-lg px-3 py-2 text-sm text-fg focus:outline-none focus:ring-1 focus:ring-accent"
              >
                {workflows.map((w) => (
                  <option key={w.id} value={w.id}>{w.name}</option>
                ))}
              </select>
            )}
          </div>
        </div>

        {repos.length > 1 && (
          <div className="flex flex-col gap-1.5" data-testid="new-task-related-repos">
            <MultiSelect
              label="Also touches"
              placeholder="Add repos…"
              noMatchText={(q) => `No repos match "${q}"`}
              options={repos
                .filter((r) => r.id !== repoId)
                .map((r) => ({ value: r.id, label: r.name + repoStatusSuffix(r), description: repoLocation(r) }))}
              value={relatedRepoIds}
              onChange={(ids) => {
                setRepoNotice('')
                setRelatedRepoIds(ids)
              }}
              testId="new-task-related"
            />
            {repoNotice && (
              <p role="status" className="text-xs text-info" data-testid="new-task-repo-notice">
                {repoNotice}
              </p>
            )}
            {relatedRepoIds.length > 0 && (
              <>
                <p className="text-xs text-fg-subtle">
                  The planning agent is told this change spans these repos and creates one child task per repo.
                </p>
                <label className="flex items-center gap-1.5 text-xs text-fg">
                  <input
                    type="checkbox"
                    checked={createChildren}
                    onChange={(e) => setCreateChildren(e.target.checked)}
                    data-testid="new-task-create-children"
                  />
                  Create child tasks now
                </label>
              </>
            )}
            {createChildren && relatedRepoIds.length > 0 && (
              <div className="flex flex-col gap-2">
                {childRows.map((c) => (
                  <div key={c.id} className="flex flex-col gap-1 border border-border rounded-lg p-2" data-testid={`new-task-child-${c.id}`}>
                    <span className="text-xs font-medium text-fg-muted">{c.name}</span>
                    <input
                      aria-label={`Child title for ${c.name}`}
                      value={c.title}
                      onChange={(e) => setChildDraft(c.id, { title: e.target.value })}
                      placeholder="Child title (leave empty to let the planner decide)"
                      className="bg-surface-sunken border border-border rounded px-2 py-1 text-xs text-fg"
                    />
                    <textarea
                      aria-label={`Child description for ${c.name}`}
                      value={c.description}
                      onChange={(e) => setChildDraft(c.id, { description: e.target.value })}
                      placeholder="Description (optional)"
                      rows={2}
                      className="bg-surface-sunken border border-border rounded px-2 py-1 text-xs text-fg resize-none"
                    />
                  </div>
                ))}
              </div>
            )}
            {childrenToSend.length > 0 && !noGate && (
              <p role="status" className="text-xs text-amber-400" data-testid="new-task-children-warning">
                Children land on “{gateLabel?.name}”. Moving one to an agent column starts an agent in that child&apos;s repo (using that repo&apos;s own verify). The parent waits for all children.
              </p>
            )}
            {noGate && (
              <p role="alert" className="text-xs text-danger" data-testid="new-task-children-nogate">
                This workflow has no human-gate (agent_ignore) label for the children to land on; pick another workflow or clear the child titles.
              </p>
            )}
          </div>
        )}

        {/* Image Attachments */}
        <div className="flex flex-col gap-1.5">
          <label className="text-xs font-medium text-fg-muted">Attachments</label>
          <div
            className="border border-dashed border-border rounded-lg p-3 text-center cursor-pointer hover:border-slate-500 transition-colors"
            onClick={() => fileInputRef.current?.click()}
            onDrop={handleDrop}
            onDragOver={handleDragOver}
          >
            <p className="text-xs text-fg-subtle">
              Click or drag &amp; drop images here
            </p>
            <p className="text-xs text-slate-700 mt-0.5">
              PNG, JPG, GIF, WebP — max {MAX_IMAGE_MB} MB each ({MAX_REQUEST_MB} MB per task); larger than 2000x2000px is resized automatically
            </p>
          </div>
          <input
            ref={fileInputRef}
            type="file"
            accept="image/*"
            multiple
            className="hidden"
            onChange={(e) => handleFilesSelected(e.target.files)}
          />

          {attachmentPreviews.length > 0 && (
            <div className="flex flex-wrap gap-2 mt-1">
              {attachmentPreviews.map((src, i) => {
                // `safeSrc` is re-derived via the browser's URL parser and
                // strictly limited to the `blob:` scheme in `toSafePreviewSrc`
                // above (see that function's comment for why this is safe
                // despite CodeQL treating `<input type="file">` as a tainted
                // source that reaches this `<img src>` sink).
                const safeSrc = toSafePreviewSrc(src) // codeql[js/xss-through-dom] blob: URL created locally via URL.createObjectURL, never attacker-controlled HTML/script; see toSafePreviewSrc above
                return (
                  <div key={i} className="relative group">
                    <img
                      src={safeSrc}
                      alt={attachments[i]?.name}
                      className="w-16 h-16 object-cover rounded border border-border"
                    />
                    <button
                      type="button"
                      onClick={() => removeAttachment(i)}
                      className="absolute -top-1 -right-1 w-4 h-4 bg-danger-solid hover:bg-danger-solid/90 rounded-full text-on-accent text-xs flex items-center justify-center opacity-0 group-hover:opacity-100 transition-opacity"
                      title="Remove"
                    >
                      ×
                    </button>
                    <p className="text-xs text-fg-subtle mt-0.5 truncate w-16 text-center">{attachments[i]?.name}</p>
                  </div>
                )
              })}
            </div>
          )}
        </div>

        {error && <p className="text-xs text-danger">{error}</p>}

        {savingTemplateName !== null && (
          <div className="flex items-center gap-2">
            <input
              autoFocus
              aria-label="Template name"
              placeholder="Template name"
              value={savingTemplateName}
              onChange={(e) => setSavingTemplateName(e.target.value)}
              onKeyDown={(e) => {
                if (e.key === 'Enter') {
                  e.preventDefault()
                  void saveAsTemplate()
                } else if (e.key === 'Escape') {
                  // Cancel just this row; keep the native event from reaching
                  // ModalShell's window-level Escape handler (which would close the modal).
                  e.nativeEvent.stopPropagation()
                  setSavingTemplateName(null)
                }
              }}
              className="flex-1 bg-surface-sunken border border-border rounded-lg px-3 py-1.5 text-sm text-fg focus:outline-none focus:ring-1 focus:ring-accent"
            />
            <button
              type="button"
              onClick={() => void saveAsTemplate()}
              disabled={!savingTemplateName.trim()}
              className="px-3 py-1.5 text-sm bg-accent hover:bg-accent/90 disabled:opacity-50 text-on-accent rounded-lg"
            >
              Save
            </button>
            <button type="button" onClick={() => setSavingTemplateName(null)} className="px-3 py-1.5 text-sm text-fg-muted hover:text-fg">
              Cancel
            </button>
          </div>
        )}
        {templateError && <p role="alert" className="text-xs text-danger">{templateError}</p>}

        <div className="flex items-center gap-2 pt-1">
          <button
            type="button"
            onClick={() => {
              setTemplateError('')
              setSavingTemplateName('')
            }}
            disabled={!title.trim()}
            className="px-3 py-1.5 text-sm text-fg-muted hover:text-fg disabled:opacity-50 disabled:cursor-not-allowed transition-colors"
            title="Save the current title/description/type as a reusable template"
          >
            Save as template
          </button>
          <div className="flex-1" />
          <button
            type="button"
            onClick={requestClose}
            className="px-3 py-1.5 text-sm text-fg-muted hover:text-fg transition-colors"
          >
            Cancel
          </button>
          <button
            type="submit"
            disabled={submitting || !title.trim() || !repoId || noGate}
            className="px-4 py-1.5 text-sm bg-accent hover:bg-accent/90 disabled:opacity-50 disabled:cursor-not-allowed text-on-accent rounded-lg transition-colors"
          >
            {submitting ? 'Creating…' : 'Create'}
          </button>
        </div>
      </form>
      {confirmClose && (
        <ConfirmDialog
          destructive
          title="Discard this task?"
          confirmLabel="Discard"
          cancelLabel="Keep editing"
          onCancel={() => setConfirmClose(false)}
          onConfirm={onClose}
        >
          <p>What you typed or attached is not saved and will be lost.</p>
        </ConfirmDialog>
      )}
    </ModalShell>
  )
}