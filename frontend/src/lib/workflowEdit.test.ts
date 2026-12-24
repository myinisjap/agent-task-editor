import { describe, it, expect } from 'vitest'
import type { Workflow } from '../api/client'
import {
  addLabel,
  addTransition,
  deleteLabel,
  draftFromWorkflow,
  isDirty,
  isGated,
  newLabel,
  removeTransition,
  renameLabel,
  serializeDraft,
  setGate,
  missingApproveRoutes,
  repairApproveRoute,
  kindOf,
  setTransitionKind,
  updateLabel,
  validateDraft,
  type WorkflowDraft,
} from './workflowEdit'

const wf = {
  id: 'w1', name: 'Main', description: 'd', created_at: '', updated_at: 't1',
  labels: [
    { id: 'a', workflow_id: 'w1', name: 'work', color: '#111111', sort_order: 1, agent_ignore: 0, is_terminal: 0, create_pr: 0, wip_limit_hard: 0, verify_mode: 'inherit', verify_command: '' },
    { id: 'b', workflow_id: 'w1', name: 'todo', color: '#222222', sort_order: 0, agent_ignore: 1, is_terminal: 0, create_pr: 0, wip_limit: 3, wip_limit_hard: 1, verify_mode: 'inherit', verify_command: '' },
    { id: 'c', workflow_id: 'w1', name: 'done', color: '', sort_order: 2, agent_ignore: 0, is_terminal: 1, create_pr: 1, wip_limit_hard: 0, verify_mode: 'custom', verify_command: 'make test' },
  ],
  transitions: [
    { id: 't1', workflow_id: 'w1', from_label: 'todo', to_label: 'work', trigger_type: 'human', path: null },
    { id: 't2', workflow_id: 'w1', from_label: 'work', to_label: 'done', trigger_type: 'agent', path: 'success' },
  ],
} as unknown as Workflow

const base = () => draftFromWorkflow(wf)

describe('workflowEdit', () => {
  it('builds a draft sorted by sort_order with booleans', () => {
    const d = base()
    expect(d.labels.map((l) => l.name)).toEqual(['todo', 'work', 'done'])
    expect(d.labels[0]).toMatchObject({ agent_ignore: true, wip_limit: 3, wip_limit_hard: true })
    expect(d.labels[2]).toMatchObject({ is_terminal: true, create_pr: true, verify_mode: 'custom' })
  })

  describe('renamed_from', () => {
    const saved = new Set(['todo', 'work', 'done'])
    it('is set when a saved stage is renamed, and serialized', () => {
      const r = renameLabel(base(), 'work', 'build', saved).draft
      expect(r.labels.find((l) => l.name === 'build')?.renamed_from).toBe('work')
      const doc = JSON.parse(serializeDraft(r))
      expect(doc.labels.find((l: { name: string }) => l.name === 'build').renamed_from).toBe('work')
      expect(doc.labels.find((l: { name: string }) => l.name === 'todo').renamed_from).toBeUndefined()
    })
    it('keeps the original name across two renames', () => {
      const once = renameLabel(base(), 'work', 'build', saved).draft
      const twice = renameLabel(once, 'build', 'ship', saved).draft
      expect(twice.labels.find((l) => l.name === 'ship')?.renamed_from).toBe('work')
    })
    it('drops it when renamed back', () => {
      const once = renameLabel(base(), 'work', 'build', saved).draft
      const back = renameLabel(once, 'build', 'work', saved).draft
      expect(back.labels.find((l) => l.name === 'work')?.renamed_from).toBeUndefined()
    })
    it('is not set for a new, unsaved label or without saved names', () => {
      const added = addLabel(base(), 'qa').draft
      expect(renameLabel(added, 'qa', 'qa2', saved).draft.labels.find((l) => l.name === 'qa2')?.renamed_from).toBeUndefined()
      expect(renameLabel(base(), 'work', 'build').draft.labels.find((l) => l.name === 'build')?.renamed_from).toBeUndefined()
    })
    it('refuses a new label named like a pending old name', () => {
      const once = renameLabel(base(), 'work', 'build', saved).draft
      expect(addLabel(once, 'work').error).toMatch(/old name/)
    })
  })

  it('adds a label and rejects empty, duplicate and bad-colour names', () => {
    const d = base()
    const ok = addLabel(d, ' review ', '#abcdef')
    expect(ok.error).toBeUndefined()
    expect(ok.draft.labels.at(-1)).toMatchObject({ name: 'review', color: '#abcdef' })
    expect(d.labels).toHaveLength(3) // input not mutated
    expect(addLabel(d, '').error).toMatch(/required/)
    expect(addLabel(d, 'work').error).toMatch(/already exists/)
    expect(addLabel(d, 'x', 'red').error).toMatch(/hex/)
    expect(addLabel(d, 'work').draft).toBe(d)
  })

  it('renames a label and rewrites transitions; rejects duplicates', () => {
    const d = base()
    const r = renameLabel(d, 'work', 'build')
    expect(r.draft.labels.map((l) => l.name)).toContain('build')
    expect(r.draft.transitions.map((t) => [t.from_label, t.to_label])).toEqual([['todo', 'build'], ['build', 'done']])
    expect(renameLabel(d, 'work', 'done').error).toMatch(/already exists/)
    expect(renameLabel(d, 'work', '  ').error).toMatch(/required/)
    expect(renameLabel(d, 'nope', 'x').error).toMatch(/No label/)
    expect(renameLabel(d, 'work', 'work').draft).toBe(d)
  })

  it('deletes a label together with its transitions', () => {
    const d = deleteLabel(base(), 'work').draft
    expect(d.labels.map((l) => l.name)).toEqual(['todo', 'done'])
    expect(d.transitions).toEqual([])
  })

  it('adds and removes transitions with validation', () => {
    const d = base()
    const r = addTransition(d, 'work', 'todo', 'agent_failure')
    expect(r.draft.transitions.at(-1)).toMatchObject({ from_label: 'work', to_label: 'todo', trigger_type: 'agent', path: 'failure' })
    expect(addTransition(d, 'work', 'ghost', 'human').error).toMatch(/not a label/)
    expect(addTransition(d, 'ghost', 'work', 'human').error).toMatch(/not a label/)
    expect(addTransition(d, 'work', 'work', 'human').error).toMatch(/itself/)
    expect(addTransition(d, 'work', 'done', 'agent_success').error).toMatch(/already exists/)
    expect(removeTransition(r.draft, 0).transitions).toHaveLength(2)
  })

  it('changes a transition kind', () => {
    const d = setTransitionKind(base(), 0, 'agent_success')
    expect(d.transitions[0]).toMatchObject({ trigger_type: 'agent', path: 'success' })
  })

  it('toggles a human gate on outgoing non-failure transitions', () => {
    let d = base()
    expect(isGated(d, 'work')).toBe(false)
    d = setGate(d, 'work', true).draft
    expect(isGated(d, 'work')).toBe(true)
    expect(d.transitions[1]).toMatchObject({ trigger_type: 'human', path: 'success' })
    d = setGate(d, 'work', false).draft
    expect(d.transitions[1]).toMatchObject({ trigger_type: 'agent', path: 'success' })
  })

  describe('approve routes', () => {
    const multi = () => {
      const d = base()
      return {
        ...d,
        labels: [...d.labels, { ...d.labels[1], name: 'alt' }],
        transitions: [...d.transitions.map((t) => (t.from_label === 'work' ? { ...t, path: null } : t)), { from_label: 'work', to_label: 'alt', trigger_type: 'agent' as const, path: null, agent_config_id: null }],
      }
    }
    it('gate off then on again writes a success path that serializes', () => {
      let d = setGate(base(), 'work', true).draft
      d = setGate(d, 'work', false).draft
      d = setGate(d, 'work', true).draft
      expect(missingApproveRoutes(d)).toEqual([])
      const doc = JSON.parse(serializeDraft(d))
      expect(doc.transitions.find((t: { from: string }) => t.from === 'work')).toMatchObject({ trigger: 'human', path: 'success' })
    })
    it('asks which exit approves when several are forward, and changes nothing meanwhile', () => {
      const d = multi()
      const r = setGate(d, 'work', true)
      expect(r.needsApproveChoice).toEqual(['done', 'alt'])
      expect(r.draft).toBe(d)
      const g = setGate(d, 'work', true, 'alt').draft
      const exits = g.transitions.filter((t) => t.from_label === 'work')
      expect(exits.filter((t) => t.path === 'success')).toHaveLength(1)
      expect(exits.find((t) => t.to_label === 'alt')?.path).toBe('success')
      expect(exits.find((t) => t.to_label === 'done')).toMatchObject({ trigger_type: 'human', path: null })
    })
    it('keeps an existing approve route without asking', () => {
      const d = multi()
      d.transitions[1] = { ...d.transitions[1], path: 'success' }
      const r = setGate(d, 'work', true)
      expect(r.needsApproveChoice).toBeUndefined()
      expect(r.draft.transitions.filter((t) => t.from_label === 'work' && t.path === 'success')).toHaveLength(1)
    })
    it('finds and repairs a saved gate with no approve route', () => {
      let d = base()
      d = { ...d, transitions: d.transitions.map((t) => (t.from_label === 'work' ? { ...t, trigger_type: 'human' as const, path: null } : t)) }
      const m = missingApproveRoutes(d)
      expect(m).toEqual([{ label: 'work', candidates: [1] }])
      d = repairApproveRoute(d, 'work', m[0].candidates[0])
      expect(missingApproveRoutes(d)).toEqual([])
      expect(d.transitions[1].path).toBe('success')
    })
    it('maps human kinds', () => {
      expect(kindOf({ trigger_type: 'human', path: 'success' })).toBe('human_approve')
      expect(kindOf({ trigger_type: 'human', path: 'failure' })).toBe('human_reject')
      expect(kindOf({ trigger_type: 'human', path: null })).toBe('human')
      const d = setTransitionKind(base(), 1, 'human_reject')
      expect(d.transitions[1]).toMatchObject({ trigger_type: 'human', path: 'failure' })
    })
  })

  it('un-gating clears the label autonomy', () => {
    let d = setGate(base(), 'work', true).draft
    d = updateLabel(d, 'work', { autonomy: { mode: 'auto', ask_on: [], hold_seconds: 600 } })
    d = setGate(d, 'work', false).draft
    expect(d.labels.find((l) => l.name === 'work')?.autonomy).toBeNull()
  })

  it('emits per-transition agent_config and the autonomy hold', () => {
    let d = base()
    d = { ...d, transitions: d.transitions.map((t, i) => (i === 1 ? { ...t, agent_config_id: 'ag1' } : t)) }
    d = updateLabel(d, 'work', { autonomy: { mode: 'auto', ask_on: [], hold_seconds: 600 } })
    const kept = JSON.parse(serializeDraft(d))
    expect(kept.transitions[1].agent_config).toBe('ag1')
    expect(kept.labels.find((l: { name: string }) => l.name === 'work').autonomy.hold).toBe('600s')
  })

  it('updateLabel keeps create_pr unique', () => {
    const d = updateLabel(base(), 'work', { create_pr: true })
    expect(d.labels.filter((l) => l.create_pr).map((l) => l.name)).toEqual(['work'])
  })

  it('detects dirtiness', () => {
    const d = base()
    expect(isDirty(d, base())).toBe(false)
    expect(isDirty(updateLabel(d, 'work', { is_terminal: true }), d)).toBe(true)
  })

  it('validates mirrored server rules', () => {
    expect(validateDraft(base())).toEqual([])
    const bad = {
      ...base(),
      labels: [
        { ...base().labels[0], name: 'a', color: 'blue', wip_limit: 0 },
        { ...base().labels[0], name: 'a', verify_mode: 'custom' as const, verify_command: ' ', create_pr: true },
        { ...base().labels[0], name: 'z', create_pr: true, is_terminal: true },
      ],
      transitions: [
        { from_label: 'a', to_label: 'ghost', trigger_type: 'human' as const, path: null, agent_config_id: null },
        { from_label: 'z', to_label: 'a', trigger_type: 'agent' as const, path: null, agent_config_id: null },
      ],
    }
    const msgs = validateDraft(bad).map((e) => e.message).join('\n')
    expect(msgs).toMatch(/Duplicate label name "a"/)
    expect(msgs).toMatch(/hex/)
    expect(msgs).toMatch(/WIP limit/)
    expect(msgs).toMatch(/custom verify mode needs a command/)
    expect(msgs).toMatch(/At most one label may open a PR/)
    expect(msgs).toMatch(/unknown label "ghost"/)
    expect(msgs).toMatch(/Terminal label "z"/)
    expect(validateDraft({ ...base(), labels: [] })[0].message).toMatch(/at least one/)
  })

  it('allows a human reopen out of a terminal label but not an agent or both one', () => {
    const d = base() // labels: work, todo, done (terminal)
    const withReopen = (trigger: 'human' | 'agent' | 'both') => ({
      ...d,
      transitions: [
        ...d.transitions,
        { from_label: 'done', to_label: 'work', trigger_type: trigger, path: null, agent_config_id: null },
      ],
    })
    expect(validateDraft(withReopen('human'))).toEqual([])
    for (const t of ['agent', 'both'] as const) {
      expect(validateDraft(withReopen(t)).map((e) => e.message).join()).toMatch(/Terminal label "done"/)
    }
  })

  it('round-trips display_name and validates its length', () => {
    const d = base()
    const withName = updateLabel(d, 'work', { display_name: '  Doing  ' })
    expect(JSON.parse(serializeDraft(withName)).labels[1].display_name).toBe('Doing')
    expect(JSON.parse(serializeDraft(d)).labels[1]).not.toHaveProperty('display_name')
    const long = updateLabel(d, 'work', { display_name: 'x'.repeat(65) })
    expect(validateDraft(long).map((e) => e.message).join()).toMatch(/display name/)
  })

  it('serialises to the yaml-shaped document', () => {
    const doc = JSON.parse(serializeDraft(base()))
    expect(doc.name).toBe('Main')
    expect(doc.labels[0]).toEqual({ name: 'todo', color: '#222222', sort_order: 0, agent_ignore: true, wip_limit: 3, wip_limit_hard: true })
    expect(doc.labels[2]).toMatchObject({ is_terminal: true, create_pr: true, verify_mode: 'custom', verify_command: 'make test' })
    expect(doc.transitions[0]).toEqual({ from: 'todo', to: 'work', trigger: 'human' })
    expect(doc.transitions[1]).toEqual({ from: 'work', to: 'done', trigger: 'agent', path: 'success' })
  })

  it('preserves a label autonomy block through a draft save', () => {
    const d = base()
    expect(JSON.parse(serializeDraft(d)).labels[1]).not.toHaveProperty('autonomy')
    const withAuto = updateLabel(d, 'work', {
      autonomy: { mode: 'on_flags', ask_on: ['migration'], hold_seconds: 600, max_cost_usd: 5 },
    })
    expect(JSON.parse(serializeDraft(withAuto)).labels[1].autonomy).toEqual({
      mode: 'on_flags', ask_on: ['migration'], hold: '600s', max_cost_usd: 5,
    })
    const ask = updateLabel(d, 'work', { autonomy: { mode: 'ask', ask_on: [], hold_seconds: 600, max_cost_usd: null } })
    expect(JSON.parse(serializeDraft(ask)).labels[1]).not.toHaveProperty('autonomy')
  })
})

describe('pr_feedback_label', () => {
  const base = (): WorkflowDraft => ({
    name: 'w',
    description: '',
    kind: 'build',
    design_target_workflow_id: null,
    design_target_label: null,
    design_save_path: '',
    labels: ['review', 'pr-fix', 'done', 'hidden'].map((n) => ({
      ...newLabel(n),
      is_terminal: n === 'done',
      agent_ignore: n === 'hidden',
    })),
    transitions: [
      { from_label: 'review', to_label: 'pr-fix', trigger_type: 'human', path: null, agent_config_id: null },
    ],
  })
  const withTarget = (d: WorkflowDraft, target: string): WorkflowDraft => ({
    ...d,
    labels: d.labels.map((l) => (l.name === 'review' ? { ...l, pr_feedback_label: target } : l)),
  })

  it('serializes only when set', () => {
    expect(serializeDraft(base())).not.toContain('pr_feedback_label')
    expect(serializeDraft(withTarget(base(), 'pr-fix'))).toContain('"pr_feedback_label":"pr-fix"')
  })

  it('accepts a valid target', () => {
    expect(validateDraft(withTarget(base(), 'pr-fix'))).toEqual([])
  })

  it.each(['nope', 'review', 'done', 'hidden'])('rejects target %s', (t) => {
    expect(validateDraft(withTarget(base(), t)).length).toBeGreaterThan(0)
  })

  it('rejects a target without a human transition', () => {
    const d = withTarget(base(), 'pr-fix')
    d.transitions[0] = { ...d.transitions[0], trigger_type: 'agent', path: 'success' }
    expect(validateDraft(d).some((e) => e.message.includes('human transition'))).toBe(true)
  })

  it('rename rewrites and delete clears the target', () => {
    const d = withTarget(base(), 'pr-fix')
    const r = renameLabel(d, 'pr-fix', 'fixer').draft
    expect(r.labels.find((l) => l.name === 'review')?.pr_feedback_label).toBe('fixer')
    expect(deleteLabel(d, 'pr-fix').draft.labels.find((l) => l.name === 'review')?.pr_feedback_label).toBe('')
  })
})

describe('design workflow settings', () => {
  const dwf = {
    id: 'd1', name: 'Design', description: '', created_at: '', updated_at: '',
    kind: 'design', design_target_workflow_id: 'w1', design_target_label: 'work', design_save_path: 'docs/x/{slug}/',
    labels: [
      { id: 'a', workflow_id: 'd1', name: 'idea', color: '#111111', sort_order: 0, agent_ignore: 1, is_terminal: 0, create_pr: 0, wip_limit_hard: 0, verify_mode: 'inherit', verify_command: '' },
      { id: 'b', workflow_id: 'd1', name: 'review', color: '#222222', sort_order: 1, agent_ignore: 1, is_terminal: 0, create_pr: 0, wip_limit_hard: 0, verify_mode: 'inherit', verify_command: '', design_gate: 1 },
      { id: 'c', workflow_id: 'd1', name: 'approved', color: '#333333', sort_order: 2, agent_ignore: 0, is_terminal: 1, create_pr: 0, wip_limit_hard: 0, verify_mode: 'inherit', verify_command: '' },
    ],
    transitions: [
      { id: 't1', workflow_id: 'd1', from_label: 'idea', to_label: 'review', trigger_type: 'agent', path: 'success', agent_config_id: 'ag1' },
      { id: 't2', workflow_id: 'd1', from_label: 'review', to_label: 'approved', trigger_type: 'human', path: 'success' },
    ],
  } as unknown as Workflow
  const dbase = () => draftFromWorkflow(dwf)

  it('is valid as loaded and serialises every design setting and agent_config', () => {
    expect(validateDraft(dbase())).toEqual([])
    const doc = JSON.parse(serializeDraft(dbase()))
    expect(doc).toMatchObject({ kind: 'design', design_target_workflow: 'w1', design_target_label: 'work', design_save_path: 'docs/x/{slug}/' })
    expect(doc.labels.map((l: { design_gate: boolean }) => l.design_gate)).toEqual([false, true, false])
    expect(doc.transitions[0].agent_config).toBe('ag1')
  })

  it('sends an explicit null when the target is unset', () => {
    const doc = JSON.parse(serializeDraft({ ...dbase(), design_target_workflow_id: null, design_target_label: null }))
    expect(doc).toHaveProperty('design_target_workflow', null)
    expect(doc).toHaveProperty('design_target_label', null)
  })

  it('refuses to delete or un-gate the design gate', () => {
    const d = dbase()
    const del = deleteLabel(d, 'review')
    expect(del.error).toMatch(/approval gate/)
    expect(del.draft).toBe(d)
    const ungate = setGate(d, 'review', false)
    expect(ungate.error).toMatch(/approval gate/)
    expect(ungate.draft).toBe(d)
    expect(deleteLabel(d, 'idea').error).toBeUndefined()
  })

  it('keeps the gate flag when the gate label is renamed', () => {
    const r = renameLabel(dbase(), 'review', 'sign-off').draft
    expect(r.labels.find((l) => l.name === 'sign-off')?.design_gate).toBe(true)
    expect(validateDraft(r)).toEqual([])
  })

  it('validates the design rules', () => {
    const msgs = (d: WorkflowDraft) => validateDraft(d).map((e) => e.message).join('\n')
    expect(msgs(setTransitionKind(dbase(), 1, 'agent_success'))).toMatch(/human-only/)
    expect(msgs(removeTransition(dbase(), 1))).toMatch(/needs a human success transition/)
    expect(msgs(updateLabel(dbase(), 'approved', { is_terminal: false }))).toMatch(/terminal label/)
    expect(msgs(updateLabel(dbase(), 'review', { is_terminal: true }))).toMatch(/must not be terminal/)
    expect(msgs(updateLabel(dbase(), 'review', { autonomy: { mode: 'auto', ask_on: [], hold_seconds: 60 } }))).toMatch(/always ask/)
    expect(msgs(updateLabel(dbase(), 'review', { design_gate: false }))).toMatch(/exactly one/)
    expect(msgs({ ...dbase(), kind: 'build' })).toMatch(/only allowed on design/)
  })
})
