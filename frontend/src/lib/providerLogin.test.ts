import { describe, it, expect } from 'vitest'
import type { ProviderCheck } from '../api/client'
import {
  providerForCheck, isInstalled, needsSignIn, parseExitFrame, firstUrl, mergeEnvKey, signInHref, supportsCliLogin,
} from './providerLogin'

const check = (over: Partial<ProviderCheck>): ProviderCheck =>
  ({ id: 'claude_cli', name: 'Claude', status: 'ok', detail: 'fine', ...over }) as ProviderCheck

describe('providerLogin helpers', () => {
  it('maps check ids to provider kinds', () => {
    expect(providerForCheck(check({ id: 'opencode_cli' }))).toBe('opencode')
    expect(providerForCheck(check({ id: 'qwen_cli' }))).toBe('qwen_code')
    expect(providerForCheck(check({ id: 'gh' }))).toBeUndefined()
    expect(supportsCliLogin('qwen_code')).toBe(false)
    expect(supportsCliLogin('claude')).toBe(true)
  })

  it('detects install and sign-in need', () => {
    expect(isInstalled(check({ detail: 'claude not found on PATH' }))).toBe(false)
    expect(needsSignIn(check({ status: 'warn', detail: 'no credentials detected' }))).toBe(true)
    expect(needsSignIn(check({ status: 'ok' }))).toBe(false)
    expect(needsSignIn(check({ status: 'ok' }), [{ provider: 'claude' } as never])).toBe(true)
    expect(needsSignIn(check({ status: 'error', detail: 'not found on PATH' }))).toBe(false)
  })

  it('parses exit frames', () => {
    expect(parseExitFrame('{"type":"exit","exit_code":0}')).toBe(0)
    expect(parseExitFrame('{"type":"exit","exit_code":-1}')).toBe(-1)
    expect(parseExitFrame('hello')).toBeNull()
    expect(parseExitFrame('{"type":"other"}')).toBeNull()
  })

  it('finds the first URL ignoring ANSI escapes', () => {
    expect(firstUrl('go to \x1b[4mhttps://example.com/a?b=1\x1b[0m now')).toBe('https://example.com/a?b=1')
    expect(firstUrl('nothing')).toBeNull()
  })

  it('merges an env key while keeping existing redacted keys', () => {
    expect(JSON.parse(mergeEnvKey('{"A":"***"}', 'K', 'v'))).toEqual({ A: '***', K: 'v' })
    expect(JSON.parse(mergeEnvKey('', 'K', 'v'))).toEqual({ K: 'v' })
    expect(JSON.parse(mergeEnvKey('not json', 'K', 'v'))).toEqual({ K: 'v' })
  })

  it('builds sign-in hrefs', () => {
    expect(signInHref()).toBe('/settings/health')
    expect(signInHref('codex_cli')).toBe('/settings/health?signin=codex_cli')
  })
})
