import { pausedFx } from '../test/paused'
import { describe, it, expect } from 'vitest'
import { stopReasons } from './workStopped'

const cost = { daily_limit_usd: 10, monthly_limit_usd: 0, daily_spent_usd: 12, monthly_spent_usd: 12, daily_unknown_count: 0, monthly_unknown_count: 0, tripped: true, tripped_reason: 'daily' }
const paused = (provider: string) => pausedFx({ provider, reason: 'Not signed in' })
const hold = { pool: 'p', provider: 'claude', provider_config_ids: ['1'], provider_config_names: ['acct'], kind: 'rate_limit' as const, resets_at: null, spent_usd: 0, limit_usd: 0 }

describe('stopReasons', () => {
  it('is empty with nothing wrong', () => {
    expect(stopReasons({ paused: [], usageLimits: [], inUseProviders: ['claude'] })).toEqual({ items: [], allStopped: false })
  })
  it('spend cap stops everything', () => {
    const r = stopReasons({ globalCost: cost, paused: [], usageLimits: [], inUseProviders: [] })
    expect(r.allStopped).toBe(true)
    expect(r.items.map((i) => i.kind)).toEqual(['spend_cap'])
  })
  it('an untripped cap is ignored', () => {
    expect(stopReasons({ globalCost: { ...cost, tripped: false }, paused: [], usageLimits: [], inUseProviders: [] }).items).toEqual([])
  })
  it('one of two in-use providers paused is only held up', () => {
    const r = stopReasons({ paused: [paused('claude')], usageLimits: [], inUseProviders: ['claude', 'codex_cli'] })
    expect(r.allStopped).toBe(false)
    expect(r.items[0]).toMatchObject({ kind: 'paused', partial: true })
  })
  it('every in-use provider paused is all stopped', () => {
    const r = stopReasons({ paused: [paused('claude')], usageLimits: [], inUseProviders: ['claude'] })
    expect(r.allStopped).toBe(true)
    expect(r.items[0]).toMatchObject({ kind: 'paused', partial: false })
  })
  it('a usage limit alone is held up, not stopped', () => {
    const r = stopReasons({ paused: [], usageLimits: [hold], inUseProviders: ['claude'] })
    expect(r).toMatchObject({ allStopped: false })
    expect(r.items).toHaveLength(1)
  })
  it('combines several reasons', () => {
    const r = stopReasons({ globalCost: cost, paused: [paused('claude')], usageLimits: [hold], inUseProviders: ['claude', 'x'] })
    expect(r.items.map((i) => i.kind)).toEqual(['spend_cap', 'paused', 'usage_limit'])
    expect(r.allStopped).toBe(true)
  })
})
