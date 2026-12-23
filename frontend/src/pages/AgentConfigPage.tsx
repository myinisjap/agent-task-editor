import { useEffect, useRef, useState } from 'react'
import { useSearchParams } from 'react-router-dom'
import { api, type AgentConfig, type Skill } from '../api/client'
import { useAgentsStore } from '../stores/agents'
import { useWorkflowStore } from '../stores/workflow'
import { useProviderConfigsStore } from '../stores/providerConfigs'
import { parseStoredCommandList, patternsToJSON, patternsToText, textToPatterns } from '../lib/commandList'
import { EMPTY as TEMPLATE_EMPTY, TEMPLATES } from '../lib/agentTemplates'
import AgentSidebar from '../components/agents/AgentSidebar'
import AgentConfigForm, { type FormState } from '../components/agents/AgentConfigForm'
import ConfirmDialog from '../components/shared/ConfirmDialog'
import { errMessage } from '../lib/errMessage'
import { agentLabelNames } from '../lib/defaultWorkflow'
import { parseAgentLabels } from '../lib/setupStatus'
import HelpModal from '../components/shared/HelpModal'
import { Button, PageFrame } from '../components/ui'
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
  const selectedIdRef = useRef<string | null>(null)
  const [searchParams, setSearchParams] = useSearchParams()
  // True once the user explicitly chose "New" (or deleted the last agent), so
  // store refreshes don't auto-select an agent over the empty form.
  const [creatingNew, setCreatingNew] = useState(false)

  // Keep the agent's current labels listed even if no workflow triggers an
  // agent there any more, so they stay visible and can be removed.
  const availableLabels = [...new Set([...agentLabelNames(workflows), ...parseAgentLabels(form.labels)])]

  useEffect(() => {
    fetchAgents()
    fetchWorkflows()
    fetchProviderConfigs()
    api.skills.list().then((l) => setAllSkills(l ?? [])).catch(() => setAllSkills([]))
  }, [fetchAgents, fetchWorkflows, fetchProviderConfigs])

  useEffect(() => {
    if (selected || creatingNew || agents.length === 0) return
    selectAgent(agents.find((a) => a.id === searchParams.get('agent')) ?? agents[0])
  }, [agents, selected, creatingNew]) // eslint-disable-line react-hooks/exhaustive-deps

  useEffect(() => {
    const provider = providerConfigs.find((pc) => pc.id === form.provider_config_id)?.provider
    if (provider !== 'claude') return
    fetchClaudeOptions()
  }, [form.provider_config_id, providerConfigs]) // eslint-disable-line react-hooks/exhaustive-deps

  function selectAgent(a: AgentConfig) {
    setError('')
    setNotice('')
    setNote('')
    setCreatingNew(false)
    setSearchParams({ agent: a.id }, { replace: true })
    selectedIdRef.current = a.id
    setSkillIds([])
    api.agents
      .skills(a.id)
      .then((l) => {
        if (selectedIdRef.current === a.id) setSkillIds((l ?? []).map((s) => s.id))
      })
      .catch(() => {})
    setSelected(a)
    setForm({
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
    })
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
    setSkillIds([])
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
      selectAgent(config)
      if (labelConflict) {
        setNotice(`Agent created but started disabled — label conflict with active config "${labelConflict}".`)
      }
    } catch (e: unknown) {
      setTemplateError(errMessage(e))
    } finally {
      setCreatingTemplate(false)
    }
  }

  // Skill attachment is a separate PUT after the agent itself is saved.
  async function saveSkills(id: string) {
    try {
      await api.agents.setSkills(id, skillIds)
      return ''
    } catch (e: unknown) {
      return `Agent saved, but attaching skills failed: ${errMessage(e)}`
    }
  }

  async function handleSave() {
    setSaving(true)
    setError('')
    setNotice('')
    let savedConfig: AgentConfig | null = null
    let nextNotice = ''
    let skillsError = ''
    try {
      if (selected) {
        const { config: updated, labelConflict } = await updateAgent(selected.id, { ...toPayload(form), enabled: !!selected.enabled, note: note.trim() || undefined })
        skillsError = await saveSkills(selected.id)
        savedConfig = updated
        if (labelConflict) {
          nextNotice = `Saved, but this label is also handled by active config "${labelConflict}" — failover will run them in priority order.`
        }
      } else {
        const { config, labelConflict } = await createAgent(toPayload(form) as Parameters<typeof createAgent>[0])
        skillsError = await saveSkills(config.id)
        savedConfig = config
        if (labelConflict) {
          nextNotice = `Agent created but started disabled — label conflict with active config "${labelConflict}".`
        }
      }
      setNote('')
      setHistoryReloadKey((k) => k + 1)
      if (savedConfig) selectAgent(savedConfig)
      setNotice(nextNotice)
      setError(skillsError)
    } catch (e: unknown) {
      setError(errMessage(e))
    } finally {
      setSaving(false)
    }
  }

  async function handleToggleEnabled() {
    if (!selected) return
    setSaving(true)
    setError('')
    try {
      const { config } = await updateAgent(selected.id, { ...toPayload(form), enabled: !selected.enabled })
      selectAgent(config)
    } catch (e: unknown) {
      setError(errMessage(e))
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
      await Promise.all(
        toUpdate.map((a) =>
          api.agents.update(a.id, {
            name: a.name,
            provider_config_id: a.provider_config_id,
            system_prompt: a.system_prompt,
            labels: a.labels,
            max_tokens: a.max_tokens,
            timeout_secs: a.timeout_secs,
            max_turns: a.max_turns,
            priority: a.priority ?? 0,
            max_retries: a.max_retries,
            retry_backoff_secs: a.retry_backoff_secs,
            resume_sessions: a.resume_sessions ?? true,
            max_cost_usd: a.max_cost_usd ?? 0,
            effort: a.effort ?? '',
            permission_mode: a.permission_mode ?? '',
            enabled_plugins: a.enabled_plugins ?? '[]',
            enabled_mcp_servers: a.enabled_mcp_servers ?? '[]',
            enabled: enable,
          })
        )
      )
      await fetchAgents()
      setMultiSelected(new Set())
    } catch (e: unknown) {
      setBulkError(errMessage(e))
    } finally {
      setBulkSaving(false)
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
          onSelect={selectAgent}
          onNew={newAgent}
          multiMode={multiMode}
          setMultiMode={setMultiMode}
          multiSelected={multiSelected}
          setMultiSelected={setMultiSelected}
          onBulkToggle={handleBulkToggle}
          bulkSaving={bulkSaving}
          showTemplates={showTemplates}
          setShowTemplates={setShowTemplates}
          creatingTemplate={creatingTemplate}
          onApplyTemplate={applyTemplate}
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
          onSave={handleSave}
          onDelete={handleDelete}
          error={error}
          notice={notice}
          onToggleEnabled={handleToggleEnabled}
          note={note}
          setNote={setNote}
          onRestored={handleRestored}
          historyReloadKey={historyReloadKey}
          skills={allSkills}
          skillIds={skillIds}
          onSkillIdsChange={setSkillIds}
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
  )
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
