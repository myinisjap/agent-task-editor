import { describe, it, expect } from 'vitest'
import { parseThumbRoute, thumbsForRevision, latestThumbRevision } from './designThumbs'
import type { TaskPreviewCapture } from '../../api/client'

const img = (route: string, width: number) => ({ id: route + width, route, variant: 'after' as const, width, height: 800, url: '/uploads/t/x.png' })
const cap = (status: 'ok' | 'failed' | 'running', images: ReturnType<typeof img>[]) =>
  ({ id: 'c', status, error: '', created_at: '', finished_at: null, images }) as TaskPreviewCapture

describe('designThumbs', () => {
  it('parses routes', () => {
    expect(parseThumbRoute('design/r2/a/b.html')).toEqual({ rev: 2, path: 'a/b.html' })
    for (const bad of ['/', 'design/rX/a', 'design/r1/', 'design/r0/a', '/tasks']) expect(parseThumbRoute(bad)).toBeNull()
  })
  it('groups by path and viewport for the matching revision', () => {
    const c = cap('ok', [img('design/r2/a.html', 1280), img('design/r2/a.html', 390), img('design/r1/a.html', 1280), img('/', 1280)])
    const m = thumbsForRevision(c, 2)
    expect([...m.keys()]).toEqual(['a.html'])
    expect(m.get('a.html')?.desktop?.width).toBe(1280)
    expect(m.get('a.html')?.phone?.width).toBe(390)
    expect(thumbsForRevision(c, 3).size).toBe(0)
    expect(latestThumbRevision(c)).toBe(2)
  })
  it('ignores captures that are not ok', () => {
    const c = cap('failed', [img('design/r1/a.html', 1280)])
    expect(thumbsForRevision(c, 1).size).toBe(0)
    expect(latestThumbRevision(c)).toBeNull()
    expect(thumbsForRevision(null, 1).size).toBe(0)
  })
})
