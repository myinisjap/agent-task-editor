import type { DesignArtifact } from '../../api/client'
import type { FileDiff } from '../../lib/parseDiff'
import type { DiffComment } from '../../lib/diffComments'

export type ChangeKind = 'new' | 'changed' | 'unchanged'

export interface ArtifactGroups {
  docs: DesignArtifact[]
  mockups: DesignArtifact[]
  other: DesignArtifact[]
}

const byPath = (a: DesignArtifact, b: DesignArtifact) => a.path.localeCompare(b.path)

// Images are grouped under Mockups: design images are mockup screenshots.
export function groupArtifacts(artifacts: DesignArtifact[]): ArtifactGroups {
  const g: ArtifactGroups = { docs: [], mockups: [], other: [] }
  for (const a of artifacts) {
    if (a.kind === 'markdown') g.docs.push(a)
    else if (a.kind === 'html' || a.kind === 'image') g.mockups.push(a)
    else g.other.push(a)
  }
  g.docs.sort(byPath)
  g.mockups.sort(byPath)
  g.other.sort(byPath)
  return g
}

export function compareArtifacts(
  current: DesignArtifact[],
  compareWith: DesignArtifact[] | null,
): { dots: Map<string, ChangeKind> | undefined; changed: number; added: number } {
  if (!compareWith) return { dots: undefined, changed: 0, added: 0 }
  const prev = new Map(compareWith.map((a) => [a.path, a.sha256]))
  const dots = new Map<string, ChangeKind>()
  let changed = 0
  let added = 0
  for (const a of current) {
    const sha = prev.get(a.path)
    if (sha === undefined) {
      dots.set(a.path, 'new')
      added++
    } else if (sha !== a.sha256) {
      dots.set(a.path, 'changed')
      changed++
    } else dots.set(a.path, 'unchanged')
  }
  return { dots, changed, added }
}

export function slugify(text: string): string {
  return text
    .toLowerCase()
    .replace(/[^\p{L}\p{N}\s-]/gu, '')
    .trim()
    .replace(/\s+/g, '-')
}

// makeSlugger returns a function yielding unique slugs (dedupe suffix -1, -2).
export function makeSlugger(): (text: string) => string {
  const seen = new Map<string, number>()
  return (text) => {
    const base = slugify(text) || 'section'
    const n = seen.get(base)
    if (n === undefined) {
      seen.set(base, 0)
      return base
    }
    seen.set(base, n + 1)
    return `${base}-${n + 1}`
  }
}

export interface OutlineItem {
  level: number
  text: string
  id: string
  line: number // 1-based source line
}

export function headingOutline(markdown: string): OutlineItem[] {
  const slug = makeSlugger()
  const out: OutlineItem[] = []
  let fence: string | null = null
  const lines = markdown.split('\n')
  for (let i = 0; i < lines.length; i++) {
    const line = lines[i]
    const f = /^\s{0,3}(`{3,}|~{3,})/.exec(line)
    if (f) {
      if (fence === null) fence = f[1][0]
      else if (f[1][0] === fence) fence = null
      continue
    }
    if (fence) continue
    const m = /^(#{1,3})\s+(.+?)\s*#*\s*$/.exec(line)
    if (m) {
      const text = m[2].replace(/[`*_]/g, '')
      out.push({ level: m[1].length, text, id: slug(text), line: i + 1 })
    }
  }
  return out
}

// sourceAsFileDiff presents plain text as a single all-context "file" so the
// diff viewer renders it with line gutters and comment support.
export function sourceAsFileDiff(path: string, text: string): FileDiff {
  const lines = text.replace(/\n$/, '').split('\n')
  return {
    oldPath: path,
    newPath: path,
    isNew: false,
    isDeleted: false,
    hunks: [
      {
        header: '',
        lines: lines.map((content, i) => ({ type: 'context' as const, content, oldNo: i + 1, newNo: i + 1 })),
      },
    ],
  }
}

// openCommentCounts counts open design comments per artifact path, across all
// revisions (every open comment is still pending for the designer).
export function openCommentCounts(comments: DiffComment[]): Map<string, number> {
  const m = new Map<string, number>()
  for (const c of comments) {
    if (!c.artifactPath || c.status === 'resolved') continue
    m.set(c.artifactPath, (m.get(c.artifactPath) ?? 0) + 1)
  }
  return m
}
