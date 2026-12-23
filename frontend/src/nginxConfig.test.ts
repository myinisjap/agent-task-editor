import { describe, it, expect } from 'vitest'
import conf from '../nginx.conf?raw'
import headers from '../nginx-security-headers.conf?raw'
import html from '../index.html?raw'

/** Returns the body of `location <sig> { ... }` (no nested braces in this file). */
function location(sig: string): string {
  const start = conf.indexOf(`location ${sig} {`)
  expect(start, `location ${sig}`).toBeGreaterThan(-1)
  return conf.slice(start, conf.indexOf('}', start))
}

describe('nginx security headers', () => {
  it('keeps the CSP in one file only', () => {
    expect(conf).not.toMatch(/Content-Security-Policy/)
    expect(conf).toContain('include /etc/nginx/snippets/security-headers.conf;')
  })

  it('includes the snippet in every location that has its own add_header', () => {
    const blocks = conf.split(/\n\s*location /).slice(1)
    let checked = 0
    for (const b of blocks) {
      const body = b.slice(0, b.indexOf('\n    }'))
      if (/add_header/.test(body)) {
        checked++
        expect(body, body.split('\n')[0]).toContain('security-headers.conf')
      }
    }
    expect(checked).toBeGreaterThanOrEqual(2)
  })

  it('allows blob: images without unsafe-inline scripts', () => {
    expect(headers).toContain("img-src 'self' data: blob:;")
    const script = /script-src ([^;]*);/.exec(headers)?.[1] ?? ''
    expect(script).toBe("'self'")
  })

  it('allows 50m bodies on the API location', () => {
    expect(location('/tasks/api/')).toContain('client_max_body_size 50m;')
  })
})

describe('index.html', () => {
  it('loads theme-init.js via the base-aware path, not a relative one (deep routes would hit the SPA fallback)', () => {
    expect(html).toContain('<script src="%BASE_URL%theme-init.js"></script>')
  })

  it('has no inline scripts (blocked by script-src self)', () => {
    const inline = [...html.matchAll(/<script(?![^>]*\bsrc=)[^>]*>/g)]
    expect(inline).toEqual([])
  })
})
