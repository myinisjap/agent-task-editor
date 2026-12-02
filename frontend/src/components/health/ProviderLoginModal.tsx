import { useCallback, useEffect, useRef, useState } from 'react'
import ModalShell from '../shared/ModalShell'
import PtyTerminal from '../terminal/PtyTerminal'
import { Button } from '../ui'
import { api } from '../../api/client'
import { wsTicketParam } from '../../api/ws'
import { providerLabel } from '../shared/ProviderPausedBanner'
import { LOGIN_HELP, appendCapped, lastCompleteUrl, parseExitInfo } from '../../lib/providerLogin'

type Phase = 'connecting' | 'running' | 'success' | 'failed' | 'error'

// In-browser terminal for a provider CLI's login flow
// (GET /providers/{provider}/login). Closing it while the login is still
// running kills the process via DELETE.
export default function ProviderLoginModal({
  provider,
  onClose,
  onFinished,
  reauth,
}: {
  provider: string
  onClose: () => void
  onFinished: () => void
  reauth?: boolean
}) {
  const [phase, setPhase] = useState<Phase>('connecting')
  const [message, setMessage] = useState('')
  const [attempt, setAttempt] = useState(0)
  const [link, setLink] = useState<string | null>(null)
  const [already, setAlready] = useState(false)
  const bufRef = useRef('')
  const quietTimer = useRef<number | undefined>(undefined)
  const phaseRef = useRef<Phase>('connecting')
  const stoppedRef = useRef(false)
  const finishedRef = useRef(onFinished)
  finishedRef.current = onFinished

  const setPhaseBoth = (p: Phase) => { phaseRef.current = p; setPhase(p) }

  const stopIfRunning = useCallback(() => {
    if (stoppedRef.current) return
    if (phaseRef.current === 'connecting' || phaseRef.current === 'running') {
      stoppedRef.current = true
      api.providerLogin.stop(provider).catch(() => { /* 404 none / 403 not admin: nothing to do */ })
    }
  }, [provider])

  // Route changes unmount the modal without going through Close.
  useEffect(() => () => { stopIfRunning(); window.clearTimeout(quietTimer.current) }, [stopIfRunning])

  const url = useCallback(async () => {
    const proto = window.location.protocol === 'https:' ? 'wss:' : 'ws:'
    const base = import.meta.env.BASE_URL.replace(/\/$/, '')
    const ticket = await wsTicketParam()
    return `${proto}//${window.location.host}${base}/api/v1/providers/${encodeURIComponent(provider)}/login${ticket}${reauth ? `${ticket ? '&' : '?'}reauth=1` : ''}`
  }, [provider, reauth])

  const finish = (code: number, alreadySignedIn = false) => {
    if (code === 0) {
      setAlready(alreadySignedIn)
      setPhaseBoth('success')
    } else {
      setPhaseBoth('failed')
      setMessage(code === -1 ? 'Sign-in was cancelled or timed out.' : `Sign-in failed (exit code ${code}).`)
    }
    finishedRef.current()
  }

  const onTextFrame = (s: string) => {
    const info = parseExitInfo(s)
    if (info === null) return false
    finish(info.code, info.alreadySignedIn)
    return true
  }

  const onClosed = (ev: CloseEvent, opened: boolean) => {
    const p = phaseRef.current
    if (p === 'success' || p === 'failed') return
    const m = /^exit:(-?\d+)$/.exec(ev.reason ?? '')
    if (m) { finish(Number(m[1])); return }
    setPhaseBoth('error')
    setMessage(
      opened
        ? 'Connection lost. Reconnect to reattach; the login keeps running for about 30 seconds.'
        : "Couldn't connect to the login terminal (check the admin API token, proxy WebSocket support, and the server logs).",
    )
  }

  const onOutput = (chunk: string) => {
    bufRef.current = appendCapped(bufRef.current, chunk)
    const apply = (u: string | null) => { if (u) setLink((prev) => (prev === u ? prev : u)) }
    apply(lastCompleteUrl(bufRef.current))
    window.clearTimeout(quietTimer.current)
    quietTimer.current = window.setTimeout(() => apply(lastCompleteUrl(bufRef.current, true)), 500)
  }

  const close = () => {
    stopIfRunning()
    finishedRef.current()
    onClose()
  }

  const done = phase === 'success' || phase === 'failed'

  return (
    <ModalShell onClose={close} ariaLabel={`Sign in: ${providerLabel(provider)}`} className="w-full max-w-3xl max-h-[90vh] flex flex-col bg-surface-raised border border-border rounded-xl p-4 gap-3">
      <div className="flex items-center justify-between gap-3">
        <h2 className="text-base font-semibold text-fg">Sign in: {providerLabel(provider)}</h2>
        <Button size="sm" onClick={close}>Close</Button>
      </div>
      {LOGIN_HELP[provider] && <p className="text-sm text-fg-muted">{LOGIN_HELP[provider]}</p>}

      {link && !done && (
        <div className="flex flex-wrap items-center gap-2 text-sm">
          <a href={link} target="_blank" rel="noopener noreferrer" className="px-3 py-1.5 rounded-lg bg-accent text-on-accent">
            Open sign-in link
          </a>
          <Button size="sm" onClick={() => { void navigator.clipboard?.writeText(link).catch(() => {}) }}>Copy link</Button>
        </div>
      )}

      {phase === 'success' && (
        <div role="status" className="bg-green-900/30 border border-green-700 text-green-300 text-sm px-3 py-2 rounded-lg">
          {already ? 'Already signed in' : 'Signed in'}
        </div>
      )}
      {(phase === 'failed' || phase === 'error') && (
        <div role="alert" className="bg-red-900/40 border border-red-700 text-red-200 text-sm px-3 py-2 rounded-lg flex items-center justify-between gap-3">
          <span>{message}</span>
          {phase === 'error' && (
            <Button size="sm" onClick={() => { stoppedRef.current = false; setPhaseBoth('connecting'); setMessage(''); bufRef.current = ''; setLink(null); window.clearTimeout(quietTimer.current); setAttempt((n) => n + 1) }}>
              Reconnect
            </Button>
          )}
        </div>
      )}

      <PtyTerminal
        key={attempt}
        url={url}
        onOpen={() => { if (phaseRef.current === 'connecting') setPhaseBoth('running') }}
        onTextFrame={onTextFrame}
        onClose={onClosed}
        onOutput={onOutput}
      />
    </ModalShell>
  )
}
