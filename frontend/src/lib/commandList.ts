// Command allow/denylists are stored as a JSON array of non-empty strings, but
// the editor shows one pattern per line so patterns can contain quotes, commas
// and backslashes without any JSON escaping. Mirrors backend
// agent.ParseCommandList.

export type ParsedCommandList =
  | { ok: true; patterns: string[] }
  | { ok: false; raw: string; error: string }

/** Parse a stored list. "" / whitespace means an empty list. */
export function parseStoredCommandList(raw: string | undefined | null): ParsedCommandList {
  const text = raw ?? ''
  if (text.trim() === '') return { ok: true, patterns: [] }
  let v: unknown
  try {
    v = JSON.parse(text)
  } catch (e) {
    return { ok: false, raw: text, error: `not valid JSON (${e instanceof Error ? e.message : String(e)})` }
  }
  if (!Array.isArray(v)) return { ok: false, raw: text, error: 'must be a JSON array of strings' }
  for (let i = 0; i < v.length; i++) {
    if (typeof v[i] !== 'string') return { ok: false, raw: text, error: `entry ${i + 1} is not a string` }
    if ((v[i] as string).trim() === '') return { ok: false, raw: text, error: `entry ${i + 1} is empty` }
  }
  return { ok: true, patterns: v as string[] }
}

export function patternsToText(patterns: string[]): string {
  return patterns.join('\n')
}

/** One pattern per line; blank lines are dropped and lines are trimmed. */
export function textToPatterns(text: string | undefined | null): string[] {
  return (text ?? '')
    .split('\n')
    .map((l) => l.replace(/\r/g, '').trim())
    .filter((l) => l !== '')
}

export function patternsToJSON(patterns: string[]): string {
  return JSON.stringify(patterns)
}
