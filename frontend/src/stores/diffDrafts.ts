import { create } from 'zustand'

/**
 * In-memory half-written diff comments, keyed `${scope}|${filePath}|${side}:${from}:${to}`
 * (scope = task or design id, so a draft never reaches another task). Lost on reload by design.
 */
interface DiffDraftsState {
  drafts: Record<string, string>
  setDraft: (key: string, text: string) => void
  clearDraft: (key: string) => void
}

export const diffDraftKey = (scope: string, filePath: string, range: string) => `${scope}|${filePath}|${range}`

export const useDiffDrafts = create<DiffDraftsState>((set) => ({
  drafts: {},
  setDraft: (key, text) =>
    set((s) => {
      if (text === '') {
        if (!(key in s.drafts)) return s
        const { [key]: _drop, ...rest } = s.drafts
        return { drafts: rest }
      }
      return { drafts: { ...s.drafts, [key]: text } }
    }),
  clearDraft: (key) =>
    set((s) => {
      if (!(key in s.drafts)) return s
      const { [key]: _drop, ...rest } = s.drafts
      return { drafts: rest }
    }),
}))
