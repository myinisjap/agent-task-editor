import type { WorkflowLabel, WorkflowTransition } from '../api/client'

/**
 * Whether the move from the design gate to one of its success targets (the
 * human transitions with path success/either/none). The server refuses it:
 * only "Approve design" (which creates the build tasks) finishes a design.
 * `labels` identifies the gate via its design_gate flag.
 */
export function isDesignApproveMove(
  labels: readonly WorkflowLabel[],
  transitions: readonly WorkflowTransition[],
  fromLabel: string,
  toLabel: string,
): boolean {
  const gate = labels.find((l) => l.design_gate)
  if (!gate || gate.name !== fromLabel) return false
  return transitions.some(
    (t) =>
      t.from_label === fromLabel &&
      t.to_label === toLabel &&
      t.trigger_type === 'human' &&
      (!t.path || t.path === 'success' || t.path === 'either'),
  )
}

/**
 * Whether a human may move a task from `fromLabel` to `toLabel`.
 *
 * Mirrors the backend rule (workflow.Engine.Transition with TriggerHuman,
 * used by PATCH /tasks/{id}/label): a human move is accepted iff a transition
 * edge exists from->to in the workflow, whatever its trigger_type. The only
 * trigger_type restriction ("human"-only edges can't be taken by an agent)
 * applies to agent-triggered moves, not human ones. Moving to the same label
 * is a no-op, so it's not a legal move.
 *
 * When `labels` is given, a design gate's success transition is excluded too
 * (see isDesignApproveMove): it can only be taken by approving the design.
 *
 * An empty transition list means the workflow hasn't loaded (or isn't known),
 * so nothing is ruled out client-side and the server stays the authority.
 */
export function canHumanMove(
  transitions: readonly WorkflowTransition[],
  fromLabel: string,
  toLabel: string,
  labels: readonly WorkflowLabel[] = [],
): boolean {
  if (fromLabel === toLabel) return false
  if (transitions.length === 0) return true
  if (isDesignApproveMove(labels, transitions, fromLabel, toLabel)) return false
  return transitions.some((t) => t.from_label === fromLabel && t.to_label === toLabel)
}
