import { Fragment, useEffect, useMemo, useState, type ReactNode } from 'react'
import ReactMarkdown from 'react-markdown'
import remarkGfm from 'remark-gfm'
import { api, type DesignArtifact } from '../../api/client'
import { headingOutline, sourceAsFileDiff } from './designFiles'
import FileDiffViewer from '../diff/FileDiffViewer'
import DesignFileComments from './DesignFileComments'
import type { DiffComment } from '../../lib/diffComments'
import { parseDiff, type FileDiff } from '../../lib/parseDiff'
import HtmlMockupViewer from './HtmlMockupViewer'

type Mode = 'rendered' | 'source' | 'changes'

function Markdown({ text }: { text: string }) {
  // Heading ids come from headingOutline keyed by source line, so they match
  // the outline links and stay stable across re-renders.
  const idByLine = new Map(headingOutline(text).map((o) => [o.line, o.id]))
  const heading = (Tag: 'h1' | 'h2' | 'h3', cls: string) =>
    ({ node, children }: { node?: { position?: { start: { line: number } } }; children?: ReactNode }) => (
      <Tag id={idByLine.get(node?.position?.start.line ?? -1)} className={cls}>{children}</Tag>
    )
  return (
    <div className="text-sm text-fg space-y-3 [&_table]:border-collapse [&_th]:border [&_td]:border [&_th]:border-border [&_td]:border-border [&_th]:px-2 [&_td]:px-2 [&_ul]:list-disc [&_ul]:pl-5 [&_ol]:list-decimal [&_ol]:pl-5 [&_code]:font-mono [&_code]:text-xs [&_pre]:overflow-x-auto [&_a]:text-accent-fg">
      <ReactMarkdown
        remarkPlugins={[remarkGfm]}
        components={{
          h1: heading('h1', 'text-xl font-semibold'),
          h2: heading('h2', 'text-lg font-semibold'),
          h3: heading('h3', 'text-base font-semibold'),
        }}
      >
        {text}
      </ReactMarkdown>
    </div>
  )
}

interface Props {
  taskId: string
  revNumber: number
  artifact: DesignArtifact
  revisionId: string
  comments: DiffComment[]
  revNumbers: Map<string, number>
  onAddComment: (c: DiffComment) => void
  onRemoveComment: (id: string) => void
  onReopenComment: (id: string) => void
  compareRev: number | null
  compareArtifact?: DesignArtifact
}

export default function DesignViewer({ taskId, revNumber, artifact, compareRev, compareArtifact, revisionId, comments, revNumbers, onAddComment, onRemoveComment, onReopenComment }: Props) {
  const [text, setText] = useState<string | null>(null)
  const [imgUrl, setImgUrl] = useState<string | null>(null)
  const [error, setError] = useState<string | null>(null)
  const [mode, setMode] = useState<Mode>('rendered')
  const [diffFiles, setDiffFiles] = useState<FileDiff[] | null>(null)
  const [diffError, setDiffError] = useState<string | null>(null)
  const { path, kind } = artifact

  useEffect(() => {
    setText(null)
    setImgUrl(null)
    setError(null)
    if (kind === 'html') return
    let cancelled = false
    let url: string | null = null
    if (kind === 'image') {
      api.design
        .fetchFileBlob(taskId, revNumber, path)
        .then((b) => {
          if (cancelled) return
          url = URL.createObjectURL(b)
          setImgUrl(url)
        })
        .catch((e: Error) => !cancelled && setError(e.message))
    } else {
      api.design
        .fetchFileText(taskId, revNumber, path)
        .then((t) => !cancelled && setText(t))
        .catch((e: Error) => !cancelled && setError(e.message))
    }
    return () => {
      cancelled = true
      if (url) URL.revokeObjectURL(url)
    }
  }, [taskId, revNumber, path, kind])

  useEffect(() => {
    if (mode === 'changes' && (compareRev === null || kind === 'image')) setMode('rendered')
  }, [mode, compareRev, kind])

  useEffect(() => {
    setDiffFiles(null)
    setDiffError(null)
    if (mode !== 'changes' || compareRev === null || kind !== 'markdown') return
    let cancelled = false
    api.design
      .diff(taskId, compareRev, revNumber)
      .then((res) => {
        if (cancelled) return
        setDiffFiles(parseDiff(res.diff).filter((f) => f.newPath === path || f.oldPath === path))
      })
      .catch((e: Error) => !cancelled && setDiffError(e.message))
    return () => {
      cancelled = true
    }
  }, [taskId, revNumber, compareRev, path, kind, mode])

  const outline = useMemo(() => (kind === 'markdown' && text ? headingOutline(text) : []), [kind, text])

  let body: ReactNode
  if (kind === 'html' && mode === 'changes' && compareRev !== null) {
    body = (
      <div className="grid grid-cols-1 lg:grid-cols-2 gap-3">
        <div className="min-w-0">
          <p className="text-xs text-fg-muted mb-1">Rev {compareRev}</p>
          {compareArtifact ? (
            <HtmlMockupViewer key={`${compareRev}:${path}`} taskId={taskId} revNumber={compareRev} path={path} />
          ) : (
            <p className="text-sm text-fg-muted border border-border rounded p-4">Not in rev {compareRev}</p>
          )}
        </div>
        <div className="min-w-0">
          <p className="text-xs text-fg-muted mb-1">Rev {revNumber} (current)</p>
          <HtmlMockupViewer key={`${revNumber}:${path}`} taskId={taskId} revNumber={revNumber} path={path} />
        </div>
      </div>
    )
  } else if (kind === 'html') {
    body = <HtmlMockupViewer key={`${revNumber}:${path}`} taskId={taskId} revNumber={revNumber} path={path} />
  } else if (kind === 'markdown' && mode === 'changes') {
    body = diffError ? (
      <p className="text-sm text-danger">{diffError}</p>
    ) : (
      <FileDiffViewer files={diffFiles ?? []} loading={diffFiles === null} />
    )
  } else if (error) {
    body = <p className="text-sm text-danger">{error}</p>
  } else if (kind === 'image') {
    body = imgUrl ? <img src={imgUrl} alt={path} className="max-w-full" /> : <p className="text-xs text-fg-muted">Loading…</p>
  } else if (text === null) {
    body = <p className="text-xs text-fg-muted">Loading…</p>
  } else if (kind === 'markdown' && mode === 'rendered') {
    body = (
      <div className="flex flex-col lg:flex-row gap-4">
        <div className="flex-1 min-w-0"><Markdown text={text} /></div>
        {outline.length > 0 && (
          <nav aria-label="Outline" className="lg:w-48 shrink-0 text-xs">
            {outline.map((o) => (
              <a
                key={o.id}
                href={`#${o.id}`}
                style={{ paddingLeft: (o.level - 1) * 8 }}
                className="block truncate py-0.5 text-fg-muted hover:text-fg"
                onClick={(e) => {
                  e.preventDefault()
                  document.getElementById(o.id)?.scrollIntoView?.({ behavior: 'smooth' })
                }}
              >
                {o.text}
              </a>
            ))}
          </nav>
        )}
      </div>
    )
  } else {
    const stamp = (c: DiffComment): DiffComment => ({ ...c, side: 'new', filePath: path, artifactPath: path, designRevisionId: revisionId })
    body = (
      <FileDiffViewer
        files={[sourceAsFileDiff(path, text)]}
        comments={comments.filter((c) => c.designRevisionId === revisionId && c.startLine > 0)}
        draftScope={`design:${taskId}:${revisionId}`}
        onAddComment={(c) => onAddComment(stamp(c))}
        onRemoveComment={onRemoveComment}
        onReopenComment={onReopenComment}
      />
    )
  }

  return (
    <div className="flex-1 min-w-0 border border-border rounded bg-surface">
      <div className="flex items-center gap-2 border-b border-border px-3 py-1.5 text-xs">
        <span className="font-mono text-fg truncate">{path}</span>
        {kind !== 'image' && (
          <div role="group" aria-label="View mode" className="ml-auto flex gap-1">
            {(kind === 'markdown' ? (['rendered', 'source', 'changes'] as const) : (['rendered', 'changes'] as const)).map((m) => (
              <Fragment key={m}>
                <button
                  type="button"
                  aria-pressed={mode === m}
                  disabled={m === 'changes' && compareRev === null}
                  title={m === 'changes' && compareRev === null ? 'Pick a revision in “Compare with” to see changes' : undefined}
                  onClick={() => setMode(m)}
                  className={`px-2 py-0.5 rounded disabled:opacity-50 ${mode === m ? 'bg-surface-raised text-fg' : 'text-fg-muted hover:text-fg'}`}
                >
                  {m === 'rendered' ? (kind === 'html' ? 'Preview' : 'Rendered') : m === 'source' ? 'Source' : 'Changes'}
                </button>
              </Fragment>
            ))}
          </div>
        )}
      </div>
      <div className={kind === 'html' ? '' : 'p-3'}>{body}</div>
      <DesignFileComments
        path={path}
        revisionId={revisionId}
        revNumber={revNumber}
        comments={comments}
        revNumbers={revNumbers}
        onAdd={onAddComment}
        onRemove={onRemoveComment}
        onReopen={onReopenComment}
      />
    </div>
  )
}
