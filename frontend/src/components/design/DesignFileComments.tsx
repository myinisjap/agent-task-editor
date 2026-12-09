import { useState } from 'react'
import type { DiffComment } from '../../lib/diffComments'

interface Props {
  path: string
  revisionId: string
  revNumber: number
  // Comments for this path on any revision (open and resolved).
  comments: DiffComment[]
  // revision id -> revision number, for labelling comments from other revisions.
  revNumbers: Map<string, number>
  onAdd: (c: DiffComment) => void
  onRemove: (id: string) => void
  onReopen: (id: string) => void
}

// DesignFileComments: whole-file comments for a design artifact (the primary
// comment UI for html and images), plus a list of line comments left on other
// revisions of the file.
export default function DesignFileComments({ path, revisionId, revNumber, comments, revNumbers, onAdd, onRemove, onReopen }: Props) {
  const [text, setText] = useState('')
  // Line comments on the current revision render inline in the source view.
  const listed = comments.filter((c) => c.startLine === 0 || c.designRevisionId !== revisionId)
  const submit = () => {
    const body = text.trim()
    if (!body) return
    onAdd({
      id: crypto.randomUUID(),
      filePath: path,
      side: 'new',
      startLine: 0,
      endLine: 0,
      quotedText: '',
      comment: body,
      status: 'open',
      designRevisionId: revisionId,
      artifactPath: path,
    })
    setText('')
  }
  const label = (c: DiffComment) => {
    const n = c.designRevisionId ? revNumbers.get(c.designRevisionId) : undefined
    const rev = n !== undefined ? `rev ${n}` : 'rev ?'
    if (c.startLine === 0) return c.designRevisionId === revisionId ? 'Whole file' : `${rev}, whole file`
    return `${rev}, ${c.startLine === c.endLine ? `line ${c.startLine}` : `lines ${c.startLine}-${c.endLine}`}`
  }
  return (
    <section aria-label="File comments" className="border-t border-border p-3 space-y-2 text-xs">
      <h4 className="text-[10px] uppercase tracking-wide text-fg-muted">Comments on this file (rev {revNumber})</h4>
      {listed.map((c) => (
        <div key={c.id} className="border border-border rounded p-2 flex items-start gap-2">
          <div className="flex-1 min-w-0">
            <div className="text-fg-muted">
              {label(c)} · {c.status === 'resolved' ? 'resolved' : 'open'}
            </div>
            <p className="text-fg whitespace-pre-wrap">{c.comment}</p>
            {c.status === 'resolved' && c.resolutionNote && <p className="text-fg-muted">{c.resolutionNote}</p>}
          </div>
          {c.status === 'resolved' && (
            <button type="button" className="text-fg-muted hover:text-fg" onClick={() => onReopen(c.id)}>
              Reopen
            </button>
          )}
          <button type="button" className="text-fg-muted hover:text-danger" onClick={() => onRemove(c.id)}>
            Delete
          </button>
        </div>
      ))}
      <textarea
        aria-label="Comment on this file"
        value={text}
        onChange={(e) => setText(e.target.value)}
        rows={2}
        placeholder="Comment on the whole file…"
        className="w-full border border-border rounded bg-surface p-1.5 text-fg"
      />
      <button
        type="button"
        onClick={submit}
        disabled={!text.trim()}
        className="px-2 py-1 rounded bg-surface-raised text-fg disabled:opacity-50"
      >
        Comment
      </button>
    </section>
  )
}
