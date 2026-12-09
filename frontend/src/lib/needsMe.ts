import type { NeedsMeReason } from '../api/client'
import { escalationInfo } from './escalation'

/**
 * Short human-readable label for why a task needs the user. For a waiting run
 * the escalation code (when recorded) names the real cause instead of
 * assuming the agent asked a question.
 */
export function needsMeReasonLabel(reason: NeedsMeReason, escalationReason?: string | null): string {
  switch (reason) {
    case 'waiting_human':
      return escalationReason ? escalationInfo(escalationReason).label : 'Agent asked a question'
    case 'human_gate':
      return 'Waiting for your review'
    case 'auto_approving':
      return 'Auto-approving'
    case 'pr_conflict':
      return 'PR has conflicts'
    case 'change_set_partial':
      return 'Change set partly merged'
    default:
      return 'Needs you'
  }
}

/** Needs-you / popup headline for a design gate item. */
export function designGateText(d: { revision: number; docs: number; mockups: number; proposed_tasks: number }): string {
  const n = (c: number, w: string) => `${c} ${w}${c === 1 ? '' : 's'}`
  return `Design ready for review: rev ${d.revision}, ${n(d.docs, 'doc')}, ${n(d.mockups, 'mockup')}, ${n(d.proposed_tasks, 'proposed task')}`
}

/** Task page link that opens the Design tab for design-gate items. */
export function needsMeOpenPath(taskId: string, hasDesign: boolean): string {
  return hasDesign ? `/tasks/${taskId}?tab=design` : `/tasks/${taskId}`
}
