import type { TaskPreviewCapture, TaskPreviewImage } from '../../api/client'

const PREFIX = 'design/r'

/** Mirror of the Go design.ParseThumbRoute. */
export function parseThumbRoute(route: string): { rev: number; path: string } | null {
  if (!route.startsWith(PREFIX)) return null
  const rest = route.slice(PREFIX.length)
  const i = rest.indexOf('/')
  if (i < 0) return null
  const num = rest.slice(0, i)
  const path = rest.slice(i + 1)
  if (!/^\d+$/.test(num) || path === '') return null
  const rev = Number(num)
  return rev >= 1 ? { rev, path } : null
}

export type DesignThumb = { desktop?: TaskPreviewImage; phone?: TaskPreviewImage }

/** Thumbnails of revision `rev`, keyed by artifact path. Empty unless the capture is ok. */
export function thumbsForRevision(capture: TaskPreviewCapture | null | undefined, rev: number): Map<string, DesignThumb> {
  const out = new Map<string, DesignThumb>()
  if (capture?.status !== 'ok') return out
  for (const img of capture.images) {
    const p = parseThumbRoute(img.route)
    if (!p || p.rev !== rev) continue
    const t = out.get(p.path) ?? {}
    if (img.width >= 1000) t.desktop = img
    else t.phone = img
    out.set(p.path, t)
  }
  return out
}

/** Highest design revision that has thumbnails in this capture, or null. */
export function latestThumbRevision(capture: TaskPreviewCapture | null | undefined): number | null {
  if (capture?.status !== 'ok') return null
  let best: number | null = null
  for (const img of capture.images) {
    const p = parseThumbRoute(img.route)
    if (p && (best === null || p.rev > best)) best = p.rev
  }
  return best
}
