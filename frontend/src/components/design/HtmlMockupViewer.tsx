import { useEffect, useMemo, useRef, useState } from 'react'
import { api } from '../../api/client'
import { IFRAME_SANDBOX, VIEWPORTS, fitScale, injectCsp, newTabDocument } from './htmlSandbox'

const FRAME_H = 720

interface Props {
  taskId: string
  revNumber: number
  path: string
}

export default function HtmlMockupViewer({ taskId, revNumber, path }: Props) {
  const [html, setHtml] = useState<string | null>(null)
  const [error, setError] = useState<string | null>(null)
  const [width, setWidth] = useState<number>(VIEWPORTS[0].width)
  const [fit, setFit] = useState(true)
  const [containerWidth, setContainerWidth] = useState(0)
  const ref = useRef<HTMLDivElement>(null)

  useEffect(() => {
    setHtml(null)
    setError(null)
    let cancelled = false
    api.design
      .fetchFileText(taskId, revNumber, path)
      .then((t) => !cancelled && setHtml(t))
      .catch((e: Error) => !cancelled && setError(e.message))
    return () => {
      cancelled = true
    }
  }, [taskId, revNumber, path])

  useEffect(() => {
    const el = ref.current
    if (!el) return
    setContainerWidth(el.clientWidth)
    if (typeof ResizeObserver === 'undefined') return
    const ro = new ResizeObserver(() => setContainerWidth(el.clientWidth))
    ro.observe(el)
    return () => ro.disconnect()
  }, [])

  const srcDoc = useMemo(() => (html === null ? undefined : injectCsp(html)), [html])
  const scale = fit ? fitScale(containerWidth, width) : 1

  const openInNewTab = () => {
    if (html === null) return
    const url = URL.createObjectURL(new Blob([newTabDocument(html)], { type: 'text/html' }))
    window.open(url, '_blank', 'noopener,noreferrer')
    setTimeout(() => URL.revokeObjectURL(url), 60_000)
  }

  const btn = (on: boolean) =>
    `px-2 py-0.5 rounded ${on ? 'bg-surface-raised text-fg' : 'text-fg-muted hover:text-fg'}`

  return (
    <div>
      <div className="flex items-center gap-2 border-b border-border px-3 py-1.5 text-xs">
        <div role="group" aria-label="Viewport" className="flex gap-1">
          {VIEWPORTS.map((v) => (
            <button
              key={v.label}
              type="button"
              aria-pressed={width === v.width}
              onClick={() => setWidth(v.width)}
              className={btn(width === v.width)}
            >
              {v.label} {v.width}
            </button>
          ))}
        </div>
        <button type="button" aria-pressed={fit} onClick={() => setFit((f) => !f)} className={btn(fit)}>
          Zoom to fit
        </button>
        <button
          type="button"
          disabled={html === null}
          onClick={openInNewTab}
          className="ml-auto px-2 py-0.5 rounded text-fg-muted hover:text-fg disabled:opacity-50"
        >
          Open in new tab
        </button>
      </div>
      <div ref={ref} className={`p-3 ${fit ? 'overflow-hidden' : 'overflow-x-auto'}`}>
        {error ? (
          <p className="text-sm text-danger">{error}</p>
        ) : html === null ? (
          <p className="text-xs text-fg-muted">Loading…</p>
        ) : (
          <div style={{ width: width * scale, height: FRAME_H * scale, overflow: 'hidden' }}>
            <iframe
              title={path}
              sandbox={IFRAME_SANDBOX}
              srcDoc={srcDoc}
              style={{
                width,
                height: FRAME_H,
                border: 0,
                transform: `scale(${scale})`,
                transformOrigin: '0 0',
                background: '#fff',
              }}
            />
          </div>
        )}
      </div>
      <p className="text-[11px] text-fg-muted border-t border-border px-3 py-1.5">
        Rendered in a sandboxed frame (scripts only, opaque origin, no network).
      </p>
    </div>
  )
}
