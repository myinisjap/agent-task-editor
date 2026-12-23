import { useCallback, useEffect, useState } from 'react'
import { api, type Dashboard } from '../api/client'
import { wsClient } from '../api/ws'
import { useDebouncedCallback } from './useDebouncedCallback'

// A burst of task events (e.g. several agents finishing around the same time,
// or a bulk board action) would otherwise each trigger their own
// GET /dashboard round-trip. Coalesce them behind a short trailing debounce.
const WS_REFRESH_DEBOUNCE_MS = 250

/**
 * Fetches the shared `GET /dashboard` payload on mount and re-fetches it
 * whenever a task-level WS event arrives (label change, agent start/done,
 * needs-human, created/updated/deleted) or the socket resyncs. Used by Home,
 * Cost & Usage, and Agent Performance pages, which all render different slices
 * of the same `Dashboard` object.
 *
 * `error` is set when the latest fetch failed; `dash` keeps the last good data.
 */
export function useDashboard() {
  const [dash, setDash] = useState<Dashboard | null>(null)
  const [error, setError] = useState<string | null>(null)

  const refresh = useCallback(() => {
    api.dashboard
      .get()
      .then((d) => {
        setDash(d)
        setError(null)
      })
      .catch((e) => {
        setError(e instanceof Error ? e.message : 'Failed to load the dashboard')
      })
  }, [])

  const debouncedRefresh = useDebouncedCallback(refresh, WS_REFRESH_DEBOUNCE_MS)

  useEffect(() => {
    refresh()
  }, [refresh])

  useEffect(() => {
    return wsClient.on((event) => {
      if (
        event.type === 'resync' ||
        event.type === 'task.label_changed' ||
        event.type === 'task.agent_started' ||
        event.type === 'task.agent_done' ||
        event.type === 'task.needs_human' ||
        event.type === 'task.created' ||
        event.type === 'task.deleted' ||
        event.type === 'task.updated'
      ) {
        debouncedRefresh()
      }
    })
  }, [debouncedRefresh])

  return { dash, error, refresh }
}
