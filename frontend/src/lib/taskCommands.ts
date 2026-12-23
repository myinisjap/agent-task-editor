import type { Task, Workflow } from '../api/client'
import type { TaskCommand } from '../stores/commandPalette'
import { canHumanMove } from './humanMoves'
import { humanActionsFor, humanPathTargetLabel } from './humanGate'
import { labelDisplayName } from './labelDisplay'
import { isReviewSource } from './prReview'

export interface TaskCommandHandlers {
  moveLabel: (label: string) => void | Promise<void>
  approve: () => void | Promise<void>
  /** Reject needs a note, so this focuses the note field rather than calling the API. */
  requestChanges: () => void
  rerun: () => void | Promise<void>
  createPR: () => void | Promise<void>
  openPR: (url: string) => void
  togglePause: () => void | Promise<void>
  toggleArchive: () => void | Promise<void>
  /** Focus the steer input (only offered while a run is running). */
  steer?: () => void
  /** Opens the design approval panel (only given when it is reachable: on the gate, no live run). */
  openDesignApproval?: () => void
  /** Moves a stranded design (on its terminal label without approval) back to its gate. */
  returnToDesignGate?: () => void | Promise<void>
}

export function buildTaskCommands(args: {
  task: Task
  workflow: Workflow | null | undefined
  canRerun: boolean
  /** False for approved designs (locked): hides the move commands. */
  canMove?: boolean
  isRunning?: boolean
  /** Gate label of a stranded design (terminal, never approved); offers a return command. */
  strandedGate?: string | null
  handlers: TaskCommandHandlers
}): TaskCommand[] {
  const { task, workflow, canRerun, handlers, isRunning, canMove = true, strandedGate } = args
  const cmds: TaskCommand[] = []
  const add = (id: string, label: string, run: TaskCommand['run'], keywords?: string) =>
    cmds.push({ id, label, group: 'Task', run, keywords })
  if (isRunning && handlers.steer) add('steer', 'Steer running agent', () => handlers.steer!(), 'note redirect guide message')

  if (workflow) {
    const labels = [...(workflow.labels ?? [])].sort((a, b) => a.sort_order - b.sort_order)
    for (const l of labels) {
      if (canMove && canHumanMove(workflow.transitions ?? [], task.label, l.name, labels)) {
        add(`move:${l.name}`, `Move to ${labelDisplayName(l)}`, () => handlers.moveLabel(l.name), 'move label column')
      }
    }
    const { canApprove, canReject } = humanActionsFor(workflow, task.label)
    const onDesignGate = !!labels.find((l) => l.name === task.label)?.design_gate
    if (canApprove && onDesignGate) {
      // A design is only finished by "Approve design" (it creates the build tasks); never a plain approve.
      if (handlers.openDesignApproval) add('approve-design', 'Approve design…', () => handlers.openDesignApproval!(), 'approve accept lgtm')
    } else if (canApprove) {
      const target = humanPathTargetLabel(workflow, task.label, 'success')
      add('approve', target?.create_pr ? 'Approve and open PR' : 'Approve', () => handlers.approve(), 'accept lgtm')
    }
    if (canReject) add('reject', 'Request changes', () => handlers.requestChanges(), 'reject')
    if (strandedGate && handlers.returnToDesignGate) {
      add('return-design-gate', `Return to ${strandedGate}`, () => handlers.returnToDesignGate!(), 'design approve stranded move back')
    }
  }
  if (canRerun) add('rerun', 'Rerun', () => handlers.rerun(), 'retry run agent')
  if (isReviewSource(task.source)) {
    const url = task.pr_review?.pr_url
    if (url) add('open-pr', 'Open PR', () => handlers.openPR(url), 'pull request github')
  } else if (task.pr_url) {
    const url = task.pr_url
    add('open-pr', 'Open PR', () => handlers.openPR(url), 'pull request github')
  } else if (task.branch) {
    add('create-pr', 'Create PR', () => handlers.createPR(), 'pull request github')
  }
  add('pause', task.paused ? 'Resume' : 'Pause', () => handlers.togglePause(), task.paused ? 'unpause' : 'hold stop')
  add('archive', task.archived ? 'Unarchive' : 'Archive', () => handlers.toggleArchive(), 'hide')
  return cmds
}
