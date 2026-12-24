import { Check, X } from 'lucide-react'
import { Button, Icon, PageFrame } from '../components/ui'
import { useEffect, useRef, useState } from 'react'
import { api, authedRawFetch, stageConflictOf, staleRevisionOf, type StageConflict, type Workflow } from '../api/client'
import StageConflictNotice from '../components/shared/StageConflictNotice'
import StaleSaveNotice from '../components/shared/StaleSaveNotice'
import { useWorkflowStore } from '../stores/workflow'
import WorkflowFlowchart from '../components/shared/WorkflowFlowchart'
import { parseWorkflowYaml, withYamlLine } from '../lib/parseWorkflowYaml'
import { defaultWorkflow } from '../lib/defaultWorkflow'
import { validateWorkflow, type WorkflowValidationError } from '../lib/validateWorkflow'
import HelpModal from '../components/shared/HelpModal'
import { WorkflowHelp } from '../components/shared/pageHelp'
import ModalShell from '../components/shared/ModalShell'
import { useLeaveGuard } from '../lib/useLeaveGuard'
import UnsavedMarker from '../components/shared/UnsavedMarker'

// ── New-workflow modal ──────────────────────────────────────────────────────

function NewWorkflowModal({
  onClose,
  onCreate,
}: {
  onClose: () => void
  onCreate: (wf: Workflow) => void
}) {
  const [name, setName] = useState('')
  const [description, setDescription] = useState('')
  const [creating, setCreating] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const inputRef = useRef<HTMLInputElement>(null)

  const handleSubmit = async (e: React.FormEvent) => {
    e.preventDefault()
    if (!name.trim()) return
    setCreating(true)
    setError(null)
    try {
      const wf = await api.workflows.create({ name: name.trim(), description: description.trim() || undefined })
      onCreate(wf)
    } catch (err: unknown) {
      setError(err instanceof Error ? err.message : 'Creation failed')
    } finally {
      setCreating(false)
    }
  }

  return (
    <ModalShell
      onClose={onClose}
      ariaLabel="New Workflow"
      initialFocusRef={inputRef}
      className="bg-surface-raised border border-border rounded-lg shadow-xl p-6 w-full max-w-sm flex flex-col gap-4"
    >
      <form
        onSubmit={handleSubmit}
        className="flex flex-col gap-4"
      >
        <h2 className="text-lg font-semibold text-fg">New Workflow</h2>

        <div className="flex flex-col gap-1">
          <label className="text-xs text-fg-muted font-medium">Name *</label>
          <input
            ref={inputRef}
            value={name}
            onChange={(e) => { setName(e.target.value); setError(null) }}
            className="bg-surface-sunken border border-border rounded px-3 py-2 text-sm text-fg focus:outline-none focus:ring-1 focus:ring-accent"
            placeholder="My Workflow"
          />
        </div>

        <div className="flex flex-col gap-1">
          <label className="text-xs text-fg-muted font-medium">Description (optional)</label>
          <input
            value={description}
            onChange={(e) => setDescription(e.target.value)}
            className="bg-surface-sunken border border-border rounded px-3 py-2 text-sm text-fg focus:outline-none focus:ring-1 focus:ring-accent"
            placeholder="A short description…"
          />
        </div>

        {error && <p className="text-sm text-danger">{error}</p>}

        <div className="flex justify-end gap-2">
          <button
            type="button"
            onClick={onClose}
            className="px-4 py-1.5 text-sm rounded bg-border hover:bg-slate-600 text-fg transition-colors"
          >
            Cancel
          </button>
          <button
            type="submit"
            disabled={creating || !name.trim()}
            className="px-4 py-1.5 text-sm font-medium rounded bg-accent hover:bg-accent/90 text-on-accent disabled:opacity-50 transition-colors"
          >
            {creating ? 'Creating…' : 'Create'}
          </button>
        </div>
      </form>
    </ModalShell>
  )
}

// ── Main page ───────────────────────────────────────────────────────────────

export default function WorkflowPage() {
  const { workflows, fetch: fetchWorkflows, setSelectedId } = useWorkflowStore()
  const [selectedWorkflowId, setSelectedWorkflowIdLocal] = useState<string | null>(null)

  const [yaml, setYaml] = useState('')
  const [saving, setSaving] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const [saved, setSaved] = useState(false)
  const [workflow, setWorkflow] = useState<Workflow | null>(null)
  const [showNewModal, setShowNewModal] = useState(false)
  const [showHelpModal, setShowHelpModal] = useState(false)
  const [deleteConfirmId, setDeleteConfirmId] = useState<string | null>(null)
  const [deleting, setDeleting] = useState(false)
  const [validationErrors, setValidationErrors] = useState<WorkflowValidationError[]>([])
  const [stageConflict, setStageConflict] = useState<StageConflict | null>(null)
  // Revision the YAML text in the editor was loaded at (from the export ETag), sent as If-Match.
  const yamlRevisionRef = useRef<number | undefined>(undefined)
  const [staleRevision, setStaleRevision] = useState<number | null>(null)

  // Monotonic id of the most recent loadWorkflow() call. Every async
  // continuation captures the value at its start and bails if a newer load
  // has begun, so a slow response for workflow A can never overwrite the
  // editor / flowchart / error banner after the user has clicked workflow B
  // (#332).
  const loadReqRef = useRef(0)
  // The workflow id the YAML currently in the textarea was loaded for. Used
  // as a belt-and-braces guard in handleSave so we can never PUT one
  // workflow's YAML onto another. null while a load is in flight / after a
  // failed load.
  const loadedYamlIdRef = useRef<string | null>(null)
  // Mirrors loadedYamlIdRef in state so the Save button's `disabled` can
  // react to it (refs don't trigger re-renders). handleSave itself reads the
  // ref, not this, since state can lag inside an async handler.
  const [yamlLoadedId, setYamlLoadedId] = useState<string | null>(null)
  // The YAML text as last loaded or saved; the editor is dirty when it differs.
  const [loadedYaml, setLoadedYaml] = useState<string | null>(null)
  const dirty = yamlLoadedId !== null && loadedYaml !== null && yaml !== loadedYaml
  const guard = useLeaveGuard(dirty, { body: <p>Your edits to this workflow's YAML are not saved and will be lost.</p> })

  // Load a specific workflow's YAML + full data
  const loadWorkflow = (id: string) => {
    const req = ++loadReqRef.current
    loadedYamlIdRef.current = null
    setYamlLoadedId(null)
    setLoadedYaml(null)
    yamlRevisionRef.current = undefined
    setStaleRevision(null)
    setSelectedWorkflowIdLocal(id)
    setSelectedId(id)
    setYaml('')
    setError(null)
    setSaved(false)
    setValidationErrors([])
    // Loading placeholder — WorkflowFlowchart renders a "Loading chart…"
    // state for `workflow === null`, so this avoids showing workflow A's
    // graph while B's data is still in flight.
    setWorkflow(null)

    api.workflows.get(id)
      .then((wf) => { if (req === loadReqRef.current) setWorkflow(wf) })
      .catch((err: unknown) => {
        if (req !== loadReqRef.current) return
        setError(err instanceof Error ? err.message : 'Failed to load workflow')
      })

    authedRawFetch(api.workflows.exportYaml(id))
      .then(async (r) => {
        if (!r.ok) throw new Error(`Failed to load YAML (${r.status})`)
        const tag = Number(r.headers?.get('ETag')?.replace(/^W\//, '').replaceAll('"', ''))
        return { text: await r.text(), revision: Number.isFinite(tag) && tag > 0 ? tag : undefined }
      })
      .then(({ text, revision }) => {
        if (req !== loadReqRef.current) return
        yamlRevisionRef.current = revision
        loadedYamlIdRef.current = id
        setYamlLoadedId(id)
        setLoadedYaml(text)
        setYaml(text)
      })
      .catch((err: unknown) => {
        if (req !== loadReqRef.current) return
        setError(err instanceof Error ? err.message : 'Failed to load workflow YAML')
      })
  }

  // Initial load
  useEffect(() => {
    fetchWorkflows().then(() => {
      // fetchWorkflows sets selectedId in the store; use that
      const { workflows: wfs, selectedId } = useWorkflowStore.getState()
      const id = selectedId ?? defaultWorkflow(wfs)?.id ?? null
      if (id) loadWorkflow(id)
    })
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [])

  // If selected workflow is removed from the list (e.g. after deletion), fall back
  useEffect(() => {
    if (selectedWorkflowId && workflows.length > 0) {
      const still = workflows.find((w) => w.id === selectedWorkflowId)
      if (!still) {
        const fallback = defaultWorkflow(workflows)
        if (fallback) loadWorkflow(fallback.id)
      }
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [workflows])

  const handleSave = async (confirmRemove = false, revisionOverride?: number) => {
    if (!selectedWorkflowId) return

    // The YAML in the editor must belong to the workflow we're about to
    // write. Cannot happen now that loadWorkflow sequences its responses,
    // but a save that silently replaces workflow B's labels/transitions
    // with A's is destructive enough to double-check (#332).
    if (loadedYamlIdRef.current !== selectedWorkflowId) {
      setError('Workflow YAML is still loading — try again in a moment.')
      return
    }

    setError(null)
    setValidationErrors([])
    setStageConflict(null)
    setStaleRevision(null)

    // The server is the judge of the YAML. The client-only reachability check
    // (every label reachable from the start label, only human transitions out
    // of a terminal label) runs when the text parses here; when it does not,
    // send it anyway and show the server's message with its line.
    let parsed = null
    try {
      parsed = parseWorkflowYaml(yaml)
    } catch {
      parsed = null
    }
    const errs = parsed ? validateWorkflow(parsed) : []
    if (errs.length > 0) {
      setValidationErrors(errs)
      setError(`Workflow has ${errs.length} validation error${errs.length > 1 ? 's' : ''} — fix before saving.`)
      return
    }

    setSaving(true)
    setSaved(false)
    const savedId = selectedWorkflowId
    const savedYaml = yaml
    const req = loadReqRef.current
    try {
      const updated = await api.workflows.updateYaml(savedId, yaml, { confirmRemove: confirmRemove || undefined, revision: revisionOverride ?? yamlRevisionRef.current })
      if (req === loadReqRef.current && typeof updated?.revision === 'number') yamlRevisionRef.current = updated.revision
      if (req === loadReqRef.current) {
        setLoadedYaml(savedYaml)
        setValidationErrors([])
        setSaved(true)
        setTimeout(() => setSaved(false), 2000)
      }
      // Re-fetch the workflow to update the flowchart + store
      api.workflows.get(savedId).then((wf) => {
        if (req === loadReqRef.current) setWorkflow(wf)
      }).catch(() => {})
      fetchWorkflows()
    } catch (err: unknown) {
      if (req === loadReqRef.current) {
        const stale = staleRevisionOf(err)
        if (stale) {
          setStaleRevision(stale.current_revision)
          return
        }
        setStageConflict(stageConflictOf(err) ?? null)
        setError(err instanceof Error ? withYamlLine(err.message) : 'Save failed')
      }
    } finally {
      // Must stay unconditional — otherwise the button can stick on
      // "Saving…" if the user switched workflows during the request.
      setSaving(false)
    }
  }

  const handleCreate = (wf: Workflow) => {
    setShowNewModal(false)
    fetchWorkflows().then(() => {
      guard.confirm(() => loadWorkflow(wf.id))
    })
  }

  const handleDelete = async (id: string) => {
    setDeleting(true)
    try {
      await api.workflows.delete(id)
      setDeleteConfirmId(null)
      await fetchWorkflows()
      // Navigate away from the deleted workflow
      const remaining = useWorkflowStore.getState().workflows
      const next = defaultWorkflow(remaining)
      if (id !== selectedWorkflowId && dirty) {
        // Deleted a different workflow: keep the open, edited one.
      } else if (next) {
        loadWorkflow(next.id)
      } else {
        setSelectedWorkflowIdLocal(null)
        setWorkflow(null)
        setYaml('')
      }
    } catch (err: unknown) {
      setError(err instanceof Error ? err.message : 'Delete failed')
      setDeleteConfirmId(null)
    } finally {
      setDeleting(false)
    }
  }

  const noWorkflows = workflows.length === 0

  return (
    <>
    {guard.dialog}
    <PageFrame
      title="Workflow"
      width="full"
      fill
      testId="workflow-page"
      help={{ onClick: () => setShowHelpModal(true), title: 'How workflows work' }}
      actions={
        <div className="flex items-center gap-3">
          {error && <span className="text-sm text-danger">{error}</span>}
          {saved && <span className="text-sm text-success inline-flex items-center gap-1"><Icon icon={Check} size="sm" />Saved</span>}
          {dirty && <UnsavedMarker />}
          <Button
            variant="primary"
            onClick={() => void handleSave()}
            disabled={saving || !selectedWorkflowId || yamlLoadedId !== selectedWorkflowId}
          >
            {saving ? 'Saving…' : 'Save'}
          </Button>
        </div>
      }
    >
      <div className="flex flex-col flex-1 min-h-0">
      <div className="flex items-center gap-2 pb-4 border-b border-border shrink-0">
      {/* Workflow Tab Bar */}
      <div className="flex items-center gap-2 overflow-x-auto min-w-0">
        {noWorkflows ? (
          <span className="text-sm text-fg-subtle">No workflows yet</span>
        ) : (
          workflows.map((wf) => (
            <div key={wf.id} className="relative flex items-center group">
              <button
                onClick={() => guard.confirm(() => loadWorkflow(wf.id))}
                className={`px-3 py-1.5 text-sm rounded-md transition-colors whitespace-nowrap ${
                  wf.id === selectedWorkflowId
                    ? 'bg-accent text-on-accent font-medium'
                    : 'bg-surface-sunken text-fg-muted hover:bg-border hover:text-fg'
                }`}
              >
                {wf.name}
              </button>
              {/* Delete button — visible on hover or when this tab is active */}
              {deleteConfirmId === wf.id ? (
                <span className="flex items-center gap-1 ml-1">
                  <button
                    onClick={() => handleDelete(wf.id)}
                    disabled={deleting}
                    className="text-xs px-1.5 py-0.5 rounded bg-danger-solid hover:bg-danger-solid/90 text-on-accent disabled:opacity-50"
                  >
                    {deleting ? '…' : 'Confirm'}
                  </button>
                  <button
                    onClick={() => setDeleteConfirmId(null)}
                    className="text-xs px-1.5 py-0.5 rounded bg-border hover:bg-border/70 text-fg-muted"
                  >
                    Cancel
                  </button>
                </span>
              ) : (
                <button
                  onClick={() => setDeleteConfirmId(wf.id)}
                  title={`Delete "${wf.name}"`}
                    aria-label={`Delete "${wf.name}"`}
                  className="ml-1 opacity-0 group-hover:opacity-100 focus:opacity-100 text-fg-subtle hover:text-danger transition-opacity text-xs leading-none"
                >
                  <Icon icon={X} size="sm" />
                </button>
              )}
            </div>
          ))
        )}

        {/* New Workflow button */}
        <button
          onClick={() => setShowNewModal(true)}
          className="flex items-center gap-1 px-3 py-1.5 text-sm rounded-md bg-surface-sunken border border-dashed border-border text-fg-muted hover:border-fg-muted hover:text-fg transition-colors whitespace-nowrap"
        >
          <span>+</span>
          <span>New Workflow</span>
        </button>
      </div>

      </div>

      {/* Empty state */}
      {noWorkflows ? (
        <div className="flex-1 flex items-center justify-center text-fg-subtle text-sm">
          No workflows. Create one to get started.
        </div>
      ) : (
        <>
          {/* Split pane: flowchart left, YAML editor right */}
          <div className="flex-1 py-4 min-h-0 flex flex-col md:flex-row gap-4 overflow-auto md:overflow-hidden">
            {/* Left: Flowchart */}
            <div className="flex-1 min-w-0 min-h-[40vh] md:min-h-0 flex flex-col gap-1">
              <span className="text-xs text-fg-subtle font-medium uppercase tracking-wide">
                Visual Preview
                <span className="ml-1 normal-case font-normal">(reflects last saved state)</span>
              </span>
              <div className="flex-1 rounded border border-border overflow-hidden bg-surface">
                <WorkflowFlowchart workflow={workflow} />
              </div>
            </div>

            {/* Right: YAML Editor */}
            <div className="flex-1 min-w-0 min-h-[40vh] md:min-h-0 flex flex-col gap-1">
              <span className="text-xs text-fg-subtle font-medium uppercase tracking-wide">YAML Editor</span>
              <textarea
                value={yaml}
                onChange={(e) => { setYaml(e.target.value); setError(null); setStageConflict(null); setValidationErrors([]) }}
                spellCheck={false}
                className="flex-1 bg-surface-raised border border-border rounded p-4 text-sm text-fg font-mono focus:outline-none focus:ring-1 focus:ring-accent resize-none"
                placeholder={selectedWorkflowId ? 'Enter YAML…' : 'Select a workflow to edit'}
              />
              {staleRevision !== null && selectedWorkflowId && (
                <StaleSaveNotice what="workflow" busy={saving} onLoadNewer={() => loadWorkflow(selectedWorkflowId)} onSaveAnyway={() => void handleSave(false, staleRevision)} />
              )}
              {stageConflict && <StageConflictNotice conflict={stageConflict} busy={saving} onConfirm={() => void handleSave(true)} />}
              {validationErrors.length > 0 && (
                <div className="mt-1 flex flex-col gap-0.5 rounded border border-red-800 bg-red-950/40 px-3 py-2 max-h-32 overflow-y-auto">
                  {validationErrors.map((e, i) => (
                    <p key={i} className="text-xs text-danger">
                      {e.label ? `[${e.label}] ` : ''}{e.message}
                    </p>
                  ))}
                </div>
              )}
            </div>
          </div>

          {/* Legend */}
          <div className="flex flex-wrap items-center gap-x-6 gap-y-2 py-2 border-t border-border flex-shrink-0">
            <span className="text-xs text-fg-subtle">Legend:</span>
            <div className="flex items-center gap-1.5">
              <svg width="24" height="8"><line x1="0" y1="4" x2="24" y2="4" stroke="#22c55e" strokeWidth="2" markerEnd="url(#arrow)" /></svg>
              <span className="text-xs text-fg-muted">Success (bottom→top)</span>
            </div>
            <div className="flex items-center gap-1.5">
              <svg width="24" height="8"><line x1="0" y1="4" x2="24" y2="4" stroke="#ef4444" strokeWidth="2" /></svg>
              <span className="text-xs text-fg-muted">Failure (right=agent / left=human)</span>
            </div>
            <div className="flex items-center gap-1.5">
              <svg width="24" height="8"><line x1="0" y1="4" x2="24" y2="4" stroke="#94a3b8" strokeWidth="2" /></svg>
              <span className="text-xs text-fg-muted">Solid = human</span>
            </div>
            <div className="flex items-center gap-1.5">
              <svg width="24" height="8"><line x1="0" y1="4" x2="24" y2="4" stroke="#94a3b8" strokeWidth="2" strokeDasharray="6 3" /></svg>
              <span className="text-xs text-fg-muted">Dashed = agent</span>
            </div>
          </div>
        </>
      )}

      {/* New Workflow Modal */}
      {showNewModal && (
        <NewWorkflowModal
          onClose={() => setShowNewModal(false)}
          onCreate={handleCreate}
        />
      )}

      {/* Help Modal */}
      {showHelpModal && (
        <HelpModal title="How Workflows Work" onClose={() => setShowHelpModal(false)}>
          <WorkflowHelp />
        </HelpModal>
      )}
      </div>
    </PageFrame>
    </>
  )
}
