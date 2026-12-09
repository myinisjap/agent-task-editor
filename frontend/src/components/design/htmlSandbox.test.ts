import { describe, it, expect } from 'vitest'
import { DESIGN_CSP, IFRAME_SANDBOX, fitScale, injectCsp, newTabDocument } from './htmlSandbox'

describe('htmlSandbox', () => {
  it('prepends meta without doctype', () => {
    const out = injectCsp('<p>hi</p>')
    expect(out.startsWith('<meta http-equiv="Content-Security-Policy"')).toBe(true)
    expect(out).toContain(`content="${DESIGN_CSP}"`)
    expect(DESIGN_CSP).toContain("default-src 'none'")
  })
  it('inserts after doctype', () => {
    const out = injectCsp('<!DocType html><html></html>')
    expect(out.startsWith('<!DocType html><meta http-equiv')).toBe(true)
  })
  it('never allows same-origin', () => {
    expect(IFRAME_SANDBOX).not.toContain('allow-same-origin')
  })
  it('fitScale', () => {
    expect(fitScale(0, 1280)).toBe(1)
    expect(fitScale(2000, 1280)).toBe(1)
    expect(fitScale(640, 1280)).toBe(0.5)
  })
  it('newTabDocument escapes srcdoc', () => {
    const out = newTabDocument('"><script>alert(1)</script>')
    expect(out.match(/<iframe/g)).toHaveLength(1)
    expect(out).toContain('sandbox="allow-scripts"')
    expect(out).not.toContain('<script')
    expect(out).not.toContain('allow-same-origin')
  })
})
