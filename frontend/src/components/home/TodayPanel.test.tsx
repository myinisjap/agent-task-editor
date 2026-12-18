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
