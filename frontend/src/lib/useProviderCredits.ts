import { useCallback, useEffect, useState } from 'react'
import { api, type ProviderCreditUsage } from '../api/client'
import { wsClient } from '../api/ws'

/** Monthly credit state per limited usage pool; refetched on provider.credits_changed. */
export function useProviderCredits(refreshKey?: unknown) {
  const [pools, setPools] = useState<ProviderCreditUsage[]>([])

  const refresh = useCallback(() => {
    api.providerUsage.get().then((r) => setPools(r?.pools ?? [])).catch(() => {})
  }, [])

  useEffect(() => {
    refresh()
  }, [refresh, refreshKey])

  useEffect(() => {
    return wsClient.on((event) => {
      if (event.type === 'provider.credits_changed' || event.type === 'resync') refresh()
    })
  }, [refresh])

  return { pools, refresh }
}
