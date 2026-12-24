import type { PausedProvider } from '../api/client'

/** A paused-provider fixture on the shared server login; override per test. */
export function pausedFx(over: Partial<PausedProvider> = {}): PausedProvider {
  const provider = over.provider ?? 'claude'
  return {
    provider,
    account: `${provider}:login`,
    shared_login: true,
    account_label: 'server login',
    provider_config_ids: [],
    provider_config_names: [],
    reason: 'Not logged in',
    hint: 'Sign in again, then press Resume.',
    paused_at: '2026-01-01T00:00:00Z',
    failures: 1,
    next_check_at: null,
    ...over,
  }
}
