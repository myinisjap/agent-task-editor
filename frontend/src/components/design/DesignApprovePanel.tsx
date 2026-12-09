import { useCallback, useEffect, useMemo, useState } from 'react'
import { api, type DesignApproval, type DesignView } from '../../api/client'
import { useReposStore } from '../../stores/repos'
import { useTasksStore } from '../../stores/tasks'
import { showToast } from '../../stores/toast'
import { useWorkflowStore } from '../../stores/workflow'
import ModalShell from '../shared/ModalShell'
import { Badge, Button, controlClasses } from '../ui'
import {
  buildRequest, canApprove, cancelPending, confirmPending, explainLine,
  effectiveRepos, initialSelection, retick, singleRepo, startsNow, untick, validateSavePath, type Selection,
} from './approvalModel'
import { approveDesign } from './designApproveApi'
import { useProposedTaskDrafts } from './proposedTaskDrafts'

const NO_TASKS: DesignView['proposed_tasks'] = []

export default function DesignApprovePanel({
  taskId, workflowId, variant, onClose, onApproved,
}: {
  taskId: string
  workflowId: string
  variant: 'desktop' | 'tablet' | 'phone'
  onClose: () => void
  onApproved?: (a: DesignApproval) => void
}) {
  const [view, setView] = useState<DesignView | null>(null)
  const [loadErr, setLoadErr] = useState<string | null>(null)
  const [sel, setSel] = useState<Selection>({ included: new Set(), dropped: new Map(), pending: null })
  const [cascadeNote, setCascadeNote] = useState('')
  const [editing, setEditing] = useState<Set<number>>(new Set())
  const [wfId, setWfId] = useState('')
  const [label, setLabel] = useState('')
  const [note, setNote] = useState('')
  const [submitting, setSubmitting] = useState(false)
  const [submitErr, setSubmitErr] = useState<string | null>(null)
  const [saveOn, setSaveOn] = useState(false)
  const [savePath, setSavePath] = useState('')
  const [saveMode, setSaveMode] = useState<'own_pr' | 'first_task'>('own_pr')

  const workflows = useWorkflowStore((s) => s.workflows)
  const repos = useReposStore((s) => s.repos)
  const storeRepoId = useTasksStore((s) => s.tasks.find((t) => t.id === taskId)?.repo_id)
  const [fetchedRepoId, setFetchedRepoId] = useState<string | undefined>()
  const designRepoId = storeRepoId || fetchedRepoId
  useEffect(() => {
    if (storeRepoId) return
    let live = true
    api.tasks.get(taskId).then(
      (t) => { if (live) setFetchedRepoId(t.repo_id) },
      () => { /* chips fall back to "this repo" */ },
    )
    return () => { live = false }
  }, [taskId, storeRepoId])

  const load = useCallback(() => {
    setLoadErr(null)
    api.design.get(taskId).then(
      (v) => {
        setView(v)
        setSel(initialSelection(v.proposed_tasks ?? []))
      },
      (e) => setLoadErr(e instanceof Error ? e.message : String(e)),
    )
  }, [taskId])
  useEffect(load, [load])
  useEffect(() => {
    if (useWorkflowStore.getState().workflows.length === 0) void useWorkflowStore.getState().fetch()
    if (useReposStore.getState().repos.length === 0) void useReposStore.getState().fetch?.()
  }, [])

  const tasks = view?.proposed_tasks ?? NO_TASKS
  const { drafts, setDraft, clear, staleWarning } = useProposedTaskDrafts(taskId, view?.revision.number, tasks)

  const buildWfs = useMemo(() => workflows.filter((w) => (w.kind ?? 'build') === 'build'), [workflows])
  const designWf = workflows.find((w) => w.id === workflowId)

  const pickLabel = useCallback((wid: string): string => {
    const w = buildWfs.find((x) => x.id === wid)
    const opts = (w?.labels ?? []).filter((l) => !l.is_terminal).map((l) => l.name)
    const want = designWf?.design_target_label
    if (want && opts.includes(want)) return want
    if (opts.includes('work')) return 'work'
    return opts[0] ?? ''
  }, [buildWfs, designWf])

  useEffect(() => {
    if (buildWfs.length === 0 || buildWfs.some((w) => w.id === wfId)) return
    const t = designWf?.design_target_workflow_id
    const id = t && buildWfs.some((w) => w.id === t) ? t : buildWfs[0].id
    setWfId(id)
    setLabel(pickLabel(id))
  }, [buildWfs, wfId, designWf, pickLabel])

  const wf = buildWfs.find((w) => w.id === wfId)
  const labelOpts = (wf?.labels ?? []).filter((l) => !l.is_terminal)
  const repoName = (id: string) => repos.find((r) => r.id === id)?.name ?? id
  // Repo choices: the design repo plus every repo a proposed task names. A related
  // repo that no proposed task references is not listed: the API does not expose
  // the design task's full related set to the panel (follow-up).
  const repoOptions = useMemo(() => {
    const ids = new Set<string>()
    if (designRepoId) ids.add(designRepoId)
    for (const t of tasks) {
      if (t.repo_id) ids.add(t.repo_id)
      for (const r of t.related_repo_ids ?? []) ids.add(r)
    }
    return [...ids]
  }, [designRepoId, tasks])

  const toggle = (ordinal: number, on: boolean) => {
    if (on) {
      setSel((s) => retick(s, tasks, ordinal))
      setCascadeNote('')
    } else {
      const r = untick(sel, tasks, ordinal)
      setSel(r.sel)
      setCascadeNote(r.note)
    }
  }

  const phone = variant === 'phone'
  const shell = (body: React.ReactNode) => (
    <ModalShell
      onClose={onClose}
      ariaLabel="Approve design"
      testId="design-approve-panel"
      overlayClassName="fixed inset-0 z-50 bg-black/40"
      className={
        phone
          ? 'fixed inset-x-0 bottom-0 max-h-[90vh] rounded-t-lg bg-surface flex flex-col shadow-xl'
          : 'fixed inset-y-0 right-0 w-full max-w-[560px] bg-surface flex flex-col shadow-xl'
      }
    >
      {body}
    </ModalShell>
  )

  if (!view) {
    return shell(
      <div className="p-4 text-sm">
        <div className="flex justify-end"><Button size="sm" onClick={onClose}>Close</Button></div>
        {loadErr ? (
          <div role="alert" className="space-y-2">
            <p className="text-danger">{loadErr}</p>
            <Button size="sm" onClick={load}>Retry</Button>
          </div>
        ) : (
          <p className="text-fg-muted">Loading…</p>
        )}
      </div>,
    )
  }

  const included = tasks.filter((t) => sel.included.has(t.ordinal))
  const n = included.length
  const alreadyApproved = !!view.approval
  const ok = canApprove(sel, tasks)
  const oneRepo = singleRepo(tasks, sel, designRepoId)
  const mode = saveMode === 'first_task' && oneRepo ? 'first_task' : 'own_pr'
  const firstTask = included[0]
const saveErr = saveOn ? validateSavePath(savePath) : null
    const disabled = !ok || !!saveErr || submitting || !wfId || !label || alreadyApproved

  const submit = async () => {
    setSubmitting(true)
    setSubmitErr(null)
    try {
      const body = buildRequest({ revision: view.revision.number, sel, tasks, drafts, workflowId: wfId, label, note, save: { enabled: saveOn, path: savePath, mode } })
      const a = await approveDesign(taskId, body)
      showToast(`Approved. ${n} task${n === 1 ? '' : 's'} created in ${wf?.name ?? 'workflow'}. Design moved to approved.`)
      clear()
      onApproved?.(a)
      onClose()
    } catch (e) {
      const msg = e instanceof Error ? e.message : String(e)
      const status = (e as { status?: number }).status
      setSubmitErr(status === 409 ? `${msg}. Reload: the design changed or moved` : msg)
      setSubmitting(false)
    }
  }

  const titleOf = (t: (typeof tasks)[number]) => drafts[t.ordinal]?.title ?? t.title

  return shell(
    <>
      <div className="flex items-center justify-between border-b border-border px-4 py-3">
        <h2 className="text-base font-semibold">Approve design · Rev {view.revision.number}</h2>
        <Button size="sm" variant="secondary" onClick={onClose}>Close</Button>
      </div>
      <div className="flex-1 overflow-y-auto px-4 py-3 space-y-5 text-sm">
        {alreadyApproved && <p className="text-fg-muted">Already approved</p>}
        {staleWarning && <p role="status" className="text-warning">{staleWarning}</p>}

        <section>
          <h3 className="font-semibold mb-2">Tasks to create</h3>
          {tasks.length === 0 && (
            // TODO: adding tasks by hand is out of scope for this panel.
            <p className="text-fg-muted">This revision has no proposed tasks. Approving creates no tasks.</p>
          )}
          <ul className="space-y-2">
            {tasks.map((t) => {
              const on = sel.included.has(t.ordinal)
              const droppedDeps = [...(sel.dropped.get(t.ordinal) ?? [])]
              const isEditing = editing.has(t.ordinal)
              const pend = sel.pending?.ordinal === t.ordinal ? sel.pending : null
              const eff = effectiveRepos(t, drafts[t.ordinal]?.repo_id, designRepoId)
              return (
                <li key={t.ordinal} data-testid="approve-task-row" className="rounded border border-border p-2 space-y-1">
                  <div className="flex items-start gap-2">
                    <input
                      type="checkbox"
                      id={`approve-t${t.ordinal}`}
                      checked={on}
                      onChange={(e) => toggle(t.ordinal, e.target.checked)}
                      aria-label={`T${t.ordinal} ${titleOf(t)}`}
                      className="mt-1"
                    />
                    <span className="flex-1 min-w-0">
                      <span className="font-mono text-xs text-fg-muted mr-1">T{t.ordinal}</span>
                      <span className={on ? '' : 'line-through text-fg-muted'}>{titleOf(t)}</span>
                    </span>
                    <Button
                      size="sm"
                      variant="secondary"
                      onClick={() => setEditing((s) => { const x = new Set(s); if (x.has(t.ordinal)) x.delete(t.ordinal); else x.add(t.ordinal); return x })}
                    >
                      {isEditing ? 'Done' : 'Edit'}
                    </Button>
                  </div>
                  <div className="flex flex-wrap gap-1 items-center text-xs text-fg-muted pl-6">
                    <Badge>{eff.repo ? repoName(eff.repo) : 'this repo'}</Badge>
                    {eff.related.length > 0 && (
                      <Badge>Also touches: {eff.related.map(repoName).join(', ')}</Badge>
                    )}
                    <span>{t.phase}</span>
                    <span>· {t.depends_on.length ? `after ${t.depends_on.map((d) => `T${d}`).join(', ')}` : 'no deps'}</span>
                    {on && (startsNow(t, sel)
                      ? <Badge tone="success">starts now</Badge>
                      : <Badge tone="warning">waits</Badge>)}
                  </div>
                  {on && droppedDeps.length > 0 && (
                    <p className="text-xs text-warning pl-6">
                      Starts without {droppedDeps.map((d) => `T${d}`).join(', ')} (not created). That dependency is dropped.
                    </p>
                  )}
                  {pend && (
                    <div className="pl-6 text-xs space-y-1" data-testid="approve-pending">
                      <p>
                        T{t.ordinal} depends on {pend.missing.map((d) => `T${d}`).join(', ')}, which won't be created.
                      </p>
                      <div className="flex gap-2">
                        <Button size="sm" variant="primary" onClick={() => {
                          const r = confirmPending(sel)
                          setSel(r.sel)
                          setCascadeNote(r.note)
                        }}>
                          Start without {pend.missing.map((d) => `T${d}`).join(', ')}
                        </Button>
                        <Button size="sm" onClick={() => setSel(cancelPending(sel))}>Cancel</Button>
                      </div>
                    </div>
                  )}
                  {isEditing && (
                    <div className="pl-6 space-y-1">
                      <input
                        className={controlClasses}
                        aria-label={`Title for T${t.ordinal}`}
                        value={titleOf(t)}
                        onChange={(e) => setDraft(t.ordinal, { title: e.target.value })}
                      />
                      <textarea
                        className={controlClasses}
                        rows={3}
                        aria-label={`Description for T${t.ordinal}`}
                        value={drafts[t.ordinal]?.description ?? t.description}
                        onChange={(e) => setDraft(t.ordinal, { description: e.target.value })}
                      />
                      <select
                        className={controlClasses}
                        aria-label={`Repo for T${t.ordinal}`}
                        value={eff.repo ?? ''}
                        disabled={repoOptions.length < 2}
                        onChange={(e) => setDraft(t.ordinal, { repo_id: e.target.value })}
                      >
                        {eff.repo === null && <option value="">this repo</option>}
                        {repoOptions.map((id) => <option key={id} value={id}>{repoName(id)}</option>)}
                      </select>
                      {eff.related.length > 0 && (
                        <p className="text-xs text-fg-muted">To split this task, use Request changes.</p>
                      )}
                    </div>
                  )}
                </li>
              )
            })}
          </ul>
          <p aria-live="polite" data-testid="approve-cascade-note" className="mt-2 text-xs text-fg-muted">{cascadeNote}</p>
        </section>

        <section className="space-y-2">
          <h3 className="font-semibold">Send to</h3>
          <label className="block">
            <span className="block text-xs text-fg-muted">Workflow</span>
            <select
              className={controlClasses}
              value={wfId}
              onChange={(e) => { setWfId(e.target.value); setLabel(pickLabel(e.target.value)) }}
            >
              {buildWfs.map((w) => <option key={w.id} value={w.id}>{w.name}</option>)}
            </select>
          </label>
          <label className="block">
            <span className="block text-xs text-fg-muted">Start label</span>
            <select className={controlClasses} value={label} onChange={(e) => setLabel(e.target.value)}>
              {labelOpts.map((l) => <option key={l.name} value={l.name}>{l.name}</option>)}
            </select>
          </label>
          <p data-testid="approve-explain" className="text-xs text-fg-muted">
            {explainLine(sel, tasks, label, wf?.name ?? '')}
          </p>
        </section>

        <section>
          <h3 className="font-semibold mb-1">Keep the design</h3>
          <label className="flex items-center gap-2">
            <input
              type="checkbox"
              checked={saveOn}
              onChange={(e) => {
                setSaveOn(e.target.checked)
                if (e.target.checked && !savePath) setSavePath(view.save_default_path ?? '')
              }}
            />
            Save design to repo
          </label>
          {saveOn && (
            <div className="mt-2 space-y-2 pl-6">
              <label className="block">
                <span className="block text-xs text-fg-muted">Path in the repo</span>
                <input
                  className={controlClasses}
                  aria-label="Save path"
                  value={savePath}
                  onChange={(e) => setSavePath(e.target.value)}
                />
              </label>
              {saveErr && <p role="alert" className="text-xs text-danger">{saveErr}</p>}
              <fieldset className="space-y-1 text-xs">
                <label className="flex items-center gap-2">
                  <input type="radio" name="save-mode" checked={mode === 'own_pr'} onChange={() => setSaveMode('own_pr')} /> Own docs PR
                </label>
                <label className={`flex items-center gap-2 ${oneRepo ? '' : 'text-fg-muted'}`}>
                  <input type="radio" name="save-mode" disabled={!oneRepo} checked={mode === 'first_task'} onChange={() => setSaveMode('first_task')} /> With the first task's PR
                  {!oneRepo && <span>(only when every task is in one repo)</span>}
                </label>
              </fieldset>
              <p className="text-xs text-fg-muted">
                {mode === 'first_task' && firstTask
                  ? `Files are committed onto T${firstTask.ordinal}: ${titleOf(firstTask)}'s branch before its first run, so they land in that task's PR.`
                  : "ate commits this revision's files to a new branch design/<slug> and opens a PR. Build tasks don't wait for it."}
              </p>
            </div>
          )}
        </section>

        <section>
          <label className="block">
            <span className="block font-semibold mb-1">Note (optional)</span>
            <textarea
              className={controlClasses}
              rows={2}
              placeholder="Recorded in the task history"
              value={note}
              onChange={(e) => setNote(e.target.value)}
            />
          </label>
        </section>
      </div>
      <div className="border-t border-border px-4 py-3 space-y-2">
        {submitErr && <p role="alert" className="text-sm text-danger">{submitErr}</p>}
        <div className="flex justify-end gap-2">
          <Button onClick={onClose}>Cancel</Button>
          <Button variant="primary" disabled={disabled} onClick={submit}>
            {n === 0 ? 'Approve without tasks' : `Approve and create ${n} task${n === 1 ? '' : 's'}`}
          </Button>
        </div>
      </div>
    </>,
  )
}
