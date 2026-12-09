import type { DesignProposedTask } from '../../api/client'
import type { DesignApproveRequest, DesignApproveTask } from './designApproveApi'

type PT = Pick<DesignProposedTask, 'ordinal' | 'title' | 'description' | 'depends_on' | 'repo_id' | 'related_repo_ids'>

export type Selection = {
  included: Set<number>
  /** dependent ordinal -> blocker ordinals whose edge the reviewer confirmed dropping */
  dropped: Map<number, Set<number>>
  pending: { ordinal: number; missing: number[] } | null
}

export type Drafts = Record<number, { title?: string; description?: string; repo_id?: string }>

export function initialSelection(tasks: PT[]): Selection {
  return { included: new Set(tasks.map((t) => t.ordinal)), dropped: new Map(), pending: null }
}

const names = (xs: number[]) => xs.map((o) => `T${o}`).join(', ')
const find = (tasks: PT[], o: number) => tasks.find((t) => t.ordinal === o)

/** Transitive dependents of ordinal, sorted. */
export function dependentsOf(tasks: PT[], ordinal: number): number[] {
  const out = new Set<number>()
  const queue = [ordinal]
  while (queue.length) {
    const cur = queue.shift()!
    for (const t of tasks) {
      if (t.depends_on.includes(cur) && !out.has(t.ordinal)) {
        out.add(t.ordinal)
        queue.push(t.ordinal)
      }
    }
  }
  out.delete(ordinal)
  return [...out].sort((a, b) => a - b)
}

export function untick(sel: Selection, tasks: PT[], ordinal: number): { sel: Selection; note: string } {
  const included = new Set(sel.included)
  const dropped = new Map(sel.dropped)
  included.delete(ordinal)
  dropped.delete(ordinal)
  const also: number[] = []
  for (const d of dependentsOf(tasks, ordinal)) {
    if (included.delete(d)) also.push(d)
    dropped.delete(d)
  }
  const pending = sel.pending && sel.pending.ordinal === ordinal ? null : sel.pending
  const note = also.length
    ? `Also unticked ${names(also)}, which depend${also.length === 1 ? 's' : ''} on T${ordinal}. Tick one again to start it without T${ordinal}.`
    : ''
  return { sel: { included, dropped, pending }, note }
}

export function retick(sel: Selection, tasks: PT[], ordinal: number): Selection {
  const t = find(tasks, ordinal)
  if (!t) return sel
  const missing = t.depends_on.filter((d) => !sel.included.has(d) && !sel.dropped.get(ordinal)?.has(d))
  if (missing.length === 0) {
    const included = new Set(sel.included)
    included.add(ordinal)
    return { ...sel, included, pending: null }
  }
  return { ...sel, pending: { ordinal, missing } }
}

export function confirmPending(sel: Selection): { sel: Selection; note: string } {
  const p = sel.pending
  if (!p) return { sel, note: '' }
  const included = new Set(sel.included)
  included.add(p.ordinal)
  const dropped = new Map(sel.dropped)
  dropped.set(p.ordinal, new Set([...(dropped.get(p.ordinal) ?? []), ...p.missing]))
  return {
    sel: { included, dropped, pending: null },
    note: `T${p.ordinal} kept on purpose: it will start without ${names(p.missing)}.`,
  }
}

export function cancelPending(sel: Selection): Selection {
  return { ...sel, pending: null }
}

export function effectiveDeps(task: PT, sel: Selection): number[] {
  const dr = sel.dropped.get(task.ordinal)
  return task.depends_on.filter((d) => !dr?.has(d) && sel.included.has(d))
}

export function startsNow(task: PT, sel: Selection): boolean {
  return effectiveDeps(task, sel).length === 0
}

export function canApprove(sel: Selection, tasks: PT[]): boolean {
  if (sel.pending) return false
  for (const t of tasks) {
    if (!sel.included.has(t.ordinal)) continue
    const dr = sel.dropped.get(t.ordinal)
    for (const d of t.depends_on) {
      if (!sel.included.has(d) && !dr?.has(d)) return false
    }
  }
  return true
}

export function explainLine(sel: Selection, tasks: PT[], labelName: string, workflowName: string): string {
  const inc = tasks.filter((t) => sel.included.has(t.ordinal))
  const n = inc.length
  if (n === 0) return 'No tasks will be created.'
  const now = inc.filter((t) => startsNow(t, sel)).length
  const wait = n - now
  return `${n} task${n === 1 ? '' : 's'} start${n === 1 ? 's' : ''} on ${labelName} in ${workflowName}. ${now} start${now === 1 ? 's' : ''} now; ${wait} wait${wait === 1 ? 's' : ''} until the tasks ${wait === 1 ? 'it depends' : 'they depend'} on ${wait === 1 ? 'is' : 'are'} done (PR merged).`
}

export function buildRequest(a: {
  revision: number
  sel: Selection
  tasks: PT[]
  drafts: Drafts
  workflowId: string
  label: string
  note: string
  save?: { enabled: boolean; path: string; mode?: 'own_pr' | 'first_task' }
}): DesignApproveRequest {
  const tasks: DesignApproveTask[] = a.tasks.map((t) => {
    const include = a.sel.included.has(t.ordinal)
    const e: DesignApproveTask = { ordinal: t.ordinal, include }
    if (!include) return e
    const d = a.drafts[t.ordinal]
    if (d?.title !== undefined && d.title !== t.title) e.title = d.title
    if (d?.description !== undefined && d.description !== t.description) e.description = d.description
    if (d?.repo_id !== undefined && d.repo_id !== (t.repo_id ?? '')) e.repo_id = d.repo_id
    const eff = effectiveDeps(t, a.sel)
    if (eff.length !== t.depends_on.length) e.depends_on = eff
    return e
  })
  const req: DesignApproveRequest = {
    revision: a.revision,
    target_workflow_id: a.workflowId,
    target_label: a.label,
    tasks,
    save: a.save?.enabled ? { enabled: true, path: a.save.path.trim(), mode: a.save.mode ?? 'own_pr' } : { enabled: false },
  }
  if (a.note.trim()) req.note = a.note.trim()
  return req
}

/**
 * The repo and also-touches repos a task will have after the reviewer's repo
 * draft. Mirrors the backend (design.planOne): moving a task to one of its
 * also-touches repos swaps it with the old primary.
 */
export function effectiveRepos(
  t: Pick<PT, 'repo_id' | 'related_repo_ids'>,
  draftRepo: string | undefined,
  designRepoId: string | undefined,
): { repo: string | null; related: string[] } {
  const primary = t.repo_id ?? designRepoId ?? null
  const related = t.related_repo_ids ?? []
  if (!draftRepo || draftRepo === primary) return { repo: primary, related }
  if (related.includes(draftRepo)) {
    return { repo: draftRepo, related: related.map((r) => (r === draftRepo ? (primary ?? r) : r)).filter((r) => r !== draftRepo) }
  }
  return { repo: draftRepo, related }
}

/**
 * validateSavePath mirrors the server's CleanSavePath for instant feedback
 * (the server stays authoritative). Returns an error message or null.
 */
export function validateSavePath(p: string): string | null {
  const v = p.trim()
  if (!v) return 'Enter a path'
  if (v.startsWith('/') || /^[A-Za-z]:/.test(v)) return 'Use a path relative to the repo'
  if (v.includes('\\')) return 'Use forward slashes'
  // eslint-disable-next-line no-control-regex
  if (/[\x00-\x1f\x7f]/.test(v)) return 'Path has control characters'
  const segs = v.split('/')
  if (segs.includes('..')) return "Path must not contain '..'"
  if (segs.some((s) => s.toLowerCase() === '.git')) return 'Path must not contain .git'
  if (segs.every((s) => s === '' || s === '.')) return 'Path must not be the repo root'
  if (v.length > 255) return 'Path is too long'
  return null
}

/**
 * singleRepo mirrors the server rule for save mode first_task: at least one
 * kept task, every kept task on the design's repo (repo_id null = the design
 * repo) and none with related repos. The server stays authoritative.
 */
export function singleRepo(tasks: PT[], sel: Selection, designRepoId?: string): boolean {
  const kept = tasks.filter((t) => sel.included.has(t.ordinal))
  if (kept.length === 0) return false
  return kept.every(
    (t) => (t.repo_id == null || (!!designRepoId && t.repo_id === designRepoId)) && (t.related_repo_ids ?? []).length === 0,
  )
}
