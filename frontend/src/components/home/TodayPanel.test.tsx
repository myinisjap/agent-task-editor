import { describe, it, expect } from 'vitest'
import { render, screen } from '@testing-library/react'
import TodayPanel from './TodayPanel'
import type { Dashboard } from '../../api/client'

function dash(claude_usage: Record<string, unknown>): Dashboard {
  return {
    cost_by_day: [],
    today: undefined,
    claude_usage,
  } as unknown as Dashboard
}

describe('TodayPanel Claude usage', () => {
  it('shows monthly credits and hides unavailable windows', () => {
    render(
      <TodayPanel
        dash={dash({
          available: true,
          five_hour_available: false,
          weekly_available: false,
          five_hour_percent: 0,
          weekly_percent: 0,
          monthly_credits_enabled: true,
          monthly_credits_used: 125,
          monthly_credits_limit: 500,
          monthly_credits_percent: 25,
        })}
      />,
    )
    expect(screen.getByText('Claude monthly credits')).toBeInTheDocument()
    expect(screen.getByText('$125.00 / $500.00 (25%)')).toBeInTheDocument()
    expect(screen.queryByText('Claude 5-hour')).not.toBeInTheDocument()
    expect(screen.queryByText('Claude weekly')).not.toBeInTheDocument()
  })

  it('legacy payload without new fields still shows 5-hour and weekly', () => {
    render(<TodayPanel dash={dash({ available: true, five_hour_percent: 10, weekly_percent: 20 })} />)
    expect(screen.getByText('Claude 5-hour')).toBeInTheDocument()
    expect(screen.getByText('Claude weekly')).toBeInTheDocument()
    expect(screen.queryByText('Claude monthly credits')).not.toBeInTheDocument()
  })
})

describe('TodayPanel spend', () => {
  const withToday = (today: Record<string, unknown>, extra: Record<string, unknown> = {}) =>
    ({ claude_usage: { available: false }, today, ...extra }) as unknown as Dashboard

  it('shows today (UTC) spend from dash.today even when no cap is set', () => {
    render(<TodayPanel dash={withToday({ day: '2026-03-10', cost_usd: 1.5, run_count: 3, unknown_count: 0 })} />)
    expect(screen.getByTestId('today-spend')).toHaveTextContent('$1.50')
    expect(screen.getByTestId('today-spend')).toHaveTextContent('today (UTC) · 3 runs')
  })

  it('says unknown when only unpriced runs ran today', () => {
    render(<TodayPanel dash={withToday({ day: 'd', cost_usd: 0, run_count: 2, unknown_count: 2 })} />)
    expect(screen.getByTestId('today-spend')).toHaveTextContent('unknown')
    expect(screen.getByTestId('today-spend')).not.toHaveTextContent('$0.00')
  })

  it('shows priced spend plus the unpriced count, alongside cap bars', () => {
    render(
      <TodayPanel
        dash={withToday(
          { day: 'd', cost_usd: 2, run_count: 3, unknown_count: 1 },
          { global_cost_budget: { daily_limit_usd: 10, monthly_limit_usd: 0, daily_spent_usd: 2, monthly_spent_usd: 2, tripped: false } },
        )}
      />,
    )
    expect(screen.getByTestId('today-spend')).toHaveTextContent('$2.00 + 1 unpriced')
    expect(screen.getByText('Spend today')).toBeInTheDocument()
  })
})
