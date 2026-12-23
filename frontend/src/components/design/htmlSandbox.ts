// NOTE: scripts in mockups do NOT run in the Docker/nginx build. A srcdoc (or
// blob:) document inherits the embedding app's CSP (`script-src 'self'`), and
// policies stack, so this meta CSP cannot loosen it. The sandbox and this meta
// CSP remain as extra layers; mockups should be static HTML/CSS.
// Never add allow-same-origin: it would let mockup scripts reach the app's
// origin (localStorage, API token).
export const IFRAME_SANDBOX = 'allow-scripts'

// Spec 7.4 policy minus the trailing `sandbox allow-scripts` directive:
// browsers ignore `sandbox` in a <meta> CSP and log a warning. The iframe
// attribute enforces the sandbox instead.
export const DESIGN_CSP =
  "default-src 'none'; style-src 'unsafe-inline'; script-src 'unsafe-inline'; img-src data:; font-src data:; form-action 'none'"

const cspMeta = `<meta http-equiv="Content-Security-Policy" content="${DESIGN_CSP}">`

/** Put the CSP meta first in the document (after any doctype, to avoid quirks mode). */
export function injectCsp(html: string): string {
  const m = /^\s*<!doctype[^>]*>/i.exec(html)
  if (!m) return cspMeta + html
  return html.slice(0, m[0].length) + cspMeta + html.slice(m[0].length)
}

export const VIEWPORTS = [
  { label: 'Desktop', width: 1280 },
  { label: 'Tablet', width: 820 },
  { label: 'Phone', width: 390 },
] as const

export function fitScale(containerWidth: number, frameWidth: number): number {
  return containerWidth > 0 ? Math.min(1, containerWidth / frameWidth) : 1
}

function escapeAttr(s: string): string {
  return s.replace(/&/g, '&amp;').replace(/"/g, '&quot;').replace(/</g, '&lt;').replace(/>/g, '&gt;')
}

/**
 * Wrapper document for "open in new tab". A blob: URL has the app's origin, so
 * the raw mockup must never be opened directly; it runs inside a sandboxed
 * (opaque-origin) iframe instead. The wrapper has no script of its own.
 */
export function newTabDocument(html: string): string {
  return (
    `<!doctype html><meta charset="utf-8">${cspMeta}<title>Mockup</title>` +
    `<style>html,body{margin:0;height:100%}iframe{border:0;width:100%;height:100%}</style>` +
    `<iframe sandbox="${IFRAME_SANDBOX}" srcdoc="${escapeAttr(injectCsp(html))}"></iframe>`
  )
}
