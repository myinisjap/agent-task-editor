import { Link } from 'react-router-dom'
import { Button } from '../ui'
import { providerLabel } from '../shared/ProviderPausedBanner'
import { supportsCliLogin } from '../../lib/providerLogin'
import type { GlobalCostStatus, UsageLimitHold } from '../../api/client'
import type { StopItem } from '../../lib/workStopped'

type Props = {
  items: StopItem[]
  allStopped: boolean
  onResume: (provider: string, account: string) => void
  onSignIn: (provider: string) => void
  onUseKey: (provider: string) => void
}

function ago(iso: string, now = Date.now()): string {
  const mins = Math.max(0, Math.round((now - new Date(iso).getTime()) / 60000))
  if (mins < 1) return 'just now'
  if (mins < 60) return `${mins} min ago`
  const h = Math.round(mins / 60)
  if (h < 48) return `${h} h ago`
  return `${Math.round(h / 24)} d ago`
}

const usd = (n: number) => `$${n.toFixed(2)}`

function capText(c: GlobalCostStatus): string {
  const monthly = c.tripped_reason === 'monthly'
  const period = monthly ? 'Monthly' : 'Daily'
  const spent = monthly ? c.monthly_spent_usd : c.daily_spent_usd
  const limit = monthly ? c.monthly_limit_usd : c.daily_limit_usd
  return `${period} spend cap reached — ${usd(spent)} spent of ${usd(limit)} limit`
}

function holdText(h: UsageLimitHold): string {
  const names = h.provider_config_names.join(', ') || h.pool
  const what = h.kind === 'credits'
    ? `monthly credit limit (${usd(h.spent_usd)} / ${usd(h.limit_usd)})`
    : 'usage limit'
  const when = h.resets_at
    ? `resets ${new Date(h.resets_at).toLocaleString()}`
    : 'reset time unknown; checking automatically'
  return `${names} is at its ${what} — ${when}`
}

/** "Work is stopped because…" card at the top of the Health page. */
export default function WorkStoppedCard({ items, allStopped, onResume, onSignIn, onUseKey }: Props) {
  if (items.length === 0) return null
  return (
    <div
      data-testid="work-stopped"
      role="alert"
      className="mb-4 rounded-xl border border-red-700 bg-red-900/30 p-4 text-sm text-red-100"
    >
      <div className="font-semibold">
        {allStopped ? 'Work is stopped because…' : 'Some work is held up because…'}
      </div>
      <ul className="mt-2 flex flex-col gap-3">
        {items.map((it) => {
          if (it.kind === 'spend_cap') {
            return (
              <li key="spend_cap" data-testid="stop-spend-cap">
                <div>{capText(it.cost)}</div>
                <div className="text-xs text-red-200/80">
                  No new runs start until the cap resets or is raised.{' '}
                  <Link to="/dashboard/usage" className="underline">Open Usage</Link>
                </div>
              </li>
            )
          }
          if (it.kind === 'paused') {
            const p = it.paused.provider
            const acct = it.paused.account
            const label = `${providerLabel(p)} (${it.paused.shared_login ? 'server login' : it.paused.account_label})`
            return (
              <li key={`paused-${acct}`} data-testid={`stop-paused-${acct}`}>
                <div>
                  {label} is paused: {it.paused.reason} (since {ago(it.paused.paused_at)})
                </div>
                {it.paused.hint && <div className="text-xs text-red-200/80">{it.paused.hint}</div>}
                {it.partial && (
                  <div className="text-xs text-red-200/80">Tasks for {label} agents wait in their column; other providers keep running.</div>
                )}
                <div className="mt-1.5 flex flex-wrap gap-2">
                  <Button size="sm" variant="primary" data-testid={`resume-${acct}`} onClick={() => onResume(p, acct)}>Resume</Button>
                  {it.paused.shared_login && supportsCliLogin(p)
                    ? <Button size="sm" data-testid={`stop-signin-${p}`} onClick={() => onSignIn(p)}>Sign in</Button>
                    : <Button size="sm" data-testid={`stop-apikey-${acct}`} onClick={() => onUseKey(p)}>Use API key</Button>}
                </div>
              </li>
            )
          }
          return (
            <li key={`limit-${it.hold.pool}-${it.hold.kind}`} data-testid="stop-usage-limit">
              <div>{holdText(it.hold)}</div>
              <div className="text-xs text-red-200/80">Tasks for agents using this account wait in their column.</div>
            </li>
          )
        })}
      </ul>
    </div>
  )
}
