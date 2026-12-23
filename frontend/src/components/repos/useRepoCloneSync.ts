import { useEffect } from 'react'
import { api, type Repo } from '../../api/client'
import { wsClient } from '../../api/ws'

/**
 * Keeps a repo list's clone_status / clone_error in sync with the
 * repo.clone_done / repo.clone_failed WebSocket events, and refetches the list
 * after a reconnect (the server sends a `resync` frame, and the client emits
 * one itself after a reopened socket) because events missed while offline
 * are never replayed.
 */
export function useRepoCloneSync(setRepos: React.Dispatch<React.SetStateAction<Repo[]>>) {
  useEffect(() => {
    return wsClient.on((event) => {
      if (event.type === 'repo.clone_done' || event.type === 'repo.clone_failed') {
        const p = event.payload
        setRepos((rs) =>
          rs.map((r) => (r.id === p.repo_id ? { ...r, clone_status: p.clone_status, clone_error: p.clone_error } : r)),
        )
      } else if (event.type === 'resync') {
        api.repos
          .list()
          .then((l) => setRepos(l ?? []))
          .catch(() => {})
      }
    })
  }, [setRepos])
}
