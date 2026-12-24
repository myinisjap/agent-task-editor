import { create } from 'zustand'

/**
 * In-memory drafts for the review popup (lost on reload by design). Notes are
 * keyed by task id; replies by task id + run id, so a reply typed for an old
 * run never shows on a newer question.
 */
interface ReviewDraftsState {
  notes: Record<string, string>
  noteOpen: Record<string, boolean>
  replies: Record<string, string>
  setNote: (taskId: string, v: string) => void
  setNoteOpen: (taskId: string, v: boolean) => void
  setReply: (key: string, v: string) => void
  clearNote: (taskId: string) => void
  clearReply: (key: string) => void
}

export const replyKey = (taskId: string, runId?: string | null) => `${taskId}:${runId ?? ''}`

export const useReviewDrafts = create<ReviewDraftsState>((set) => ({
  notes: {},
  noteOpen: {},
  replies: {},
  setNote: (id, v) => set((s) => ({ notes: { ...s.notes, [id]: v } })),
  setNoteOpen: (id, v) => set((s) => ({ noteOpen: { ...s.noteOpen, [id]: v } })),
  setReply: (k, v) => set((s) => ({ replies: { ...s.replies, [k]: v } })),
  clearNote: (id) => set((s) => ({ notes: { ...s.notes, [id]: '' }, noteOpen: { ...s.noteOpen, [id]: false } })),
  clearReply: (k) => set((s) => ({ replies: { ...s.replies, [k]: '' } })),
}))
