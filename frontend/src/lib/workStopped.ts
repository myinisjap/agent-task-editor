import type { GlobalCostStatus, PausedProvider, UsageLimitHold } from '../api/client'

export type StopItem =
  | { kind: 'spend_cap'; cost: GlobalCostStatus }
  | { kind: 'paused'; paused: PausedProvider; /** Other in-use providers keep working. */ partial: boolean }
  | { kind: 'usage_limit'; hold: UsageLimitHold }

export type StopInput = {
  globalCost?: GlobalCostStatus
  paused: PausedProvider[]
  usageLimits: UsageLimitHold[]
  inUseProviders: string[]
}

/**
 * Why work is stopped or held up. allStopped is true when the spend cap is
 * tripped (nothing new starts) or every in-use provider is paused; otherwise
 * the items only hold up the work that uses those providers/accounts.
 * Usage limits are per account, so on their own they never mean "all stopped".
 */
export function stopReasons(s: StopInput): { items: StopItem[]; allStopped: boolean } {
  const capped = !!s.globalCost?.tripped
  // A kind counts as fully stopped only when its shared server login is paused
  // (every credential-less config is stopped). Paused own-key accounts leave
  // other accounts of the kind working, so they only hold some work up.
  const pausedKinds = new Set(s.paused.filter((p) => p.shared_login).map((p) => p.provider))
  const allPaused = s.inUseProviders.length > 0 && s.inUseProviders.every((p) => pausedKinds.has(p))
  const allStopped = capped || allPaused
  const items: StopItem[] = []
  if (capped && s.globalCost) items.push({ kind: 'spend_cap', cost: s.globalCost })
  for (const p of s.paused) items.push({ kind: 'paused', paused: p, partial: !allStopped })
  for (const h of s.usageLimits) items.push({ kind: 'usage_limit', hold: h })
  return { items, allStopped }
}
