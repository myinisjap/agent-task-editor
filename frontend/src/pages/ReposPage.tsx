import { useEffect, useState } from 'react'
import { Button, PageFrame, controlClasses } from '../components/ui'
import { api, staleRevisionOf, type Repo, type Skill, type RuntimeLanguagePin, type RuntimeCICheck, type Workflow, type VerifySuggestion, type ProviderConfig } from '../api/client'
import SkillPicker from '../components/skills/SkillPicker'
import LessonsPanel from '../components/lessons/LessonsPanel'
import RepoMapPanel from '../components/repomap/RepoMapPanel'
import VerifyTry from '../components/repos/VerifyTry'
import RepoCloneStatus, { repoNotReady } from '../components/repos/RepoCloneStatus'
import { useRepoCloneSync } from '../components/repos/useRepoCloneSync'
import ConfirmDialog from '../components/shared/ConfirmDialog'
import StaleSaveNotice from '../components/shared/StaleSaveNotice'
import HelpModal from '../components/shared/HelpModal'
import { ReposHelp } from '../components/shared/pageHelp'

type IssueSyncUpdatePolicy = 'gate' | 'always' | 'never'
type IssueSyncGoneAction = 'flag' | 'archive' | 'move'

// Mirrors the backend allowlist (backend/internal/agent/runtime/runtime.go).
const RUNTIME_LANGUAGE_IDS = ['go', 'node', 'python', 'rust', 'ruby', 'java', 'godot'] as const
type RuntimeLanguageId = (typeof RUNTIME_LANGUAGE_IDS)[number]

// Mirrors the backend version regex (^[A-Za-z0-9][A-Za-z0-9._-]{0,31}$).
const RUNTIME_VERSION_RE = /^[A-Za-z0-9][A-Za-z0-9._-]{0,31}$/

// A form row for one runtime language pin. `source` is set only when the row
// was pre-filled by "Detect from repo", to show the hint (e.g. "from go.mod").
type RuntimeRow = { id: RuntimeLanguageId; version: string; source?: string }

function parseRuntimeLanguages(json: string | undefined): RuntimeRow[] {
  if (!json) return []
  try {
    const parsed = JSON.parse(json) as RuntimeLanguagePin[]
    if (!Array.isArray(parsed)) return []
    return parsed
      .filter((p): p is RuntimeLanguagePin => !!p && RUNTIME_LANGUAGE_IDS.includes(p.id as RuntimeLanguageId))
      .map((p) => ({ id: p.id as RuntimeLanguageId, version: p.version }))
  } catch {
    return []
  }
}

/** Returns null if every row is valid, else a human-readable error. */
function validateRuntimeRows(rows: RuntimeRow[]): string | null {
  const seen = new Set<string>()
  for (const row of rows) {
    if (seen.has(row.id)) return `Duplicate runtime language: ${row.id}`
    seen.add(row.id)
    if (!RUNTIME_VERSION_RE.test(row.version)) {
      return `Invalid version for ${row.id}: "${row.version}"`
    }
  }
  return null
}

export const PR_ASSOCS = ['OWNER', 'MEMBER', 'COLLABORATOR', 'CONTRIBUTOR', 'FIRST_TIME_CONTRIBUTOR', 'FIRST_TIMER', 'NONE'] as const
const DEFAULT_PR_ASSOCS = ['OWNER', 'MEMBER', 'COLLABORATOR']

type EditForm = {
  name: string
  path: string
  remote_url: string
  workflow_id: string
  issue_sync_enabled: boolean
  issue_sync_label: string
  issue_writeback_enabled: boolean
  issue_writeback_label: string
  pr_review_auto_transition_enabled: boolean
  review_reply_enabled: boolean
  review_reply_resolve_enabled: boolean
  issue_sync_update_policy: IssueSyncUpdatePolicy
  issue_sync_gone_action: IssueSyncGoneAction
  issue_sync_gone_label: string
  issue_comment_sync_enabled: boolean
  // Empty string = no repo-specific cap (falls back to the global
  // MAX_WORKERS). Kept as a string so the input can be blank rather than 0.
  max_concurrent_runs: string
  runtimeRows: RuntimeRow[]
  // Authoritative post-run verification (blank command = disabled). The
  // timeout is a string so the input can be blank (server default 600s).
  verify_command: string
  verify_timeout_seconds: string
  preview_command: string
  preview_routes: string
  preview_paths_glob: string
  design_kit_paths: string
  // Review-only PR path (opt-in).
  pr_review_enabled: boolean
  pr_review_author_assocs: string[]
  pr_review_label: string
  pr_review_skip_drafts: boolean
  pr_review_workflow_id: string
  pr_review_target_label: string
  auto_merge_mode: 'off' | 'when_green'
  auto_merge_method: 'squash' | 'merge' | 'rebase'
  auto_merge_without_approval: boolean
}

// State of the edit form's verify-command Suggest flow (one repo at a time).
interface VerifySuggestState {
  loading: boolean
  candidates: VerifySuggestion[]
  selected: number
  empty: boolean
  error: string
  aiLoading: boolean
  aiProvider: string
  providers: ProviderConfig[]
}

const BLANK_VERIFY_SUGGEST: VerifySuggestState = {
  loading: false,
  candidates: [],
  selected: 0,
  empty: false,
  error: '',
  aiLoading: false,
  aiProvider: '',
  providers: [],
}

const BLANK_FORM: EditForm = {
  name: '',
  path: '',
  remote_url: '',
  workflow_id: '',
  issue_sync_enabled: false,
  issue_sync_label: '',
  issue_writeback_enabled: false,
  issue_writeback_label: '',
  pr_review_auto_transition_enabled: false,
  review_reply_enabled: false,
  review_reply_resolve_enabled: false,
  issue_sync_update_policy: 'gate',
  issue_sync_gone_action: 'flag',
  issue_sync_gone_label: '',
  issue_comment_sync_enabled: false,
  max_concurrent_runs: '',
  runtimeRows: [],
  verify_command: '',
  verify_timeout_seconds: '',
  preview_command: '',
  preview_routes: '',
  preview_paths_glob: '',
  design_kit_paths: '',
  pr_review_enabled: false,
  pr_review_author_assocs: [...DEFAULT_PR_ASSOCS],
  pr_review_label: '',
  pr_review_skip_drafts: true,
  pr_review_workflow_id: '',
  pr_review_target_label: '',
  auto_merge_mode: 'off',
  auto_merge_method: 'squash',
  auto_merge_without_approval: false,
}

/** The PATCH body for an edit form (the same mapping for the form as opened and as edited, so only real changes are sent). */
function repoBody(f: EditForm) {
  return {
    name: f.name.trim() || undefined,
    path: f.path.trim() || undefined,
    remote_url: f.remote_url.trim() || null,
    workflow_id: f.workflow_id || null,
    issue_sync_enabled: f.issue_sync_enabled,
    issue_sync_label: f.issue_sync_label.trim(),
    issue_writeback_enabled: f.issue_writeback_enabled,
    issue_writeback_label: f.issue_writeback_label.trim(),
    pr_review_auto_transition_enabled: f.pr_review_auto_transition_enabled,
    review_reply_enabled: f.review_reply_enabled,
    review_reply_resolve_enabled: f.review_reply_resolve_enabled,
    issue_sync_update_policy: f.issue_sync_update_policy,
    issue_sync_gone_action: f.issue_sync_gone_action,
    issue_sync_gone_label: f.issue_sync_gone_label.trim(),
    issue_comment_sync_enabled: f.issue_comment_sync_enabled,
    max_concurrent_runs: f.max_concurrent_runs.trim() ? Number(f.max_concurrent_runs) : null,
    runtime_languages: f.runtimeRows.map(({ id, version }) => ({ id, version })),
    verify_command: f.verify_command.trim(),
    verify_timeout_seconds: f.verify_timeout_seconds.trim() ? Number(f.verify_timeout_seconds) : undefined,
    preview_command: f.preview_command.trim(),
    preview_routes: f.preview_routes,
    preview_paths_glob: f.preview_paths_glob,
    design_kit_paths: f.design_kit_paths,
    pr_review_enabled: f.pr_review_enabled,
    pr_review_author_assocs: f.pr_review_author_assocs,
    pr_review_label: f.pr_review_label.trim(),
    pr_review_skip_drafts: f.pr_review_skip_drafts,
    pr_review_workflow_id: f.pr_review_workflow_id,
    pr_review_target_label: f.pr_review_target_label,
    auto_merge_mode: f.auto_merge_mode,
    auto_merge_method: f.auto_merge_method,
    auto_merge_without_approval: f.auto_merge_without_approval,
  }
}

export default function ReposPage() {
  const [repos, setRepos] = useState<Repo[]>([])
  const [workflows, setWorkflows] = useState<Workflow[]>([])
  const [loading, setLoading] = useState(true)
  const [editCICheck, setEditCICheck] = useState<RuntimeCICheck | null>(null)
  const [showForm, setShowForm] = useState(false)
  const [form, setForm] = useState<EditForm>({ ...BLANK_FORM })
  const [saving, setSaving] = useState(false)
  const [error, setError] = useState('')
  const [showHelp, setShowHelp] = useState(false)
  const [repoToRemove, setRepoToRemove] = useState<Repo | null>(null)
  const [mapOpenId, setMapOpenId] = useState<string | null>(null)

  // Inline edit state
  const [lessonsOpenId, setLessonsOpenId] = useState<string | null>(null)
  const [editingId, setEditingId] = useState<string | null>(null)
  const [editForm, setEditForm] = useState<EditForm>({ ...BLANK_FORM })
  const [editSaving, setEditSaving] = useState(false)
  const [editError, setEditError] = useState('')
  // The form as opened and the repo revision it came from: the diff base and If-Match.
  const [editBaseline, setEditBaseline] = useState<EditForm | null>(null)
  const [editRevision, setEditRevision] = useState<number | undefined>(undefined)
  const [editStale, setEditStale] = useState<number | null>(null)
  const [editDetecting, setEditDetecting] = useState(false)
  const [editDetectNote, setEditDetectNote] = useState('')
  const [verifySuggest, setVerifySuggest] = useState<VerifySuggestState>({ ...BLANK_VERIFY_SUGGEST })
  const [allSkills, setAllSkills] = useState<Skill[]>([])
  const [editSkillIds, setEditSkillIds] = useState<string[]>([])
  // Only PUT skills on save if the current attachments were fetched, so a failed
  // load can't wipe them.
  const [editSkillsLoaded, setEditSkillsLoaded] = useState(false)

  useEffect(() => {
    Promise.all([api.repos.list(), api.workflows.list()])
      .then(([r, w]) => {
        setRepos(r ?? [])
        setWorkflows(w ?? [])
      })
      .catch((e) => setError(String(e)))
      .finally(() => setLoading(false))
  }, [])

  useRepoCloneSync(setRepos)

  useEffect(() => {
    api.skills.list().then((l) => setAllSkills(l ?? [])).catch(() => setAllSkills([]))
  }, [])

  function workflowName(id?: string | null) {
    if (!id) return '—'
    return workflows.find((w) => w.id === id)?.name ?? id
  }

  /** Parse org/repo from a GitHub URL for auto-filling the Name field. */
  function parseGitHubName(url: string): string {
    const trimmed = url.trim()
    // HTTPS: https://github.com/org/repo[.git]
    const httpsMatch = trimmed.match(/^https:\/\/github\.com\/([^/]+)\/([^/]+?)(?:\.git)?\/?$/)
    if (httpsMatch) return `${httpsMatch[1]}/${httpsMatch[2]}`
    // SSH: git@github.com:org/repo[.git]
    const sshMatch = trimmed.match(/^git@github\.com:([^/]+)\/([^/]+?)(?:\.git)?$/)
    if (sshMatch) return `${sshMatch[1]}/${sshMatch[2]}`
    return ''
  }

  function handleRemoteUrlChange(e: React.ChangeEvent<HTMLInputElement>) {
    const url = e.target.value
    setForm((f) => {
      const parsed = parseGitHubName(url)
      return {
        ...f,
        remote_url: url,
        // Auto-fill name only when it hasn't been manually set
        name: f.name === '' || f.name === parseGitHubName(f.remote_url) ? parsed : f.name,
      }
    })
  }

  async function handleCreate(e: React.FormEvent) {
    e.preventDefault()
    const runtimeError = validateRuntimeRows(form.runtimeRows)
    if (runtimeError) {
      setError(runtimeError)
      return
    }
    setSaving(true)
    setError('')
    try {
      const repo = await api.repos.create({
        name: form.name.trim() || undefined,
        path: form.path.trim() || undefined,
        remote_url: form.remote_url.trim() || undefined,
        workflow_id: form.workflow_id || undefined,
        issue_sync_enabled: form.issue_sync_enabled,
        issue_sync_label: form.issue_sync_label.trim(),
        issue_writeback_enabled: form.issue_writeback_enabled,
        issue_writeback_label: form.issue_writeback_label.trim(),
        pr_review_auto_transition_enabled: form.pr_review_auto_transition_enabled,
        review_reply_enabled: form.review_reply_enabled,
        review_reply_resolve_enabled: form.review_reply_resolve_enabled,
        issue_sync_update_policy: form.issue_sync_update_policy,
        issue_sync_gone_action: form.issue_sync_gone_action,
        issue_sync_gone_label: form.issue_sync_gone_label.trim(),
        issue_comment_sync_enabled: form.issue_comment_sync_enabled,
        max_concurrent_runs: form.max_concurrent_runs.trim() ? Number(form.max_concurrent_runs) : undefined,
        runtime_languages: form.runtimeRows.map(({ id, version }) => ({ id, version })),
        verify_command: form.verify_command.trim() || undefined,
        verify_timeout_seconds: form.verify_timeout_seconds.trim() ? Number(form.verify_timeout_seconds) : undefined,
        preview_command: form.preview_command.trim() || undefined,
        preview_routes: form.preview_routes.trim() || undefined,
        preview_paths_glob: form.preview_paths_glob.trim() || undefined,
        design_kit_paths: form.design_kit_paths.trim() || undefined,
        auto_merge_mode: form.auto_merge_mode,
        auto_merge_method: form.auto_merge_method,
        auto_merge_without_approval: form.auto_merge_without_approval,
      })
      setRepos((r) => [...r, repo])
      setShowForm(false)
      setForm({ ...BLANK_FORM })
    } catch (e) {
      setError(String(e))
    } finally {
      setSaving(false)
    }
  }

  function startEdit(repo: Repo) {
    setEditingId(repo.id)
    setVerifySuggest({ ...BLANK_VERIFY_SUGGEST })
    setEditCICheck(null)
    api.repos
      .runtimeCICheck(repo.id)
      .then((c) => setEditCICheck(c ?? null))
      .catch(() => {})
    const opened: EditForm = {
      name: repo.name,
      path: repo.path,
      remote_url: repo.remote_url ?? '',
      workflow_id: repo.workflow_id ?? '',
      issue_sync_enabled: !!repo.issue_sync_enabled,
      issue_sync_label: repo.issue_sync_label ?? '',
      issue_writeback_enabled: !!repo.issue_writeback_enabled,
      issue_writeback_label: repo.issue_writeback_label ?? '',
      pr_review_auto_transition_enabled: !!repo.pr_review_auto_transition_enabled,
      review_reply_enabled: !!repo.review_reply_enabled,
      review_reply_resolve_enabled: !!repo.review_reply_resolve_enabled,
      issue_sync_update_policy: repo.issue_sync_update_policy ?? 'gate',
      issue_sync_gone_action: repo.issue_sync_gone_action ?? 'flag',
      issue_sync_gone_label: repo.issue_sync_gone_label ?? '',
      issue_comment_sync_enabled: !!repo.issue_comment_sync_enabled,
      max_concurrent_runs: repo.max_concurrent_runs != null ? String(repo.max_concurrent_runs) : '',
      runtimeRows: parseRuntimeLanguages(repo.runtime_languages),
      verify_command: repo.verify_command ?? '',
      verify_timeout_seconds: repo.verify_timeout_seconds ? String(repo.verify_timeout_seconds) : '',
      preview_command: repo.preview_command ?? '',
      preview_routes: repo.preview_routes ?? '',
      preview_paths_glob: repo.preview_paths_glob ?? '',
      design_kit_paths: repo.design_kit_paths ?? '',
      pr_review_enabled: !!repo.pr_review_enabled,
      pr_review_author_assocs: repo.pr_review_author_assocs?.length ? [...repo.pr_review_author_assocs] : [...DEFAULT_PR_ASSOCS],
      pr_review_label: repo.pr_review_label ?? '',
      pr_review_skip_drafts: repo.pr_review_skip_drafts ?? true,
      pr_review_workflow_id: repo.pr_review_workflow_id ?? '',
      pr_review_target_label: repo.pr_review_target_label ?? '',
      auto_merge_mode: repo.auto_merge_mode === 'when_green' ? 'when_green' : 'off',
      auto_merge_method: repo.auto_merge_method === 'merge' || repo.auto_merge_method === 'rebase' ? repo.auto_merge_method : 'squash',
      auto_merge_without_approval: !!repo.auto_merge_without_approval,
    }
    setEditForm(opened)
    setEditBaseline(opened)
    setEditRevision(repo.revision)
    setEditStale(null)
    setEditError('')
    setEditDetectNote('')
    setEditSkillIds([])
    setEditSkillsLoaded(false)
    api.repos
      .skills(repo.id)
      .then((l) => {
        setEditSkillIds((l ?? []).map((x) => x.id))
        setEditSkillsLoaded(true)
      })
      .catch(() => {})
  }

  function cancelEdit() {
    setEditingId(null)
    setVerifySuggest({ ...BLANK_VERIFY_SUGGEST })
    setEditForm({ ...BLANK_FORM })
    setEditError('')
    setEditDetectNote('')
  }

  function handleUpdate(e: React.FormEvent) {
    e.preventDefault()
    void saveEdit()
  }

  async function loadNewerRepo() {
    if (!editingId) return
    try {
      const fresh = await api.repos.get(editingId)
      setRepos((r) => r.map((x) => (x.id === fresh.id ? fresh : x)))
      startEdit(fresh)
    } catch (err) {
      setEditError(String(err))
    }
  }

  async function saveEdit(revisionOverride?: number) {
    if (!editingId) return
    const runtimeError = validateRuntimeRows(editForm.runtimeRows)
    if (runtimeError) {
      setEditError(runtimeError)
      return
    }
    setEditSaving(true)
    setEditError('')
    setEditStale(null)
    try {
      // Send only what the person changed, so everything else keeps whatever it is now.
      const base = repoBody(editBaseline ?? editForm)
      const cur = repoBody(editForm)
      const changes: Partial<typeof cur> = {}
      for (const k of Object.keys(cur) as (keyof typeof cur)[]) {
        if (JSON.stringify(cur[k]) !== JSON.stringify(base[k])) (changes as Record<string, unknown>)[k] = cur[k]
      }
      // Nothing changed: no request, but changed skills are still saved below.
      if (Object.keys(changes).length > 0) {
        const updated = await api.repos.update(editingId, changes, { revision: revisionOverride ?? editRevision })
        setRepos((r) => r.map((x) => (x.id === editingId ? updated : x)))
      }
      if (editSkillsLoaded) {
        try {
          await api.repos.setSkills(editingId, editSkillIds)
          api.skills.list().then((l) => setAllSkills(l ?? [])).catch(() => {})
        } catch (err) {
          setEditError(`Repo saved, but attaching skills failed: ${String(err)}`)
          return
        }
      }
      cancelEdit()
    } catch (e) {
      const stale = staleRevisionOf(e)
      if (stale) {
        setEditStale(stale.current_revision)
        return
      }
      setEditError(String(e))
    } finally {
      setEditSaving(false)
    }
  }

  // ----- Runtime row helpers (shared by both the create and edit forms) -----

  function addRuntimeRow(setter: React.Dispatch<React.SetStateAction<EditForm>>) {
    setter((f) => {
      const used = new Set(f.runtimeRows.map((r) => r.id))
      const next = RUNTIME_LANGUAGE_IDS.find((id) => !used.has(id))
      if (!next) return f
      return { ...f, runtimeRows: [...f.runtimeRows, { id: next, version: '' }] }
    })
  }

  function removeRuntimeRow(setter: React.Dispatch<React.SetStateAction<EditForm>>, index: number) {
    setter((f) => ({ ...f, runtimeRows: f.runtimeRows.filter((_, i) => i !== index) }))
  }

  function updateRuntimeRow(
    setter: React.Dispatch<React.SetStateAction<EditForm>>,
    index: number,
    patch: Partial<RuntimeRow>,
  ) {
    setter((f) => ({
      ...f,
      runtimeRows: f.runtimeRows.map((row, i) => (i === index ? { ...row, ...patch, source: undefined } : row)),
    }))
  }

  async function detectRuntime(
    repoId: string,
    setter: React.Dispatch<React.SetStateAction<EditForm>>,
    setDetectingFlag: React.Dispatch<React.SetStateAction<boolean>>,
    setNote: React.Dispatch<React.SetStateAction<string>>,
  ) {
    setDetectingFlag(true)
    setNote('')
    try {
      const { suggestions } = await api.repos.detectRuntime(repoId)
      if (!suggestions || suggestions.length === 0) {
        setNote('Nothing detected.')
        return
      }
      setter((f) => ({
        ...f,
        runtimeRows: suggestions.map((s) => ({ id: s.id as RuntimeLanguageId, version: s.version, source: s.source })),
      }))
      setNote('')
    } catch (e) {
      setNote(`Detection failed: ${String(e)}`)
    } finally {
      setDetectingFlag(false)
    }
  }

  // Fills the verify command field (unsaved) from the deterministic rules.
  async function suggestVerify(repoId: string) {
    setVerifySuggest({ ...BLANK_VERIFY_SUGGEST, loading: true })
    try {
      const { suggestions } = await api.repos.suggestVerify(repoId)
      const candidates = (suggestions ?? []).slice(0, 3)
      if (candidates.length === 0) {
        setVerifySuggest({ ...BLANK_VERIFY_SUGGEST, empty: true })
        api.providerConfigs
          .list()
          .then((providers) => setVerifySuggest((v) => ({ ...v, providers })))
          .catch(() => {})
        return
      }
      setEditForm((f) => ({ ...f, verify_command: candidates[0].command }))
      setVerifySuggest({ ...BLANK_VERIFY_SUGGEST, candidates, selected: 0 })
    } catch (e) {
      setVerifySuggest({ ...BLANK_VERIFY_SUGGEST, error: `Suggest failed: ${String(e)}` })
    }
  }

  // Ask the AI (read-only, UI-only fallback) when the rules found nothing.
  async function askVerifyAI(repoId: string) {
    const provider = verifySuggest.aiProvider
    setVerifySuggest((v) => ({ ...v, aiLoading: true, error: '' }))
    try {
      const { suggestions } = await api.repos.suggestVerifyAI(repoId, provider || undefined)
      const candidates = (suggestions ?? []).slice(0, 3)
      if (candidates.length === 0) {
        setVerifySuggest((v) => ({ ...v, aiLoading: false, error: 'The AI did not propose a usable command.' }))
        return
      }
      setEditForm((f) => ({ ...f, verify_command: candidates[0].command }))
      setVerifySuggest((v) => ({ ...v, aiLoading: false, empty: false, candidates, selected: 0 }))
    } catch (e) {
      setVerifySuggest((v) => ({ ...v, aiLoading: false, error: `Ask AI failed: ${String(e)}` }))
    }
  }

  function pickVerifyCandidate(index: number) {
    const c = verifySuggest.candidates[index]
    if (!c) return
    setEditForm((f) => ({ ...f, verify_command: c.command }))
    setVerifySuggest((v) => ({ ...v, selected: index }))
  }

  function handleDelete(repo: Repo) {
    setRepoToRemove(repo)
  }

  async function performRemove(repo: Repo) {
    await api.repos.delete(repo.id)
    setRepos((r) => r.filter((x) => x.id !== repo.id))
    setRepoToRemove(null)
  }

  const inputCls = controlClasses

  // Review-only PR path: opt-in plus the filters, workflow and target label.
  function renderPRReviewSection() {
    const f = editForm
    const wf = workflows.find((w) => w.id === f.pr_review_workflow_id)
    const targets = (wf?.labels ?? []).filter((l) => !l.is_terminal && !l.agent_ignore)
    const toggleAssoc = (a: string) =>
      setEditForm((cur) => ({
        ...cur,
        pr_review_author_assocs: cur.pr_review_author_assocs.includes(a)
          ? cur.pr_review_author_assocs.filter((x) => x !== a)
          : [...cur.pr_review_author_assocs, a],
      }))
    return (
      <fieldset className="sm:col-span-2 flex flex-col gap-2 rounded border border-line p-3" data-testid="pr-review-section">
        <legend className="px-1 text-xs font-semibold text-fg-muted">PR review (review-only)</legend>
        <label className="flex items-center gap-2 text-xs font-medium text-fg-muted cursor-pointer">
          <input
            type="checkbox"
            checked={f.pr_review_enabled}
            onChange={(e) => setEditForm((cur) => ({ ...cur, pr_review_enabled: e.target.checked }))}
            className="accent-indigo-500"
          />
          Review pull requests opened by others
          <span className="text-fg-subtle">
            (an agent posts a comment-only review on the PR; it never approves, requests changes, or pushes; requires remote URL)
          </span>
        </label>
        {f.pr_review_enabled && (
          <>
            <div className="flex flex-col gap-1">
              <span className="text-xs font-medium text-fg-muted">Author association allowlist</span>
              <div className="flex flex-wrap gap-x-4 gap-y-1">
                {PR_ASSOCS.map((a) => (
                  <label key={a} className="flex items-center gap-1.5 text-xs text-fg-muted cursor-pointer">
                    <input
                      type="checkbox"
                      checked={f.pr_review_author_assocs.includes(a)}
                      onChange={() => toggleAssoc(a)}
                      className="accent-indigo-500"
                    />
                    {a}
                  </label>
                ))}
              </div>
            </div>
            <div className="flex flex-col gap-1.5">
              <label className="text-xs font-medium text-fg-muted" htmlFor="pr-review-label">
                Label filter <span className="text-fg-subtle">(blank = review every eligible PR)</span>
              </label>
              <input
                id="pr-review-label"
                value={f.pr_review_label}
                onChange={(e) => setEditForm((cur) => ({ ...cur, pr_review_label: e.target.value }))}
                placeholder="agent-review"
                className={inputCls}
              />
            </div>
            <label className="flex items-center gap-2 text-xs font-medium text-fg-muted cursor-pointer">
              <input
                type="checkbox"
                checked={f.pr_review_skip_drafts}
                onChange={(e) => setEditForm((cur) => ({ ...cur, pr_review_skip_drafts: e.target.checked }))}
                className="accent-indigo-500"
              />
              Skip draft PRs
            </label>
            <div className="flex flex-col gap-1.5">
              <label className="text-xs font-medium text-fg-muted" htmlFor="pr-review-workflow">
                Review workflow
              </label>
              <select
                id="pr-review-workflow"
                value={f.pr_review_workflow_id}
                onChange={(e) => setEditForm((cur) => ({ ...cur, pr_review_workflow_id: e.target.value, pr_review_target_label: '' }))}
                className={inputCls}
              >
                <option value="">Default ("PR review")</option>
                {workflows.map((w) => (
                  <option key={w.id} value={w.id}>
                    {w.name}
                  </option>
                ))}
              </select>
            </div>
            {wf && (
              <div className="flex flex-col gap-1.5">
                <label className="text-xs font-medium text-fg-muted" htmlFor="pr-review-target">
                  Starting label
                </label>
                <select
                  id="pr-review-target"
                  value={f.pr_review_target_label}
                  onChange={(e) => setEditForm((cur) => ({ ...cur, pr_review_target_label: e.target.value }))}
                  className={inputCls}
                >
                  <option value="">First agent label</option>
                  {targets.map((l) => (
                    <option key={l.name} value={l.name}>
                      {l.name}
                    </option>
                  ))}
                </select>
              </div>
            )}
            <span className="text-xs text-fg-subtle">
              Review tasks only run once an enabled agent config lists the starting label (create an agent for
              label <code className="font-mono">{f.pr_review_target_label || 'pr-review'}</code>).
            </span>
          </>
        )}
      </fieldset>
    )
  }

  // Renders the "Auto-merge" section shared by the create and edit forms.
  function renderAutoMergeSection(opts: {
    form: EditForm
    setter: React.Dispatch<React.SetStateAction<EditForm>>
  }) {
    const { form: f, setter } = opts
    const wf = workflows.find((w) => w.id === f.workflow_id)
    const autoGate = (wf?.labels ?? []).some((l) => l.autonomy?.mode === 'auto')
    return (
      <div className="flex flex-col gap-2 sm:col-span-2 border-t border-border pt-4">
        <label className="text-xs font-medium text-fg-muted">Auto-merge</label>
        <div className="flex gap-2 flex-wrap">
          <select
            value={f.auto_merge_mode}
            onChange={(e) => setter((x) => ({ ...x, auto_merge_mode: e.target.value as EditForm['auto_merge_mode'] }))}
            aria-label="Auto-merge mode"
            className={inputCls}
          >
            <option value="off">Off (merge PRs yourself)</option>
            <option value="when_green">Merge when green</option>
          </select>
          <select
            value={f.auto_merge_method}
            onChange={(e) => setter((x) => ({ ...x, auto_merge_method: e.target.value as EditForm['auto_merge_method'] }))}
            aria-label="Auto-merge method"
            disabled={f.auto_merge_mode === 'off'}
            className={inputCls}
          >
            <option value="squash">Squash</option>
            <option value="merge">Merge commit</option>
            <option value="rebase">Rebase</option>
          </select>
        </div>
        <span className="text-xs text-fg-subtle">
          When on, ATE merges a task&apos;s PR itself once every check has passed, it has no conflicts or requested
          changes, and the task is idle (not paused, not marked always-ask). A PR waiting at a human review stage
          merges only after it is approved. Branch protection still applies; a refusal shows up in Needs you.
        </span>
        {f.auto_merge_mode === 'when_green' && (
          <>
            <label className="flex items-center gap-2 text-xs text-fg-muted">
              <input
                type="checkbox"
                checked={f.auto_merge_without_approval}
                onChange={(e) => setter((x) => ({ ...x, auto_merge_without_approval: e.target.checked }))}
              />
              Merge without approval: PRs merge as soon as checks pass, without anyone reviewing them
            </label>
            <span className="text-xs text-fg-subtle">
              Off: a PR waiting at a human review stage merges only after it is approved. A task whose changes were
              requested never merges until it passes review again.
            </span>
          </>
        )}
        {f.auto_merge_mode === 'when_green' && !f.verify_command.trim() && (
          <span role="alert" className="text-xs text-amber-400">
            Warning: this repo has no verify command, so nothing but CI vets the change before it merges.
          </span>
        )}
        {f.auto_merge_mode === 'when_green' && autoGate && (
          <span role="alert" className="text-xs text-amber-400">
            Warning: a gate in this workflow is set to Auto, so a PR can open and merge with no human involved.
          </span>
        )}
      </div>
    )
  }

  // Renders the "Verification" section shared by the create and edit forms.
  function renderVerifySection(opts: {
    command: string
    timeout: string
    setter: React.Dispatch<React.SetStateAction<EditForm>>
    // Set on the edit form only: the repo must exist (and be cloned) before the
    // server can scan its files.
    repoId?: string
  }) {
    const { command, timeout, setter, repoId } = opts
    const notReady = repoId ? repoNotReady(repos.find((r) => r.id === repoId) ?? {}) : false
    const vs = verifySuggest
    const chosen = vs.candidates[vs.selected]
    return (
      <div className="flex flex-col gap-2 sm:col-span-2 border-t border-border pt-4">
        <label className="text-xs font-medium text-fg-muted">
          Verify command <span className="text-fg-subtle">(blank = no verification)</span>
        </label>
        <div className="flex items-center gap-2">
          <input
            type="text"
            value={command}
            onChange={(e) => setter((f) => ({ ...f, verify_command: e.target.value }))}
            placeholder="go test ./..."
            aria-label="Verify command"
            className={`${inputCls} font-mono flex-1`}
          />
          {repoId && (
            <Button
              type="button"
              variant="secondary"
              onClick={() => suggestVerify(repoId)}
              disabled={vs.loading || notReady}
              aria-label="Suggest verify command"
            >
              {vs.loading ? 'Suggesting…' : 'Suggest'}
            </Button>
          )}
        </div>
        {!repoId && (
          <span className="text-xs text-fg-subtle">
            Suggest is available after the repo is added: save it, wait for the clone to finish, then use Suggest in its
            settings.
          </span>
        )}
        {repoId && chosen && (
          <div className="flex flex-col gap-1.5">
            <span className="text-xs text-fg-muted">
              from {chosen.source} — {chosen.reason} (not saved until you press Save)
            </span>
            {vs.candidates.length > 1 && (
              <div className="flex flex-wrap gap-1.5">
                {vs.candidates.map((c, i) =>
                  i === vs.selected ? null : (
                    <button
                      key={c.command}
                      type="button"
                      onClick={() => pickVerifyCandidate(i)}
                      aria-label={`Use ${c.command}`}
                      title={`from ${c.source} — ${c.reason}`}
                      className="rounded border border-border bg-surface-raised px-2 py-0.5 font-mono text-xs text-fg-muted hover:text-fg"
                    >
                      {c.command}
                    </button>
                  ),
                )}
              </div>
            )}
          </div>
        )}
        {repoId && vs.empty && (
          <div className="flex flex-wrap items-center gap-2 text-xs text-fg-muted">
            <span>Nothing found.</span>
            <select
              value={vs.aiProvider}
              onChange={(e) => setVerifySuggest((v) => ({ ...v, aiProvider: e.target.value }))}
              aria-label="Provider for Ask AI"
              className={`${inputCls} max-w-[14rem]`}
            >
              <option value="">Repo map provider (default)</option>
              {vs.providers.map((p) => (
                <option key={p.id} value={p.id}>
                  {p.name}
                </option>
              ))}
            </select>
            <Button
              type="button"
              variant="secondary"
              onClick={() => askVerifyAI(repoId)}
              disabled={vs.aiLoading || notReady}
              aria-label="Ask AI for verify command"
            >
              {vs.aiLoading ? 'Asking…' : 'Ask AI'}
            </Button>
          </div>
        )}
        {repoId && vs.error && (
          <span role="alert" className="text-xs text-danger">
            {vs.error}
          </span>
        )}
        {repoId && notReady && (
          <span className="text-xs text-fg-subtle">Suggest and Try are available once the clone finishes.</span>
        )}
        {repoId && !notReady && <VerifyTry repoId={repoId} command={command} timeout={timeout} />}
        <span className="text-xs text-fg-subtle">
          Runs in the task worktree as the agent user when a run reports success. It is authoritative: a non-zero exit
          or timeout overrides the agent&apos;s claim, the success transition is not taken, and the output is fed back
          to the next run. Individual workflow labels can override or disable it in the workflow YAML.
        </span>
        <div className="flex flex-col gap-1.5">
          <label className="text-xs font-medium text-fg-muted">
            Verify timeout (seconds) <span className="text-fg-subtle">(blank = 600)</span>
          </label>
          <input
            type="number"
            min={1}
            max={3600}
            value={timeout}
            onChange={(e) => setter((f) => ({ ...f, verify_timeout_seconds: e.target.value }))}
            placeholder="600"
            aria-label="Verify timeout seconds"
            className={`${inputCls} max-w-[10rem]`}
          />
        </div>
      </div>
    )
  }

  // Renders the "Preview screenshots" section shared by the create and edit forms.
  function renderPreviewSection(opts: {
    command: string
    routes: string
    globs: string
    setter: React.Dispatch<React.SetStateAction<EditForm>>
  }) {
    const { command, routes, globs, setter } = opts
    return (
      <div className="flex flex-col gap-2 sm:col-span-2 border-t border-border pt-4">
        <label className="text-xs font-medium text-fg-muted">
          Preview command <span className="text-fg-subtle">(blank = no screenshots)</span>
        </label>
        <input
          type="text"
          value={command}
          onChange={(e) => setter((f) => ({ ...f, preview_command: e.target.value }))}
          placeholder="cd frontend && npm ci && npm run dev -- --port $PORT --host 127.0.0.1"
          aria-label="Preview command"
          className={`${inputCls} font-mono`}
        />
        <span className="text-xs text-fg-subtle">
          When a run succeeds into a human gate and its diff touches UI files, this starts the app in the task
          worktree (as the agent user, <code>$PORT</code> is a free port) and screenshots the routes below at desktop
          and phone width for the review brief. Failures never block the task.
        </span>
        <label className="text-xs font-medium text-fg-muted">
          Preview routes <span className="text-fg-subtle">(one path per line)</span>
        </label>
        <textarea
          value={routes}
          onChange={(e) => setter((f) => ({ ...f, preview_routes: e.target.value }))}
          placeholder={'/\n/inbox'}
          aria-label="Preview routes"
          rows={3}
          className={`${inputCls} font-mono`}
        />
        <label className="text-xs font-medium text-fg-muted">
          UI path globs <span className="text-fg-subtle">(one per line; blank = defaults)</span>
        </label>
        <textarea
          value={globs}
          onChange={(e) => setter((f) => ({ ...f, preview_paths_glob: e.target.value }))}
          placeholder={'frontend/**\nweb/**\nsrc/**/*.{tsx,jsx,vue,svelte,css}'}
          aria-label="Preview path globs"
          rows={3}
          className={`${inputCls} font-mono`}
        />
      </div>
    )
  }

  // Renders the "Design kit" section shared by the create and edit forms.
  function renderDesignKitSection(opts: {
    paths: string
    setter: React.Dispatch<React.SetStateAction<EditForm>>
  }) {
    const { paths, setter } = opts
    return (
      <div className="flex flex-col gap-2 sm:col-span-2 border-t border-border pt-4">
        <label className="text-xs font-medium text-fg-muted">
          Design kit paths <span className="text-fg-subtle">(one glob per line)</span>
        </label>
        <textarea
          value={paths}
          onChange={(e) => setter((f) => ({ ...f, design_kit_paths: e.target.value }))}
          placeholder={'frontend/src/index.css\nfrontend/tailwind.config.*'}
          aria-label="Design kit paths"
          rows={3}
          className={`${inputCls} font-mono`}
        />
        <span className="text-xs text-fg-subtle">
          Designer runs get these files listed and inline their tokens into mockups.
        </span>
      </div>
    )
  }

  // Renders the "Agent runtime" section shared by the create and edit forms.
  // `repoId`/`onDetect` are omitted on the create form since detection needs
  // an already-saved repo (it scans the repo's path on disk).
  function renderRuntimeSection(opts: {
    rows: RuntimeRow[]
    setter: React.Dispatch<React.SetStateAction<EditForm>>
    detecting?: boolean
    detectNote?: string
    onDetect?: () => void
    detectDisabled?: boolean
    ciCheck?: RuntimeCICheck | null
  }) {
    const { rows, setter, detecting = false, detectNote = '', onDetect, detectDisabled = false, ciCheck } = opts
    const rowError = validateRuntimeRows(rows)
    return (
      <div className="flex flex-col gap-2 sm:col-span-2 border-t border-border pt-4">
        <div className="flex items-center justify-between">
          <label className="text-xs font-medium text-fg-muted">Agent runtime</label>
          {onDetect && (
            <button
              type="button"
              onClick={onDetect}
              disabled={detecting || detectDisabled}
              title={detectDisabled ? 'Available once the clone finishes' : undefined}
              className="text-xs text-accent-fg hover:text-accent-fg disabled:opacity-50 transition-colors"
            >
              {detecting ? 'Detecting…' : 'Detect from repo'}
            </button>
          )}
        </div>
        <span className="text-xs text-fg-subtle">
          Tasks and chat sessions on this repo run with these toolchains. If installation fails, tasks escalate to
          Waiting for human. Empty = current behavior (no pinned toolchain). The agent CLI itself always runs on the
          app&apos;s bundled Node.js — a node pin applies to the agent&apos;s own commands (e.g. its Bash tool), not
          the CLI process.
        </span>

        {detectNote && <p className="text-xs text-fg-subtle">{detectNote}</p>}

        {rows.map((row, i) => (
          <div key={i} className="flex items-center gap-2">
            <select
              value={row.id}
              onChange={(e) => updateRuntimeRow(setter, i, { id: e.target.value as RuntimeLanguageId })}
              className={inputCls}
            >
              {RUNTIME_LANGUAGE_IDS.map((id) => (
                <option key={id} value={id} disabled={rows.some((r, j) => r.id === id && j !== i)}>
                  {id}
                </option>
              ))}
            </select>
            <input
              value={row.version}
              onChange={(e) => updateRuntimeRow(setter, i, { version: e.target.value })}
              placeholder="e.g. 1.21"
              className={`${inputCls} max-w-[8rem]`}
            />
            {row.source && <span className="text-xs text-fg-subtle">from {row.source}</span>}
            <button
              type="button"
              onClick={() => removeRuntimeRow(setter, i)}
              className="text-xs text-fg-subtle hover:text-danger transition-colors"
            >
              Remove
            </button>
          </div>
        ))}

        {rowError && <p className="text-xs text-danger">{rowError}</p>}

        {ciCheck?.status === 'mismatch' && (
          <div role="alert" className="rounded border border-amber-500/30 bg-amber-500/10 p-2 text-xs text-warning flex flex-col gap-1">
            {ciCheck.langs.filter((l) => l.status === 'mismatch').map((l) => (
              <div key={l.lang}>
                <p>{l.message}</p>
                {l.fix && <p>{l.fix}</p>}
              </div>
            ))}
            <p className="text-fg-subtle">Compared against saved pins and .github/workflows on the default branch.</p>
          </div>
        )}
        {ciCheck?.status === 'unknown' && (
          <p className="text-xs text-fg-subtle">
            {ciCheck.langs.filter((l) => l.status === 'unknown').map((l) => l.message).join('; ') || ciCheck.reason}
          </p>
        )}

        <button
          type="button"
          onClick={() => addRuntimeRow(setter)}
          disabled={rows.length >= RUNTIME_LANGUAGE_IDS.length}
          className="self-start text-xs text-accent-fg hover:text-accent-fg disabled:opacity-50 disabled:cursor-not-allowed transition-colors"
        >
          + Add language
        </button>
      </div>
    )
  }

  return (
    <PageFrame
      title="Repos"
      help={{ onClick: () => setShowHelp(true), title: 'About repos' }}
      actions={<Button variant="primary" onClick={() => setShowForm((v) => !v)}>{showForm ? 'Cancel' : '+ Add Repo'}</Button>}
    >
      {showHelp && (
        <HelpModal title="About Repos" onClose={() => setShowHelp(false)}>
          <ReposHelp />
        </HelpModal>
      )}

      {showForm && (
        <form
          onSubmit={handleCreate}
          className="mb-6 bg-surface-raised border border-border rounded-xl p-5 flex flex-col gap-4"
        >
          <h2 className="text-sm font-semibold text-fg">New Repo</h2>

          <div className="grid grid-cols-1 sm:grid-cols-2 gap-4">
            <div className="flex flex-col gap-1.5">
              <label className="text-xs font-medium text-fg-muted">
                Name <span className="text-fg-subtle">(auto-filled from GitHub URL)</span>
              </label>
              <input
                value={form.name}
                onChange={(e) => setForm((f) => ({ ...f, name: e.target.value }))}
                placeholder="org/repo"
                className={inputCls}
              />
            </div>

            <div className="flex flex-col gap-1.5">
              <label className="text-xs font-medium text-fg-muted">
                Local path <span className="text-fg-subtle">(optional — leave blank to auto-clone)</span>
              </label>
              <input
                value={form.path}
                onChange={(e) => setForm((f) => ({ ...f, path: e.target.value }))}
                placeholder="Leave blank to auto-clone via Remote URL"
                className={inputCls}
              />
            </div>

            <div className="flex flex-col gap-1.5">
              <label className="text-xs font-medium text-fg-muted">Remote URL</label>
              <input
                value={form.remote_url}
                onChange={handleRemoteUrlChange}
                placeholder="https://github.com/org/repo"
                className={inputCls}
              />
              <span className="text-xs text-fg-subtle">GitHub is supported. Gitea is not supported yet.</span>
            </div>

            <label className="flex items-center gap-2 text-xs font-medium text-fg-muted cursor-pointer">
              <input
                type="checkbox"
                checked={form.issue_sync_enabled}
                onChange={(e) => setForm((f) => ({ ...f, issue_sync_enabled: e.target.checked }))}
                className="accent-indigo-500"
              />
              Import GitHub Issues as tasks
              <span className="text-fg-subtle">(requires remote URL + workflow)</span>
            </label>

            {form.issue_sync_enabled && (
              <>
                <div className="flex flex-col gap-1.5">
                  <label className="text-xs font-medium text-fg-muted">
                    Workflow <span className="text-fg-subtle">(imported issues become tasks here)</span>
                  </label>
                  <select
                    value={form.workflow_id}
                    onChange={(e) => setForm((f) => ({ ...f, workflow_id: e.target.value }))}
                    className={inputCls}
                  >
                    <option value="">None</option>
                    {workflows.map((w) => (
                      <option key={w.id} value={w.id}>{w.name}</option>
                    ))}
                  </select>
                </div>

                <div className="flex flex-col gap-1.5">
                  <label className="text-xs font-medium text-fg-muted">
                    Issue label filter{' '}
                    <span className="text-fg-subtle">
                      (empty = all open issues; deprecated — prefer an Intake Rule with a match_labels condition)
                    </span>
                  </label>
                  <input
                    value={form.issue_sync_label}
                    onChange={(e) => setForm((f) => ({ ...f, issue_sync_label: e.target.value }))}
                    placeholder="agent-ok"
                    className={inputCls}
                  />
                </div>

                <div className="flex flex-col gap-1.5">
                  <label className="text-xs font-medium text-fg-muted">
                    Keep in sync <span className="text-fg-subtle">(apply upstream title/body/label changes)</span>
                  </label>
                  <select
                    value={form.issue_sync_update_policy}
                    onChange={(e) => setForm((f) => ({ ...f, issue_sync_update_policy: e.target.value as IssueSyncUpdatePolicy }))}
                    className={inputCls}
                  >
                    <option value="gate">Only while in the human-gate column (default)</option>
                    <option value="always">Always</option>
                    <option value="never">Never (detect drift, don't write it)</option>
                  </select>
                </div>

                <div className="flex flex-col gap-1.5">
                  <label className="text-xs font-medium text-fg-muted">
                    If the issue closes or loses the label
                  </label>
                  <select
                    value={form.issue_sync_gone_action}
                    onChange={(e) => setForm((f) => ({ ...f, issue_sync_gone_action: e.target.value as IssueSyncGoneAction }))}
                    className={inputCls}
                  >
                    <option value="flag">Flag the task only (default)</option>
                    <option value="archive">Flag and archive the task</option>
                    <option value="move">Flag and move to a label</option>
                  </select>
                </div>

                {form.issue_sync_gone_action === 'move' && (
                  <div className="flex flex-col gap-1.5">
                    <label className="text-xs font-medium text-fg-muted">Move to label</label>
                    <input
                      value={form.issue_sync_gone_label}
                      onChange={(e) => setForm((f) => ({ ...f, issue_sync_gone_label: e.target.value }))}
                      placeholder="triage"
                      className={inputCls}
                    />
                  </div>
                )}

                <label className="flex items-center gap-2 text-xs font-medium text-fg-muted cursor-pointer">
                  <input
                    type="checkbox"
                    checked={form.issue_comment_sync_enabled}
                    onChange={(e) => setForm((f) => ({ ...f, issue_comment_sync_enabled: e.target.checked }))}
                    className="accent-indigo-500"
                  />
                  Ingest issue comments
                  <span className="text-fg-subtle">
                    (write-access authors only, passed to the agent as untrusted context; off by default)
                  </span>
                </label>
              </>
            )}

            <label className="flex items-center gap-2 text-xs font-medium text-fg-muted cursor-pointer">
              <input
                type="checkbox"
                checked={form.issue_writeback_enabled}
                onChange={(e) => setForm((f) => ({ ...f, issue_writeback_enabled: e.target.checked }))}
                className="accent-indigo-500"
              />
              Issue write-back
              <span className="text-fg-subtle">
                (comment on the source issue when a PR opens, close it when merged; requires remote URL)
              </span>
            </label>

            {form.issue_writeback_enabled && (
              <div className="flex flex-col gap-1.5 pl-6">
                <label className="text-xs font-medium text-fg-muted">
                  In-progress label <span className="text-fg-subtle">(blank = default agent-in-progress)</span>
                </label>
                <input
                  value={form.issue_writeback_label}
                  onChange={(e) => setForm((f) => ({ ...f, issue_writeback_label: e.target.value }))}
                  placeholder="agent-in-progress"
                  className={inputCls}
                />
                <span className="text-xs text-fg-subtle">
                  Applied to the source issue when a task first leaves the human-gate label. The label must
                  already exist on the GitHub repo, or the write-back is silently skipped.
                </span>
              </div>
            )}

            <label className="flex items-center gap-2 text-xs font-medium text-fg-muted cursor-pointer">
              <input
                type="checkbox"
                checked={form.pr_review_auto_transition_enabled}
                onChange={(e) => setForm((f) => ({ ...f, pr_review_auto_transition_enabled: e.target.checked }))}
                className="accent-indigo-500"
              />
              Auto-transition to work on PR changes-requested
              <span className="text-fg-subtle">
                (move a task back to its failure-path label when GitHub reports a changes-requested review, new review comment, or failed check; requires remote URL)
              </span>
            </label>

            <label className="flex items-center gap-2 text-xs font-medium text-fg-muted cursor-pointer">
              <input
                type="checkbox"
                checked={form.review_reply_enabled}
                onChange={(e) => setForm((f) => ({ ...f, review_reply_enabled: e.target.checked }))}
                className="accent-indigo-500"
              />
              Reply on PR review threads when the agent resolves a comment
              <span className="text-fg-subtle">(posted after the branch is pushed, with the resolution note and short SHA)</span>
            </label>

            <label className="flex items-center gap-2 text-xs font-medium text-fg-muted cursor-pointer">
              <input
                type="checkbox"
                checked={form.review_reply_resolve_enabled}
                disabled={!form.review_reply_enabled}
                onChange={(e) => setForm((f) => ({ ...f, review_reply_resolve_enabled: e.target.checked }))}
                className="accent-indigo-500"
              />
              Also resolve the thread
              <span className="text-fg-subtle">(GitHub only)</span>
            </label>

            <div className="flex flex-col gap-1.5">
              <label className="text-xs font-medium text-fg-muted">
                Max concurrent agent runs <span className="text-fg-subtle">(blank = use the global default)</span>
              </label>
              <input
                type="number"
                min={1}
                value={form.max_concurrent_runs}
                onChange={(e) => setForm((f) => ({ ...f, max_concurrent_runs: e.target.value }))}
                placeholder="unset"
                className={`${inputCls} max-w-[10rem]`}
              />
            </div>

            {renderRuntimeSection({
              rows: form.runtimeRows,
              setter: setForm,
            })}

            {renderVerifySection({ command: form.verify_command, timeout: form.verify_timeout_seconds, setter: setForm })}
            {renderDesignKitSection({ paths: form.design_kit_paths, setter: setForm })}
            {renderPreviewSection({ command: form.preview_command, routes: form.preview_routes, globs: form.preview_paths_glob, setter: setForm })}
            {renderAutoMergeSection({ form, setter: setForm })}
          </div>

          {error && <p className="text-xs text-danger">{error}</p>}

          <div className="flex justify-end">
            <button
              type="submit"
              disabled={saving || (!form.name.trim() && !form.remote_url.trim()) || (!form.path.trim() && !form.remote_url.trim())}
              className="px-4 py-1.5 text-sm bg-accent hover:bg-accent/90 disabled:opacity-50 disabled:cursor-not-allowed text-on-accent rounded-lg transition-colors"
            >
              {saving ? 'Adding…' : 'Add Repo'}
            </button>
          </div>
        </form>
      )}

      {loading ? (
        <div className="text-fg-muted text-sm">Loading…</div>
      ) : error && repos.length === 0 ? (
        <div className="text-danger text-sm">{error}</div>
      ) : repos.length === 0 ? (
        <div className="text-fg-subtle text-sm">No repos added yet.</div>
      ) : (
        <div className="flex flex-col gap-2">
          {repos.map((repo) => (
            <div key={repo.id} className="bg-surface-raised border border-border rounded-xl overflow-hidden">
              {/* Repo row header — stacks on mobile, single row from sm up */}
              <div className="px-5 py-4 flex flex-col gap-3 sm:flex-row sm:items-center sm:gap-4">
                <div className="flex-1 min-w-0">
                  <div className="text-sm font-medium text-fg break-words">{repo.name}</div>
                  <div className="text-xs text-fg-subtle font-mono mt-0.5 truncate">{repo.path}</div>
                  {repo.remote_url && (
                    <div className="text-xs text-fg-subtle mt-0.5 truncate">{repo.remote_url}</div>
                  )}
                  {repoNotReady(repo) && (
                    <div className="mt-1.5">
                      <RepoCloneStatus repo={repo} onChange={(u) => setRepos((rs) => rs.map((x) => (x.id === u.id ? u : x)))} />
                    </div>
                  )}
                </div>
                <div className="flex flex-wrap items-center gap-2 sm:justify-end">
                  {!!repo.issue_sync_enabled && (
                    <span
                      className="text-[10px] px-2 py-0.5 rounded-full bg-indigo-500/10 text-accent-fg border border-indigo-500/30 shrink-0"
                      title={`Importing open GitHub issues${repo.issue_sync_label ? ` labeled "${repo.issue_sync_label}"` : ''} as tasks into the "${workflowName(repo.workflow_id)}" workflow`}
                    >
                      Issue sync{repo.issue_sync_label ? `: ${repo.issue_sync_label}` : ''}
                    </span>
                  )}
                  {!!repo.issue_writeback_enabled && (
                    <span
                      className="text-[10px] px-2 py-0.5 rounded-full bg-emerald-500/10 text-success border border-emerald-500/30 shrink-0"
                      title="Commenting on the source issue when a task's PR opens, and closing it when the PR merges"
                    >
                      Write-back
                    </span>
                  )}
                  {!!repo.pr_review_auto_transition_enabled && (
                    <span
                      className="text-[10px] px-2 py-0.5 rounded-full bg-amber-500/10 text-warning border border-amber-500/30 shrink-0"
                      title="Auto-transitioning tasks back to their failure-path label on GitHub changes-requested reviews, new review comments, or failed checks"
                    >
                      PR auto-transition
                    </span>
                  )}
                  {repo.max_concurrent_runs != null && (
                    <span
                      className="text-[10px] px-2 py-0.5 rounded-full bg-sky-500/10 text-accent-fg border border-sky-500/30 shrink-0"
                      title="The dispatcher will not run more than this many agents on this repo at once, regardless of free global worker slots"
                    >
                      Max {repo.max_concurrent_runs} concurrent
                    </span>
                  )}
                  <button
                    onClick={() => editingId === repo.id ? cancelEdit() : startEdit(repo)}
                    className="text-xs text-fg-subtle hover:text-accent-fg transition-colors shrink-0"
                  >
                    {editingId === repo.id ? 'Cancel' : 'Edit'}
                  </button>
                  <button
                    onClick={() => setMapOpenId(mapOpenId === repo.id ? null : repo.id)}
                    aria-expanded={mapOpenId === repo.id}
                    className="text-xs text-fg-subtle hover:text-accent-fg transition-colors shrink-0"
                  >
                    {mapOpenId === repo.id ? 'Hide map' : 'Map'}
                  </button>
                  <button
                    onClick={() => setLessonsOpenId(lessonsOpenId === repo.id ? null : repo.id)}
                    aria-expanded={lessonsOpenId === repo.id}
                    className="text-xs text-fg-subtle hover:text-accent-fg transition-colors shrink-0"
                  >
                    {lessonsOpenId === repo.id ? 'Hide lessons' : 'Lessons'}
                  </button>
                  <button
                    onClick={() => handleDelete(repo)}
                    className="text-xs text-fg-subtle hover:text-danger transition-colors shrink-0"
                  >
                    Remove
                  </button>
                </div>
              </div>

              {mapOpenId === repo.id && (
                <div className="border-t border-border px-4 py-4 sm:px-5">
                  <RepoMapPanel repoId={repo.id} />
                </div>
              )}

              {lessonsOpenId === repo.id && (
                <div className="border-t border-border px-4 py-4 sm:px-5">
                  <LessonsPanel repoId={repo.id} />
                </div>
              )}

              {/* Inline edit form */}
              {editingId === repo.id && (
                <form
                  onSubmit={handleUpdate}
                  className="border-t border-border bg-surface-raised px-5 py-4 flex flex-col gap-4"
                >
                  <h3 className="text-xs font-semibold text-fg-muted uppercase tracking-wide">Edit Repo</h3>

                  <div className="grid grid-cols-1 sm:grid-cols-2 gap-4">
                    <div className="flex flex-col gap-1.5">
                      <label className="text-xs font-medium text-fg-muted">Name</label>
                      <input
                        value={editForm.name}
                        onChange={(e) => setEditForm((f) => ({ ...f, name: e.target.value }))}
                        placeholder="org/repo"
                        className={inputCls}
                      />
                    </div>

                    <div className="flex flex-col gap-1.5">
                      <label className="text-xs font-medium text-fg-muted">Local path</label>
                      <input
                        value={editForm.path}
                        onChange={(e) => setEditForm((f) => ({ ...f, path: e.target.value }))}
                        placeholder="/path/to/repo"
                        className={inputCls}
                      />
                    </div>

                    <div className="flex flex-col gap-1.5">
                      <label className="text-xs font-medium text-fg-muted">Remote URL</label>
                      <input
                        value={editForm.remote_url}
                        onChange={(e) => setEditForm((f) => ({ ...f, remote_url: e.target.value }))}
                        placeholder="https://github.com/org/repo"
                        className={inputCls}
                      />
                      <span className="text-xs text-fg-subtle">GitHub is supported. Gitea is not supported yet.</span>
                    </div>

                    <label className="flex items-center gap-2 text-xs font-medium text-fg-muted cursor-pointer">
                      <input
                        type="checkbox"
                        checked={editForm.issue_sync_enabled}
                        onChange={(e) => setEditForm((f) => ({ ...f, issue_sync_enabled: e.target.checked }))}
                        className="accent-indigo-500"
                      />
                      Import GitHub Issues as tasks
                      <span className="text-fg-subtle">(requires remote URL + workflow)</span>
                    </label>

                    {editForm.issue_sync_enabled && (
                      <>
                        <div className="flex flex-col gap-1.5">
                          <label className="text-xs font-medium text-fg-muted">
                            Workflow <span className="text-fg-subtle">(imported issues become tasks here)</span>
                          </label>
                          <select
                            value={editForm.workflow_id}
                            onChange={(e) => setEditForm((f) => ({ ...f, workflow_id: e.target.value }))}
                            className={inputCls}
                          >
                            <option value="">None</option>
                            {workflows.map((w) => (
                              <option key={w.id} value={w.id}>{w.name}</option>
                            ))}
                          </select>
                        </div>

                        <div className="flex flex-col gap-1.5">
                          <label className="text-xs font-medium text-fg-muted">
                            Issue label filter{' '}
                            <span className="text-fg-subtle">
                              (empty = all open issues; deprecated — prefer an Intake Rule with a match_labels condition)
                            </span>
                          </label>
                          <input
                            value={editForm.issue_sync_label}
                            onChange={(e) => setEditForm((f) => ({ ...f, issue_sync_label: e.target.value }))}
                            placeholder="agent-ok"
                            className={inputCls}
                          />
                        </div>

                        <div className="flex flex-col gap-1.5">
                          <label className="text-xs font-medium text-fg-muted">
                            Keep in sync <span className="text-fg-subtle">(apply upstream title/body/label changes)</span>
                          </label>
                          <select
                            value={editForm.issue_sync_update_policy}
                            onChange={(e) => setEditForm((f) => ({ ...f, issue_sync_update_policy: e.target.value as IssueSyncUpdatePolicy }))}
                            className={inputCls}
                          >
                            <option value="gate">Only while in the human-gate column (default)</option>
                            <option value="always">Always</option>
                            <option value="never">Never (detect drift, don't write it)</option>
                          </select>
                        </div>

                        <div className="flex flex-col gap-1.5">
                          <label className="text-xs font-medium text-fg-muted">
                            If the issue closes or loses the label
                          </label>
                          <select
                            value={editForm.issue_sync_gone_action}
                            onChange={(e) => setEditForm((f) => ({ ...f, issue_sync_gone_action: e.target.value as IssueSyncGoneAction }))}
                            className={inputCls}
                          >
                            <option value="flag">Flag the task only (default)</option>
                            <option value="archive">Flag and archive the task</option>
                            <option value="move">Flag and move to a label</option>
                          </select>
                        </div>

                        {editForm.issue_sync_gone_action === 'move' && (
                          <div className="flex flex-col gap-1.5">
                            <label className="text-xs font-medium text-fg-muted">Move to label</label>
                            <input
                              value={editForm.issue_sync_gone_label}
                              onChange={(e) => setEditForm((f) => ({ ...f, issue_sync_gone_label: e.target.value }))}
                              placeholder="triage"
                              className={inputCls}
                            />
                          </div>
                        )}

                        <label className="flex items-center gap-2 text-xs font-medium text-fg-muted cursor-pointer">
                          <input
                            type="checkbox"
                            checked={editForm.issue_comment_sync_enabled}
                            onChange={(e) => setEditForm((f) => ({ ...f, issue_comment_sync_enabled: e.target.checked }))}
                            className="accent-indigo-500"
                          />
                          Ingest issue comments
                          <span className="text-fg-subtle">
                            (write-access authors only, passed to the agent as untrusted context; off by default)
                          </span>
                        </label>
                      </>
                    )}

                    <label className="flex items-center gap-2 text-xs font-medium text-fg-muted cursor-pointer">
                      <input
                        type="checkbox"
                        checked={editForm.issue_writeback_enabled}
                        onChange={(e) => setEditForm((f) => ({ ...f, issue_writeback_enabled: e.target.checked }))}
                        className="accent-indigo-500"
                      />
                      Issue write-back
                      <span className="text-fg-subtle">
                        (comment on the source issue when a PR opens, close it when merged; requires remote URL)
                      </span>
                    </label>

                    {editForm.issue_writeback_enabled && (
                      <div className="flex flex-col gap-1.5 pl-6">
                        <label className="text-xs font-medium text-fg-muted">
                          In-progress label <span className="text-fg-subtle">(blank = default agent-in-progress)</span>
                        </label>
                        <input
                          value={editForm.issue_writeback_label}
                          onChange={(e) => setEditForm((f) => ({ ...f, issue_writeback_label: e.target.value }))}
                          placeholder="agent-in-progress"
                          className={inputCls}
                        />
                        <span className="text-xs text-fg-subtle">
                          Applied to the source issue when a task first leaves the human-gate label. The label
                          must already exist on the GitHub repo, or the write-back is silently skipped.
                        </span>
                      </div>
                    )}

                    <label className="flex items-center gap-2 text-xs font-medium text-fg-muted cursor-pointer">
                      <input
                        type="checkbox"
                        checked={editForm.pr_review_auto_transition_enabled}
                        onChange={(e) => setEditForm((f) => ({ ...f, pr_review_auto_transition_enabled: e.target.checked }))}
                        className="accent-indigo-500"
                      />
                      Auto-transition to work on PR changes-requested
                      <span className="text-fg-subtle">
                        (move a task back to its failure-path label when GitHub reports a changes-requested review, new review comment, or failed check; requires remote URL)
                      </span>
                    </label>

                    <label className="flex items-center gap-2 text-xs font-medium text-fg-muted cursor-pointer">
                      <input
                        type="checkbox"
                        checked={editForm.review_reply_enabled}
                        onChange={(e) => setEditForm((f) => ({ ...f, review_reply_enabled: e.target.checked }))}
                        className="accent-indigo-500"
                      />
                      Reply on PR review threads when the agent resolves a comment
                      <span className="text-fg-subtle">(posted after the branch is pushed, with the resolution note and short SHA)</span>
                    </label>

                    <label className="flex items-center gap-2 text-xs font-medium text-fg-muted cursor-pointer">
                      <input
                        type="checkbox"
                        checked={editForm.review_reply_resolve_enabled}
                        disabled={!editForm.review_reply_enabled}
                        onChange={(e) => setEditForm((f) => ({ ...f, review_reply_resolve_enabled: e.target.checked }))}
                        className="accent-indigo-500"
                      />
                      Also resolve the thread
                      <span className="text-fg-subtle">(GitHub only)</span>
                    </label>

                    <div className="flex flex-col gap-1.5">
                      <label className="text-xs font-medium text-fg-muted">
                        Max concurrent agent runs <span className="text-fg-subtle">(blank = use the global default)</span>
                      </label>
                      <input
                        type="number"
                        min={1}
                        value={editForm.max_concurrent_runs}
                        onChange={(e) => setEditForm((f) => ({ ...f, max_concurrent_runs: e.target.value }))}
                        placeholder="unset"
                        className={`${inputCls} max-w-[10rem]`}
                      />
                    </div>

                    {renderRuntimeSection({
                      rows: editForm.runtimeRows,
                      setter: setEditForm,
                      detecting: editDetecting,
                      detectNote: editDetectNote,
                      onDetect: () => detectRuntime(repo.id, setEditForm, setEditDetecting, setEditDetectNote),
                      detectDisabled: repoNotReady(repo),
                      ciCheck: editCICheck,
                    })}

                    {renderPRReviewSection()}

                    {renderVerifySection({ command: editForm.verify_command, timeout: editForm.verify_timeout_seconds, setter: setEditForm, repoId: repo.id })}
                    {renderDesignKitSection({ paths: editForm.design_kit_paths, setter: setEditForm })}
                    {renderPreviewSection({ command: editForm.preview_command, routes: editForm.preview_routes, globs: editForm.preview_paths_glob, setter: setEditForm })}
                    {renderAutoMergeSection({ form: editForm, setter: setEditForm })}

                    <div className="sm:col-span-2">
                      <p className="text-xs font-medium text-fg-muted mb-1">Skills</p>
                      <p className="text-xs text-fg-subtle mb-2">
                        Repo-wide: copied for every agent run on this repo, in addition to the agent's own skills.
                      </p>
                      <SkillPicker skills={allSkills} selected={editSkillIds} onChange={setEditSkillIds} />
                    </div>
                  </div>

                  {editError && <p className="text-xs text-danger">{editError}</p>}
                  {editStale !== null && <StaleSaveNotice what="repo" busy={editSaving} onLoadNewer={() => void loadNewerRepo()} onSaveAnyway={() => void saveEdit(editStale)} />}

                  <div className="flex items-center justify-end gap-2">
                    <button
                      type="button"
                      onClick={cancelEdit}
                      className="px-3 py-1.5 text-sm text-fg-muted hover:text-fg transition-colors"
                    >
                      Cancel
                    </button>
                    <button
                      type="submit"
                      disabled={editSaving || !editForm.name.trim() || !editForm.path.trim()}
                      className="px-4 py-1.5 text-sm bg-accent hover:bg-accent/90 disabled:opacity-50 disabled:cursor-not-allowed text-on-accent rounded-lg transition-colors"
                    >
                      {editSaving ? 'Saving…' : 'Save'}
                    </button>
                  </div>
                </form>
              )}
            </div>
          ))}
        </div>
      )}
      {repoToRemove && (
        <ConfirmDialog
          destructive
          title={`Remove repo "${repoToRemove.name}"?`}
          confirmLabel="Remove repo"
          requireText={repoToRemove.name}
          onCancel={() => setRepoToRemove(null)}
          onConfirm={() => performRemove(repoToRemove)}
        >
          <p>
            The repo and its lessons, skill attachments, task schedules, webhook endpoints and chat sessions are permanently
            removed from this app (the files on disk are not touched). If tasks still reference it, the server will refuse
            and say so.
          </p>
        </ConfirmDialog>
      )}
    </PageFrame>
  )
}
