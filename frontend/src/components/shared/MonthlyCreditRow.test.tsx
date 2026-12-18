import { describe, it, expect } from 'vitest'
import { render, screen } from '@testing-library/react'
import MonthlyCreditRow from './MonthlyCreditRow'
import type { ProviderCreditUsage } from '../../api/client'

const base: ProviderCreditUsage = {
  pool: 'p',
  provider_config_ids: ['a'],
  provider_config_names: ['A'],
  limit_usd: 200,
  spent_usd: 50,
  percent: 25,
  reset_day: 15,
  period_start: '2025-03-15T00:00:00Z',
  resets_at: '2025-04-15T00:00:00Z',
  unpriced_run_count: 0,
  exhausted: false,
}

describe('MonthlyCreditRow', () => {
  it('is neutral under 80%', () => {
    render(<MonthlyCreditRow credit={base} />)
    const amount = screen.getByText(/\$50\.00 \/ \$200\.00 \(25%\) · resets Apr 15/)
    expect(amount.className).toContain('text-fg-muted')
  })
  it('is amber at 80% and red at 100%', () => {
    const { rerender } = render(<MonthlyCreditRow credit={{ ...base, spent_usd: 160 }} />)
    expect(screen.getByText(/\(80%\)/).className).toContain('text-warning')
    rerender(<MonthlyCreditRow credit={{ ...base, spent_usd: 200, exhausted: true }} />)
    expect(screen.getByText(/\(100%\)/).className).toContain('text-danger')
  })
  it('shows an unpriced hint', () => {
    render(<MonthlyCreditRow credit={{ ...base, unpriced_run_count: 2 }} />)
    expect(screen.getByText(/Some runs unpriced \(2\)/)).toBeInTheDocument()
  })
})
