import { describe, it, expect } from 'vitest'
import {
  buildRequest, canApprove, cancelPending, confirmPending, effectiveDeps, explainLine,
  effectiveRepos, initialSelection, retick, singleRepo, startsNow, untick, dependentsOf, validateSavePath, type Selection,
} from './approvalModel'

const mk = (ordinal: number, depends_on: number[], title = `Task ${ordinal}`) => ({ ordinal, title, description: `d${ordinal}`, depends_on, repo_id: null as string | null, related_repo_ids: [] as string[] })
// T1 <- T2 <- T3, T1 <- T4
const tasks = [mk(1, []), mk(2, [1]), mk(3, [2]), mk(4, [1])]

describe('approvalModel', () => {
  it('dependentsOf is transitive', () => {
    expect(dependentsOf(tasks, 1)).toEqual([2, 3, 4])
  })

  it('unticking T1 cascades with a note', () => {
    const r = untick(initialSelection(tasks), tasks, 1)
    expect([...r.sel.included]).toEqual([])
    expect(r.note).toBe('Also unticked T2, T3, T4, which depend on T1. Tick one again to start it without T1.')
  })

  it('re-tick sets pending, blocks approval; confirm drops the edge', () => {
    let sel = untick(initialSelection(tasks), tasks, 1).sel
    sel = retick(sel, tasks, 3)
    expect(sel.included.has(3)).toBe(false)
    expect(sel.pending).toEqual({ ordinal: 3, missing: [2] })
    expect(canApprove(sel, tasks)).toBe(false)
    const c = confirmPending(sel)
    expect(c.sel.included.has(3)).toBe(true)
    expect(c.sel.dropped.get(3)).toEqual(new Set([2]))
    expect(effectiveDeps(tasks[2], c.sel)).toEqual([])
    expect(startsNow(tasks[2], c.sel)).toBe(true)
    expect(c.note).toBe('T3 kept on purpose: it will start without T2.')
    expect(canApprove(c.sel, tasks)).toBe(true)
  })

  it('cancel clears pending; retick with deps present includes directly', () => {
    let sel = untick(initialSelection(tasks), tasks, 1).sel
    sel = cancelPending(retick(sel, tasks, 2))
    expect(sel.pending).toBeNull()
    sel = retick(retick(sel, tasks, 1), tasks, 2)
    expect(sel.included.has(2)).toBe(true)
  })

  it('buildRequest', () => {
    let sel = untick(initialSelection(tasks), tasks, 1).sel
    sel = confirmPending(retick(sel, tasks, 3)).sel
    const req = buildRequest({
      revision: 2, sel, tasks, drafts: { 3: { title: 'New', description: 'd3' } },
      workflowId: 'w', label: 'work', note: '  hi  ',
    })
    expect(req.revision).toBe(2)
    expect(req.note).toBe('hi')
    expect(req.save).toEqual({ enabled: false })
    expect(req.tasks).toEqual([
      { ordinal: 1, include: false }, { ordinal: 2, include: false },
      { ordinal: 3, include: true, title: 'New', depends_on: [] },
      { ordinal: 4, include: false },
    ])
    expect(buildRequest({ revision: 1, sel, tasks, drafts: {}, workflowId: 'w', label: 'x', note: ' ' }).note).toBeUndefined()
  })

  it('buildRequest sends save fields only when enabled', () => {
    const sel = initialSelection(tasks)
    const base = { revision: 1, sel, tasks, drafts: {}, workflowId: 'w', label: 'x', note: '' }
    expect(buildRequest({ ...base, save: { enabled: false, path: 'docs/x' } }).save).toEqual({ enabled: false })
    expect(buildRequest({ ...base, save: { enabled: true, path: ' docs/x/ ' } }).save).toEqual({ enabled: true, path: 'docs/x/', mode: 'own_pr' })
  })

  it('validateSavePath', () => {
    for (const bad of ['', '  ', '/abs', 'a\\b', '../x', 'a/../b', '.git/x', 'a/.GIT', '.', './', 'C:/x']) {
      expect(validateSavePath(bad), bad).not.toBeNull()
    }
    expect(validateSavePath('docs/designs/foo/')).toBeNull()
  })

  it('explainLine plurals', () => {
    const sel = initialSelection(tasks)
    expect(explainLine(sel, tasks, 'work', 'Build')).toBe(
      '4 tasks start on work in Build. 1 starts now; 3 wait until the tasks they depend on are done (PR merged).')
    expect(explainLine(initialSelection([tasks[0]]), [tasks[0]], 'work', 'B')).toContain('1 task starts on work in B. 1 starts now; 0 wait')
    expect(explainLine({ ...sel, included: new Set() }, tasks, 'work', 'B')).toBe('No tasks will be created.')
  })

  it('canApprove false for a bad selection', () => {
    const bad: Selection = { included: new Set([2]), dropped: new Map(), pending: null }
    expect(canApprove(bad, tasks)).toBe(false)
  })
})

describe('effectiveRepos', () => {
  const t = { repo_id: 'a' as string | null, related_repo_ids: ['b'] }
  it('keeps the task repos without a draft', () => {
    expect(effectiveRepos(t, undefined, 'd')).toEqual({ repo: 'a', related: ['b'] })
    expect(effectiveRepos({ repo_id: null, related_repo_ids: [] }, undefined, 'd')).toEqual({ repo: 'd', related: [] })
  })
  it('moves to an unrelated repo', () => {
    expect(effectiveRepos(t, 'c', 'd')).toEqual({ repo: 'c', related: ['b'] })
  })
  it('swaps with an also-touches repo', () => {
    expect(effectiveRepos(t, 'b', 'd')).toEqual({ repo: 'b', related: ['a'] })
    expect(effectiveRepos({ repo_id: null, related_repo_ids: ['b'] }, 'b', 'd')).toEqual({ repo: 'b', related: ['d'] })
  })
  it('buildRequest sends repo_id only when changed', () => {
    const sel = initialSelection([{ ...mk(1, []), ...t }])
    const base = { revision: 1, sel, tasks: [{ ...mk(1, []), ...t }], workflowId: 'w', label: 'l', note: '' }
    expect(buildRequest({ ...base, drafts: { 1: { repo_id: 'a' } } }).tasks?.[0]?.repo_id).toBeUndefined()
    expect(buildRequest({ ...base, drafts: { 1: { repo_id: 'b' } } }).tasks?.[0]?.repo_id).toBe('b')
  })
})

describe('singleRepo', () => {
  const t = (ordinal: number, extra: Record<string, unknown> = {}) =>
    ({ ordinal, title: 't', description: '', depends_on: [], repo_id: null, related_repo_ids: [], ...extra }) as never
  it('accepts design-repo tasks and rejects other repos / related repos / none', () => {
    const tasks = [t(1), t(2, { repo_id: 'd' })]
    const sel = initialSelection(tasks)
    expect(singleRepo(tasks, sel, 'd')).toBe(true)
    expect(singleRepo(tasks, sel)).toBe(false)
    expect(singleRepo([t(1, { repo_id: 'x' })], initialSelection([t(1)]), 'd')).toBe(false)
    expect(singleRepo([t(1, { related_repo_ids: ['x'] })], initialSelection([t(1)]), 'd')).toBe(false)
    expect(singleRepo([], initialSelection([]))).toBe(false)
  })
  it('passes the mode through buildRequest', () => {
    const tasks = [t(1)]
    const req = buildRequest({ revision: 1, sel: initialSelection(tasks), tasks, drafts: {}, workflowId: 'w', label: 'l', note: '', save: { enabled: true, path: 'a', mode: 'first_task' } })
    expect(req.save).toEqual({ enabled: true, path: 'a', mode: 'first_task' })
  })
})
