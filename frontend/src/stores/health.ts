import { useEffect } from 'react'
import { create } from 'zustand'
import { readSnoozed, writeSnoozed } from '../lib/healthTiers'
import {
  api,
  type GlobalCostStatus,
  type PausedProvider,
  type ProviderCheck,
  type ProvidersResponse,
  type UsageLimitHold,
} from '../api/client'

type HealthState = {
  checks: ProviderCheck[]
  /** Providers whose dispatch the circuit breaker paused after an auth failure. */
  paused: PausedProvider[]
  /** Global spend-cap status; undefined when the server reports none. */
  globalCost?: GlobalCostStatus
  /** Accounts held at their usage / credit limit. */
  usageLimits: UsageLimitHold[]
  /** Provider kinds used by enabled agents. */
  inUseProviders: string[]
  loaded: boolean
  /** Store a /health/providers response (the Health page fetches it itself). */
  apply: (r: ProvidersResponse) => void
  /** Advice check ids the user chose not to be reminded about (localStorage). */
  snoozed: string[]
  setSnoozed: (id: string, snoozed: boolean) => void
  /** Always fetches fresh data. */
  fetch: () => Promise<void>
  /** Like fetch, but joins a request already in flight (startup dedupe). */
  load: () => Promise<void>
  /** Resume one account (usage pool) when given, else every paused account of the kind. */
  resume: (provider: string, account?: string) => Promise<void>
}

let inFlight: Promise<void> | null = null
/** Registers a request so load() can join it. */
function track(p: Promise<void>): Promise<void> {
  const q: Promise<void> = p.finally(() => { if (inFlight === q) inFlight = null })
  inFlight = q
  return q
}

// Shared by the StatusBanner, the nav/Settings Health dot and the Get Started
// checklist. Polling is done once by useHealthPolling() in App.
export const useHealthStore = create<HealthState>((set, get) => ({
  checks: [],
  paused: [],
  usageLimits: [],
  inUseProviders: [],
  loaded: false,
  snoozed: readSnoozed(),
  setSnoozed: (id, on) => {
    const rest = get().snoozed.filter((x) => x !== id)
    const next = on ? [...rest, id] : rest
    writeSnoozed(next)
    set({ snoozed: next })
  },
  apply: (r) =>
    set({
      checks: r.checks ?? [],
      paused: r.paused_providers ?? [],
      globalCost: r.global_cost,
      usageLimits: r.usage_limits ?? [],
      inUseProviders: r.in_use_providers ?? [],
      loaded: true,
    }),
  load: () => inFlight ?? get().fetch(),
  fetch: () => track((async () => {
    try {
      const r = await api.health.providers()
      get().apply(r)
    } catch {
      // Keep the last known checks; an unreachable endpoint is not a
      // provider failure.
      set({ loaded: true })
    }
  })()),
  resume: async (provider, account) => {
    try {
      await api.health.resumeProvider(provider, account)
    } finally {
      await get().fetch()
    }
  },
}))

/** Worst severity among non-ok checks, or null when everything is ok. */
export function worstHealth(checks: ProviderCheck[]): 'error' | 'warn' | null {
  if (checks.some((c) => c.status === 'error')) return 'error'
  if (checks.some((c) => c.status === 'warn')) return 'warn'
  return null
}

const POLL_MS = 60_000

/** Fetch health on mount, every 60s and on window focus. Call once at app level. */
export function useHealthPolling() {
  const fetchHealth = useHealthStore((s) => s.load)
  useEffect(() => {
    fetchHealth()
    const id = setInterval(fetchHealth, POLL_MS)
    const onFocus = () => fetchHealth()
    window.addEventListener('focus', onFocus)
    return () => {
      clearInterval(id)
      window.removeEventListener('focus', onFocus)
    }
  }, [fetchHealth])
}
