import { useEffect } from 'react'
import { wsClient } from '../api/ws'
import { useNeedsMeStore } from '../stores/needsMe'
import { useDebouncedCallback } from './useDebouncedCallback'

const WS_REFRESH_DEBOUNCE_MS = 250

/**
 * Keeps the needs-me store fresh: fetches on mount and re-fetches (debounced)
 * on task-level WS events that can change the set, on a reconnect (`resync`),
 * and when the window regains focus. Mounted once, in the nav.
 */
export function useNeedsMeSync() {
  const refresh = useNeedsMeStore((s) => s.refresh)
  const load = useNeedsMeStore((s) => s.load)
  const markDeleted = useNeedsMeStore((s) => s.markDeleted)
  const debounced = useDebouncedCallback(() => { void refresh() }, WS_REFRESH_DEBOUNCE_MS)

  useEffect(() => {
    void load()
  }, [load])

  useEffect(() => {
    return wsClient.on((event) => {
      if (event.type === 'task.deleted') {
        markDeleted(event.payload.id)
        debounced()
      } else if (
        event.type === 'resync' ||
        event.type === 'task.created' ||
        event.type === 'task.label_changed' ||
        event.type === 'task.agent_started' ||
        event.type === 'task.agent_done' ||
        event.type === 'task.needs_human' ||
        event.type === 'task.updated' ||
        event.type === 'task.autonomy_pending' ||
        event.type === 'task.autonomy_held' ||
        event.type === 'task.autonomy_approved' ||
        event.type === 'task.autonomy_undone' ||
        event.type === 'task.autonomy_asked' ||
        event.type === 'task.git_state_changed' ||
        event.type === 'task.pr_mergeable_changed'
      ) {
        debounced()
      }
    })
  }, [debounced, markDeleted])

  // A backgrounded or offline tab may have missed events.
  useEffect(() => {
    const onFocus = () => debounced()
    const onVisible = () => {
      if (document.visibilityState === 'visible') debounced()
    }
    window.addEventListener('focus', onFocus)
    document.addEventListener('visibilitychange', onVisible)
    return () => {
      window.removeEventListener('focus', onFocus)
      document.removeEventListener('visibilitychange', onVisible)
    }
  }, [debounced])
}
