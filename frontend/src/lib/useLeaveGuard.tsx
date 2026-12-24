import { useCallback, useEffect, useRef, useState, type ReactNode } from 'react'
import { useBlocker } from 'react-router-dom'
import ConfirmDialog from '../components/shared/ConfirmDialog'

/**
 * Shared unsaved-changes guard. Asks before a route change (link, tab, Back),
 * a reload/close, or an in-page selection change (via `confirm`) drops edits.
 * Silent while `dirty` is false. Requires a data router (useBlocker).
 */
export function useLeaveGuard(
  dirty: boolean,
  opts: { title?: string; body?: ReactNode } = {},
): {
  confirm: (action: () => void) => void
  bypass: (action: () => void) => void
  dialog: ReactNode
} {
  const dirtyRef = useRef(dirty)
  useEffect(() => {
    dirtyRef.current = dirty
  }, [dirty])
  const bypassRef = useRef(false)
  const [pending, setPending] = useState<(() => void) | null>(null)

  const blocker = useBlocker(
    ({ currentLocation, nextLocation }) =>
      dirtyRef.current && !bypassRef.current && currentLocation.pathname !== nextLocation.pathname,
  )

  useEffect(() => {
    if (!dirty) return
    const h = (e: BeforeUnloadEvent) => {
      e.preventDefault()
      e.returnValue = ''
    }
    window.addEventListener('beforeunload', h)
    return () => window.removeEventListener('beforeunload', h)
  }, [dirty])

  // A blocked navigation may be pending when the page becomes clean (e.g. save finished).
  useEffect(() => {
    if (!dirty && blocker.state === 'blocked') blocker.proceed()
  }, [dirty, blocker])

  const confirm = useCallback((action: () => void) => {
    if (dirtyRef.current) setPending(() => action)
    else action()
  }, [])

  const bypass = useCallback((action: () => void) => {
    bypassRef.current = true
    try {
      action()
    } finally {
      bypassRef.current = false
    }
  }, [])

  const open = blocker.state === 'blocked' || pending !== null
  const dialog = open ? (
    <ConfirmDialog
      title={opts.title ?? 'Discard unsaved changes?'}
      confirmLabel="Discard changes"
      cancelLabel="Stay"
      destructive
      onConfirm={() => {
        if (blocker.state === 'blocked') blocker.proceed()
        if (pending) {
          const a = pending
          setPending(null)
          a()
        }
      }}
      onCancel={() => {
        if (blocker.state === 'blocked') blocker.reset()
        setPending(null)
      }}
    >
      {opts.body ?? <p>Your edits are not saved and will be lost.</p>}
    </ConfirmDialog>
  ) : null
  return { confirm, bypass, dialog }
}
