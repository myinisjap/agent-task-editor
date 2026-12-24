import { X } from 'lucide-react'
import Icon from '../ui/Icon'
import { useEffect, useState } from 'react'
import { Link } from 'react-router-dom'
import { wsClient } from '../../api/ws'
import { useHealthStore } from '../../stores/health'
import { signInHref } from '../../lib/providerLogin'
import { pausedSignature, readBannerDismissed, writeBannerDismissed } from '../../lib/healthTiers'

const PROVIDER_LABELS: Record<string, string> = {
  claude: 'Claude',
  codex_cli: 'Codex',
  qwen_code: 'Qwen',
  opencode: 'opencode',
  antigravity: 'Antigravity',
}

/** Friendly provider name for the banner, falling back to the raw kind. */
export function providerLabel(provider: string): string {
  return PROVIDER_LABELS[provider] ?? provider
}

// The app's only banner (tier 1, "blocking"): shown while the provider circuit
// breaker has paused dispatch for a provider. One slim line with the fix
// action; dismissible for the session, and it reappears when the paused set
// changes. Other health problems are a counted dot, never a banner. Health
// polling lives in useHealthPolling(); this refetches on provider.pause_changed
// so it appears and clears without a reload.
export default function ProviderPausedBanner() {
  const paused = useHealthStore((s) => s.paused)
  const fetchHealth = useHealthStore((s) => s.fetch)
  const resume = useHealthStore((s) => s.resume)
  const [resuming, setResuming] = useState(false)
  const [dismissedSig, setDismissedSig] = useState<string | null>(readBannerDismissed)
  const [detailsOpen, setDetailsOpen] = useState(false)

  useEffect(() => {
    return wsClient.on((event) => {
      if (event.type === 'provider.pause_changed') fetchHealth()
    })
  }, [fetchHealth])

  if (paused.length === 0) return null
  const sig = pausedSignature(paused)
  if (dismissedSig === sig) return null

  const accountName = (p: (typeof paused)[number]) =>
    `${providerLabel(p.provider)} (${p.shared_login ? 'server login' : p.account_label})`
  const names = paused.map(accountName).join(', ')
  const title =
    paused.length === 1
      ? `${names} isn't logged in — dispatch paused.`
      : `${names} aren't logged in — dispatch paused.`
  const sharedLogin = paused.find((p) => p.shared_login)
  const keyAccount = paused.find((p) => !p.shared_login)

  const onResume = async (p: (typeof paused)[number]) => {
    setResuming(true)
    try {
      await resume(p.provider, p.account)
    } finally {
      setResuming(false)
    }
  }

  const dismiss = () => {
    writeBannerDismissed(sig)
    setDismissedSig(sig)
  }

  const waitText = 'Queued tasks wait; dispatch resumes when the login or provider config changes.'

  return (
    <div role="alert" data-testid="provider-paused-banner" className="border-b px-3 py-1.5 text-xs bg-red-900/40 border-red-700 text-red-200">
      <div className="flex items-center gap-x-2">
        <span className="min-w-0 truncate font-medium">{title}</span>
        <span className="hidden md:inline">
          {waitText}
          {paused.map((p) => (p.hint ? ` ${accountName(p)}: ${p.hint}` : ''))}
        </span>
        <button
          type="button"
          onClick={() => setDetailsOpen((v) => !v)}
          aria-expanded={detailsOpen}
          className="md:hidden shrink-0 underline"
        >
          Details
        </button>
        <span className="ml-auto flex shrink-0 items-center gap-2">
          {paused.map((p) => (
            <button
              key={p.account}
              type="button"
              data-testid={`resume-${p.account}`}
              onClick={() => void onResume(p)}
              disabled={resuming}
              className="rounded border border-red-500 px-2 py-0.5 font-medium hover:bg-red-800/50 disabled:opacity-50"
            >
              {paused.length === 1 ? 'Resume' : `Resume ${accountName(p)}`}
            </button>
          ))}
          {sharedLogin && (
            <Link to={signInHref(sharedLogin.provider)} className="underline font-medium whitespace-nowrap">
              Sign in
            </Link>
          )}
          {keyAccount && (
            <Link to="/settings/providers" className="underline font-medium whitespace-nowrap">
              Provider configs
            </Link>
          )}
          <Link to="/settings/health" className="underline font-medium whitespace-nowrap">
            View health →
          </Link>
          <button type="button" onClick={dismiss} aria-label="Dismiss for this session" className="px-1 hover:text-white">
            <Icon icon={X} size="md" />
          </button>
        </span>
      </div>
      {detailsOpen && (
        <div className="md:hidden mt-1">
          {waitText}
          {paused.map((p) => (
            <div key={p.account}>
              {accountName(p)}: {p.reason}. {p.hint}
            </div>
          ))}
        </div>
      )}
    </div>
  )
}
