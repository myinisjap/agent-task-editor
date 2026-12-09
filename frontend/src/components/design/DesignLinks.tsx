import { useEffect, useState } from 'react'
import { Link, useNavigate } from 'react-router-dom'
import { api, type DesignLinks as DesignLinksData } from '../../api/client'
import { Button, controlClasses } from '../ui'

interface Props {
  taskId: string
  /** True when the design is approved (terminal label): offers "New design from this". */
  approved: boolean
  taskTitle: string
}

/** "Based on" / "Follow-up designs" links plus the "New design from this" action. */
export default function DesignLinks({ taskId, approved, taskTitle }: Props) {
  const navigate = useNavigate()
  const [links, setLinks] = useState<DesignLinksData | null>(null)
  const [open, setOpen] = useState(false)
  const [title, setTitle] = useState(`Follow-up: ${taskTitle}`)
  const [description, setDescription] = useState('')
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<string | null>(null)

  useEffect(() => {
    let cancelled = false
    api.design
      .links(taskId)
      .then((l) => !cancelled && setLinks(l))
      .catch(() => !cancelled && setLinks(null))
    return () => {
      cancelled = true
    }
  }, [taskId, approved])

  const submit = async () => {
    setBusy(true)
    setError(null)
    try {
      const created = await api.design.followUp(taskId, { title: title.trim() || undefined, description: description || undefined })
      navigate(`/tasks/${created.id}`)
    } catch (e) {
      setError((e as Error).message)
    } finally {
      setBusy(false)
    }
  }

  const basedOn = links?.based_on ?? []
  const followUps = links?.follow_ups ?? []
  if (!approved && basedOn.length === 0 && followUps.length === 0) return null

  return (
    <div className="space-y-2 text-sm" data-testid="design-links">
      {basedOn.length > 0 && (
        <div>
          <span className="text-fg-muted">Based on: </span>
          {basedOn.map((l, i) => (
            <span key={l.task_id}>
              {i > 0 && ', '}
              <Link to={`/tasks/${l.task_id}`} className="text-accent-fg hover:underline">
                {l.title}
              </Link>
              {l.revision_number != null && <span className="text-fg-muted"> (rev {l.revision_number})</span>}
            </span>
          ))}
        </div>
      )}
      {followUps.length > 0 && (
        <div>
          <span className="text-fg-muted">Follow-up designs: </span>
          {followUps.map((l, i) => (
            <span key={l.task_id}>
              {i > 0 && ', '}
              <Link to={`/tasks/${l.task_id}`} className="text-accent-fg hover:underline">
                {l.title}
              </Link>
              <span className="text-fg-muted"> ({l.label})</span>
            </span>
          ))}
        </div>
      )}
      {approved && !open && (
        <Button size="sm" onClick={() => setOpen(true)}>
          New design from this
        </Button>
      )}
      {approved && open && (
        <form
          className="space-y-2 max-w-xl"
          onSubmit={(e) => {
            e.preventDefault()
            void submit()
          }}
        >
          <input
            aria-label="Follow-up title"
            className={`${controlClasses} w-full`}
            value={title}
            onChange={(e) => setTitle(e.target.value)}
          />
          <textarea
            aria-label="Follow-up description"
            className={`${controlClasses} w-full`}
            rows={3}
            placeholder="What should the follow-up design change or add?"
            value={description}
            onChange={(e) => setDescription(e.target.value)}
          />
          {error && <div className="text-danger">{error}</div>}
          <div className="flex gap-2">
            <Button size="sm" type="submit" disabled={busy}>
              {busy ? 'Creating…' : 'Create follow-up'}
            </Button>
            <Button size="sm" variant="secondary" type="button" onClick={() => setOpen(false)} disabled={busy}>
              Cancel
            </Button>
          </div>
        </form>
      )}
    </div>
  )
}
