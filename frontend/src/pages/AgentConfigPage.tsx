import { useEffect, useRef, useState } from 'react'
import { useSearchParams } from 'react-router-dom'
import { api, staleRevisionOf, type AgentConfig, type Skill } from '../api/client'
import { useAgentsStore } from '../stores/agents'
import { useWorkflowStore } from '../stores/workflow'
import { useProviderConfigsStore } from '../stores/providerConfigs'
import { parseStoredCommandList, patternsToJSON, patternsToText, textToPatterns } from '../lib/commandList'
import { EMPTY as TEMPLATE_EMPTY, TEMPLATES } from '../lib/agentTemplates'
import AgentSidebar from '../components/agents/AgentSidebar'
import AgentConfigForm, { type FormState } from '../components/agents/AgentConfigForm'
import ConfirmDialog from '../components/shared/ConfirmDialog'
import StaleSaveNotice from '../components/shared/StaleSaveNotice'
import { errMessage } from '../lib/errMessage'
import { agentLabelNames } from '../lib/defaultWorkflow'
import { parseAgentLabels } from '../lib/setupStatus'
import HelpModal from '../components/shared/HelpModal'
import { Button, PageFrame } from '../components/ui'
import { useLeaveGuard } from '../lib/useLeaveGuard'
import { AgentsHelp } from '../components/shared/pageHelp'

// The form holds command lists as line text (one pattern per line), so an empty
// form starts with empty text rather than the stored "[]".
const EMPTY: FormState = { ...TEMPLATE_EMPTY, command_allowlist: '', command_denylist: '' }

/**
 * Converts form state to an API body: line text becomes a JSON array (an empty
 * box clears the list), and UI-only fields are dropped. A stored list that
 * couldn't be read and hasn't been edited is omitted so saving other settings
 * keeps it (and its banner) instead of silently replacing it with "[]".
 */
function toPayload(form: FormState) {
  const { command_lists_broken, command_lists_touched, ...rest } = form
  const body: Omit<typeof rest, 'command_allowlist' | 'command_denylist'> & { command_allowlist?: string; command_denylist?: string } = { ...rest }
  const lists = [
    ['allowlist', 'command_allowlist'],
    ['denylist', 'command_denylist'],
  ] as const
  for (const [k, field] of lists) {
    if (command_lists_broken?.[k] && !command_lists_touched?.[k]) delete body[field]
    else body[field] = patternsToJSON(textToPatterns(form[field]))
  }
  return body
}

// Order-insensitive equality of two id lists.
function sameIds(a: string[], b: string[]) {
  if (a.length !== b.length) return false
  const set = new Set(a)
  return b.every((id) => set.has(id))
}

export default function AgentConfigPage() {
  const {
    configs: agents,
    fetch: fetchAgents,
    claudeOptions,
    fetchClaudeOptions,
    create: createAgent,
    update: updateAgent,
    delete: deleteAgent,
  } = useAgentsStore()
  const { workflows, fetch: fetchWorkflows } = useWorkflowStore()
  const { configs: providerConfigs, fetch: fetchProviderConfigs } = useProviderConfigsStore()
  const [selected, setSelected] = useState<AgentConfig | null>(null)
  const [form, setForm] = useState<FormState>(EMPTY)
  const [saving, setSaving] = useState(false)
  const [deleting, setDeleting] = useState(false)
  const [showTemplates, setShowTemplates] = useState(false)
  const [error, setError] = useState('')
  const [notice, setNotice] = useState('')
  const [stale, setStale] = useState<{ currentRevision: number } | null>(null)
  const [templateError, setTemplateError] = useState('')
  const [bulkError, setBulkError] = useState('')
  const [confirmDelete, setConfirmDelete] = useState(false)
  const [creatingTemplate, setCreatingTemplate] = useState(false)
  const [multiMode, setMultiMode] = useState(false)
  const [multiSelected, setMultiSelected] = useState<Set<string>>(new Set())
  const [bulkSaving, setBulkSaving] = useState(false)
  const [sidebarOpen, setSidebarOpen] = useState(false)
  const [showHelp, setShowHelp] = useState(false)
  const [note, setNote] = useState('')
  const [historyReloadKey, setHistoryReloadKey] = useState(0)
  const [skillIds, setSkillIds] = useState<string[]>([])
  const [allSkills, setAllSkills] = useState<Skill[]>([])
  const [allSkillsError, setAllSkillsError] = useState('')
  // Skills are only sent on save once the agent's current list was loaded and
  // the user changed it; savedSkillIds is the last list confirmed by the server.
  const [skillsStatus, setSkillsStatus] = useState<'loading' | 'loaded' | 'error'>('loaded')
  const [skillsLoadError, setSkillsLoadError] = useState('')
  const [savedSkillIds, setSavedSkillIds] = useState<string[]>([])
  const skillsLoadSeq = useRef(0)
  const savingRef = useRef(false)
  const skillsDirty = skillsStatus === 'loaded' && !sameIds(skillIds, savedSkillIds)
  const selectedIdRef = useRef<string | null>(null)
  const [searchParams, setSearchParams] = useSearchParams()
  // True once the user explicitly chose "New" (or deleted the last agent), so
  // store refreshes don't auto-select an agent over the empty form.
  const [creatingNew, setCreatingNew] = useState(false)

  const dirty = selected
    ? JSON.stringify(form) !== JSON.stringify(formFromAgent(selected)) || note.trim() !== '' || skillsDirty
    : creatingNew && (JSON.stringify(form) !== JSON.stringify({ ...EMPTY, provider_config_id: form.provider_config_id }) || skillIds.length > 0)
  const guard = useLeaveGuard(dirty, { body: <p>Your edits to this agent config are not saved and will be lost.</p> })

  // Keep the agent's current labels listed even if no workflow triggers an
  // agent there any more, so they stay visible and can be removed.
  const availableLabels = [...new Set([...agentLabelNames(workflows), ...parseAgentLabels(form.labels)])]

  useEffect(() => {
    fetchAgents()
    fetchWorkflows()
    fetchProviderConfigs()
    loadAllSkills()
  }, [fetchAgents, fetchWorkflows, fetchProviderConfigs]) // eslint-disable-line react-hooks/exhaustive-deps

  function loadAllSkills() {
    setAllSkillsError('')
    api.skills
      .list()
      .then((l) => setAllSkills(l ?? []))
      .catch((e: unknown) => setAllSkillsError(errMessage(e)))
  }

  function loadAgentSkills(id: string) {
    const seq = ++skillsLoadSeq.current
    setSkillsStatus('loading')
    setSkillsLoadError('')
    api.agents
      .skills(id)
      .then((l) => {
        if (seq !== skillsLoadSeq.current || selectedIdRef.current !== id) return
        const ids = (l ?? []).map((s) => s.id)
        setSkillIds(ids)
        setSavedSkillIds(ids)
        setSkillsStatus('loaded')
      })
      .catch((e: unknown) => {
        if (seq !== skillsLoadSeq.current || selectedIdRef.current !== id) return
        setSkillsLoadError(errMessage(e))
        setSkillsStatus('error')
      })
  }

  useEffect(() => {
    if (selected || creatingNew || agents.length === 0) return
    selectAgent(agents.find((a) => a.id === searchParams.get('agent')) ?? agents[0])
  }, [agents, selected, creatingNew]) // eslint-disable-line react-hooks/exhaustive-deps

  useEffect(() => {
    const provider = providerConfigs.find((pc) => pc.id === form.provider_config_id)?.provider
    if (provider !== 'claude') return
    fetchClaudeOptions()
  }, [form.provider_config_id, providerConfigs]) // eslint-disable-line react-hooks/exhaustive-deps

  // Re-selecting the current agent (after Update, Active toggle, Restore)
  // keeps its skill picks; switching agents resets and reloads them.
  function selectAgent(a: AgentConfig, opts?: { keepSkills?: boolean }) {
    setError('')
    setStale(null)
    setNotice('')
    setNote('')
    setCreatingNew(false)
    setSearchParams({ agent: a.id }, { replace: true })
    const switching = a.id !== selectedIdRef.current
    selectedIdRef.current = a.id
    if (switching && !opts?.keepSkills) {
      setSkillIds([])
      setSavedSkillIds([])
      loadAgentSkills(a.id)
    }
    setSelected(a)
    setForm(formFromAgent(a))
  }

  function handleRestored(config: AgentConfig) {
    selectAgent(config)
    fetchAgents()
  }

  function newAgent() {
    setError('')
    setNotice('')
    setCreatingNew(true)
    setSearchParams({}, { replace: true })
    selectedIdRef.current = null
    skillsLoadSeq.current++
    setSkillIds([])
    setSavedSkillIds([])
    setSkillsStatus('loaded')
    setSkillsLoadError('')
    setSelected(null)
    // Preserve whatever provider config was already chosen (if any) so
    // switching templates doesn't force re-picking it every time.
    setForm((f) => ({ ...EMPTY, provider_config_id: f.provider_config_id }))
  }

  async function applyTemplate(t: typeof TEMPLATES[0]) {
    setCreatingTemplate(true)
    setShowTemplates(false)
    setTemplateError('')
    try {
      const providerConfigId = form.provider_config_id || providerConfigs[0]?.id || ''
      if (!providerConfigId) {
        setTemplateError('Create a provider config first (Providers page) before applying a template.')
        return
      }
      const { config, labelConflict } = await createAgent({ ...t, provider_config_id: providerConfigId, fallback_provider_config_ids: [] })
      // Skills picked on the New form are attached to the template's agent.
      const onNewForm = selectedIdRef.current === null
      const picks = onNewForm ? skillIds : []
      let attachError = ''
      let attached = false
      if (picks.length > 0) {
        try {
          await api.agents.setSkills(config.id, picks)
          attached = true
        } catch (e: unknown) {
          attachError = `Agent saved, but attaching skills failed: ${errMessage(e)}`
        }
      }
      if (picks.length > 0 && selectedIdRef.current === null) {
        setSkillIds(picks)
        setSavedSkillIds(attached ? picks : [])
        setSkillsStatus('loaded')
        selectAgent(config, { keepSkills: true })
      } else {
        selectAgent(config)
      }
      if (labelConflict) {
        setNotice(`Agent created but started disabled — label conflict with active config "${labelConflict}".`)
      }
      if (attachError) setError(attachError)
    } catch (e: unknown) {
      setTemplateError(errMessage(e))
    } finally {
      setCreatingTemplate(false)
    }
  }

  async function handleSave(revisionOverride?: number) {
    if (savingRef.current) return
    savingRef.current = true
    setSaving(true)
    setError('')
    setNotice('')
    setStale(null)
    // Snapshot: the user may switch agents or edit picks while requests run.
    const id = selected?.id ?? null
    const picks = skillIds
    const sendSkills = selected ? skillsDirty : picks.length > 0
    try {
      let savedConfig: AgentConfig
      let nextNotice = ''
      let skillsError = ''
      let attached = false
      if (selected) {
        const { config: updated, labelConflict } = await updateAgent(selected.id, { ...toPayload(form), note: note.trim() || undefined }, { revision: revisionOverride ?? selected.revision })
        savedConfig = updated
        if (labelConflict) {
          nextNotice = `Saved, but this label is also handled by active config "${labelConflict}" — failover will run them in priority order.`
        }
      } else {
        const { config, labelConflict } = await createAgent(toPayload(form) as Parameters<typeof createAgent>[0])
        savedConfig = config
        if (labelConflict) {
          nextNotice = `Agent created but started disabled — label conflict with active config "${labelConflict}".`
        }
      }
      if (sendSkills) {
        try {
          await api.agents.setSkills(savedConfig.id, picks)
          attached = true
        } catch (e: unknown) {
          skillsError = `Agent saved, but attaching skills failed: ${errMessage(e)}`
        }
      }
      setHistoryReloadKey((k) => k + 1)
      if (selectedIdRef.current !== id) return // user moved on; don't jump back
      setNote('')
      if (id !== null) {
        if (attached) setSavedSkillIds(picks)
        selectAgent(savedConfig)
      } else {
        // Created from the New form: keep the picks; a failed attach stays dirty.
        setSkillIds(picks)
        setSavedSkillIds(attached ? picks : [])
        setSkillsStatus('loaded')
        selectAgent(savedConfig, { keepSkills: true })
      }
      setNotice(nextNotice)
      setError(skillsError)
    } catch (e: unknown) {
      const s = staleRevisionOf(e)
      if (s && selectedIdRef.current === id) {
        setStale({ currentRevision: s.current_revision })
        return
      }
      if (selectedIdRef.current === id) setError(errMessage(e))
    } finally {
      savingRef.current = false
      setSaving(false)
    }
  }

  // Takes only the remotely-changed bits (enabled, and the revision when this
  // PATCH was the only write) into `selected`, leaving the form draft alone. If
  // someone else wrote in between, the old revision is kept so the next full
  // save still gets a conflict instead of silently adopting their change.
  function applyRemoteMeta(config: AgentConfig) {
    setSelected((prev) => {
      if (!prev || prev.id !== config.id) return prev
      const only = typeof prev.revision === 'number' && config.revision === prev.revision + 1
      return { ...prev, enabled: config.enabled, ...(only ? { revision: config.revision, updated_at: config.updated_at } : {}) }
    })
  }

  async function handleToggleEnabled() {
    if (!selected) return
    const id = selected.id
    setSaving(true)
    setError('')
    try {
      // Only `enabled` is sent: a half-typed draft is neither saved nor needed.
      const { config } = await api.agents.patch(id, { enabled: !selected.enabled })
      await fetchAgents()
      if (selectedIdRef.current === id) applyRemoteMeta(config)
    } catch (e: unknown) {
      if (selectedIdRef.current === id) setError(errMessage(e))
    } finally {
      setSaving(false)
    }
  }

  async function handleBulkToggle(enable: boolean) {
    if (multiSelected.size === 0) return
    setBulkSaving(true)
    setBulkError('')
    try {
      const toUpdate = agents.filter((a) => multiSelected.has(a.id))
      const results = await Promise.all(toUpdate.map((a) => api.agents.patch(a.id, { enabled: enable })))
      await fetchAgents()
      // The open form shows the new Active/Disabled state and keeps its draft.
      for (const { config } of results) {
        if (config.id === selectedIdRef.current) applyRemoteMeta(config)
      }
      setMultiSelected(new Set())
    } catch (e: unknown) {
      setBulkError(errMessage(e))
    } finally {
      setBulkSaving(false)
    }
  }

  async function handleLoadNewer() {
    if (!selected) return
    setSaving(true)
    try {
      const fresh = await api.agents.get(selected.id)
      await fetchAgents()
      selectAgent(fresh)
    } catch (e: unknown) {
      setError(errMessage(e))
    } finally {
      setSaving(false)
    }
  }

  function handleDelete() {
    if (!selected) return
    setConfirmDelete(true)
  }

  async function performDelete() {
    if (!selected) return
    setDeleting(true)
    try {
      const remaining = agents.filter((a) => a.id !== selected.id)
      await deleteAgent(selected.id)
      setConfirmDelete(false)
      if (remaining.length > 0) selectAgent(remaining[0])
      else newAgent()
    } finally {
      setDeleting(false)
    }
  }

  return (
    <>
    {guard.dialog}
    <PageFrame
      title="Agents"
      testId="agents-page"
      help={{ onClick: () => setShowHelp(true), title: 'About agent configs' }}
      actions={
        <Button size="sm" className="md:hidden" onClick={() => setSidebarOpen(true)}>
          Configs
        </Button>
      }
    >
      <div className="flex items-start gap-6">
        <AgentSidebar
          agents={agents}
          selected={selected}
          onSelect={(a) => guard.confirm(() => selectAgent(a))}
          onNew={() => guard.confirm(newAgent)}
          multiMode={multiMode}
          setMultiMode={setMultiMode}
          multiSelected={multiSelected}
          setMultiSelected={setMultiSelected}
          onBulkToggle={handleBulkToggle}
          bulkSaving={bulkSaving}
          showTemplates={showTemplates}
          setShowTemplates={setShowTemplates}
          creatingTemplate={creatingTemplate}
          onApplyTemplate={(t) => guard.confirm(() => void applyTemplate(t))}
          templateError={templateError}
          bulkError={bulkError}
          isOpen={sidebarOpen}
          onClose={() => setSidebarOpen(false)}
        />

        <AgentConfigForm
          selected={selected}
          form={form}
          setForm={setForm}
          availableLabels={availableLabels}
          providerConfigs={providerConfigs}
          claudeOptions={claudeOptions}
          saving={saving}
          deleting={deleting}
          onSave={() => void handleSave()}
          onDelete={handleDelete}
          error={error}
          notice={notice}
          staleNotice={stale ? <StaleSaveNotice what="agent" busy={saving} onLoadNewer={() => void handleLoadNewer()} onSaveAnyway={() => void handleSave(stale.currentRevision)} /> : undefined}
          onToggleEnabled={handleToggleEnabled}
          note={note}
          setNote={setNote}
          onRestored={handleRestored}
          historyReloadKey={historyReloadKey}
          skills={allSkills}
          skillIds={skillIds}
          onSkillIdsChange={setSkillIds}
          skillsStatus={skillsStatus}
          skillsError={skillsLoadError}
          onRetrySkills={() => selected && loadAgentSkills(selected.id)}
          allSkillsError={allSkillsError}
          onRetryAllSkills={loadAllSkills}
          dirty={dirty}
        />
      </div>

      {confirmDelete && selected && (
        <ConfirmDialog
          destructive
          title={`Delete agent "${selected.name}"?`}
          confirmLabel="Delete agent"
          onCancel={() => setConfirmDelete(false)}
          onConfirm={performDelete}
        >
          <p>
            The agent, its saved version history and experiments are permanently deleted. Labels it handles will have no
            agent unless another enabled config covers them, and past runs keep their logs but lose the link to this agent.
          </p>
        </ConfirmDialog>
      )}

      {showHelp && (
        <HelpModal title="About Agent Configs" onClose={() => setShowHelp(false)}>
          <AgentsHelp />
        </HelpModal>
      )}
    </PageFrame>
    </>
  )
}

// Form state as loaded from a stored agent; also the baseline for dirty checks.
function formFromAgent(a: AgentConfig): FormState {
  return {
    name: a.name,
    provider_config_id: a.provider_config_id,
    fallback_provider_config_ids: a.fallback_provider_config_ids ?? [],
    escalation_ladder: a.escalation_ladder ?? [],
    system_prompt: a.system_prompt,
    labels: a.labels,
    max_tokens: a.max_tokens,
    timeout_secs: a.timeout_secs,
    max_turns: a.max_turns,
    priority: a.priority ?? 0,
    max_retries: a.max_retries,
    retry_backoff_secs: a.retry_backoff_secs,
    resume_sessions: a.resume_sessions ?? true,
    subtasks_enabled: a.subtasks_enabled ?? false,
    cross_repo_subtasks_enabled: a.cross_repo_subtasks_enabled ?? false,
    review_fanout_enabled: a.review_fanout_enabled ?? false,
    review_fanout_min_lines: a.review_fanout_min_lines ?? 400,
    review_fanout_min_files: a.review_fanout_min_files ?? 15,
    max_subtasks: a.max_subtasks ?? 10,
    max_cost_usd: a.max_cost_usd ?? 0,
    effort: a.effort ?? '',
    permission_mode: a.permission_mode ?? '',
    enabled_plugins: a.enabled_plugins ?? '[]',
    enabled_mcp_servers: a.enabled_mcp_servers ?? '[]',
    ...listFormState(a),
  }
}

// Loads an agent's stored command lists into line text; an unreadable list
// leaves the box empty and is reported so the form can show the raw value.
function listFormState(a: AgentConfig): Pick<FormState, 'command_allowlist' | 'command_denylist' | 'command_lists_broken' | 'command_lists_touched'> {
  const allow = parseStoredCommandList(a.command_allowlist)
  const deny = parseStoredCommandList(a.command_denylist)
  const broken: NonNullable<FormState['command_lists_broken']> = {}
  if (!allow.ok) broken.allowlist = { raw: allow.raw, error: allow.error }
  if (!deny.ok) broken.denylist = { raw: deny.raw, error: deny.error }
  return {
    command_allowlist: allow.ok ? patternsToText(allow.patterns) : '',
    command_denylist: deny.ok ? patternsToText(deny.patterns) : '',
    command_lists_broken: broken,
    command_lists_touched: {},
  }
}
