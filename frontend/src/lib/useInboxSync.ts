import { useEffect } from 'react'
import { wsClient } from '../api/ws'
import { useInboxStore } from '../stores/inbox'
import { useHealthStore } from '../stores/health'
import { useDebouncedCallback } from './useDebouncedCallback'

const WS_REFRESH_DEBOUNCE_MS = 250

/**
 * Keeps the non-needs-me parts of the inbox fresh: failed side effects
 * (refetched on task.side_effect / task.updated / created / deleted, on
 * `resync` and on window focus) and paused providers (refetched on
 * provider.pause_changed, `resync` and focus). Needs-me itself is kept by
 * useNeedsMeSync. Mounted once, in the nav.
 */
export function useInboxSync() {
  const refreshEffects = useInboxStore((s) => s.refresh)
  const loadEffects = useInboxStore((s) => s.load)
  const loadHealth = useHealthStore((s) => s.load)
  const fetchHealth = useHealthStore((s) => s.fetch)
  const debouncedEffects = useDebouncedCallback(() => { void refreshEffects() }, WS_REFRESH_DEBOUNCE_MS)
  const debouncedHealth = useDebouncedCallback(() => { void fetchHealth() }, WS_REFRESH_DEBOUNCE_MS)

  useEffect(() => {
    void loadEffects()
    void loadHealth()
  }, [loadEffects, loadHealth])

  useEffect(() => {
    return wsClient.on((event) => {
      if (event.type === 'resync') {
        debouncedEffects()
        debouncedHealth()
      } else if (
        event.type === 'task.side_effect' ||
        event.type === 'task.updated' ||
        event.type === 'task.created' ||
        event.type === 'task.deleted'
      ) {
        debouncedEffects()
      } else if (event.type === 'provider.pause_changed') void fetchHealth()
    })
  }, [debouncedEffects, debouncedHealth, fetchHealth])

  useEffect(() => {
    const refreshAll = () => {
      debouncedEffects()
      debouncedHealth()
    }
    const onVisible = () => {
      if (document.visibilityState === 'visible') refreshAll()
    }
    window.addEventListener('focus', refreshAll)
    document.addEventListener('visibilitychange', onVisible)
    return () => {
      window.removeEventListener('focus', refreshAll)
      document.removeEventListener('visibilitychange', onVisible)
    }
  }, [debouncedEffects, debouncedHealth])
}
