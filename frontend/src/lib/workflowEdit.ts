// Pure model-edit helpers for the Pipeline graph editor. A WorkflowDraft is the
// editable shape of a workflow (booleans instead of 0/1 ints, no ids); every
// function returns a new draft and never mutates its input. Persistence goes
// through the same YAML endpoint the Workflow tab uses (PUT /workflows/{id}/yaml),
// because that is the one write path that round-trips create_pr, wip_limit and
// verify_* together (see serializeDraft).
//
// Every workflow, label and transition field the API returns is carried through
// load, edit and serialise, including fields the editor does not show (design
// settings, the design gate, per-transition agents). The compile-time guard at
// the bottom of this file fails when a schema field is added without a decision.

import type { Workflow } from '../api/client'
import type { components } from '../api/types'

export type LabelAutonomy = components['schemas']['LabelAutonomy']

export type VerifyMode = 'inherit' | 'custom' | 'disabled'
export type TriggerType = 'agent' | 'human' | 'both'
export type TransitionPath = 'success' | 'failure' | 'either'

export const MAX_DISPLAY_NAME = 64

export type DraftLabel = {
  name: string
  display_name: string
  color: string
  agent_ignore: boolean
  is_terminal: boolean
  create_pr: boolean
  wip_limit: number | null
  wip_limit_hard: boolean
  verify_mode: VerifyMode
  verify_command: string
  pr_feedback_label: string
  /** Per-gate autonomy policy; null = ask. Carried through so graph saves do not drop it. */
  autonomy: LabelAutonomy | null
  /** The design workflow's approval gate. Not editable here: it moves with the label, and the editor refuses to delete or un-gate it. */
  design_gate: boolean
  /** The saved stage this label replaces (set by a rename). Sent as renamed_from so tasks, agents, rules and settings move with it; input only, never returned by the server. */
  renamed_from?: string
}

export type DraftTransition = {
  from_label: string
  to_label: string
  trigger_type: TriggerType
  /** null = unset (the "either" default for agent edges; meaningless for human edges). */
  path: TransitionPath | null
  /** Per-transition agent; carried through and saved as agent_config. */
  agent_config_id: string | null
}

/** Label order in the array is the sort order. */
export type WorkflowDraft = {
  name: string
  description: string
  labels: DraftLabel[]
  transitions: DraftTransition[]
  /** Design workflow settings, carried through unchanged (not editable in the graph editor). */
  kind: 'build' | 'design'
  design_target_workflow_id: string | null
  design_target_label: string | null
  design_save_path: string
}

export type DraftError = { label?: string; message: string }

/** The transition kinds the editor offers, as one pick-list. */
export type TransitionKind =
  | 'agent_success'
  | 'agent_failure'
  | 'agent_either'
  | 'human_approve'
  | 'human_reject'
  | 'human'
  | 'both'

export const TRANSITION_KINDS: { value: TransitionKind; label: string }[] = [
  { value: 'agent_success', label: 'Agent: on success' },
  { value: 'agent_failure', label: 'Agent: on failure' },
  { value: 'agent_either', label: 'Agent: either outcome' },
  { value: 'human_approve', label: 'Human: approve' },
  { value: 'human_reject', label: 'Human: reject' },
  { value: 'human', label: 'Human: move (no approve/reject)' },
  { value: 'both', label: 'Agent or human' },
]

export const DEFAULT_LABEL_COLOR = '#6366f1'
const COLOR_RE = /^#[0-9a-fA-F]{3,8}$/

export function draftFromWorkflow(wf: Workflow): WorkflowDraft {
  const labels = [...(wf.labels ?? [])].sort((a, b) => (a.sort_order ?? 0) - (b.sort_order ?? 0))
  return {
    name: wf.name,
    description: wf.description ?? '',
    kind: wf.kind === 'design' ? 'design' : 'build',
    design_target_workflow_id: wf.design_target_workflow_id ?? null,
    design_target_label: wf.design_target_label ?? null,
    design_save_path: wf.design_save_path ?? '',
    labels: labels.map((l) => ({
      name: l.name,
      display_name: l.display_name ?? '',
      color: l.color ?? '',
      agent_ignore: Boolean(l.agent_ignore),
      is_terminal: Boolean(l.is_terminal),
      create_pr: Boolean(l.create_pr),
      wip_limit: l.wip_limit ?? null,
      wip_limit_hard: Boolean(l.wip_limit_hard),
      verify_mode: (l.verify_mode ?? 'inherit') as VerifyMode,
      verify_command: l.verify_command ?? '',
      pr_feedback_label: l.pr_feedback_label ?? '',
      autonomy: l.autonomy ?? null,
      design_gate: Boolean(l.design_gate),
    })),
    transitions: (wf.transitions ?? []).map((t) => ({
      from_label: t.from_label,
      to_label: t.to_label,
      trigger_type: t.trigger_type as TriggerType,
      path: (t.path ?? null) as TransitionPath | null,
      agent_config_id: t.agent_config_id ?? null,
    })),
  }
}

/**
 * Build a Workflow-shaped object from a draft so the read-only flowchart and
 * staffing helpers can render unsaved edits. Ids are synthetic.
 */
export function draftToWorkflow(draft: WorkflowDraft, base: Workflow): Workflow {
  return {
    ...base,
    name: draft.name,
    description: draft.description,
    kind: draft.kind,
    design_target_workflow_id: draft.design_target_workflow_id,
    design_target_label: draft.design_target_label,
    design_save_path: draft.design_save_path,
    labels: draft.labels.map((l, i) => ({
      id: `draft-${l.name}`,
      workflow_id: base.id,
      name: l.name,
      display_name: l.display_name,
      color: l.color,
      sort_order: i,
      agent_ignore: l.agent_ignore ? 1 : 0,
      is_terminal: l.is_terminal ? 1 : 0,
      create_pr: l.create_pr ? 1 : 0,
      wip_limit: l.wip_limit,
      wip_limit_hard: l.wip_limit_hard ? 1 : 0,
      verify_mode: l.verify_mode,
      verify_command: l.verify_command,
      pr_feedback_label: l.pr_feedback_label,
      autonomy: l.autonomy,
      design_gate: l.design_gate ? 1 : 0,
    })),
    transitions: draft.transitions.map((t, i) => ({
      id: `draft-t-${i}`,
      workflow_id: base.id,
      from_label: t.from_label,
      to_label: t.to_label,
      trigger_type: t.trigger_type,
      agent_config_id: t.agent_config_id,
      path: t.path,
    })),
  }
}

export function isDirty(a: WorkflowDraft, b: WorkflowDraft): boolean {
  return JSON.stringify(a) !== JSON.stringify(b)
}

export function newLabel(name: string, color: string = DEFAULT_LABEL_COLOR): DraftLabel {
  return {
    name: name.trim(),
    display_name: '',
    color: color.trim(),
    agent_ignore: false,
    is_terminal: false,
    create_pr: false,
    wip_limit: null,
    wip_limit_hard: false,
    verify_mode: 'inherit',
    verify_command: '',
    pr_feedback_label: '',
    autonomy: null,
    design_gate: false,
  }
}

/** Appends a label. Invalid input (empty / duplicate name, bad colour) is returned as an error, not applied. */
export function addLabel(
  draft: WorkflowDraft,
  name: string,
  color: string = DEFAULT_LABEL_COLOR,
): { draft: WorkflowDraft; error?: string } {
  const label = newLabel(name, color)
  const error = checkLabelName(draft, label.name) ?? checkColor(label.name, label.color)
  if (error) return { draft, error }
  return { draft: { ...draft, labels: [...draft.labels, label] } }
}

function checkLabelName(draft: WorkflowDraft, name: string, ignore?: string): string | undefined {
  if (!name) return 'Label name is required.'
  if (draft.labels.some((l) => l.name === name && l.name !== ignore)) {
    return `A label named "${name}" already exists.`
  }
  if (draft.labels.some((l) => l.renamed_from === name)) {
    return `"${name}" is the old name of a stage renamed in this draft; save first, then reuse it.`
  }
  return undefined
}

function checkColor(name: string, color: string): string | undefined {
  if (color !== '' && !COLOR_RE.test(color)) {
    return `Label "${name}": color must be a hex value like #6366f1.`
  }
  return undefined
}

/**
 * Renames a label and rewrites every transition that references it. When
 * `savedNames` (the stage names on the server) is given, a rename of a saved
 * stage records renamed_from so the server moves its tasks, agents and rules;
 * renaming it again keeps the original name, and renaming it back clears it.
 */
export function renameLabel(
  draft: WorkflowDraft,
  from: string,
  to: string,
  savedNames?: Set<string>,
): { draft: WorkflowDraft; error?: string } {
  const next = to.trim()
  if (next === from) return { draft }
  if (!draft.labels.some((l) => l.name === from)) return { draft, error: `No label named "${from}".` }
  const error = checkLabelName(draft, next, from)
  if (error) return { draft, error }
  return {
    draft: {
      ...draft,
      labels: draft.labels.map((l) => {
        let renamed = l
        if (l.name === from) {
          renamed = { ...l, name: next }
          const origin = l.renamed_from ?? (savedNames?.has(from) ? from : undefined)
          if (origin === undefined || origin === next) delete renamed.renamed_from
          else renamed.renamed_from = origin
        }
        return renamed.pr_feedback_label === from ? { ...renamed, pr_feedback_label: next } : renamed
      }),
      transitions: draft.transitions.map((t) => ({
        ...t,
        from_label: t.from_label === from ? next : t.from_label,
        to_label: t.to_label === from ? next : t.to_label,
      })),
    },
  }
}

/** Why a label can't be removed or un-gated, or undefined when it can: the design gate is what the workflow's approval hangs on. */
export function gateLockReason(draft: WorkflowDraft, name: string): string | undefined {
  const l = draft.labels.find((x) => x.name === name)
  if (!l?.design_gate) return undefined
  return `"${name}" is the approval gate of this Design workflow and can't be deleted or un-gated here. Move the gate (design_gate) to another stage in the Workflow YAML tab first.`
}

/** Removes a label and every transition touching it. Refused for the design gate. */
export function deleteLabel(draft: WorkflowDraft, name: string): { draft: WorkflowDraft; error?: string } {
  const error = gateLockReason(draft, name)
  if (error) return { draft, error }
  return {
    draft: {
      ...draft,
      labels: draft.labels
        .filter((l) => l.name !== name)
        .map((l) => (l.pr_feedback_label === name ? { ...l, pr_feedback_label: '' } : l)),
      transitions: draft.transitions.filter((t) => t.from_label !== name && t.to_label !== name),
    },
  }
}

/** Number of transitions that deleting `name` would also remove. */
export function transitionsTouching(draft: WorkflowDraft, name: string): number {
  return draft.transitions.filter((t) => t.from_label === name || t.to_label === name).length
}

export function updateLabel(
  draft: WorkflowDraft,
  name: string,
  patch: Partial<Omit<DraftLabel, 'name'>>,
): WorkflowDraft {
  // create_pr is workflow-unique (server rejects two): turning it on elsewhere moves it.
  const labels = draft.labels.map((l) => {
    if (l.name === name) return { ...l, ...patch }
    if (patch.create_pr === true && l.create_pr) return { ...l, create_pr: false }
    return l
  })
  return { ...draft, labels }
}

export function kindOf(t: Pick<DraftTransition, 'trigger_type' | 'path'>): TransitionKind {
  if (t.trigger_type === 'human') {
    if (t.path === 'success') return 'human_approve'
    if (t.path === 'failure') return 'human_reject'
    return 'human'
  }
  if (t.trigger_type === 'both') return 'both'
  if (t.path === 'success') return 'agent_success'
  if (t.path === 'failure') return 'agent_failure'
  return 'agent_either'
}

function kindFields(kind: TransitionKind): Pick<DraftTransition, 'trigger_type' | 'path'> {
  switch (kind) {
    case 'agent_success': return { trigger_type: 'agent', path: 'success' }
    case 'agent_failure': return { trigger_type: 'agent', path: 'failure' }
    case 'agent_either': return { trigger_type: 'agent', path: null }
    case 'human_approve': return { trigger_type: 'human', path: 'success' }
    case 'human_reject': return { trigger_type: 'human', path: 'failure' }
    case 'human': return { trigger_type: 'human', path: null }
    case 'both': return { trigger_type: 'both', path: null }
  }
}

/** Adds a transition. Rejects unknown labels, self-loops, and exact from/to/kind duplicates. */
export function addTransition(
  draft: WorkflowDraft,
  from: string,
  to: string,
  kind: TransitionKind,
): { draft: WorkflowDraft; error?: string } {
  const names = new Set(draft.labels.map((l) => l.name))
  if (!names.has(from)) return { draft, error: `Transition source "${from}" is not a label.` }
  if (!names.has(to)) return { draft, error: `Transition target "${to}" is not a label.` }
  if (from === to) return { draft, error: 'A transition cannot loop a label onto itself.' }
  const fields = kindFields(kind)
  if (
    draft.transitions.some(
      (t) => t.from_label === from && t.to_label === to && t.trigger_type === fields.trigger_type && t.path === fields.path,
    )
  ) {
    return { draft, error: `That transition from "${from}" to "${to}" already exists.` }
  }
  return {
    draft: {
      ...draft,
      transitions: [...draft.transitions, { from_label: from, to_label: to, agent_config_id: null, ...fields }],
    },
  }
}

export function removeTransition(draft: WorkflowDraft, index: number): WorkflowDraft {
  return { ...draft, transitions: draft.transitions.filter((_, i) => i !== index) }
}

export function setTransitionKind(draft: WorkflowDraft, index: number, kind: TransitionKind): WorkflowDraft {
  const fields = kindFields(kind)
  return { ...draft, transitions: draft.transitions.map((t, i) => (i === index ? { ...t, ...fields } : t)) }
}

/** True when the label has success-style exits and every one of them is human-triggered. */
export function isGated(draft: WorkflowDraft, name: string): boolean {
  const exits = draft.transitions.filter((t) => t.from_label === name && t.path !== 'failure')
  return exits.length > 0 && exits.every((t) => t.trigger_type === 'human')
}

/**
 * Human approval gate. Turning it on makes the forward exits of `name` human-
 * triggered and marks exactly one of them as the approve route (human + path
 * success), because that is the transition Approve follows. With several
 * forward exits and no existing approve route the caller must say which one
 * (`approveTo`); until then the draft is returned unchanged with
 * `needsApproveChoice` listing the candidate targets. Failure edges are left
 * alone. Turning it off hands the exits back to the agent (on success).
 */
export function setGate(
  draft: WorkflowDraft,
  name: string,
  gated: boolean,
  approveTo?: string,
): { draft: WorkflowDraft; error?: string; needsApproveChoice?: string[] } {
  if (!gated) {
    const error = gateLockReason(draft, name)
    if (error) return { draft, error }
    return { draft: setGateUnchecked(draft, name) }
  }
  const forward = draft.transitions.filter((t) => t.from_label === name && t.path !== 'failure')
  let approveIdx = -1
  const existing = draft.transitions.findIndex((t) => t.from_label === name && t.path === 'success')
  if (approveTo !== undefined) {
    approveIdx = draft.transitions.findIndex((t) => t.from_label === name && t.path !== 'failure' && t.to_label === approveTo)
  } else if (existing >= 0) {
    approveIdx = existing
  } else if (forward.length === 1) {
    approveIdx = draft.transitions.indexOf(forward[0])
  } else if (forward.length > 1) {
    return { draft, needsApproveChoice: forward.map((t) => t.to_label) }
  }
  return {
    draft: {
      ...draft,
      transitions: draft.transitions.map((t, i) => {
        if (t.from_label !== name || t.path === 'failure') return t
        return { ...t, trigger_type: 'human', path: i === approveIdx ? 'success' : null }
      }),
    },
  }
}

/** Gated labels that have no human `success` transition: tasks there cannot be approved. */
export function missingApproveRoutes(draft: WorkflowDraft): { label: string; candidates: number[] }[] {
  const out: { label: string; candidates: number[] }[] = []
  for (const l of draft.labels) {
    if (l.is_terminal || l.agent_ignore || !isGated(draft, l.name)) continue
    if (draft.transitions.some((t) => t.from_label === l.name && t.trigger_type === 'human' && t.path === 'success')) continue
    const candidates: number[] = []
    draft.transitions.forEach((t, i) => {
      if (t.from_label === l.name && t.trigger_type === 'human' && t.path === null) candidates.push(i)
    })
    out.push({ label: l.name, candidates })
  }
  return out
}

/** Makes the transition at `index` the approve route of `label` (human + success). */
export function repairApproveRoute(draft: WorkflowDraft, label: string, index: number): WorkflowDraft {
  return {
    ...draft,
    transitions: draft.transitions.map((t, i) =>
      i === index && t.from_label === label ? { ...t, trigger_type: 'human', path: 'success' } : t,
    ),
  }
}

function setGateUnchecked(draft: WorkflowDraft, name: string): WorkflowDraft {
  return {
    ...draft,
    // The server rejects un-gating a label that still has autonomy, so clear it in the same save.
    labels: draft.labels.map((l) => (l.name === name ? { ...l, autonomy: null } : l)),
    transitions: draft.transitions.map((t) => {
      if (t.from_label !== name || t.path === 'failure') return t
      return t.trigger_type === 'human' ? { ...t, trigger_type: 'agent', path: 'success' } : t
    }),
  }
}

/** True if a human or both-triggered transition from -> to exists. */
export function hasHumanTransition(draft: WorkflowDraft, from: string, to: string): boolean {
  return draft.transitions.some(
    (t) => t.from_label === from && t.to_label === to && (t.trigger_type === 'human' || t.trigger_type === 'both'),
  )
}

/** Client-side mirror of the server's workflow rules (handlers/workflow_yaml.go + repos.go). */
export function validateDraft(draft: WorkflowDraft): DraftError[] {
  const errors: DraftError[] = []
  if (draft.labels.length === 0) return [{ message: 'Workflow must have at least one label.' }]

  const seen = new Set<string>()
  for (const l of draft.labels) {
    if (!l.name.trim()) {
      errors.push({ message: 'Every label needs a name.' })
      continue
    }
    if (seen.has(l.name)) errors.push({ label: l.name, message: `Duplicate label name "${l.name}".` })
    seen.add(l.name)
    const colorErr = checkColor(l.name, l.color)
    if (colorErr) errors.push({ label: l.name, message: colorErr })
    if (l.wip_limit !== null && (!Number.isInteger(l.wip_limit) || l.wip_limit <= 0)) {
      errors.push({ label: l.name, message: `Label "${l.name}": WIP limit must be a positive whole number.` })
    }
    if (l.display_name.length > MAX_DISPLAY_NAME) {
      errors.push({ label: l.name, message: `Label "${l.name}": display name must be at most ${MAX_DISPLAY_NAME} characters.` })
    }
    if (l.verify_mode === 'custom' && !l.verify_command.trim()) {
      errors.push({ label: l.name, message: `Label "${l.name}": custom verify mode needs a command.` })
    }
  }
  for (const l of draft.labels) {
    const target = l.pr_feedback_label.trim()
    if (!target) continue
    const dest = draft.labels.find((x) => x.name === target)
    const q = `Label "${l.name}": PR feedback target "${target}"`
    if (!dest) errors.push({ label: l.name, message: `${q} is not a label in this workflow.` })
    else if (target === l.name) errors.push({ label: l.name, message: `${q} must not be the label itself.` })
    else if (dest.is_terminal) errors.push({ label: l.name, message: `${q} must not be a terminal label.` })
    else if (dest.agent_ignore) errors.push({ label: l.name, message: `${q} must not be an agent-ignored label.` })
    else if (!hasHumanTransition(draft, l.name, target)) {
      errors.push({ label: l.name, message: `${q} needs a human transition from "${l.name}" to "${target}".` })
    }
  }
  const prLabels = draft.labels.filter((l) => l.create_pr)
  if (prLabels.length > 1) errors.push({ message: 'At most one label may open a PR.' })

  for (const t of draft.transitions) {
    for (const ref of [t.from_label, t.to_label]) {
      if (!seen.has(ref)) errors.push({ message: `Transition references unknown label "${ref}".` })
    }
  }
  for (const l of draft.labels) {
    // Human transitions out of a terminal label are allowed (a manual reopen,
    // e.g. the seeded "PR review" workflow's done -> pr-review re-review).
    if (l.is_terminal && draft.transitions.some((t) => t.from_label === l.name && t.trigger_type !== 'human')) {
      errors.push({
        label: l.name,
        message: `Terminal label "${l.name}" has non-human outgoing transitions. Only human transitions (a manual reopen) may leave a terminal label.`,
      })
    }
  }
  errors.push(...validateDesign(draft))
  return errors
}

/** Client-side mirror of workflow.ValidateDesignWorkflow (the gate rules; target settings are the server's). */
function validateDesign(draft: WorkflowDraft): DraftError[] {
  const gates = draft.labels.filter((l) => l.design_gate)
  if (draft.kind !== 'design') {
    return gates.length > 0
      ? [{ label: gates[0].name, message: `design_gate is only allowed on design workflows (label ${gates.map((g) => g.name).join(', ')}).` }]
      : []
  }
  if (gates.length !== 1) {
    return [{ message: `A design workflow needs exactly one design gate label, found ${gates.length}.` }]
  }
  const gate = gates[0]
  const errors: DraftError[] = []
  if (gate.is_terminal) errors.push({ label: gate.name, message: `Design gate label "${gate.name}" must not be terminal.` })
  if (gate.autonomy && gate.autonomy.mode !== 'ask') {
    errors.push({ label: gate.name, message: 'Design gate autonomy is always ask.' })
  }
  const byName = new Map(draft.labels.map((l) => [l.name, l]))
  const exits = draft.transitions.filter((t) => t.from_label === gate.name && (t.path === null || t.path === 'success' || t.path === 'either'))
  if (exits.length === 0) {
    errors.push({ label: gate.name, message: `Design gate "${gate.name}" needs a human success transition to a terminal label.` })
  }
  for (const t of exits) {
    if (t.trigger_type !== 'human') {
      errors.push({ label: gate.name, message: `Design gate success transition "${t.from_label}" -> "${t.to_label}" must be human-only.` })
    } else if (!byName.get(t.to_label)?.is_terminal) {
      errors.push({ label: gate.name, message: `Design gate success transition lands on "${t.to_label}", which must be a terminal label.` })
    }
  }
  return errors
}

/**
 * Serialises a draft as the workflow YAML document. JSON is valid YAML, and it
 * sidesteps quoting rules for arbitrary names and commands, so the body is the
 * JSON encoding of the yaml-shaped object, sent as application/yaml.
 */
export function serializeDraft(draft: WorkflowDraft): string {
  const design = draft.kind === 'design'
  const doc = {
    name: draft.name,
    description: draft.description || undefined,
    kind: draft.kind,
    // The server resolves a workflow id or name. null is sent explicitly so the
    // document says what it means (an omitted key would keep the stored value).
    design_target_workflow: design ? draft.design_target_workflow_id : undefined,
    design_target_label: design ? draft.design_target_label : undefined,
    design_save_path: design ? draft.design_save_path || undefined : undefined,
    labels: draft.labels.map((l, i) => ({
      name: l.name,
      display_name: l.display_name.trim() || undefined,
      color: l.color,
      sort_order: i,
      agent_ignore: l.agent_ignore || undefined,
      is_terminal: l.is_terminal || undefined,
      create_pr: l.create_pr || undefined,
      wip_limit: l.wip_limit ?? undefined,
      wip_limit_hard: l.wip_limit !== null && l.wip_limit_hard ? true : undefined,
      verify_mode: l.verify_mode === 'inherit' ? undefined : l.verify_mode,
      verify_command: l.verify_mode === 'custom' ? l.verify_command.trim() : undefined,
      pr_feedback_label: l.pr_feedback_label.trim() || undefined,
      autonomy:
        l.autonomy && l.autonomy.mode !== 'ask'
          ? {
              mode: l.autonomy.mode,
              ask_on: l.autonomy.ask_on,
              hold: `${l.autonomy.hold_seconds}s`,
              max_cost_usd: l.autonomy.max_cost_usd ?? undefined,
            }
          : undefined,
      design_gate: design ? l.design_gate : undefined,
      renamed_from: l.renamed_from && l.renamed_from !== l.name ? l.renamed_from : undefined,
    })),
    transitions: draft.transitions.map((t) => ({
      from: t.from_label,
      to: t.to_label,
      trigger: t.trigger_type,
      path: t.path ?? undefined,
      agent_config: t.agent_config_id ?? undefined,
    })),
  }
  return JSON.stringify(doc)
}

// Compile-time guard: every field of the API schemas is either carried by the
// draft or listed here as deliberately not editable (ids, timestamps, derived).
type Schemas = components['schemas']
type Missing<T, Draft, Skip extends PropertyKey> = Exclude<keyof T, keyof Draft | Skip>
const _labelCarried: [Missing<Schemas['WorkflowLabel'], DraftLabel, 'id' | 'workflow_id' | 'sort_order'>] extends [never] ? true : never = true
const _transitionCarried: [Missing<Schemas['WorkflowTransition'], DraftTransition, 'id' | 'workflow_id'>] extends [never] ? true : never = true
const _workflowCarried: [Missing<Schemas['Workflow'], WorkflowDraft, 'id' | 'created_at' | 'updated_at' | 'is_default' | 'revision'>] extends [never] ? true : never = true
void [_labelCarried, _transitionCarried, _workflowCarried]
