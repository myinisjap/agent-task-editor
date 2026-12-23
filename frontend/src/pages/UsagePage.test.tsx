// UsagePage global-cost-ceiling tests: verifies the "Global spend ceiling"
// section (daily/monthly progress bars + burn-rate forecast) and the
// cost-by-repo table render from the dashboard payload's global_cost_budget
// / cost_by_repo fields, and stay hidden when those fields are absent
// (no cap configured / no repo spend recorded).
import { describe, it, expect, vi, beforeEach } from 'vitest'
import { render, screen, waitFor } from '@testing-library/react'
import { MemoryRouter } from 'react-router-dom'
import UsagePage from './UsagePage'

const dashboardGetMock = vi.fn()
const providerUsageMock = vi.fn()

vi.mock('../api/client', async () => {
  const actual = await vi.importActual<typeof import('../api/client')>('../api/client')
  return {
    ...actual,
    api: {
      dashboard: { get: (...args: unknown[]) => dashboardGetMock(...args) },
      providerUsage: { get: (...args: unknown[]) => providerUsageMock(...args) },
    },
  }
})

vi.mock('../api/ws', () => ({
  wsClient: {
    on: vi.fn(() => () => {}),
  },
}))

function renderPage() {
  return render(
    <MemoryRouter>
      <UsagePage />
    </MemoryRouter>
  )
}

describe('UsagePage global spend ceiling', () => {
  beforeEach(() => {
    providerUsageMock.mockReset()
    providerUsageMock.mockResolvedValue({ pools: [] })
  })

  it('renders daily and monthly progress bars with the forecast when a cap is configured', async () => {
    dashboardGetMock.mockResolvedValue({
      label_counts: {},
      workflow_label_counts: {},
      workflow_label_run_counts: {},
      max_workers: 4,
      active_agents: [],
      intervention_queue: [],
      cost_total: { input_tokens: 0, output_tokens: 0, cost_usd: 0 },
      cost_by_provider: [],
      agent_config_stats: [],
      cost_by_day: [],
      cost_by_task: [],
      cost_by_repo: [],
      claude_usage: { available: false, five_hour_percent: 0, weekly_percent: 0 },
      repo_concurrency: [],
      global_cost_budget: {
        daily_limit_usd: 10,
        monthly_limit_usd: 100,
        daily_spent_usd: 3.5,
        monthly_spent_usd: 3.5,
        tripped: false,
        daily_forecast_usd: 5.25,
        monthly_forecast_usd: 42,
      },
    })

    renderPage()

    await waitFor(() => expect(screen.getByText('Global spend ceiling')).toBeInTheDocument())
    expect(screen.getByText('Today')).toBeInTheDocument()
    expect(screen.getByText('This month')).toBeInTheDocument()
    expect(screen.getByText('$3.50 / $10.00')).toBeInTheDocument()
    expect(screen.getByText('$3.50 / $100.00')).toBeInTheDocument()
    expect(screen.getByText(/Projected at current burn: \$5.25/)).toBeInTheDocument()
    expect(screen.queryByText(/Dispatch is halted/)).not.toBeInTheDocument()
  })

  it('surfaces the tripped banner when the cap has been reached', async () => {
    dashboardGetMock.mockResolvedValue({
      label_counts: {},
      workflow_label_counts: {},
      workflow_label_run_counts: {},
      max_workers: 4,
      active_agents: [],
      intervention_queue: [],
      cost_total: { input_tokens: 0, output_tokens: 0, cost_usd: 0 },
      cost_by_provider: [],
      agent_config_stats: [],
      cost_by_day: [],
      cost_by_task: [],
      cost_by_repo: [],
      claude_usage: { available: false, five_hour_percent: 0, weekly_percent: 0 },
      repo_concurrency: [],
      global_cost_budget: {
        daily_limit_usd: 10,
        monthly_limit_usd: 0,
        daily_spent_usd: 12,
        monthly_spent_usd: 0,
        tripped: true,
        tripped_reason: 'daily',
        daily_forecast_usd: 12,
      },
    })

    renderPage()

    await waitFor(() => expect(screen.getByText(/Dispatch is halted/)).toBeInTheDocument())
    expect(screen.getByText(/the daily spend cap has been reached/)).toBeInTheDocument()
  })

  it('omits the global spend ceiling section entirely when no cap is configured', async () => {
    dashboardGetMock.mockResolvedValue({
      label_counts: {},
      workflow_label_counts: {},
      workflow_label_run_counts: {},
      max_workers: 4,
      active_agents: [],
      intervention_queue: [],
      cost_total: { input_tokens: 0, output_tokens: 0, cost_usd: 0 },
      cost_by_provider: [],
      agent_config_stats: [],
      cost_by_day: [],
      cost_by_task: [],
      cost_by_repo: [],
      claude_usage: { available: false, five_hour_percent: 0, weekly_percent: 0 },
      repo_concurrency: [],
    })

    renderPage()

    await waitFor(() => expect(screen.getByText('No usage data yet.')).toBeInTheDocument())
    expect(screen.queryByText('Global spend ceiling')).not.toBeInTheDocument()
  })

  it('renders the cost-by-repo table', async () => {
    dashboardGetMock.mockResolvedValue({
      label_counts: {},
      workflow_label_counts: {},
      workflow_label_run_counts: {},
      max_workers: 4,
      active_agents: [],
      intervention_queue: [],
      cost_total: { input_tokens: 100, output_tokens: 50, cost_usd: 1.5 },
      cost_by_provider: [],
      agent_config_stats: [],
      cost_by_day: [],
      cost_by_task: [],
      cost_by_repo: [
        { repo_id: 'r1', repo_name: 'my-repo', input_tokens: 100, output_tokens: 50, cost_usd: 1.5, run_count: 3 },
      ],
      claude_usage: { available: false, five_hour_percent: 0, weekly_percent: 0 },
      repo_concurrency: [],
    })

    renderPage()

    await waitFor(() => expect(screen.getByText('Cost by repo')).toBeInTheDocument())
    expect(screen.getByText('my-repo')).toBeInTheDocument()
  })

  it('shows a temporarily-unavailable note instead of hiding the section when rate limited', async () => {
    dashboardGetMock.mockResolvedValue({
      label_counts: {},
      workflow_label_counts: {},
      workflow_label_run_counts: {},
      max_workers: 4,
      active_agents: [],
      intervention_queue: [],
      cost_total: { input_tokens: 0, output_tokens: 0, cost_usd: 0 },
      cost_by_provider: [],
      agent_config_stats: [],
      cost_by_day: [],
      cost_by_task: [],
      cost_by_repo: [],
      claude_usage: { available: false, rate_limited: true, five_hour_percent: 0, weekly_percent: 0 },
      repo_concurrency: [],
    })

    renderPage()

    await waitFor(() => expect(screen.getByText('Claude usage')).toBeInTheDocument())
    expect(screen.getByText(/Usage temporarily unavailable/)).toBeInTheDocument()
    expect(screen.queryByText('No usage data yet.')).not.toBeInTheDocument()
  })
})

describe('UsagePage Claude usage windows', () => {
  const base = {
    label_counts: {},
    workflow_label_counts: {},
    workflow_label_run_counts: {},
    max_workers: 4,
    active_agents: [],
    intervention_queue: [],
    cost_total: { input_tokens: 0, output_tokens: 0, cost_usd: 0 },
    cost_by_provider: [],
    agent_config_stats: [],
    cost_by_day: [],
    cost_by_task: [],
    cost_by_repo: [],
    repo_concurrency: [],
  }

  it('shows only the monthly credits bar when windows are unavailable', async () => {
    dashboardGetMock.mockResolvedValue({
      ...base,
      claude_usage: {
        available: true,
        five_hour_available: false,
        weekly_available: false,
        five_hour_percent: 0,
        weekly_percent: 0,
        monthly_credits_enabled: true,
        monthly_credits_used: 125,
        monthly_credits_limit: 500,
        monthly_credits_percent: 25,
      },
    })
    renderPage()
    await waitFor(() => expect(screen.getByText('Monthly credits')).toBeInTheDocument())
    expect(screen.getByText('$125.00 / $500.00 (25%)')).toBeInTheDocument()
    expect(screen.queryByText('5-hour window')).not.toBeInTheDocument()
    expect(screen.queryByText('Weekly window')).not.toBeInTheDocument()
  })

  it('shows windows and no monthly bar when monthly credits are disabled', async () => {
    dashboardGetMock.mockResolvedValue({
      ...base,
      claude_usage: {
        available: true,
        five_hour_available: true,
        weekly_available: true,
        five_hour_percent: 10,
        weekly_percent: 20,
        monthly_credits_enabled: false,
      },
    })
    renderPage()
    await waitFor(() => expect(screen.getByText('5-hour window')).toBeInTheDocument())
    expect(screen.getByText('Weekly window')).toBeInTheDocument()
    expect(screen.queryByText('Monthly credits')).not.toBeInTheDocument()
  })

  it('hides the section when nothing is available', async () => {
    dashboardGetMock.mockResolvedValue({
      ...base,
      claude_usage: {
        available: true,
        five_hour_available: false,
        weekly_available: false,
        five_hour_percent: 0,
        weekly_percent: 0,
        monthly_credits_enabled: false,
      },
    })
    renderPage()
    await waitFor(() => expect(screen.getByText('No usage data yet.')).toBeInTheDocument())
    expect(screen.queryByText('Claude usage')).not.toBeInTheDocument()
  })
})

describe('UsagePage monthly credits', () => {
  beforeEach(() => {
    providerUsageMock.mockReset()
    providerUsageMock.mockResolvedValue({ pools: [] })
  })

  const emptyDash = {
    label_counts: {},
    workflow_label_counts: {},
    workflow_label_run_counts: {},
    max_workers: 4,
    active_agents: [],
    intervention_queue: [],
    cost_total: { input_tokens: 0, output_tokens: 0, cost_usd: 0 },
    cost_by_provider: [],
    agent_config_stats: [],
    cost_by_day: [],
    cost_by_task: [],
    cost_by_repo: [],
    claude_usage: { available: false, five_hour_percent: 0, weekly_percent: 0 },
    repo_concurrency: [],
  }
  const pool = (over: Record<string, unknown>) => ({
    pool: 'claude:login',
    provider_config_ids: ['a'],
    provider_config_names: ['Main Claude'],
    limit_usd: 100,
    spent_usd: 85,
    percent: 85,
    reset_day: 1,
    period_start: '2025-03-01T00:00:00Z',
    resets_at: '2025-04-01T00:00:00Z',
    unpriced_run_count: 0,
    exhausted: false,
    ...over,
  })

  it('renders a row per limited pool, amber at 85% with the reset date', async () => {
    dashboardGetMock.mockResolvedValue(emptyDash)
    providerUsageMock.mockResolvedValue({ pools: [pool({})] })
    renderPage()
    await waitFor(() => expect(screen.getByText('Monthly credits', { selector: 'h2' })).toBeInTheDocument())
    expect(screen.getByText('Main Claude')).toBeInTheDocument()
    const amount = screen.getByText(/\$85\.00 \/ \$100\.00 \(85%\)/)
    expect(amount.textContent).toContain('resets Apr 1')
    expect(amount.className).toContain('text-warning')
    expect(screen.queryByText(/unpriced/i)).not.toBeInTheDocument()
  })

  it('is red at 100% and flags unpriced runs', async () => {
    dashboardGetMock.mockResolvedValue(emptyDash)
    providerUsageMock.mockResolvedValue({ pools: [pool({ spent_usd: 100, percent: 100, exhausted: true, unpriced_run_count: 3 })] })
    renderPage()
    const amount = await screen.findByText(/\$100\.00 \/ \$100\.00 \(100%\)/)
    expect(amount.className).toContain('text-danger')
    expect(screen.getByText(/Some runs unpriced \(3\)/)).toBeInTheDocument()
  })

  it('shows no section when no pool has a limit', async () => {
    dashboardGetMock.mockResolvedValue(emptyDash)
    renderPage()
    await waitFor(() => expect(providerUsageMock).toHaveBeenCalled())
    expect(screen.queryByText('Monthly credits', { selector: 'h2' })).not.toBeInTheDocument()
  })
})

describe('UsagePage unknown cost and attribution', () => {
  const base = {
    label_counts: {}, workflow_label_counts: {}, workflow_label_run_counts: {}, max_workers: 4,
    active_agents: [], intervention_queue: [], agent_config_stats: [], cost_by_task: [], cost_by_repo: [],
    claude_usage: { available: false, five_hour_percent: 0, weekly_percent: 0 }, repo_concurrency: [],
    cost_day_boundary: 'UTC',
  }
  beforeEach(() => {
    providerUsageMock.mockReset()
    providerUsageMock.mockResolvedValue({ pools: [] })
  })

  it('shows unknown, not $0.00, when only unpriced runs exist', async () => {
    dashboardGetMock.mockResolvedValue({
      ...base,
      cost_total: { input_tokens: 100, output_tokens: 50, cost_usd: 0, run_count: 2, unknown_count: 2 },
      cost_by_provider: [{ provider: 'qwen_code', unattributed: false, input_tokens: 100, output_tokens: 50, cost_usd: 0, run_count: 2, unknown_count: 2 }],
      cost_by_day: [],
    })
    renderPage()
    await waitFor(() => expect(screen.getByText('Total cost')).toBeInTheDocument())
    expect(screen.getAllByText('unknown').length).toBeGreaterThanOrEqual(2)
    expect(screen.queryByText('$0.00')).not.toBeInTheDocument()
  })

  it('shows priced cost plus the unpriced count, the unattributed row and the UTC day header', async () => {
    dashboardGetMock.mockResolvedValue({
      ...base,
      cost_total: { input_tokens: 300, output_tokens: 150, cost_usd: 3, run_count: 4, unknown_count: 1 },
      cost_by_provider: [
        { provider: 'claude', unattributed: false, input_tokens: 200, output_tokens: 100, cost_usd: 2, run_count: 2, unknown_count: 1 },
        { provider: '', unattributed: true, input_tokens: 100, output_tokens: 50, cost_usd: 1, run_count: 2, unknown_count: 0 },
      ],
      cost_by_day: [{ day: '2026-03-10', input_tokens: 300, output_tokens: 150, cost_usd: 3, run_count: 4, unknown_count: 1 }],
    })
    renderPage()
    await waitFor(() => expect(screen.getByText('Total cost')).toBeInTheDocument())
    expect(screen.getAllByText('$3.0000 + 1 unpriced').length).toBeGreaterThanOrEqual(2)
    expect(screen.getByText('$2.0000 + 1 unpriced')).toBeInTheDocument()
    expect(screen.getByText('Unattributed (deleted provider or older runs)')).toBeInTheDocument()
    expect(screen.getByText('Day (UTC)')).toBeInTheDocument()
  })
})
