import { useEffect, useState } from 'react'
import { api } from '../../api/client'

const CSP =
  `<meta http-equiv="Content-Security-Policy" content="default-src 'none'; style-src 'unsafe-inline'; script-src 'unsafe-inline'; img-src data:; font-src data:">`

export function withCsp(html: string): string {
  const m = /<head[^>]*>/i.exec(html)
  if (!m) return CSP + html
  const end = m.index + m[0].length
  return html.slice(0, end) + CSP + html.slice(end)
}

interface Props {
  taskId: string
  revNumber: number
  path: string
  title: string
}

// Renders a design HTML artifact in a sandboxed iframe (spec 7.4). Scripts may
// run, but never add allow-same-origin: the frame must stay an opaque origin.
export default function SandboxedHtml({ taskId, revNumber, path, title }: Props) {
  const [doc, setDoc] = useState<string | null>(null)
  const [error, setError] = useState<string | null>(null)

  useEffect(() => {
    setDoc(null)
    setError(null)
    let cancelled = false
    api.design
      .fetchFileText(taskId, revNumber, path)
      .then((t) => !cancelled && setDoc(withCsp(t)))
      .catch((e: Error) => !cancelled && setError(e.message))
    return () => {
      cancelled = true
    }
  }, [taskId, revNumber, path])

  if (error) return <p className="text-sm text-danger">{error}</p>
  if (doc === null) return <p className="text-xs text-fg-muted">Loading…</p>
  return (
    <iframe
      sandbox="allow-scripts"
      srcDoc={doc}
      title={title}
      className="w-full h-[600px] bg-white border border-border rounded"
    />
  )
}
