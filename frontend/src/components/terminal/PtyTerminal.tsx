import { useEffect, useRef, useState } from 'react'
import { Terminal } from '@xterm/xterm'
import { FitAddon } from '@xterm/addon-fit'
import { WebLinksAddon } from '@xterm/addon-web-links'
import '@xterm/xterm/css/xterm.css'
import TerminalKeyBar from '../chat/TerminalKeyBar'
import { toControlChar } from '../../lib/termKeys'
import { looksLikePrompt } from '../../lib/termFont'

type Props = {
  /** Resolves the full ws(s):// URL (including any ticket) for one connection. */
  url: () => Promise<string>
  /** Text frame hook; return true when the frame was consumed (not printed). */
  onTextFrame?: (s: string) => boolean
  onOpen?: () => void
  /** `opened` is false when the socket closed without ever opening. */
  onClose?: (ev: CloseEvent, opened: boolean) => void
  /** Decoded output chunks, for callers that want to scan for links. */
  onOutput?: (chunk: string) => void
}

// A single-shot PTY terminal over a WebSocket (no auto-reconnect). Used by the
// provider login modal; the chat page has its own richer TerminalView.
export default function PtyTerminal({ url, onTextFrame, onOpen, onClose, onOutput }: Props) {
  const containerRef = useRef<HTMLDivElement>(null)
  const sendRef = useRef<(data: string) => void>(() => {})
  const focusRef = useRef<() => void>(() => {})
  const ctrlRef = useRef(false)
  const [ctrlArmed, setCtrlArmed] = useState(false)
  const [promptLike, setPromptLike] = useState(false)
  // Latest callbacks, so the effect doesn't need to re-run when they change.
  const cb = useRef({ url, onTextFrame, onOpen, onClose, onOutput })
  cb.current = { url, onTextFrame, onOpen, onClose, onOutput }

  useEffect(() => {
    const container = containerRef.current
    if (!container) return

    const term = new Terminal({
      fontFamily: 'ui-monospace, SFMono-Regular, Menlo, monospace',
      fontSize: window.innerWidth < 768 ? 12 : 14,
      theme: { background: '#0f172a' },
      cursorBlink: true,
    })
    const fit = new FitAddon()
    term.loadAddon(fit)
    // Sign-in URLs are long and wrap across rows; the addon joins wrapped lines.
    term.loadAddon(new WebLinksAddon((_e, uri) => { window.open(uri, '_blank', 'noopener,noreferrer') }))
    term.open(container)

    term.onSelectionChange(() => {
      const sel = term.getSelection()
      if (sel) navigator.clipboard?.writeText(sel).catch(() => {})
    })

    let ws: WebSocket | null = null
    let closedByUs = false
    let opened = false
    let keepAliveTimer: ReturnType<typeof setInterval> | null = null
    const encoder = new TextEncoder()
    const decoder = new TextDecoder()

    function sendResize() {
      // Text frame (not binary) so the backend can tell it from keystrokes.
      if (ws?.readyState === WebSocket.OPEN) ws.send(`\x00resize:${term.cols},${term.rows}`)
    }
    function refit() {
      try {
        fit.fit()
        sendResize()
      } catch { /* not laid out yet */ }
    }
    requestAnimationFrame(() => {
      refit()
      requestAnimationFrame(refit)
    })

    async function connect() {
      const target = await cb.current.url()
      if (closedByUs) return
      ws = new WebSocket(target)
      ws.binaryType = 'arraybuffer'
      ws.onopen = () => {
        opened = true
        sendResize()
        keepAliveTimer = setInterval(sendResize, 30000)
        cb.current.onOpen?.()
      }
      ws.onmessage = (e) => {
        if (typeof e.data === 'string') {
          if (cb.current.onTextFrame?.(e.data)) return
          term.write(e.data)
          cb.current.onOutput?.(e.data)
        } else {
          const bytes = new Uint8Array(e.data)
          term.write(bytes)
          if (cb.current.onOutput) cb.current.onOutput(decoder.decode(bytes, { stream: true }))
        }
      }
      ws.onclose = (ev) => {
        if (keepAliveTimer) { clearInterval(keepAliveTimer); keepAliveTimer = null }
        if (closedByUs) return
        cb.current.onClose?.(ev, opened)
      }
    }
    void connect()

    function send(data: string) {
      if (ws?.readyState === WebSocket.OPEN) ws.send(encoder.encode(data))
    }
    sendRef.current = send
    focusRef.current = () => term.focus()

    term.onData((data) => {
      if (ctrlRef.current) {
        ctrlRef.current = false
        setCtrlArmed(false)
        const ctrl = toControlChar(data)
        if (ctrl !== null) { send(ctrl); return }
      }
      send(data)
    })

    const d2 = term.onWriteParsed(() => {
      const b = term.buffer.active
      for (let i = b.baseY + term.rows - 1; i >= b.baseY; i--) {
        const text = b.getLine(i)?.translateToString(true) ?? ''
        if (text.trim()) { setPromptLike(looksLikePrompt(text)); return }
      }
      setPromptLike(false)
    })

    const ro = new ResizeObserver(refit)
    ro.observe(container)
    const focus = () => term.focus()
    container.addEventListener('click', focus)
    const vv = window.visualViewport
    vv?.addEventListener('resize', refit)

    return () => {
      closedByUs = true
      sendRef.current = () => {}
      focusRef.current = () => {}
      if (keepAliveTimer) clearInterval(keepAliveTimer)
      ro.disconnect()
      container.removeEventListener('click', focus)
      vv?.removeEventListener('resize', refit)
      d2.dispose()
      ws?.close()
      term.dispose()
    }
  }, [])

  return (
    <div className="flex flex-col min-h-0 flex-1">
      <div
        ref={containerRef}
        data-testid="pty-terminal"
        className="flex-1 min-h-[16rem] bg-surface-raised p-3 touch-none md:touch-manipulation"
      />
      <div className="md:hidden">
        <TerminalKeyBar
          onKey={(seq) => { sendRef.current(seq); focusRef.current() }}
          onToggleCtrl={() => { ctrlRef.current = !ctrlRef.current; setCtrlArmed(ctrlRef.current); focusRef.current() }}
          ctrlArmed={ctrlArmed}
          promptLike={promptLike}
        />
      </div>
    </div>
  )
}
