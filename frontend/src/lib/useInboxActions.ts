import { useRef, useState } from 'react'
import { api, headConflictOf, type Workflow } from '../api/client'
import { useNeedsMeStore } from '../stores/needsMe'
import { useInboxStore } from '../stores/inbox'
import { useHealthStore } from '../stores/health'
import { entryKey, entryTaskId, type InboxEntry } from './inbox'
import { useReviewDrafts, replyKey } from '../stores/reviewDrafts'
import { showError, showToast, showUndoToast } from '../stores/toast'
import type { InboxPreviewProps } from '../components/inbox/InboxPreview'

/**
 * All action state and wiring for inbox entries (approve, request changes,
 * reply, retry, dismiss, apply/discard, resume). Busy/error state is keyed by
 * `entryKey`; notes and replies by task id.
 */
export function useInboxActions({ onSuccess }: { onSuccess?: (advance: string | undefined) => void } = {}) {
  const refreshNeedsMe = useNeedsMeStore((s) => s.refresh)
  const refreshEffects = useInboxStore((s) => s.refresh)
  const resume = useHealthStore((s) => s.resume)
  const [busy, setBusy] = useState<Record<string, boolean>>({})
  const [errors, setErrors] = useState<Record<string, string>>({})
  // Drafts live in a store so they survive the popup closing (and never cross tasks/runs).
  const { notes, noteOpen, replies } = useReviewDrafts()
  const drafts = useReviewDrafts.getState
  const replyKeyOf = (e: InboxEntry) => (e.kind === 'needs_me' ? replyKey(e.item.task_id, e.item.run_id) : '')
  // Head commit of the brief shown per task, so Approve only approves what was seen.
  const [briefHeads, setBriefHeads] = useState<Record<string, string>>({})
  // Bumped to make a task's brief card reload after the branch moved under it.
  const [briefNonce, setBriefNonce] = useState<Record<string, number>>({})
  const noteRef = useRef<HTMLTextAreaElement>(null)
  const replyRef = useRef<HTMLTextAreaElement>(null)

  const refreshAll = () => Promise.all([refreshNeedsMe(), refreshEffects()])

  // Resolves true on success; `advance` is handed to onSuccess so the caller can move on.
  const run = async (key: string, fn: () => Promise<unknown>, after: () => Promise<unknown> | void, advance?: string, toastErrors = false): Promise<boolean> => {
    setErrors((e) => ({ ...e, [key]: '' }))
    setBusy((b) => ({ ...b, [key]: true }))
    try {
      await fn()
      await after()
      onSuccess?.(advance)
      return true
    } catch (e) {
      const msg = e instanceof Error ? e.message : String(e)
      setErrors((m) => ({ ...m, [key]: msg }))
      // The item may vanish on the next refresh, so make sure the user sees why it did not go through.
      if (toastErrors) showError(msg)
      return false
    } finally {
      setBusy((b) => ({ ...b, [key]: false }))
    }
  }

  const ek = entryKey
  const idOf = (e: InboxEntry) => entryTaskId(e) ?? ''

  const labelOf = (e: InboxEntry) => (e.kind === 'needs_me' ? e.item.label : undefined)
  const approve = (e: InboxEntry, adv?: string) => {
    const label = labelOf(e)
    const id = idOf(e)
    return run(ek(e), async () => {
      try {
        await api.tasks.approve(id, undefined, label, briefHeads[id] || undefined)
      } catch (err) {
        if (headConflictOf(err)) setBriefNonce((m) => ({ ...m, [id]: (m[id] ?? 0) + 1 }))
        throw err
      }
    }, refreshAll, adv, true)
  }
  const sendChanges = (e: InboxEntry, adv?: string) => {
    const id = idOf(e)
    const label = labelOf(e)
    return run(ek(e), async () => {
      await api.tasks.reject(id, (notes[id] ?? '').trim(), undefined, label)
      drafts().clearNote(id)
    }, refreshAll, adv, true)
  }
  const sendReply = (e: InboxEntry, adv?: string) => {
    if (e.kind !== 'needs_me' || !e.item.run_id) return Promise.resolve(false)
    const { task_id: id, run_id } = e.item
    return run(ek(e), async () => {
      await api.tasks.replyRun(id, run_id, (replies[replyKey(id, run_id)] ?? '').trim())
      drafts().clearReply(replyKey(id, run_id))
    }, refreshAll, adv)
  }
  const retry = (e: InboxEntry, adv?: string) => run(ek(e), () => api.tasks.rerun(idOf(e)), refreshAll, adv)
  const dismissEffects = (e: InboxEntry, adv?: string) => run(ek(e), () => api.tasks.dismissSideEffects(idOf(e)), refreshEffects, adv)
  const retryEffects = (e: InboxEntry, adv?: string) => run(ek(e), () => api.tasks.retrySideEffects(idOf(e)), refreshEffects, adv)
  const applySource = (e: InboxEntry, adv?: string) => run(ek(e), () => api.tasks.applySourceUpdate(idOf(e)), refreshEffects, adv)
  const discardSource = (e: InboxEntry, adv?: string) => run(ek(e), () => api.tasks.discardSourceUpdate(idOf(e)), refreshEffects, adv)
  const resumeProvider = (e: InboxEntry, adv?: string) =>
    e.kind === 'provider' ? run(ek(e), () => resume(e.provider.provider, e.provider.account), () => undefined, adv) : Promise.resolve(false)

  // Hold: optimistic move into Decide. Passes the SAME key to onSuccess so the popup stays on
  // the task (now in Decide) instead of advancing or showing All clear.
  const hold = async (e: InboxEntry, _adv?: string): Promise<boolean> => {
    if (e.kind !== 'needs_me' || e.item.reason !== 'auto_approving') return false
    const key = ek(e)
    const id = e.item.task_id
    const title = e.item.task_title
    const label = e.item.label
    setErrors((m) => ({ ...m, [key]: '' }))
    setBusy((b) => ({ ...b, [key]: true }))
    const revert = useNeedsMeStore.getState().markHeld(id)
    try {
      await api.autonomy.hold(id)
      await refreshNeedsMe()
      // There is no un-hold endpoint, so undoing a hold means letting the approval go through now.
      // Do not defer the hold call instead: the due time could pass and auto-approve.
      showUndoToast(`Held "${title}". It's in Decide now.`, () => api.tasks.approve(id, undefined, label).then(refreshAll))
      onSuccess?.(key)
      return true
    } catch (err) {
      revert()
      const msg = err instanceof Error ? err.message : String(err)
      setErrors((m) => ({ ...m, [key]: msg }))
      showError(`Couldn't hold: ${msg}`)
      void refreshNeedsMe()
      return false
    } finally {
      setBusy((b) => ({ ...b, [key]: false }))
    }
  }

  const undoApproval = async (e: InboxEntry, adv?: string): Promise<boolean> => {
    if (e.kind !== 'policy_approval') return false
    const key = ek(e)
    const a = e.approval
    setErrors((m) => ({ ...m, [key]: '' }))
    setBusy((b) => ({ ...b, [key]: true }))
    const revert = useNeedsMeStore.getState().markUndone(a.task_id)
    try {
      const resp = await api.autonomy.undo(a.task_id)
      const fallback = `Moved "${a.task_title}" back to ${a.gate_label}`
      showToast((resp.message || fallback) + (resp.pr_left_open ? '. The pull request stays open.' : ''))
      await refreshAll()
      onSuccess?.(adv)
      return true
    } catch (err) {
      revert()
      const msg = err instanceof Error ? err.message : String(err)
      setErrors((m) => ({ ...m, [key]: msg }))
      showError(`Couldn't undo: ${msg}`)
      return false
    } finally {
      setBusy((b) => ({ ...b, [key]: false }))
    }
  }

  const [shouldAskKey, setShouldAskKey] = useState<string | null>(null)
  const [undoOpen, setUndoOpen] = useState<Record<string, boolean>>({})

  const openNote = (taskId: string) => drafts().setNoteOpen(taskId, true)
  const closeNote = (taskId: string) => drafts().setNoteOpen(taskId, false)
  const isNoteOpen = (taskId: string) => !!noteOpen[taskId]
  const isBusy = (e: InboxEntry) => !!busy[ek(e)]

  /** Every InboxPreview prop for an entry. */
  const previewProps = (entry: InboxEntry | undefined, workflow: Workflow | undefined, advance: string | undefined): InboxPreviewProps => {
    const key = entry ? ek(entry) : ''
    const id = entry ? idOf(entry) : ''
    const e = entry as InboxEntry
    return {
      entry,
      workflow,
      noteRef,
      replyRef,
      busy: !!busy[key],
      briefNonce: briefNonce[id] ?? 0,
      onBriefHead: (head) => setBriefHeads((m) => (m[id] === (head ?? '') ? m : { ...m, [id]: head ?? '' })),
      error: errors[key],
      noteOpen: !!noteOpen[id],
      note: notes[id] ?? '',
      setNote: (v) => drafts().setNote(id, v),
      setNoteOpen: (v) => drafts().setNoteOpen(id, v),
      reply: replies[entry ? replyKeyOf(e) : ''] ?? '',
      setReply: (v) => drafts().setReply(replyKeyOf(e), v),
      onApprove: () => void approve(e, advance),
      onReject: () => void sendChanges(e, advance),
      onReply: () => void sendReply(e, advance),
      onRetry: () => void retry(e, advance),
      onDismissEffects: () => void dismissEffects(e, advance),
      onRetryEffects: () => void retryEffects(e, advance),
      onApplySource: () => void applySource(e, advance),
      onDiscardSource: () => void discardSource(e, advance),
      onResume: () => void resumeProvider(e, advance),
      onHold: () => void hold(e, advance),
      onReviewNow: () => void hold(e, advance),
      onUndo: () => void undoApproval(e, advance),
      onShouldHaveAsked: () => setShouldAskKey(key),
      undoConfirmOpen: !!undoOpen[key],
      setUndoConfirmOpen: (v) => setUndoOpen((o) => ({ ...o, [key]: v })),
    }
  }

  return {
    noteRef, replyRef, previewProps, isBusy, noteText: (id: string) => notes[id] ?? '', replyText: (e: InboxEntry) => replies[replyKeyOf(e)] ?? '', errorFor: (e: InboxEntry) => errors[ek(e)] ?? '',

    approve, sendChanges, sendReply, retry, dismissEffects, retryEffects, applySource, discardSource, resumeProvider, hold, undoApproval,
    reviewNow: hold,
    closeUndoConfirm: (e: InboxEntry) => setUndoOpen((o) => ({ ...o, [ek(e)]: false })),
    isUndoConfirmOpen: (e: InboxEntry) => !!undoOpen[ek(e)],
    openNote, closeNote, isNoteOpen,
    shouldAskKey,
    openShouldHaveAsked: (e: InboxEntry) => setShouldAskKey(ek(e)),
    closeShouldHaveAsked: () => setShouldAskKey(null),
  }
}
