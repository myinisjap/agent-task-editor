import { useEffect } from 'react'
import { wsClient } from '../api/ws'
import { useWorkflowStore } from '../stores/workflow'
import { useReposStore } from '../stores/repos'

/**
 * Reloads workflows and repos when the socket resyncs (a reconnect, including
 * the first successful connection of a page opened while the backend was
 * down). Mounted once, in the nav, so every page recovers its catalogs.
 */
export function useCatalogSync() {
  useEffect(() => {
    return wsClient.on((event) => {
      if (event.type === 'resync') {
        void useWorkflowStore.getState().fetch()
        void useReposStore.getState().fetch()
      }
    })
  }, [])
}
