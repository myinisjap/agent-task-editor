import { describe, expect, it } from 'vitest'
import { formatCost } from './cost'

describe('formatCost', () => {
  it('shows plain dollars when every run was priced', () => {
    expect(formatCost(1.5, 0)).toBe('$1.5000')
    expect(formatCost(1.5, undefined, 2)).toBe('$1.50')
    expect(formatCost(0, 0)).toBe('$0.00')
  })
  it('says unknown when only unpriced runs exist', () => {
    expect(formatCost(0, 3)).toBe('unknown')
  })
  it('adds the unpriced count to a priced total', () => {
    expect(formatCost(1.5, 2, 2)).toBe('$1.50 + 2 unpriced')
  })
})
