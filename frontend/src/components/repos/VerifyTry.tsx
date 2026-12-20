import { useCallback, useEffect, useRef, useState } from 'react'
import { api, type VerifyTryResult } from '../../api/client'
import { Badge, Button, type BadgeTone } from '../ui'

const POLL_MS = 2000

const STATUS: Record<string, { label: string; tone: BadgeTone }> = {
  pass: { label: 'Pass', tone: 'success' },
  fail: { label: 'Fail', tone: 'danger' },
  timeout: { label: 'Timed out', tone: 'warning' },
  error: { label: 'Error', tone: 'danger' },
}

export function formatDuration(ms: number): string {
  const s = Math.round(ms / 1000)
  if (s < 60) return `${(ms / 1000).toFixed(1)}s`
  return `${Math.floor(s / 60)}m ${s % 60}s`
}

/**
 * "Try it" for the repo Verify command: runs the field's current value once in
 * a throwaway worktree (POST /repos/{id}/verify/try) and polls for the result.
 */
export default function VerifyTry({ repoId, command, timeout }: { repoId: string; command: string; timeout: string }) {
  const [result, setResult] = useState<VerifyTryResult | null>(null)
  const [error, setError] = useState<string | null>(null)
  const [note, setNote] = useState<string | null>(null)
  const timer = useRef<ReturnType<typeof setTimeout> | null>(null)
  const alive = useRef(true)

  const stopPolling = useCallback(() => {
    if (timer.current) clearTimeout(timer.current)
    timer.current = null
  }, [])

  const poll = useCallback(() => {
    stopPolling()
    timer.current = setTimeout(async () => {
      try {
        const r = await api.repos.getVerifyTry(repoId)
        if (!alive.current) return
        setResult(r)
        if (r.status === 'running') poll()
      } catch (e) {
        if (!alive.current) return
        setError(e instanceof Error ? e.message : 'Failed to read the try result')
        setResult(null)
      }
    }, POLL_MS)
  }, [repoId, stopPolling])

  // Resume an in-flight try (e.g. the form was closed and reopened), and clean
  // up on unmount / repo change.
  useEffect(() => {
    alive.current = true
    setResult(null)
    setError(null)
    setNote(null)
    api.repos
      .getVerifyTry(repoId)
      .then((r) => {
        if (!alive.current) return
        if (r.status === 'running') {
          setResult(r)
          poll()
        }
      })
      .catch(() => {})
    return () => {
      alive.current = false
      stopPolling()
    }
  }, [repoId, poll, stopPolling])

  const running = result?.status === 'running'

  async function start() {
    setError(null)
    setNote(null)
    const body: { command: string; timeout_seconds?: number } = { command: command.trim() }
    const secs = Number(timeout)
    if (timeout.trim() !== '' && Number.isInteger(secs) && secs >= 1 && secs <= 3600) body.timeout_seconds = secs
    try {
      const r = await api.repos.tryVerify(repoId, body)
      if (!alive.current) return
      setResult(r)
      poll()
    } catch (e) {
      if (!alive.current) return
      const msg = e instanceof Error ? e.message : 'Failed to start the try'
      if (msg.includes('already running')) {
        setNote('A try is already running for this repo.')
        setResult({ status: 'running' } as VerifyTryResult)
        poll()
      } else {
        setError(msg)
      }
    }
  }

  const meta = result ? STATUS[result.status] : undefined

  return (
    <div className="flex flex-col gap-2">
      <div className="flex flex-wrap items-center gap-2">
        <Button
          size="sm"
          aria-label="Try verify command"
          onClick={start}
          disabled={command.trim() === '' || running}
          loading={running}
        >
          {running ? 'Running…' : 'Try it'}
        </Button>
        <span className="text-xs text-fg-subtle">
          Runs the command above once on a clean checkout of the default branch. Nothing is saved.
        </span>
      </div>
      {note && <span className="text-xs text-fg-muted">{note}</span>}
      {error && (
        <span role="alert" className="text-xs text-danger">
          {error}
        </span>
      )}
      {result && meta && (
        <div className="flex flex-col gap-1.5" data-testid="verify-try-result">
          <div className="flex flex-wrap items-center gap-2 text-xs text-fg-muted">
            <Badge tone={meta.tone}>{meta.label}</Badge>
            <span>{formatDuration(result.duration_ms)}</span>
            {result.exit_code != null && <span>exit code {result.exit_code}</span>}
          </div>
          {result.output_tail && (
            <details>
              <summary className="cursor-pointer text-xs text-fg-muted">
                Output{result.truncated ? ' (tail)' : ''}
              </summary>
              <pre className="mt-1 max-h-64 overflow-auto rounded border border-border bg-surface-sunken p-2 text-xs font-mono whitespace-pre-wrap">
                {result.output_tail}
              </pre>
            </details>
          )}
        </div>
      )}
    </div>
  )
}
