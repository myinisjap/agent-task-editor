import { useState } from 'react'
import { api, type Repo } from '../../api/client'
import { Badge, Button } from '../ui'

/** True while the repo has no usable checkout (still cloning, or the clone failed). */
export function repoNotReady(repo: Pick<Repo, 'clone_status'>): boolean {
  return !!repo.clone_status && repo.clone_status !== 'ready'
}

/** Status text for a repo option, e.g. "acme/app (cloning)". Empty when ready. */
export function repoStatusSuffix(repo: Pick<Repo, 'clone_status'>): string {
  if (repo.clone_status === 'cloning') return ' (cloning)'
  if (repo.clone_status === 'error') return ' (clone failed)'
  return ''
}

/**
 * Clone state of a repo card: a "Cloning…" badge, or "Clone failed" with git's
 * message and a Retry clone action (optionally with a corrected address).
 * Renders nothing for a ready repo.
 */
export default function RepoCloneStatus({ repo, onChange }: { repo: Repo; onChange: (r: Repo) => void }) {
  const [editing, setEditing] = useState(false)
  const [url, setUrl] = useState('')
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')

  if (repo.clone_status === 'cloning') {
    return (
      <div className="flex items-center gap-2" role="status">
        <span
          aria-hidden
          className="inline-block h-3 w-3 animate-spin rounded-full border-2 border-border border-t-accent-fg"
        />
        <Badge tone="info">Cloning…</Badge>
      </div>
    )
  }
  if (repo.clone_status !== 'error') return null

  function open() {
    setUrl(repo.remote_url ?? '')
    setError('')
    setEditing(true)
  }

  async function retry(e: React.FormEvent) {
    e.preventDefault()
    setBusy(true)
    setError('')
    try {
      const trimmed = url.trim()
      const body = trimmed !== (repo.remote_url ?? '') ? { remote_url: trimmed } : {}
      const updated = await api.repos.retryClone(repo.id, body)
      setEditing(false)
      onChange(updated)
    } catch (err) {
      setError(err instanceof Error ? err.message : String(err))
    } finally {
      setBusy(false)
    }
  }

  return (
    <div className="flex flex-col gap-1.5 sm:col-span-2" role="alert">
      <div className="flex flex-wrap items-center gap-2">
        <Badge tone="danger">Clone failed</Badge>
        {!editing && (
          <Button type="button" size="sm" variant="secondary" onClick={open}>
            Retry clone
          </Button>
        )}
      </div>
      {repo.clone_error && <pre className="whitespace-pre-wrap break-words text-xs text-danger font-sans">{repo.clone_error}</pre>}
      {editing && (
        <form onSubmit={retry} className="flex flex-wrap items-center gap-2">
          <input
            type="text"
            value={url}
            onChange={(e) => setUrl(e.target.value)}
            aria-label="Remote URL to clone"
            className="flex-1 min-w-[16rem] rounded border border-border bg-surface px-2 py-1 text-sm font-mono text-fg"
          />
          <Button type="submit" size="sm" disabled={busy}>
            {busy ? 'Retrying…' : 'Retry'}
          </Button>
          <Button type="button" size="sm" variant="secondary" onClick={() => setEditing(false)}>
            Cancel
          </Button>
          {error && <span className="w-full text-xs text-danger">{error}</span>}
        </form>
      )}
    </div>
  )
}
