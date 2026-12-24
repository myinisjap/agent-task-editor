import { labelDisplayName } from '../lib/labelDisplay'
import { resolveSelectedWorkflow } from '../lib/defaultWorkflow'
import { useEffect, useMemo, useState } from 'react'
import { Link, useSearchParams } from 'react-router-dom'
import { api, stageConflictOf, staleRevisionOf, type AgentConfig, type StageConflict, type Workflow } from '../api/client'
import StageConflictNotice from '../components/shared/StageConflictNotice'
import StaleSaveNotice from '../components/shared/StaleSaveNotice'
import ConfirmDialog from '../components/shared/ConfirmDialog'
import WorkflowGraphEditor from '../components/shared/WorkflowGraphEditor'
import { useTasksStore } from '../stores/tasks'
import {
  draftFromWorkflow,
  draftToWorkflow,
  isDirty,
  serializeDraft,
  validateDraft,
  addTransition,
  missingApproveRoutes,
  repairApproveRoute,
  type WorkflowDraft,
} from '../lib/workflowEdit'
import { validateWorkflow } from '../lib/validateWorkflow'
import { useLeaveGuard } from '../lib/useLeaveGuard'
import { Button, Icon, PageFrame, controlClasses } from '../components/ui'
import { ChevronRight, X } from 'lucide-react'
import GateDialPanel from '../components/pipeline/GateDialPanel'
import GateDialSheet from '../components/pipeline/GateDialSheet'
import AutonomyDialChip from '../components/shared/AutonomyDialChip'
import { gateMode, isAutonomyGate } from '../lib/autonomyDial'
import { useIsMobile } from '../lib/useIsMobile'
import WorkflowFlowchart from '../components/shared/WorkflowFlowchart'
import { useAgentsStore } from '../stores/agents'
import { useWorkflowStore } from '../stores/workflow'
import { parseAgentLabels } from '../lib/setupStatus'
import { workflowStaffing } from '../lib/staffing'

/**
 * Read-only graph of a workflow with who works each stage, plus a small panel
 * to assign agent configs to the clicked stage. Assignment edits the agent
 * config's `labels` through the normal agent update API.
 */
export default function PipelineOverviewPage() {
  const workflows = useWorkflowStore((s) => s.workflows)
  const selectedId = useWorkflowStore((s) => s.selectedId)
  const fetchWorkflows = useWorkflowStore((s) => s.fetch)
  const setSelectedId = useWorkflowStore((s) => s.setSelectedId)
  const agents = useAgentsStore((s) => s.configs)
  const fetchAgents = useAgentsStore((s) => s.fetch)

  const [selectedLabel, setSelectedLabel] = useState<string | null>(null)
  const [stageConflict, setStageConflict] = useState<StageConflict | null>(null)
  const [busyId, setBusyId] = useState<string | null>(null)
  const [error, setError] = useState<string | null>(null)

  // ── Edit mode ───────────────────────────────────────────────────────────
  const tasks = useTasksStore((s) => s.tasks)
  const fetchTasks = useTasksStore((s) => s.fetch)
  const tasksLoading = useTasksStore((s) => s.loading)
  const [editing, setEditing] = useState(false)
  const [draft, setDraft] = useState<WorkflowDraft | null>(null)
  const [baseline, setBaseline] = useState<WorkflowDraft | null>(null)
  const [baseWf, setBaseWf] = useState<Workflow | null>(null)
  const [saving, setSaving] = useState(false)
  const [saveError, setSaveError] = useState<string | null>(null)
  const [staleRevision, setStaleRevision] = useState<number | null>(null)
  const [savedNote, setSavedNote] = useState(false)
  const [prefill, setPrefill] = useState<{ from: string; to: string; n: number } | null>(null)

  useEffect(() => {
    void fetchWorkflows()
    void fetchAgents()
  }, [fetchWorkflows, fetchAgents])

  const workflow = resolveSelectedWorkflow(workflows, selectedId)
  const staffing = useMemo(
    () => (workflow ? workflowStaffing(workflow, agents) : undefined),
    [workflow, agents],
  )
  const label = workflow?.labels.find((l) => l.name === selectedLabel)
  // Agents are assigned by stage name, so assigning here also staffs same-named stages elsewhere.
  const sharedWith = useMemo(
    () => (label ? workflows.filter((w) => w.id !== workflow?.id && (w.labels ?? []).some((l) => l.name === label.name)).map((w) => w.name) : []),
    [workflows, workflow?.id, label],
  )
  const isMobile = useIsMobile()
  const [searchParams, setSearchParams] = useSearchParams()
  const gateParam = searchParams.get('gate')
  // Deep link from the graph editor: ?gate=<label> selects that gate. While
  // editing, leave it in place so the panel opens after Save/Discard.
  useEffect(() => {
    if (!gateParam || editing) return
    setSelectedLabel(gateParam)
    setSearchParams((p) => { p.delete('gate'); return p }, { replace: true })
  }, [gateParam, editing, setSearchParams])
  const selectedIsGate = !editing && !!workflow && !!label && isAutonomyGate(workflow, label.name)
  const gates = useMemo(
    () => (workflow && !editing ? workflow.labels.filter((l) => isAutonomyGate(workflow, l.name)) : []),
    [workflow, editing],
  )

  const dirty = editing && draft !== null && baseline !== null && isDirty(draft, baseline)
  const guard = useLeaveGuard(dirty, { body: <p>Your edits to this workflow are not saved and will be lost.</p> })
  const draftWorkflow = useMemo(
    () => (editing && draft && workflow ? draftToWorkflow(draft, workflow) : undefined),
    [editing, draft, workflow],
  )
  const draftStaffing = useMemo(
    () => (draftWorkflow ? workflowStaffing(draftWorkflow, agents) : undefined),
    [draftWorkflow, agents],
  )
  const errors = useMemo(() => (draft ? validateDraft(draft) : []), [draft])
  const warnings = useMemo(() => {
    if (!draft || draft.labels.length === 0) return []
    return validateWorkflow({
      name: draft.name,
      labels: draft.labels.map((l, i) => ({ name: l.name, sortOrder: i, isTerminal: l.is_terminal, agentIgnore: l.agent_ignore })),
      transitions: draft.transitions.map((t) => ({ from: t.from_label, to: t.to_label, trigger: t.trigger_type })),
    }).filter((w) => w.message.includes('not reachable'))
  }, [draft])
  const taskCounts = useMemo(() => {
    const m = new Map<string, number>()
    for (const t of tasks) {
      if (t.workflow_id !== workflow?.id) continue
      m.set(t.label, (m.get(t.label) ?? 0) + 1)
    }
    return m
  }, [tasks, workflow?.id])
  const savedLabelNames = useMemo(() => new Set((baseWf?.labels ?? []).map((l) => l.name)), [baseWf])

  // Gates saved without an approve route (human + path success): tasks there cannot be approved.
  const savedMissing = useMemo(() => (workflow && !editing ? missingApproveRoutes(draftFromWorkflow(workflow)) : []), [workflow, editing])
  const draftMissing = useMemo(() => (draft ? missingApproveRoutes(draft) : []), [draft])

  const startEdit = (repair?: { label: string; index?: number }) => {
    if (!workflow) return
    const saved = draftFromWorkflow(workflow)
    let d = saved
    if (repair) {
      if (repair.index !== undefined) d = repairApproveRoute(saved, repair.label, repair.index)
      setSelectedLabel(repair.label)
    }
    setDraft(d)
    setBaseline(saved)
    setBaseWf(workflow)
    setEditing(true)
    setSaveError(null)
    setStaleRevision(null)
    setSavedNote(false)
    void fetchTasks()
  }
  const [confirmDiscard, setConfirmDiscard] = useState(false)
  const discard = () => {
    setConfirmDiscard(false)
    setEditing(false)
    setDraft(null)
    setBaseline(null)
    setStageConflict(null)
    setSaveError(null)
    setStaleRevision(null)
    setSelectedLabel(null)
  }
  const save = async (opts: { revision?: number; confirmRemove?: boolean } = {}) => {
    if (!draft || !baseWf || errors.length > 0) return
    setSaving(true)
    setSaveError(null)
    setStageConflict(null)
    try {
      // The server refuses the save (409) when the workflow moved on since baseWf was loaded.
      await api.workflows.updateYaml(baseWf.id, serializeDraft(draft), { confirmRemove: opts.confirmRemove, revision: opts.revision ?? baseWf.revision })
      await fetchWorkflows()
      setEditing(false)
      setDraft(null)
      setBaseline(null)
      setStaleRevision(null)
      setSavedNote(true)
    } catch (e) {
      const stale = staleRevisionOf(e)
      if (stale) {
        setStaleRevision(stale.current_revision)
        return
      }
      setStageConflict(stageConflictOf(e) ?? null)
      setSaveError(e instanceof Error ? e.message : 'Save failed')
    } finally {
      setSaving(false)
    }
  }
  const reloadFromServer = async () => {
    await fetchWorkflows()
    discard()
  }
  const connect = (from: string, to: string) => {
    if (!draft) return
    setPrefill({ from, to, n: (prefill?.n ?? 0) + 1 })
    // A drag is a complete gesture: create the default agent-success edge now;
    // its type can be changed in the Transitions list.
    const r = addTransition(draft, from, to, 'agent_success')
    if (r.error) setSaveError(r.error)
    else { setSaveError(null); setDraft(r.draft) }
  }

  const toggle = async (agent: AgentConfig, assigned: boolean) => {
    if (!label) return
    setBusyId(agent.id)
    setError(null)
    try {
      // Only this label changes; the rest of the agent is never sent.
      await api.agents.patch(agent.id, assigned ? { add_labels: [label.name] } : { remove_labels: [label.name] })
      await fetchAgents()
    } catch (e) {
      setError(`Could not update ${agent.name}: ${e instanceof Error ? e.message : String(e)}`)
    } finally {
      setBusyId(null)
    }
  }

  return (
    <>
    {guard.dialog}
    <PageFrame
      title="Pipeline"
      width="full"
      fill
      testId="pipeline-overview"
      headerClassName="mb-4"
      description={
        <>
            {editing
              ? 'Editing: changes are staged until you save.'
              : 'Who works each stage. Click a stage to assign agents. Prefer YAML? Use the '}
            {!editing && (
              <>
                <Link to="/pipeline/workflow" className="text-accent-fg hover:text-accent-fg">Workflow</Link> tab (Advanced).
              </>
            )}
        </>
      }
      actions={
        <div className="flex flex-wrap items-center gap-2">
          {workflows.length > 1 && (
            <select
              aria-label="Workflow"
              value={workflow?.id ?? ''}
              onChange={(e) => {
                setSelectedId(e.target.value)
                setSelectedLabel(null)
                setSavedNote(false)
              }}
              disabled={editing}
              className={`${controlClasses} !w-auto !py-1`}
            >
              {workflows.map((w) => (
                <option key={w.id} value={w.id}>{w.name}</option>
              ))}
            </select>
          )}
          {savedNote && !editing && <span role="status" className="text-xs text-success">Saved</span>}
          {editing && dirty && <span data-testid="dirty-indicator" className="text-xs text-warning">Unsaved changes</span>}
          {!editing && workflow && (
            <Button size="sm" onClick={() => startEdit()}>Edit workflow</Button>
          )}
          {editing && (
            <>
              <Button size="sm" onClick={() => (dirty ? setConfirmDiscard(true) : discard())} disabled={saving}>{dirty ? 'Discard' : 'Cancel'}</Button>
              <Button size="sm" variant="primary" onClick={() => void save()} disabled={!dirty || saving || errors.length > 0}>
                {saving ? 'Saving…' : 'Save'}
              </Button>
            </>
          )}

        </div>
      }
    >
      <div className="flex flex-col flex-1 min-h-0 gap-3">
      {!editing && savedMissing.length > 0 && (
        <ul aria-label="Gate warnings" className="text-xs text-warning space-y-1">
          {savedMissing.map((m) => (
            <li key={m.label} className="flex flex-wrap items-center gap-2">
              <span>{m.label} is a gate with no approve route, so tasks can't be approved.</span>
              <Button size="sm" onClick={() => startEdit({ label: m.label, index: m.candidates.length === 1 ? m.candidates[0] : undefined })}>
                {m.candidates.length === 1 ? 'Repair' : 'Choose route'}
              </Button>
            </li>
          ))}
        </ul>
      )}
      {editing && (
        <div className="space-y-1">
          {staleRevision !== null && (
            <StaleSaveNotice what="workflow" busy={saving} onLoadNewer={() => void reloadFromServer()} onSaveAnyway={() => void save({ revision: staleRevision })} />
          )}
          {saveError && <p role="alert" className="text-sm text-danger">{saveError}</p>}
          {stageConflict && <StageConflictNotice conflict={stageConflict} busy={saving} onConfirm={() => void save({ confirmRemove: true })} />}
          {errors.length > 0 && (
            <ul aria-label="Validation errors" className="text-xs text-danger list-disc pl-5">
              {errors.map((e, i) => <li key={i}>{e.message}</li>)}
            </ul>
          )}
          {warnings.length > 0 && (
            <ul aria-label="Warnings" className="text-xs text-warning list-disc pl-5">
              {warnings.map((w, i) => <li key={i}>{w.message}</li>)}
            </ul>
          )}
          {draftMissing.length > 0 && (
            <ul aria-label="Gate warnings" className="text-xs text-warning list-disc pl-5">
              {draftMissing.map((m) => (
                <li key={m.label}>{m.label} is a gate with no approve route, so tasks can't be approved. Select the stage to repair it.</li>
              ))}
            </ul>
          )}
          {draft?.transitions.some((t) => t.agent_config_id) && (
            <p className="text-xs text-warning">
              Some transitions name a specific agent config. Saving from the graph editor (like the YAML tab) does not keep that per-transition assignment; assign agents to labels instead.
            </p>
          )}
        </div>
      )}

      {!workflow ? (
        <div className="flex-1 flex items-center justify-center text-fg-subtle text-sm">
          No workflows. Create one in the Workflow tab to get started.
        </div>
      ) : (
        <div className={`flex-1 min-h-0 flex flex-col gap-3 ${selectedIsGate && !isMobile ? '' : 'md:flex-row'}`}>
          <div className={`flex-1 min-w-0 min-h-[50vh] ${selectedIsGate && !isMobile ? 'md:min-h-[40vh]' : 'md:min-h-0'} rounded border border-border overflow-hidden bg-surface`}>
            <WorkflowFlowchart
              workflow={draftWorkflow ?? workflow}
              staffing={draftStaffing ?? staffing}
              onSelectLabel={setSelectedLabel}
              onConnectLabels={editing ? connect : undefined}
              selectedLabel={selectedLabel}
            />
          </div>
          {editing && draft && (
            <WorkflowGraphEditor
              draft={draft}
              onChange={setDraft}
              selectedLabel={selectedLabel}
              onSelectLabel={setSelectedLabel}
              taskCounts={taskCounts}
              tasksPending={tasksLoading}
              savedLabelNames={savedLabelNames}
              connectPrefill={prefill}
            />
          )}
          {!isMobile && selectedIsGate && workflow && label && (
            <section
              aria-label={`Gate settings for ${labelDisplayName(label)}`}
              className="max-h-[55vh] overflow-auto rounded border border-border bg-surface-raised"
            >
              <GateDialPanel workflow={workflow} label={label} onClose={() => setSelectedLabel(null)} />
            </section>
          )}
          {isMobile && gates.length > 0 && (
            <ul aria-label="Gates" className="space-y-1">
              {gates.map((g) => (
                <li key={g.name}>
                  <button
                    type="button"
                    onClick={() => setSelectedLabel(g.name)}
                    className="flex w-full items-center justify-between gap-2 rounded border border-border bg-surface-raised px-3 py-2 text-sm text-fg"
                  >
                    <span className="truncate">{labelDisplayName(g)}</span>
                    <span className="flex items-center gap-2">
                      <AutonomyDialChip mode={gateMode(g)} />
                      <Icon icon={ChevronRight} size="sm" />
                    </span>
                  </button>
                </li>
              ))}
            </ul>
          )}
          {isMobile && selectedIsGate && workflow && label && (
            <GateDialSheet workflow={workflow} label={label} onClose={() => setSelectedLabel(null)} />
          )}
          {!editing && label && !selectedIsGate && (
            <aside
              aria-label={`Assign agents to ${labelDisplayName(label)}`}
              className="md:w-72 shrink-0 rounded border border-border bg-surface-raised p-3 space-y-2 overflow-auto"
            >
              <div className="flex items-start justify-between gap-2">
                <h2 className="text-sm font-semibold text-fg">{labelDisplayName(label)}</h2>
                <button
                  type="button"
                  aria-label="Close panel"
                  onClick={() => setSelectedLabel(null)}
                  className="text-fg-muted hover:text-fg"
                >
                  <Icon icon={X} size="md" />
                </button>
              </div>
              {sharedWith.length > 0 && (
                <p className="text-xs text-fg-muted">Also applies to {labelDisplayName(label)} in: {sharedWith.join(', ')}</p>
              )}
              {staffing?.get(label.name)?.kind === 'human' && (
                <p className="text-xs text-fg-muted">
                  Only a human moves tasks out of this stage. Assigning an agent only matters once the stage
                  has an agent transition.
                </p>
              )}
              {agents.length === 0 ? (
                <p className="text-xs text-fg-muted">
                  No agent configs yet. <Link to="/pipeline/agents" className="text-accent-fg hover:underline">Create one →</Link>
                </p>
              ) : (
                <ul className="space-y-1">
                  {agents.map((a) => {
                    const assigned = parseAgentLabels(a.labels).includes(label.name)
                    return (
                      <li key={a.id} className="flex items-center gap-2 text-sm">
                        <label className="flex flex-1 min-w-0 items-center gap-2 text-fg">
                          <input
                            type="checkbox"
                            checked={assigned}
                            disabled={busyId !== null}
                            onChange={(e) => void toggle(a, e.target.checked)}
                          />
                          <span className="truncate">{a.name}</span>
                          <span className="text-xs text-fg-subtle shrink-0">
                            {a.provider_config?.provider ?? ''}{a.enabled ? '' : ' · disabled'}
                          </span>
                        </label>
                        <Link
                          to={`/pipeline/agents?agent=${a.id}`}
                          title={`Edit ${a.name}`}
                          aria-label={`Edit ${a.name}`}
                          className="text-xs text-accent-fg hover:text-accent-fg shrink-0"
                        >
                          Edit
                        </Link>
                      </li>
                    )
                  })}
                </ul>
              )}
              {error && <p role="alert" className="text-xs text-danger">{error}</p>}
            </aside>
          )}
        </div>
      )}
      </div>
      {confirmDiscard && (
        <ConfirmDialog
          destructive
          title="Discard workflow changes?"
          confirmLabel="Discard changes"
          cancelLabel="Keep editing"
          onCancel={() => setConfirmDiscard(false)}
          onConfirm={discard}
        >
          <p>
            Your unsaved edits to the {workflow?.name ?? 'workflow'} pipeline (labels, transitions and layout) will be lost.
            The saved workflow is not changed.
          </p>
        </ConfirmDialog>
      )}
    </PageFrame>
    </>
  )
}
