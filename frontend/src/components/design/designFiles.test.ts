import { describe, it, expect } from 'vitest'
import type { DesignArtifact } from '../../api/client'
import { groupArtifacts, compareArtifacts, headingOutline, sourceAsFileDiff, openCommentCounts } from './designFiles'

const art = (path: string, kind: DesignArtifact['kind'], sha = 'a'): DesignArtifact => ({
  path, kind, size: 1, sha256: sha, change: 'unchanged',
})

describe('designFiles', () => {
  it('groups artifacts', () => {
    const g = groupArtifacts([
      art('b.md', 'markdown'), art('a.md', 'markdown'), art('m.html', 'html'),
      art('s.png', 'image'), art('tasks.yaml', 'text'),
    ])
    expect(g.docs.map((a) => a.path)).toEqual(['a.md', 'b.md'])
    expect(g.mockups.map((a) => a.path)).toEqual(['m.html', 's.png'])
    expect(g.other.map((a) => a.path)).toEqual(['tasks.yaml'])
  })

  it('compares artifacts by sha', () => {
    const cur = [art('a.md', 'markdown', '2'), art('b.md', 'markdown', '1'), art('c.md', 'markdown', '1')]
    const prev = [art('a.md', 'markdown', '1'), art('b.md', 'markdown', '1')]
    const r = compareArtifacts(cur, prev)
    expect(r.dots?.get('a.md')).toBe('changed')
    expect(r.dots?.get('b.md')).toBe('unchanged')
    expect(r.dots?.get('c.md')).toBe('new')
    expect(r).toMatchObject({ changed: 1, added: 1 })
    expect(compareArtifacts(cur, null).dots).toBeUndefined()
  })

  it('builds heading outline skipping fenced code and deduping slugs', () => {
    const md = '# Title\n\n```\n# not a heading\n```\n\n## Dup\n\n## Dup\n\n#### deep\n'
    expect(headingOutline(md).map((o) => [o.level, o.id])).toEqual([[1, 'title'], [2, 'dup'], [2, 'dup-1']])
  })
})

describe('sourceAsFileDiff / openCommentCounts', () => {
  it('numbers lines from 1 as context', () => {
    const d = sourceAsFileDiff('a.md', 'x\ny\n')
    expect(d.newPath).toBe('a.md')
    expect(d.hunks[0].lines.map((l) => [l.type, l.newNo, l.content])).toEqual([
      ['context', 1, 'x'],
      ['context', 2, 'y'],
    ])
  })
  it('counts only open design comments', () => {
    const base = { side: 'new' as const, startLine: 0, endLine: 0, quotedText: '', comment: 'c' }
    const m = openCommentCounts([
      { ...base, id: '1', filePath: 'a', artifactPath: 'a.md', status: 'open' },
      { ...base, id: '2', filePath: 'a', artifactPath: 'a.md', status: 'open' },
      { ...base, id: '3', filePath: 'a', artifactPath: 'a.md', status: 'resolved' },
      { ...base, id: '4', filePath: 'x.go', status: 'open' },
    ])
    expect(m.get('a.md')).toBe(2)
    expect(m.size).toBe(1)
  })
})
