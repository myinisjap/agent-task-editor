import { describe, it, expect } from 'vitest'
import type { ProviderCheck } from '../api/client'
import {
  providerForCheck, isInstalled, needsSignIn, parseExitFrame, parseExitInfo, firstUrl, appendCapped, lastCompleteUrl, mergeEnvKey, signInHref, supportsCliLogin,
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
    expect(needsSignIn(check({ status: 'ok' }), [{ provider: 'claude', shared_login: true } as never])).toBe(true)
    // an own-key account is fixed by updating its key, not by signing in
    expect(needsSignIn(check({ status: 'ok' }), [{ provider: 'claude', shared_login: false } as never])).toBe(false)
    expect(needsSignIn(check({ status: 'error', detail: 'not found on PATH' }))).toBe(false)
  })

  it('parses exit frames', () => {
    expect(parseExitFrame('{"type":"exit","exit_code":0}')).toBe(0)
    expect(parseExitFrame('{"type":"exit","exit_code":-1}')).toBe(-1)
    expect(parseExitFrame('hello')).toBeNull()
    expect(parseExitFrame('{"type":"other"}')).toBeNull()
    expect(parseExitInfo('{"type":"exit","exit_code":0,"already_signed_in":true}')).toEqual({ code: 0, alreadySignedIn: true })
    expect(parseExitInfo('{"type":"exit","exit_code":0}')).toEqual({ code: 0, alreadySignedIn: false })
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

describe('lastCompleteUrl', () => {
  const feed = (...chunks: string[]) => chunks.reduce((b, c) => appendCapped(b, c), '')
  it('joins a URL split over chunks', () => {
    expect(lastCompleteUrl(feed('visit https://a.com/o?x=1&re', 'sponse_type=co', 'de&y=2\nthen go'))).toBe('https://a.com/o?x=1&response_type=code&y=2')
  })
  it('ignores unterminated URL unless quiet', () => {
    const b = feed('visit https://a.com/o?x=1')
    expect(lastCompleteUrl(b)).toBeNull()
    expect(lastCompleteUrl(b, true)).toBe('https://a.com/o?x=1')
  })
  it('later URL replaces earlier', () => {
    expect(lastCompleteUrl(feed('https://a.com/1\n', 'https://b.com/2\n'))).toBe('https://b.com/2')
  })
  it('returns the full agy login --no-browser URL wrapped at 80 cols', () => {
    const url = 'https://accounts.google.com/o/oauth2/v2/auth?access_type=offline&client_id=1234567890-abc.apps.googleusercontent.com&code_challenge=abcdefghijklmnopqrstuvwxyz0123456789&redirect_uri=https%3A%2F%2Fexample.com%2Fcallback&response_type=code&scope=openid+email&state=xyz'
    const wrapped = url.match(/.{1,80}/g)!.join('\r\n')
    const out = `Open this URL in a browser to sign in with Google:\r\n${wrapped}\r\n\r\nPaste the authorization code (or full callback URL) and press Enter: `
    expect(lastCompleteUrl(feed(out))).toBe(url)
  })
  it('handles ANSI', () => {
    expect(lastCompleteUrl(feed('\x1b[4mhttps://a.com/x\x1b[0m\r\n'))).toBe('https://a.com/x')
  })
  it('unwraps hard-wrapped URLs', () => {
    expect(lastCompleteUrl('open https://a.com/o?a=1&b=aaaaaaaaaaaaaaaaaaaaaa\n2222&c=3aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa\nddd&e=4\n\nnext')).toBe('https://a.com/o?a=1&b=aaaaaaaaaaaaaaaaaaaaaa2222&c=3aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaddd&e=4')
  })
  it('does not join following prose', () => {
    expect(lastCompleteUrl('open https://a.com/x\nPaste the code here\n')).toBe('https://a.com/x')
  })
  it('caps the buffer', () => {
    expect(appendCapped('abc', 'defgh', 4)).toBe('efgh')
  })
})
