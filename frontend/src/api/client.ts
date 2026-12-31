import { authHeaders, notifyUnauthorized } from './authToken'
import type { components } from './types'

// ----- API schema types -----
//
// These are re-exported straight from the generated OpenAPI types
// (src/api/types.ts, produced by `npm run gen:api` from the root
// openapi.yaml — do NOT hand-edit it). openapi.yaml is the single source of
// truth for the wire shapes; adjust a type by editing the spec and
// regenerating, not by editing here. Consumers keep importing these names
// from './client' unchanged.
type Schemas = components['schemas']

export type ProviderConfig = Schemas['ProviderConfig']
export type ProviderCreditUsage = Schemas['ProviderCreditUsage']
export type ChatSession = Schemas['ChatSession']
export type ChatWorktreeWork = Schemas['ChatWorktreeWork']

/** Thrown by api.chat.delete when the server refuses (409) because the worktree has work that would be lost. */
export class ChatDeleteConflictError extends Error {
  work: ChatWorktreeWork
  constructor(work: ChatWorktreeWork, message = 'chat has work that would be lost') {
    super(message)
    this.name = 'ChatDeleteConflictError'
    this.work = work
  }
}
export type Task = Schemas['Task']

/** A task as held in list stores: description/agent_notes are absent when the row came from GET /tasks?view=summary. `undefined` means not loaded; never treat it as "". */
export type TaskRow = Omit<Task, 'description' | 'agent_notes'> & { description?: string; agent_notes?: string }
/** True when the row carries its full text (i.e. it is not a summary row). */
export function hasFullText(t: TaskRow): t is Task {
  return typeof t.description === 'string'
}
export type ChangeSet = Schemas['ChangeSet']
export type ChangeSetChild = Schemas['ChangeSetChild']
export type Skill = Schemas['Skill']
export type RepoLesson = Schemas['RepoLesson']
export type RepoLessonCreate = Schemas['RepoLessonCreate']
export type RepoLessonUpdate = Schemas['RepoLessonUpdate']
export type RepoMap = Schemas['RepoMap']
export type RepoMapConfig = Schemas['RepoMapConfig']
export type RepoMapConfigUpdate = Schemas['RepoMapConfigUpdate']
export type RepoMapRun = Schemas['RepoMapRun']
export type RepoMapSettings = Schemas['RepoMapSettings']
export type TaskHumanDecision = Schemas['TaskHumanDecision']
export type LessonStatus = RepoLesson['status']
export type LessonKind = RepoLesson['kind']
export type BlockReason = Schemas['BlockReason']
export type DependencyEdge = Schemas['DependencyEdge']
export type TaskDependencies = Schemas['TaskDependencies']
export type TaskTemplate = Schemas['TaskTemplate']
export type TaskSchedule = Schemas['TaskSchedule']
export type IntakeRule = Schemas['IntakeRule']
export type AutomationRecipe = Schemas['AutomationRecipe']
export type AutomationRecipeParam = Schemas['AutomationRecipeParam']
export type AutomationRecipeInstallRequest = Schemas['AutomationRecipeInstallRequest']
export type AutomationRecipeInstallResult = Schemas['AutomationRecipeInstallResult']
export type IntakeEndpoint = Schemas['IntakeEndpoint']
export type IntakeEndpointCreated = Schemas['IntakeEndpointCreated']
export type IntakeEndpointBody = Schemas['IntakeEndpointBody']
export type IntakeEndpointTestRequest = Schemas['IntakeEndpointTestRequest']
export type IntakeEndpointTestResponse = Schemas['IntakeEndpointTestResponse']
export type BackupSettings = Schemas['BackupSettings']
export type LogRetentionSettings = Schemas['LogRetentionSettings']
export type ModelPricing = Schemas['ModelPricing']
export type UnpricedModel = Schemas['UnpricedModel']
export type WorkflowLabel = Schemas['WorkflowLabel']
export type WorkflowTransition = Schemas['WorkflowTransition']
export type Workflow = Schemas['Workflow']
export type AgentConfig = Schemas['AgentConfig']
export type AgentConfigVersion = Schemas['AgentConfigVersion']
export type AgentExperiment = Schemas['AgentExperiment']
export type AgentExperimentArmStats = Schemas['AgentExperimentArmStats']
export type AgentExperimentStart = Schemas['AgentExperimentStart']
export type AgentExperimentPromoteResponse = Schemas['AgentExperimentPromoteResponse']
export type AgentConfigSnapshot = Schemas['AgentConfigSnapshot']
export type OutcomeQualityGroupBy = 'config' | 'version' | 'provider_config' | 'repo' | 'task_type'
export type ModelList = Schemas['ModelList']
export type ClaudeOptions = Schemas['ClaudeOptions']
export type Repo = Schemas['Repo']
export type RuntimeLanguagePin = Schemas['RuntimeLanguagePin']
export type RuntimeCICheck = Schemas['RuntimeCICheck']
export type VerifyTryResult = Schemas['VerifyTryResult']
export type VerifySuggestion = Schemas['VerifySuggestion']
export type ReviewComment = Schemas['ReviewComment']
export type TaskSourceComment = Schemas['TaskSourceComment']
export type AgentRun = Schemas['AgentRun']
export type RunVerification = Schemas['RunVerification']
export type TaskPreviewCapture = Schemas['TaskPreviewCapture']
export type TaskPreviewImage = Schemas['TaskPreviewImage']
export type DesignView = Schemas['DesignView']
export type DesignBuild = Schemas['DesignBuild']
export type DesignBuildTask = Schemas['DesignBuildTask']
export type DesignRevision = Schemas['DesignRevision']
export type DesignRevisionListItem = Schemas['DesignRevisionListItem']
export type DesignArtifact = Schemas['DesignArtifact']
export type DesignProposedTask = Schemas['DesignProposedTask']
export type DesignApproval = Schemas['DesignApproval']
export type DesignLink = Schemas['DesignLink']
export type DesignLinks = Schemas['DesignLinks']
export type ReviewBrief = Schemas['ReviewBrief']
export type AutonomyDecision = Schemas['AutonomyDecision']
export type AutonomyReason = Schemas['AutonomyReason']
export type AutonomySuggestions = Schemas['AutonomySuggestions']
export type AutonomyBacktest = Schemas['AutonomyBacktest']
export type ShouldHaveAskedRequest = Schemas['ShouldHaveAskedRequest']
export type ShouldHaveAskedResponse = Schemas['ShouldHaveAskedResponse']
export type AskRuleInput = Schemas['AskRuleInput']
export type RiskFlag = Schemas['RiskFlag']
export type RiskFlagCode = Schemas['RiskFlagCode']
export type LabelAutonomy = Schemas['LabelAutonomy']
export type AskRule = Schemas['AskRule']
export type AutonomyHistory = Schemas['AutonomyHistory']
export type AutonomyChange = Schemas['AutonomyChange']
export type AutonomyEscape = Schemas['AutonomyEscape']
export type AutonomySettings = Schemas['AutonomySettings']
export type IntakeCheck = Schemas['IntakeCheck']
export type IntakeAssistantSettings = Schemas['IntakeAssistantSettings']
export type AgentGitHubSettings = Schemas['AgentGitHubSettings']
export type PossibleDuplicate = Schemas['PossibleDuplicate']
export type RuleProposal = Schemas['RuleProposal']
export type RuleProposalRun = Schemas['RuleProposalRun']
export type LessonDistillRun = Schemas['LessonDistillRun']
// Named *Entry historically; the schema is TaskLabelHistory.
export type TaskLabelHistoryEntry = Schemas['TaskLabelHistory']
export type AgentLog = Schemas['AgentLog']
export type Dashboard = Schemas['Dashboard']
export type NeedsMeItem = Schemas['NeedsMeItem']
export type PolicyApprovalItem = Schemas['PolicyApprovalItem']
export type NeedsMeReason = NeedsMeItem['reason']
export type OutcomeQuality = Schemas['OutcomeQuality']
export type ProviderCheck = Schemas['ProviderCheck']
export type PausedProvider = Schemas['PausedProvider']
export type GlobalCostStatus = Schemas['GlobalCostStatus']
export type UsageLimitHold = Schemas['UsageLimitHold']
export type ProvidersResponse = {
  checks: ProviderCheck[]
  paused_providers?: PausedProvider[]
  global_cost?: GlobalCostStatus
  usage_limits?: UsageLimitHold[]
  in_use_providers?: string[]
}

// Narrowed alias for the ProviderCheck.status enum, kept for callers that
// annotate a status value directly.
export type ProviderCheckStatus = ProviderCheck['status']

// ----- App-only helper types (not part of openapi.yaml) -----

// Cursor-paginated result: a page of items plus the cursor for the next page
// (null when the list is exhausted).
export type Page<T> = { items: T[]; nextCursor: string | null }

// Optional filters for GET /tasks. `q` is a case-insensitive substring match
// against title/description; the rest are exact matches. `archived` defaults
// to hiding archived tasks; 'only' returns just archived, 'all' everything.
export type TaskFilters = {
  q?: string
  label?: string
  repo_id?: string
  type?: string
  git_state?: string
  archived?: 'all' | 'only'
  // 'summary' omits description and agent_notes from each returned task.
  view?: 'summary'
  // true keeps only tasks with a failed side effect or a held source edit.
  attention?: boolean
}

// Action applied by POST /tasks/bulk to every id in the request.
export type BulkAction = 'move' | 'pause' | 'resume' | 'archive' | 'unarchive'

export type BulkResult = { id: string; ok: boolean; error?: string }

// TaskCost is a single row of the { task_id, cost_usd } cost rollup returned
// by GET /dashboard/cost-by-task, used by the board page to compute the
// total cost of the currently-selected filter. Unlike Dashboard.cost_by_task
// this endpoint returns every task (no top-N cap, no title) since the board
// needs a cost for every visible task, not just the most expensive ones.
export type TaskCost = { task_id: string; input_tokens: number; output_tokens: number; cost_usd: number }

// IntakeRuleBody is the create/update request shape for POST/PUT
// /intake-rules (see openapi.yaml and internal/api/handlers/intake_rules.go
// — match_* fields are AND'd together, empty/absent = "any"; apply_* fields
// are all optional, absent = "leave the caller's default").
export type IntakeRuleBody = {
  name: string
  enabled?: boolean
  sort_order?: number
  match_source?: '' | 'manual' | 'issue' | 'schedule' | 'webhook' | 'subtask'
  match_repo_id?: string | null
  match_labels?: string[]
  match_title_pattern?: string
  match_body_pattern?: string
  match_author_assoc?: ('OWNER' | 'MEMBER' | 'COLLABORATOR' | 'CONTRIBUTOR' | 'NONE')[]
  apply_template_id?: string | null
  apply_priority?: -1 | 0 | 1 | 2 | null
  apply_target_label?: string
  apply_workflow_id?: string | null
  apply_max_cost_usd?: number | null
}

// IntakeRulePreviewMatch is one row of POST /intake-rules/preview's
// `matches` array: an already-imported task for the repo, whether the
// (possibly unsaved) rule would have matched it, and what it would apply.
export type IntakeRulePreviewMatch = {
  task_id: string
  title: string
  matched: boolean
  target_label?: string
  priority?: number | null
  max_cost_usd?: number | null
}

// BASE is the API root, BASE_URL-prefixed so the app works when served from
// a non-root base (e.g. the production '/tasks/' base set in
// vite.config.ts). Exported so other modules that need to build API-relative
// URLs (e.g. TaskHeader's attachment links, see #145) share this single
// source of truth instead of re-deriving it (and risking drift).
export const BASE = `${import.meta.env.BASE_URL.replace(/\/$/, '')}/api/v1`

// authedRawFetch is a thin wrapper around fetch() that merges in the
// Authorization header from the runtime token (see authToken.ts) and, on a
// 401 response, clears the stored token and notifies ApiTokenGate so it can
// prompt for a new one. It does not throw on non-2xx — callers handle that
// themselves (request()/requestWithHeaders() below, or any other raw fetch()
// call site that needs auth, e.g. HealthPage's backup download or
// WorkflowPage's YAML export).
export async function authedRawFetch(url: string, init?: RequestInit): Promise<Response> {
  const res = await fetch(url, {
    ...init,
    headers: { ...authHeaders(), ...init?.headers },
  })
  if (res.status === 401) notifyUnauthorized()
  return res
}

async function request<T>(path: string, init?: RequestInit & { isFormData?: boolean }): Promise<T> {
  const headers: Record<string, string> = { ...authHeaders() }
  if (!init?.isFormData) {
    headers['Content-Type'] = 'application/json'
  }
  // `headers` must be spread AFTER `...init` — init still carries its own
  // (unmerged) `headers` key, which would otherwise clobber the merged
  // object below if spread last. This was a latent bug even before
  // authHeaders() existed (it happened to be unobservable when the only
  // thing at stake was Content-Type, since callers that pass a custom
  // `init.headers` were always overriding an equivalent single-key
  // default) — see #138, where it meant a caller-supplied `init.headers`
  // (e.g. workflows.updateYaml/importYaml's 'application/yaml'
  // Content-Type) silently dropped the Authorization header entirely.
  const res = await authedRawFetch(`${BASE}${path}`, {
    ...init,
    headers: { ...headers, ...init?.headers },
  })
  if (!res.ok) {
    // nginx answers an over-limit body with an HTML 413, so json() fails.
    const err = await res.json().catch(() => ({ error: res.status === 413 ? TOO_LARGE_MESSAGE : res.statusText }))
    throw new ApiError(err.error ?? res.statusText, res.status, err)
  }
  if (res.status === 204) return undefined as T
  return res.json()
}

/** Upload limits enforced by the server (and nginx client_max_body_size). */
export const MAX_IMAGE_MB = 10
export const MAX_REQUEST_MB = 50
export const TOO_LARGE_MESSAGE = `Upload too large: images are limited to ${MAX_IMAGE_MB} MB each and ${MAX_REQUEST_MB} MB per task`

/** Error from a non-2xx API response. `message` is the server's `error` text; `body` is the whole JSON body (e.g. a workflow save's 409 stage conflict). */
export class ApiError extends Error {
  status: number
  body: unknown
  constructor(message: string, status: number, body: unknown) {
    super(message)
    this.name = 'ApiError'
    this.status = status
    this.body = body
  }
}

/** Body of the 409 a workflow update returns when a stage change would strand tasks, agents, rules or settings. */
export type StageConflict = components['schemas']['WorkflowStageConflict']

export function stageConflictOf(e: unknown): StageConflict | undefined {
  if (e instanceof ApiError && e.status === 409) {
    const b = e.body as Partial<StageConflict> | null
    if (b && typeof b.code === 'string' && Array.isArray(b.stages)) return b as StageConflict
  }
  return undefined
}

/** Body of the 409 returned when a save was made against an older revision of the record. */
export type StaleRevision = components['schemas']['StaleRevision']

export function staleRevisionOf(e: unknown): StaleRevision | undefined {
  if (e instanceof ApiError && e.status === 409) {
    const b = e.body as Partial<StaleRevision> | null
    if (b && b.code === 'stale_revision' && typeof b.current_revision === 'number') return b as StaleRevision
  }
  return undefined
}

/** Body of the 409 approve returns when the branch is no longer at the commit the reviewer saw. */
export type HeadConflict = { code: 'head_moved' | 'branch_gone'; error?: string; expected_head?: string; current_head?: string }

export function headConflictOf(e: unknown): HeadConflict | undefined {
  if (e instanceof ApiError && e.status === 409) {
    const b = e.body as Partial<HeadConflict> | null
    if (b && (b.code === 'head_moved' || b.code === 'branch_gone')) return b as HeadConflict
  }
  return undefined
}

/** The 410 the diff endpoint returns once the branch was deleted (usually after a merge). */
export function branchGoneOf(e: unknown): { pr_url?: string | null } | undefined {
  if (e instanceof ApiError && e.status === 410) {
    const b = e.body as { code?: string; pr_url?: string | null } | null
    if (b && b.code === 'branch_gone') return { pr_url: b.pr_url }
  }
  return undefined
}

/** `revision` is the record revision the caller loaded; the server refuses the save when it moved on. */
export type WriteOpts = { revision?: number }

function ifMatch(opts?: WriteOpts): { headers?: Record<string, string> } {
  return opts?.revision === undefined ? {} : { headers: { 'If-Match': `"${opts.revision}"` } }
}

// requestWithHeaders is like request but also surfaces the response headers, so
// callers can read pagination cursors (X-Next-Cursor / X-Prev-Cursor /
// X-Has-More) that the list endpoints return alongside the array body.
async function requestWithHeaders<T>(path: string, init?: RequestInit): Promise<{ data: T; headers: Headers }> {
  const res = await authedRawFetch(`${BASE}${path}`, {
    ...init,
    headers: { 'Content-Type': 'application/json', ...init?.headers },
  })
  if (!res.ok) {
    const err = await res.json().catch(() => ({ error: res.statusText }))
    throw new Error(err.error ?? res.statusText)
  }
  const data = (res.status === 204 ? undefined : await res.json()) as T
  return { data, headers: res.headers }
}

// listAllPages fetches every page of a now-paginated config-list endpoint
// (provider configs, agent configs, repos, workflows) and concatenates them
// into a single array, looping on X-Next-Cursor until it's empty. These
// endpoints are still exposed to callers as a plain array (stores/dropdowns
// across the app assume the full list fits in memory, which holds for
// realistic config counts) — this keeps the request bounded per-page on the
// wire while leaving every existing caller's Promise<T[]> signature intact.
async function listAllPages<T>(path: string): Promise<T[]> {
  const items: T[] = []
  let after: string | undefined
  for (;;) {
    const params = new URLSearchParams()
    if (after) params.set('after', after)
    const qs = params.toString()
    const { data, headers } = await requestWithHeaders<T[]>(`${path}${qs ? `?${qs}` : ''}`)
    if (Array.isArray(data)) items.push(...data)
    const next = headers.get('X-Next-Cursor')
    if (!next) break
    after = next
  }
  return items
}

async function designFile(taskId: string, n: number, path: string): Promise<Response> {
  const encoded = path.split('/').map(encodeURIComponent).join('/')
  const res = await authedRawFetch(`${BASE}/tasks/${taskId}/design/revisions/${n}/files/${encoded}`)
  if (!res.ok) {
    const err = await res.json().catch(() => ({ error: res.statusText }))
    throw new Error(err.error ?? res.statusText)
  }
  return res
}

export const api = {
  design: {
    get: (taskId: string) => request<DesignView>(`/tasks/${taskId}/design`),
    build: (taskId: string) => request<DesignBuild>(`/tasks/${taskId}/design/build`),
    revisions: (taskId: string) => request<DesignRevisionListItem[]>(`/tasks/${taskId}/design/revisions`),
    revision: (taskId: string, n: number) => request<DesignView>(`/tasks/${taskId}/design/revisions/${n}`),
    diff: (taskId: string, from: number, to: number) =>
      request<{ from: number; to: number; diff: string }>(`/tasks/${taskId}/design/diff?from=${from}&to=${to}`),
    fetchFileText: async (taskId: string, n: number, path: string) => (await designFile(taskId, n, path)).text(),
    fetchFileBlob: async (taskId: string, n: number, path: string) => (await designFile(taskId, n, path)).blob(),
    links: (taskId: string) => request<DesignLinks>(`/tasks/${taskId}/design/links`),
    followUp: (taskId: string, body: { title?: string; description?: string; reference_task_ids?: string[] }) =>
      request<Task>(`/tasks/${taskId}/design/follow-up`, { method: 'POST', body: JSON.stringify(body) }),
  },
  tasks: {
    similar: (repoId: string, q: string, signal?: AbortSignal) =>
      request<PossibleDuplicate[]>(`/tasks/similar?repo_id=${encodeURIComponent(repoId)}&q=${encodeURIComponent(q)}`, { signal }),
    intakeCheck: (id: string) => request<IntakeCheck>(`/tasks/${id}/intake-check`),
    runIntakeCheck: (id: string) => request<IntakeCheck>(`/tasks/${id}/intake-check`, { method: 'POST' }),
    // list returns a single page of tasks (newest first). Pass `after` (a
    // cursor from a previous page's nextCursor) and `limit` to page through.
    // The nextCursor is read from the X-Next-Cursor response header; it is null
    // once no more tasks remain.
    list: async (filters?: TaskFilters, opts?: { after?: string; limit?: number; signal?: AbortSignal }): Promise<Page<TaskRow>> => {
      const params = new URLSearchParams()
      for (const [key, value] of Object.entries(filters ?? {})) {
        if (value) params.set(key, String(value))
      }
      if (opts?.after) params.set('after', opts.after)
      if (opts?.limit) params.set('limit', String(opts.limit))
      const qs = params.toString()
      const { data, headers } = await requestWithHeaders<TaskRow[]>(`/tasks${qs ? `?${qs}` : ''}`, opts?.signal ? { signal: opts.signal } : undefined)
      return { items: data ?? [], nextCursor: headers.get('X-Next-Cursor') || null }
    },
    get: (id: string) => request<Task>(`/tasks/${id}`),
    create: (body: FormData | { title: string; description?: string; type?: string; repo_id: string; workflow_id?: string; priority?: number; related_repo_ids?: string[]; children?: { repo_id: string; title: string; description?: string }[] }) => {
      if (body instanceof FormData) {
        return request<Task>('/tasks', { method: 'POST', body, isFormData: true })
      }
      return request<Task>('/tasks', { method: 'POST', body: JSON.stringify(body) })
    },
    update: (id: string, body: { title?: string; description?: string; type?: string; repo_id?: string; max_cost_usd?: number; priority?: number }) =>
      request<Task>(`/tasks/${id}`, { method: 'PATCH', body: JSON.stringify(body) }),
    delete: (id: string) => request<void>(`/tasks/${id}`, { method: 'DELETE' }),
    moveLabel: (id: string, to_label: string, note?: string) =>
      request<Task>(`/tasks/${id}/label`, { method: 'PATCH', body: JSON.stringify({ to_label, note }) }),
    // forceMoveLabel moves a task to any label of its workflow, bypassing the
    // transition table (escape hatch for wedged tasks). Recorded in label
    // history as a "Forced move".
    forceMoveLabel: (id: string, to_label: string, note?: string) =>
      request<Task>(`/tasks/${id}/label`, { method: 'PATCH', body: JSON.stringify({ to_label, note, force: true }) }),
    approve: (id: string, note?: string, expectedLabel?: string, expectedHead?: string) =>
      request<Task>(`/tasks/${id}/approve`, {
        method: 'POST',
        body: JSON.stringify({ note, expected_label: expectedLabel, expected_head: expectedHead || undefined }),
      }),
   reject: (id: string, note: string, to_label?: string, expectedLabel?: string) =>
       request<Task>(`/tasks/${id}/reject`, { method: 'POST', body: JSON.stringify({ note, to_label, expected_label: expectedLabel }) }),
     updateNotes: (id: string, notes: string, append = false) =>
       request<Task>(`/tasks/${id}/notes`, { method: 'PATCH', body: JSON.stringify({ notes, append }) }),
     rerun: (id: string) => request<void>(`/tasks/${id}/rerun`, { method: 'POST' }),
    diff: (id: string) => request<{ branch: string; diff: string; head_sha: string }>(`/tasks/${id}/diff`),
    diffHead: (id: string) =>
      request<{ branch: string; head_sha: string; branch_gone: boolean }>(`/tasks/${id}/diff/head`),
    prUrl: (id: string) => request<{ url: string }>(`/tasks/${id}/pr-url`),
    createPR: (id: string) =>
      request<{ pr_url: string; git_state: Task['git_state'] }>(`/tasks/${id}/pr`, { method: 'POST' }),
    dismissSideEffects: (id: string) =>
      request<void>(`/tasks/${id}/side-effects`, { method: 'DELETE' }),
    retrySideEffects: (id: string) =>
      request<Task>(`/tasks/${id}/side-effects/retry`, { method: 'POST' }),
    applySourceUpdate: (id: string) =>
      request<Task>(`/tasks/${id}/source-update/apply`, { method: 'POST' }),
    discardSourceUpdate: (id: string) =>
      request<Task>(`/tasks/${id}/source-update`, { method: 'DELETE' }),
    githubStatus: (id: string) =>
      request<{ git_state: Task['git_state']; pr_url: string; error?: string }>(`/tasks/${id}/github-status`),
    updateGitState: (id: string, git_state: string) =>
      request<Task>(`/tasks/${id}/git-state`, { method: 'PATCH', body: JSON.stringify({ git_state }) }),
    setPaused: (id: string, paused: boolean) =>
      request<Task>(`/tasks/${id}/pause`, { method: 'PATCH', body: JSON.stringify({ paused }) }),
    setAlwaysAsk: (id: string, always_ask: boolean) =>
      request<Task>(`/tasks/${id}/always-ask`, { method: 'PATCH', body: JSON.stringify({ always_ask }) }),
    setArchived: (id: string, archived: boolean) =>
      request<Task>(`/tasks/${id}/archive`, { method: 'PATCH', body: JSON.stringify({ archived }) }),
    bulk: (ids: string[], action: BulkAction, opts?: { to_label?: string; note?: string }) =>
      request<{ results: BulkResult[] }>('/tasks/bulk', {
        method: 'POST',
        body: JSON.stringify({ ids, action, ...opts }),
      }),
    // Peer dependencies (dispatch gate). dependencies() lists both directions;
    // addDependency() gates this task behind another (409 on cycle/duplicate,
    // 400 on self/cross-workflow); removeDependency() drops the edge.
    dependencies: (id: string) => request<TaskDependencies>(`/tasks/${id}/dependencies`),
    addDependency: (id: string, dependsOnTaskId: string) =>
      request<void>(`/tasks/${id}/dependencies`, {
        method: 'POST',
        body: JSON.stringify({ depends_on_task_id: dependsOnTaskId }),
      }),
    removeDependency: (id: string, depId: string) =>
      request<void>(`/tasks/${id}/dependencies/${depId}`, { method: 'DELETE' }),
    // Subtasks (Mechanism 2). subtasks() lists a parent's children; createSubtask
    // adds one under the parent (lands on a human-gate label).
    subtasks: (id: string) => request<Task[]>(`/tasks?parent_id=${encodeURIComponent(id)}`),
    changeSet: (id: string) => request<ChangeSet>(`/tasks/${encodeURIComponent(id)}/change-set`),
    createSubtask: (id: string, body: { title: string; description?: string; type?: string; label?: string }) =>
      request<Task>(`/tasks/${id}/subtasks`, { method: 'POST', body: JSON.stringify(body) }),
    reviewComments: (id: string) => request<ReviewComment[]>(`/tasks/${id}/review-comments`),
    addReviewComment: (id: string, body: { file_path: string; side: 'old' | 'new'; start_line: number; end_line: number; quoted_text?: string; body: string; design_revision_id?: string; artifact_path?: string }) =>
      request<ReviewComment>(`/tasks/${id}/review-comments`, { method: 'POST', body: JSON.stringify(body) }),
    updateReviewComment: (id: string, commentId: string, body: { status: 'resolved' | 'open'; resolution_note?: string }) =>
      request<ReviewComment>(`/tasks/${id}/review-comments/${commentId}`, { method: 'PATCH', body: JSON.stringify(body) }),
    deleteReviewComment: (id: string, commentId: string) =>
      request<void>(`/tasks/${id}/review-comments/${commentId}`, { method: 'DELETE' }),
    // runs returns a single page of a task's agent runs (newest first). Pass
    // `after` (a cursor from a previous page's nextCursor) and `limit` to
    // page through. The task's lifetime cumulative cost is not derivable
    // from a single page of runs; use Task.cumulative_cost_usd (from
    // tasks.get) instead of summing this page client-side.
    runs: async (id: string, opts?: { after?: string; limit?: number }): Promise<Page<AgentRun>> => {
      const params = new URLSearchParams()
      if (opts?.after) params.set('after', opts.after)
      if (opts?.limit) params.set('limit', String(opts.limit))
      const qs = params.toString()
      const { data, headers } = await requestWithHeaders<AgentRun[]>(`/tasks/${id}/runs${qs ? `?${qs}` : ''}`)
      return { items: data ?? [], nextCursor: headers.get('X-Next-Cursor') || null }
    },
    // verifications returns the task's repo verify-command results, newest
    // first (empty when no verify command has run).
    verifications: (id: string) => request<RunVerification[]>(`/tasks/${id}/verifications`),
    // reviewBrief is the deterministic risk-flag/verification summary for a
    // task waiting on a human (GET /tasks/{id}/review-brief).
    // autonomyDecision is the shadow decision for the task's current label;
    // rejects (404) when none was recorded.
    autonomyDecision: (id: string) => request<AutonomyDecision>(`/tasks/${id}/autonomy-decision`),
    reviewBrief: (id: string) => request<ReviewBrief>(`/tasks/${id}/review-brief`),
    // previews is the latest preview screenshot capture (capture is null when
    // none was taken).
    previews: (id: string) => request<{ capture: TaskPreviewCapture | null }>(`/tasks/${id}/previews`),
    getRun: (id: string, runId: string) => request<AgentRun>(`/tasks/${id}/runs/${runId}`),
    // listLabelHistory returns the task's label-transition audit trail
    // (oldest first), including the resolved actor for human transitions.
    listLabelHistory: (id: string) => request<TaskLabelHistoryEntry[]>(`/tasks/${id}/label-history`),
    // sourceComments returns the comment thread ingested from the task's
    // source item (e.g. its GitHub issue), oldest first. Empty when the repo
    // hasn't opted into issue_comment_sync_enabled or nothing's been
    // ingested yet.
    sourceComments: (id: string) => request<TaskSourceComment[]>(`/tasks/${id}/source-comments`),
    // humanDecisions lists the human replies to the task's waiting_human runs.
    humanDecisions: (id: string) => request<TaskHumanDecision[]>(`/tasks/${id}/human-decisions`),
    // cancelRun stops a pending or running run. A pending (queued) run is
    // cancelled synchronously (status "cancelled"); a running one is signalled
    // (status "cancelling"). The pool marks the run
    // "cancelled" and pauses the task asynchronously, then broadcasts
    // task.agent_done, so callers rely on the WS event rather than the response.
    cancelRun: (id: string, runId: string) =>
      request<{ status: string; run_id: string }>(`/tasks/${id}/runs/${runId}/cancel`, { method: 'POST' }),
    // replyRun answers a waiting_human run's request_human question with text.
    // The backend starts a new run that resumes the prior provider session
    // where supported (claude) or starts cold with the reply in the prompt;
    // the task stays on its label. 202 + the new run id on success.
    replyRun: (id: string, runId: string, message: string) =>
      request<{ run_id: string }>(`/tasks/${id}/runs/${runId}/reply`, { method: 'POST', body: JSON.stringify({ message }) }),
    // steerRun sends a note to a RUNNING run: the run is interrupted gracefully
    // (status "interrupted", not a failure) and a follow-up run resumes with the note.
    steerRun: (id: string, runId: string, message: string) =>
      request<{ status: string; run_id: string }>(`/tasks/${id}/runs/${runId}/steer`, { method: 'POST', body: JSON.stringify({ message }) }),
    // runLogs returns a page of a run's log entries in chronological order
    // (oldest first). Omit `before` for the newest page (the tail); pass a
    // previous page's prevCursor as `before` to load earlier entries. hasMore
    // and prevCursor come from the X-Has-More / X-Prev-Cursor headers.
    runLogs: async (
      id: string,
      runId: string,
      opts?: { before?: string; limit?: number },
    ): Promise<{ items: AgentLog[]; hasMore: boolean; prevCursor: string | null }> => {
      const params = new URLSearchParams()
      if (opts?.before) params.set('before', opts.before)
      if (opts?.limit) params.set('limit', String(opts.limit))
      const qs = params.toString()
      const { data, headers } = await requestWithHeaders<AgentLog[]>(
        `/tasks/${id}/runs/${runId}/logs${qs ? `?${qs}` : ''}`,
      )
      return {
        items: data ?? [],
        hasMore: headers.get('X-Has-More') === 'true',
        prevCursor: headers.get('X-Prev-Cursor') || null,
      }
    },
  },
  workflows: {
    list: () => listAllPages<Workflow>('/workflows'),
    get: (id: string) => request<Workflow>(`/workflows/${id}`),
    create: (body: { name: string; description?: string }) =>
      request<Workflow>('/workflows', { method: 'POST', body: JSON.stringify(body) }),
    update: (id: string, body: { name: string; description: string; labels: { name: string; color: string; renamed_from?: string; sort_order: number; agent_ignore: boolean; is_terminal: boolean }[]; transitions: { from_label: string; to_label: string; trigger_type: string; agent_config_id?: string; path?: string | null }[] }, opts?: { confirmRemove?: boolean } & WriteOpts) =>
      request<Workflow>(`/workflows/${id}${opts?.confirmRemove ? '?confirm_remove=true' : ''}`, { method: 'PUT', body: JSON.stringify(body), ...ifMatch(opts) }),
    delete: (id: string) => request<void>(`/workflows/${id}`, { method: 'DELETE' }),
    exportYaml: (id: string) => `${BASE}/workflows/${id}/export.yaml`,
    updateYaml: (id: string, yaml: string, opts?: { confirmRemove?: boolean } & WriteOpts) =>
      request<Workflow>(`/workflows/${id}/yaml${opts?.confirmRemove ? '?confirm_remove=true' : ''}`, { method: 'PUT', body: yaml, headers: { 'Content-Type': 'application/yaml', ...ifMatch(opts).headers } }),
    importYaml: (yaml: string) =>
      request<Workflow>('/workflows/import', { method: 'POST', body: yaml, headers: { 'Content-Type': 'application/yaml' } }),
  },
  agents: {
    list: () => listAllPages<AgentConfig>('/agents'),
    get: (id: string) => request<AgentConfig>(`/agents/${id}`),
    create: async (body: Omit<AgentConfig, 'id' | 'created_at' | 'updated_at' | 'enabled' | 'provider_config' | 'current_version' | 'running_experiment'> & { note?: string }): Promise<{ config: AgentConfig; labelConflict?: string }> => {
      const res = await authedRawFetch(`${BASE}/agents`, {
        method: 'POST',
        headers: { 'Content-Type': 'application/json', ...authHeaders() },
        body: JSON.stringify(body),
      })
      if (!res.ok) {
        const err = await res.json().catch(() => ({ error: res.statusText }))
        throw new Error(err.error ?? res.statusText)
      }
      const config: AgentConfig = await res.json()
      const labelConflict = res.headers.get('X-Label-Conflict') ?? undefined
      return { config, labelConflict }
    },
    update: async (id: string, body: Omit<AgentConfig, 'id' | 'created_at' | 'updated_at' | 'provider_config' | 'current_version' | 'running_experiment' | 'revision' | 'enabled'> & { enabled?: boolean; note?: string }, opts?: WriteOpts): Promise<{ config: AgentConfig; labelConflict?: string }> => {
      const res = await authedRawFetch(`${BASE}/agents/${id}`, {
        method: 'PUT',
        headers: { 'Content-Type': 'application/json', ...ifMatch(opts).headers },
        body: JSON.stringify(body),
      })
      if (!res.ok) {
        const err = await res.json().catch(() => ({ error: res.statusText }))
        throw new ApiError(err.error ?? res.statusText, res.status, err)
      }
      const config: AgentConfig = await res.json()
      const labelConflict = res.headers.get('X-Label-Conflict') ?? undefined
      return { config, labelConflict }
    },
    // Changes only the named things (PATCH /agents/{id}); never needs the full record.
    patch: async (id: string, body: { enabled?: boolean; add_labels?: string[]; remove_labels?: string[] }, opts?: WriteOpts): Promise<{ config: AgentConfig; labelConflict?: string }> => {
      const res = await authedRawFetch(`${BASE}/agents/${id}`, {
        method: 'PATCH',
        headers: { 'Content-Type': 'application/json', ...authHeaders(), ...ifMatch(opts).headers },
        body: JSON.stringify(body),
      })
      if (!res.ok) {
        const err = await res.json().catch(() => ({ error: res.statusText }))
        throw new ApiError(err.error ?? res.statusText, res.status, err)
      }
      const config: AgentConfig = await res.json()
      const labelConflict = res.headers.get('X-Label-Conflict') ?? undefined
      return { config, labelConflict }
    },
    delete: (id: string) => request<void>(`/agents/${id}`, { method: 'DELETE' }),
    versions: (id: string) => request<AgentConfigVersion[]>(`/agents/${id}/versions`),
    version: (id: string, version: number) => request<AgentConfigVersion>(`/agents/${id}/versions/${version}`),
    experiments: (id: string) => request<AgentExperiment[]>(`/agents/${id}/experiments`),
    experiment: (id: string, expId: string) => request<AgentExperiment>(`/agents/${id}/experiments/${expId}`),
    startExperiment: (id: string, body: AgentExperimentStart) =>
      request<AgentExperiment>(`/agents/${id}/experiments`, { method: 'POST', body: JSON.stringify(body) }),
    stopExperiment: (id: string, expId: string) =>
      request<AgentExperiment>(`/agents/${id}/experiments/${expId}/stop`, { method: 'POST', body: '{}' }),
    promoteExperiment: (id: string, expId: string, note?: string) =>
      request<AgentExperimentPromoteResponse>(`/agents/${id}/experiments/${expId}/promote`, { method: 'POST', body: JSON.stringify(note ? { note } : {}) }),
    restoreVersion: (id: string, version: number, note?: string) =>
      request<AgentConfig>(`/agents/${id}/versions/${version}/restore`, { method: 'POST', body: JSON.stringify(note ? { note } : {}) }),
    models: (provider: string) => request<ModelList>(`/agents/models?provider=${provider}`),
    claudeOptions: () => request<ClaudeOptions>('/agents/claude-options'),
    skills: (id: string) => request<Skill[]>(`/agents/${id}/skills`),
    setSkills: (id: string, skill_ids: string[]) =>
      request<Skill[]>(`/agents/${id}/skills`, { method: 'PUT', body: JSON.stringify({ skill_ids }) }),
  },
  providerUsage: {
    // Monthly credit state of every usage pool that has a limit.
    get: () => request<{ pools: ProviderCreditUsage[] }>('/providers/usage'),
  },
  providerLogin: {
    // Kills the provider CLI login session (admin only). 404 = none running.
    stop: (provider: string) =>
      request<void>(`/providers/${encodeURIComponent(provider)}/login`, { method: 'DELETE' }),
  },
  providerConfigs: {
    list: () => listAllPages<ProviderConfig>('/provider-configs'),
    get: (id: string) => request<ProviderConfig>(`/provider-configs/${id}`),
    create: (body: Omit<ProviderConfig, 'id' | 'created_at' | 'updated_at'>) =>
      request<ProviderConfig>('/provider-configs', { method: 'POST', body: JSON.stringify(body) }),
    update: (id: string, body: Omit<ProviderConfig, 'id' | 'created_at' | 'updated_at'>) =>
      request<ProviderConfig>(`/provider-configs/${id}`, { method: 'PUT', body: JSON.stringify(body) }),
    delete: (id: string) => request<void>(`/provider-configs/${id}`, { method: 'DELETE' }),
  },
  repos: {
    list: () => listAllPages<Repo>('/repos'),
    get: (id: string) => request<Repo>(`/repos/${id}`),
    create: (body: { name?: string; path?: string; remote_url?: string; workflow_id?: string; issue_sync_enabled?: boolean; issue_sync_label?: string; issue_writeback_enabled?: boolean; issue_writeback_label?: string; pr_review_auto_transition_enabled?: boolean; issue_sync_update_policy?: 'gate' | 'always' | 'never'; issue_sync_gone_action?: 'flag' | 'archive' | 'move'; issue_sync_gone_label?: string; issue_comment_sync_enabled?: boolean; review_reply_enabled?: boolean; review_reply_resolve_enabled?: boolean; pr_review_enabled?: boolean; pr_review_author_assocs?: string[]; pr_review_label?: string; pr_review_skip_drafts?: boolean; pr_review_workflow_id?: string | null; pr_review_target_label?: string; max_concurrent_runs?: number; runtime_languages?: RuntimeLanguagePin[]; verify_command?: string; verify_timeout_seconds?: number; preview_command?: string; preview_routes?: string; preview_paths_glob?: string; design_kit_paths?: string; auto_merge_mode?: 'off' | 'when_green'; auto_merge_method?: 'squash' | 'merge' | 'rebase'; auto_merge_without_approval?: boolean }) =>
      request<Repo>('/repos', { method: 'POST', body: JSON.stringify(body) }),
    // max_concurrent_runs: omit the key to leave it unchanged, or pass null to
    // clear it back to "use the global default" — the backend distinguishes
    // an omitted field from an explicit null (see ReposHandler.Update).
    update: (id: string, body: { name?: string; path?: string; remote_url?: string | null; workflow_id?: string | null; issue_sync_enabled?: boolean; issue_sync_label?: string; issue_writeback_enabled?: boolean; issue_writeback_label?: string; pr_review_auto_transition_enabled?: boolean; issue_sync_update_policy?: 'gate' | 'always' | 'never'; issue_sync_gone_action?: 'flag' | 'archive' | 'move'; issue_sync_gone_label?: string; issue_comment_sync_enabled?: boolean; review_reply_enabled?: boolean; review_reply_resolve_enabled?: boolean; pr_review_enabled?: boolean; pr_review_author_assocs?: string[]; pr_review_label?: string; pr_review_skip_drafts?: boolean; pr_review_workflow_id?: string | null; pr_review_target_label?: string; max_concurrent_runs?: number | null; runtime_languages?: RuntimeLanguagePin[]; verify_command?: string; verify_timeout_seconds?: number; preview_command?: string; preview_routes?: string; preview_paths_glob?: string; design_kit_paths?: string; auto_merge_mode?: 'off' | 'when_green'; auto_merge_method?: 'squash' | 'merge' | 'rebase'; auto_merge_without_approval?: boolean }, opts?: WriteOpts) =>

      request<Repo>(`/repos/${id}`, { method: 'PATCH', body: JSON.stringify(body), ...ifMatch(opts) }),
    delete: (id: string) => request<void>(`/repos/${id}`, { method: 'DELETE' }),
    // Restart a failed clone, optionally with a corrected address (POST /repos/{id}/clone/retry).
    retryClone: (id: string, body: { remote_url?: string } = {}) =>
      request<Repo>(`/repos/${id}/clone/retry`, { method: 'POST', body: JSON.stringify(body) }),
    lessons: (id: string, status?: LessonStatus) =>
      request<RepoLesson[]>(`/repos/${id}/lessons${status ? `?status=${status}` : ''}`),
    // Repo map (docs/repo-map.md): generated codebase guide per repo.
    map: (id: string) => request<RepoMap>(`/repos/${id}/map`),
    setMapConfig: (id: string, body: RepoMapConfigUpdate) =>
      request<RepoMapConfig>(`/repos/${id}/map/config`, { method: 'PUT', body: JSON.stringify(body) }),
    generateMap: (id: string) => request<RepoMapRun>(`/repos/${id}/map/generate`, { method: 'POST', body: '{}' }),
    mapRuns: (id: string, limit = 10) => request<RepoMapRun[]>(`/repos/${id}/map/runs?limit=${limit}`),
    distillLessons: (id: string) => request<LessonDistillRun>(`/repos/${id}/lessons/distill`, { method: 'POST' }),
    lessonDistillRuns: (id: string, limit = 1) =>
      request<LessonDistillRun[]>(`/repos/${id}/lessons/distill-runs?limit=${limit}`),
    skills: (id: string) => request<Skill[]>(`/repos/${id}/skills`),
    setSkills: (id: string, skill_ids: string[]) =>
      request<Skill[]>(`/repos/${id}/skills`, { method: 'PUT', body: JSON.stringify({ skill_ids }) }),
    createLesson: (id: string, body: RepoLessonCreate) =>
      request<RepoLesson>(`/repos/${id}/lessons`, { method: 'POST', body: JSON.stringify(body) }),
    tree: (id: string, ref = 'HEAD') => request<{ ref: string; files: string[] }>(`/repos/${id}/tree?ref=${ref}`),
    // Manifest-scan-only detection (go.mod, .nvmrc, .python-version, etc.) —
    // never writes runtime_languages; the caller pre-fills the form and the
    // human still saves explicitly.
    detectRuntime: (id: string) =>
      request<{ suggestions?: (RuntimeLanguagePin & { source: string })[] }>(`/repos/${id}/runtime/detect`, { method: 'POST' }),
    runtimeCICheck: (id: string) => request<RuntimeCICheck>(`/repos/${id}/runtime/ci-check`),
    // Dry-run a verify command in a throwaway worktree: start returns 202, then poll.
    tryVerify: (id: string, body: { command: string; timeout_seconds?: number }) =>
      request<VerifyTryResult>(`/repos/${id}/verify/try`, { method: 'POST', body: JSON.stringify(body) }),
    getVerifyTry: (id: string) => request<VerifyTryResult>(`/repos/${id}/verify/try`),
    // Deterministic verify-command rules; never writes verify_command (the form
    // fills the field and the human saves).
    suggestVerify: (id: string) =>
      request<{ suggestions: VerifySuggestion[] }>(`/repos/${id}/verify/suggest`, { method: 'POST' }),
    // UI-only AI fallback for when the rules find nothing.
    suggestVerifyAI: (id: string, provider_config_id?: string) =>
      request<{ suggestions: VerifySuggestion[] }>(`/repos/${id}/verify/suggest-ai`, {
        method: 'POST',
        body: JSON.stringify(provider_config_id ? { provider_config_id } : {}),
      }),
  },
  skills: {
    list: () => request<Skill[]>('/skills'),
    get: (id: string) => request<Skill>(`/skills/${id}`),
    createFromMarkdown: (skill_md: string) =>
      request<Skill>('/skills', { method: 'POST', body: JSON.stringify({ skill_md }) }),
    createFromZip: (file: Blob) =>
      request<Skill>('/skills', { method: 'POST', body: file, headers: { 'Content-Type': 'application/zip' } }),
    update: (id: string, body: { enabled?: boolean; skill_md?: string }) =>
      request<Skill>(`/skills/${id}`, { method: 'PATCH', body: JSON.stringify(body) }),
    delete: (id: string) => request<void>(`/skills/${id}`, { method: 'DELETE' }),
  },
  lessons: {
    listGlobal: (status?: LessonStatus) => request<RepoLesson[]>(`/lessons${status ? `?status=${status}` : ''}`),
    createGlobal: (body: RepoLessonCreate) => request<RepoLesson>('/lessons', { method: 'POST', body: JSON.stringify(body) }),
    update: (id: string, body: RepoLessonUpdate) => request<RepoLesson>(`/lessons/${id}`, { method: 'PATCH', body: JSON.stringify(body) }),
    delete: (id: string) => request<void>(`/lessons/${id}`, { method: 'DELETE' }),
    dismiss: (id: string) => request<void>(`/lessons/${id}/dismiss`, { method: 'POST' }),
  },
  templates: {
    list: () => request<TaskTemplate[]>('/templates'),
    create: (body: { name: string; title?: string; description?: string; type?: string; workflow_id?: string | null }) =>
      request<TaskTemplate>('/templates', { method: 'POST', body: JSON.stringify(body) }),
    update: (id: string, body: { name: string; title?: string; description?: string; type?: string; workflow_id?: string | null }) =>
      request<TaskTemplate>(`/templates/${id}`, { method: 'PUT', body: JSON.stringify(body) }),
    delete: (id: string) => request<void>(`/templates/${id}`, { method: 'DELETE' }),
  },
  schedules: {
    list: () => request<TaskSchedule[]>('/schedules'),
    get: (id: string) => request<TaskSchedule>(`/schedules/${id}`),
    create: (body: { template_id: string; repo_id: string; cron_expr: string; target_label?: string; enabled?: boolean }) =>
      request<TaskSchedule>('/schedules', { method: 'POST', body: JSON.stringify(body) }),
    update: (id: string, body: { cron_expr: string; target_label?: string; enabled?: boolean }) =>
      request<TaskSchedule>(`/schedules/${id}`, { method: 'PUT', body: JSON.stringify(body) }),
    delete: (id: string) => request<void>(`/schedules/${id}`, { method: 'DELETE' }),
  },
  intakeRules: {
    list: () => request<IntakeRule[]>('/intake-rules'),
    get: (id: string) => request<IntakeRule>(`/intake-rules/${id}`),
    create: (body: IntakeRuleBody) =>
      request<IntakeRule>('/intake-rules', { method: 'POST', body: JSON.stringify(body) }),
    update: (id: string, body: IntakeRuleBody) =>
      request<IntakeRule>(`/intake-rules/${id}`, { method: 'PUT', body: JSON.stringify(body) }),
    delete: (id: string) => request<void>(`/intake-rules/${id}`, { method: 'DELETE' }),
    preview: (repoId: string, rule: IntakeRuleBody, limit?: number) =>
      request<{ matches: IntakeRulePreviewMatch[] }>('/intake-rules/preview', {
        method: 'POST',
        body: JSON.stringify({ repo_id: repoId, rule, limit }),
      }),
  },
  automationRecipes: {
    list: () => request<AutomationRecipe[]>('/automation-recipes'),
    install: (id: string, body: AutomationRecipeInstallRequest) =>
      request<AutomationRecipeInstallResult>(`/automation-recipes/${encodeURIComponent(id)}/install`, {
        method: 'POST',
        body: JSON.stringify(body),
      }),
    remove: (id: string) => request<void>(`/automation-recipes/${encodeURIComponent(id)}`, { method: 'DELETE' }),
  },
  intakeEndpoints: {
    list: () => request<IntakeEndpoint[]>('/intake-endpoints'),
    get: (id: string) => request<IntakeEndpoint>(`/intake-endpoints/${id}`),
    create: (body: IntakeEndpointBody) =>
      request<IntakeEndpointCreated>('/intake-endpoints', { method: 'POST', body: JSON.stringify(body) }),
    update: (id: string, body: IntakeEndpointBody) =>
      request<IntakeEndpoint>(`/intake-endpoints/${id}`, { method: 'PUT', body: JSON.stringify(body) }),
    delete: (id: string) => request<void>(`/intake-endpoints/${id}`, { method: 'DELETE' }),
    rotateSecret: (id: string) =>
      request<{ secret: string }>(`/intake-endpoints/${id}/rotate-secret`, { method: 'POST', body: '{}' }),
    test: (id: string, body: IntakeEndpointTestRequest) =>
      request<IntakeEndpointTestResponse>(`/intake-endpoints/${id}/test`, { method: 'POST', body: JSON.stringify(body) }),
  },
  agentGitHub: {
    get: () => request<AgentGitHubSettings>('/settings/agent-github'),
    update: (body: { enabled: boolean }) =>
      request<AgentGitHubSettings>('/settings/agent-github', { method: 'PUT', body: JSON.stringify(body) }),
  },
  intakeAssistant: {
    get: () => request<IntakeAssistantSettings>('/settings/intake-assistant'),
    update: (body: IntakeAssistantSettings) =>
      request<IntakeAssistantSettings>('/settings/intake-assistant', { method: 'PUT', body: JSON.stringify(body) }),
  },
  needsMe: {
    list: () => request<Schemas['NeedsMeResponse']>('/needs-me').then((r) => r.items),
    get: () => request<Schemas['NeedsMeResponse']>('/needs-me'),
  },
  autonomy: {
    hold: (taskId: string) =>
      request<Schemas['AutonomyDecision']>(`/tasks/${taskId}/autonomy/hold`, { method: 'POST' }),
    undo: (taskId: string) =>
      request<Schemas['AutonomyUndoResponse']>(`/tasks/${taskId}/autonomy/undo`, { method: 'POST' }),
    suggestions: (taskId: string) =>
      request<Schemas['AutonomySuggestions']>(`/tasks/${taskId}/autonomy/suggestions`),
    shouldHaveAsked: (taskId: string, body: Schemas['ShouldHaveAskedRequest']) =>
      request<Schemas['ShouldHaveAskedResponse']>(`/tasks/${taskId}/autonomy/should-have-asked`, {
        method: 'POST',
        body: JSON.stringify(body),
      }),
    backtest: (
      workflowId: string,
      label: string,
      body: { mode: LabelAutonomy['mode']; ask_on?: RiskFlagCode[]; max_cost_usd?: number | null; days?: number; extra_rules?: AskRuleInput[] },
      signal?: AbortSignal,
    ) =>
      request<AutonomyBacktest>(
        `/workflows/${workflowId}/labels/${encodeURIComponent(label)}/autonomy/backtest`,
        { method: 'POST', body: JSON.stringify(body), signal },
      ),
    history: (workflowId: string, label: string) =>
      request<AutonomyHistory>(`/workflows/${workflowId}/labels/${encodeURIComponent(label)}/autonomy/history`),
    askRules: {
      list: (q: { workflow_id: string; label: string }) => {
        const qs = new URLSearchParams({ workflow_id: q.workflow_id, label: q.label })
        return request<AskRule[]>(`/autonomy/ask-rules?${qs}`)
      },
      delete: (id: string) => request<void>(`/autonomy/ask-rules/${id}`, { method: 'DELETE' }),
    },
    // Model-proposed ask rules (ADR 0040): inert until accepted.
    proposals: {
      list: (q: { workflow_id: string; label: string }) => {
        const qs = new URLSearchParams({ workflow_id: q.workflow_id, label: q.label })
        return request<RuleProposal[]>(`/autonomy/rule-proposals?${qs}`)
      },
      accept: (id: string) =>
        request<{ proposal: RuleProposal; rule: AskRule }>(`/autonomy/rule-proposals/${id}/accept`, { method: 'POST' }),
      dismiss: (id: string) => request<RuleProposal>(`/autonomy/rule-proposals/${id}/dismiss`, { method: 'POST' }),
      run: (workflowId: string, label: string) =>
        request<RuleProposalRun>(
          `/workflows/${workflowId}/labels/${encodeURIComponent(label)}/autonomy/proposals/run`,
          { method: 'POST' },
        ),
      runs: (workflowId: string, label: string, limit = 1) =>
        request<RuleProposalRun[]>(
          `/workflows/${workflowId}/labels/${encodeURIComponent(label)}/autonomy/proposal-runs?limit=${limit}`,
        ),
    },
    settings: {
      get: () => request<AutonomySettings>('/settings/autonomy'),
      update: (body: AutonomySettings) =>
        request<AutonomySettings>('/settings/autonomy', { method: 'PUT', body: JSON.stringify(body) }),
    },
  },
  dashboard: {
    get: () => request<Dashboard>('/dashboard'),
    // Full per-task cost rollup (no top-N cap), used by the board page to
    // compute the cost of the currently-selected filter.
    costByTask: () => request<TaskCost[]>('/dashboard/cost-by-task'),
    // Per-agent-config outcome-quality analytics (rework rate, cost-to-done,
    // review burden, human-touch rate, escalation rate) — see the Agent
    // Performance page. Cached server-side with a short TTL; optionally
    // scoped to a single repo.
    outcomeQuality: (repoId?: string, groupBy?: OutcomeQualityGroupBy) => {
      const qs = new URLSearchParams()
      if (repoId) qs.set('repo_id', repoId)
      if (groupBy && groupBy !== 'config') qs.set('group_by', groupBy)
      const s = qs.toString()
      return request<OutcomeQuality>(`/dashboard/outcome-quality${s ? `?${s}` : ''}`)
    },
  },
  github: {
    authStatus: () => request<{ authed: boolean; note: string }>('/github/auth-status'),
  },
  health: {
    providers: () => request<ProvidersResponse>('/health/providers'),
    resumeProvider: (provider: string, account?: string) =>
      request<{ resumed: boolean }>(
        `/health/providers/${encodeURIComponent(provider)}/resume${account ? `?account=${encodeURIComponent(account)}` : ''}`,
        { method: 'POST' },
      ),
  },
  chat: {
    list: () => request<ChatSession[]>('/chat/sessions'),
    create: (body: { repo_id: string; provider_config_id: string; title?: string }) =>
      request<ChatSession>('/chat/sessions', { method: 'POST', body: JSON.stringify(body) }),
    get: (id: string) => request<{ session: ChatSession; provider_config?: ProviderConfig }>(`/chat/sessions/${id}`),
    delete: async (id: string, opts?: { force?: boolean }): Promise<void> => {
      const q = opts?.force ? '?force=true' : ''
      const res = await authedRawFetch(`${BASE}/chat/sessions/${id}${q}`, { method: 'DELETE' })
      if (res.ok) return
      const body = await res.json().catch(() => ({ error: res.statusText }))
      if (res.status === 409 && body.work) throw new ChatDeleteConflictError(body.work, body.error)
      throw new Error(body.error ?? res.statusText)
    },
  },
  runs: {
    // Raw gzip download; fetch via authedRawFetch (see backup.url).
    logArchiveUrl: (taskId: string, runId: string) => `${BASE}/tasks/${taskId}/runs/${runId}/logs/archive`,
  },
  backup: {
    // Raw binary download — not a JSON request<T>() call, mirrors
    // workflows.exportYaml. Callers must fetch() this URL themselves via
    // authedRawFetch (browsers can't set headers on <a href>, and downloads
    // need the same Authorization header as everything else).
    url: () => `${BASE}/backup`,
    getSettings: () => request<BackupSettings>('/backup/settings'),
    updateSettings: (body: { interval_seconds: number; keep: number }) =>
      request<BackupSettings>('/backup/settings', { method: 'PUT', body: JSON.stringify(body) }),
  },
  logRetention: {
    getSettings: () => request<LogRetentionSettings>('/log-retention/settings'),
    updateSettings: (body: { days: number; interval_seconds: number; archive_enabled?: boolean; archive_retention_days?: number; design_revisions_keep?: number }) =>
      request<LogRetentionSettings>('/log-retention/settings', { method: 'PUT', body: JSON.stringify(body) }),
  },
  modelPricing: {
    // version is the table's ETag; pass it back to update() so a save over a
    // table changed since loading is refused (409).
    list: async (): Promise<{ rows: ModelPricing[]; version: string | null }> => {
      const { data, headers } = await requestWithHeaders<ModelPricing[]>('/settings/pricing')
      return { rows: data ?? [], version: headers.get('ETag') }
    },
    // Models seen in cost-unknown runs that still resolve to no price.
    unpriced: () => request<UnpricedModel[]>('/settings/pricing/unpriced'),
    // Replaces the entire table — add/remove/edit a model are all expressed
    // client-side as a new full list (see PricingSettingsPage).
    // An empty table is refused by the server unless confirmEmpty is set.
    update: async (
      rows: { model: string; input_per_1m: number; output_per_1m: number; cached_input_per_1m?: number | null; cache_write_input_per_1m?: number | null }[],
      opts?: { version?: string | null; confirmEmpty?: boolean },
    ): Promise<{ rows: ModelPricing[]; version: string | null }> => {
      const { data, headers } = await requestWithHeaders<ModelPricing[]>(
        `/settings/pricing${opts?.confirmEmpty ? '?confirm_empty=true' : ''}`,
        {
          method: 'PUT',
          body: JSON.stringify(rows),
          headers: opts?.version ? { 'If-Match': opts.version } : undefined,
        },
      )
      return { rows: data ?? [], version: headers.get('ETag') }
    },
  },
  uploads: {
    // Raw binary download — mirrors backup.url(). Callers must fetch() this
    // URL themselves via authedRawFetch since <img>/window.open can't carry
    // an Authorization header, and BASE_URL must be respected for prod
    // deployments served under a sub-path (e.g. nginx `/tasks/`).
    downloadUrl: (rel: string) => `${BASE}/uploads/${rel}`,
  },
}
