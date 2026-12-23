import { useEffect, useRef } from 'react'

export type InboxKeyAction = 'hold' | 'next' | 'prev' | 'approve' | 'reject' | 'open' | 'escape'

type KeyLike = Pick<KeyboardEvent, 'key' | 'metaKey' | 'ctrlKey' | 'altKey' | 'defaultPrevented'> & Partial<Pick<KeyboardEvent, 'repeat' | 'shiftKey'>> & { target: EventTarget | null }

export function isTypingTarget(el: EventTarget | null): boolean {
  const t = el as HTMLElement | null
  if (!t || !t.tagName) return false
  const tag = t.tagName.toLowerCase()
  if (tag === 'input' || tag === 'textarea' || tag === 'select' || !!t.isContentEditable) return true
  return !!t.closest?.('.xterm')
}

/** Single-key shortcuts stay ignored this long after a text field was typed in or lost focus. */
export const TYPING_GRACE_MS = 1500
/** ...and this long after the review popup's selection changes (approve/reject/hold only). */
export const SELECTION_GRACE_MS = 400

let lastTypingAt = 0
let guardsInstalled = 0
const noteTyping = (e: Event) => { if (isTypingTarget(e.target)) lastTypingAt = Date.now() }

export function recentlyTyped(now = Date.now()): boolean {
  return now - lastTypingAt < TYPING_GRACE_MS
}

/** Test hook: forget any recorded typing. */
export function __resetInboxKeyGuards() { lastTypingAt = 0 }

/**
 * Whether a shortcut should be swallowed because the keystroke was probably meant for
 * a text field (typed in / blurred a moment ago) or for the previously selected item.
 */
export function shouldSuppress(a: { action: InboxKeyAction; now: number; lastTypingAt: number; selectionChangedAt?: number }): boolean {
  if (a.action === 'escape') return false
  if (a.now - a.lastTypingAt < TYPING_GRACE_MS) return true
  const acts = a.action === 'approve' || a.action === 'reject' || a.action === 'hold'
  return acts && a.selectionChangedAt !== undefined && a.now - a.selectionChangedAt < SELECTION_GRACE_MS
}

/** Maps a keydown to an Inbox action, or null when it must be left alone. */
export function inboxKeyAction(e: KeyLike): InboxKeyAction | null {
  if (e.metaKey || e.ctrlKey || e.altKey || e.shiftKey || e.repeat || e.defaultPrevented) return null
  if (isTypingTarget(e.target)) return null
  switch (e.key) {
    case 'j': case 'ArrowDown': return 'next'
    case 'k': case 'ArrowUp': return 'prev'
    case 'a': return 'approve'
    case 'r': return 'reject'
    case 'h': return 'hold'
    case 'o': return 'open'
    case 'Enter': {
      const tag = (e.target as HTMLElement | null)?.tagName?.toLowerCase()
      return tag === 'a' || tag === 'button' ? null : 'open'
    }
    case 'Escape': return 'escape'
    default: return null
  }
}

/**
 * `opts.ownDialogTestId`: the caller is itself a dialog (the review popup), so only
 * a *different* open dialog (lightbox, palette, help) takes the keyboard.
 */
export function useInboxKeyboard(enabled: boolean, handler: (action: InboxKeyAction) => void, opts?: { ownDialogTestId?: string; selectionChangedAt?: () => number | undefined }) {
  const ref = useRef(handler)
  useEffect(() => { ref.current = handler })
  const ownId = opts?.ownDialogTestId
  useEffect(() => {
    if (!enabled) return
    guardsInstalled++
    if (guardsInstalled === 1) {
      for (const t of ['keydown', 'input', 'focusout']) document.addEventListener(t, noteTyping, true)
    }
    const onKey = (e: KeyboardEvent) => {
      const action = inboxKeyAction(e)
      if (!action) return
      if (shouldSuppress({ action, now: Date.now(), lastTypingAt, selectionChangedAt: opts?.selectionChangedAt?.() })) return
      // A modal or lightbox owns the keyboard while open.
      const sel = ownId ? `[role="dialog"]:not([data-testid="${ownId}"])` : '[role="dialog"]'
      if (document.querySelector(sel)) return
      e.preventDefault()
      ref.current(action)
    }
    window.addEventListener('keydown', onKey)
    return () => {
      window.removeEventListener('keydown', onKey)
      if (--guardsInstalled === 0) {
        for (const t of ['keydown', 'input', 'focusout']) document.removeEventListener(t, noteTyping, true)
      }
    }
  }, [enabled, ownId])
}
