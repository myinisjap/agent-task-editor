import { describe, expect, it } from 'vitest'
import { parseStoredCommandList, patternsToJSON, patternsToText, textToPatterns } from './commandList'

describe('commandList', () => {
  it('round-trips patterns with quotes, commas, backslashes and stars', () => {
    const patterns = ['a "b"', 'c,d', 'e\\f', 'literal \\n x', 'git *']
    const json = patternsToJSON(textToPatterns(patternsToText(patterns)))
    const parsed = parseStoredCommandList(json)
    expect(parsed).toEqual({ ok: true, patterns })
    expect(patternsToText((parsed as { patterns: string[] }).patterns)).toBe(patternsToText(patterns))
  })

  it('drops blank lines and carriage returns', () => {
    expect(textToPatterns('a\r\n\n  \n b \n')).toEqual(['a', 'b'])
    expect(textToPatterns('')).toEqual([])
  })

  it('treats empty and [] as an empty list', () => {
    expect(parseStoredCommandList('')).toEqual({ ok: true, patterns: [] })
    expect(parseStoredCommandList(undefined)).toEqual({ ok: true, patterns: [] })
    expect(parseStoredCommandList('[]')).toEqual({ ok: true, patterns: [] })
  })

  it('reports unreadable stored values', () => {
    for (const raw of ['["curl *",]', 'curl *', '"x"', '{}', 'null', '[1]', '[""]', '["  "]']) {
      const r = parseStoredCommandList(raw)
      expect(r.ok, raw).toBe(false)
      if (!r.ok) expect(r.raw).toBe(raw)
    }
  })
})
