import { useState } from 'react'
import { PageFrame } from '../components/ui'
import { useNavigate } from 'react-router-dom'
import { useDashboard } from '../lib/useDashboard'
import HelpModal from '../components/shared/HelpModal'
import { UsageHelp } from '../components/shared/pageHelp'
import MonthlyCreditRow from '../components/shared/MonthlyCreditRow'
import { formatCost } from '../lib/cost'
import { useProviderCredits } from '../lib/useProviderCredits'
import { UsageBar, CostBudgetBar, MonthlyCreditsBar, claudeUsageWindows } from '../components/insights/UsageBars'

export default function UsagePage() {
  const navigate = useNavigate()
  const { dash } = useDashboard()
  const [showHelp, setShowHelp] = useState(false)
  const { pools: creditPools } = useProviderCredits()
  const cw = claudeUsageWindows(dash?.claude_usage)

  return (
    <PageFrame title="Cost & Usage" help={{ onClick: () => setShowHelp(true), title: 'About cost & usage' }}>

      {showHelp && (
        <HelpModal title="About Cost & Usage" onClose={() => setShowHelp(false)}>
          <UsageHelp />
        </HelpModal>
      )}

      {/* Claude usage (live 5-hour / weekly rate-limit utilization) */}
      {dash && (cw.any || dash.claude_usage?.rate_limited) && (
        <section className="mb-8">
          <h2 className="text-xs font-medium text-fg-subtle uppercase tracking-wide mb-3">Claude usage</h2>
          {cw.any ? (
            <div className="bg-surface-raised rounded-lg border border-border p-4 flex flex-col gap-4">
              {cw.showFiveHour && (
              <UsageBar
                label="5-hour window"
                percent={dash.claude_usage.five_hour_percent ?? 0}
                resetsAt={dash.claude_usage.five_hour_resets_at}
              />
              )}
              {cw.showWeekly && (
              <UsageBar
                label="Weekly window"
                percent={dash.claude_usage.weekly_percent ?? 0}
                resetsAt={dash.claude_usage.weekly_resets_at}
              />
              )}
              {cw.showMonthly && (
                <MonthlyCreditsBar
                  label="Monthly credits"
                  used={dash.claude_usage.monthly_credits_used ?? 0}
                  limit={dash.claude_usage.monthly_credits_limit ?? 0}
                  percent={dash.claude_usage.monthly_credits_percent ?? 0}
                />
              )}
            </div>
          ) : (
            <div className="bg-surface-raised rounded-lg border border-border p-4">
              <p className="text-sm text-fg-muted">
                Usage temporarily unavailable —{' '}
                <span className="text-fg-subtle">
                  Claude's usage API is rate-limiting requests. This will refresh automatically.
                </span>
              </p>
            </div>
          )}
        </section>
      )}

      {/* Global daily/monthly spend ceiling, if configured (MAX_DAILY_COST_USD / MAX_MONTHLY_COST_USD) */}
      {dash && dash.global_cost_budget && (
        <section className="mb-8">
          <h2 className="text-xs font-medium text-fg-subtle uppercase tracking-wide mb-3">Global spend ceiling</h2>
          <div className="bg-surface-raised rounded-lg border border-border p-4 flex flex-col gap-4">
            {dash.global_cost_budget.tripped && (
              <div className="text-sm text-danger bg-red-950/40 border border-red-900 rounded px-3 py-2">
                Dispatch is halted: the {dash.global_cost_budget.tripped_reason} spend cap has been reached.
                Running work will finish, but no new runs will start until spend drops back under the cap.
              </div>
            )}
            {dash.global_cost_budget.daily_limit_usd > 0 && (
              <CostBudgetBar
                label="Today"
                spent={dash.global_cost_budget.daily_spent_usd}
                limit={dash.global_cost_budget.daily_limit_usd}
                forecast={dash.global_cost_budget.daily_forecast_usd}
              />
            )}
            {dash.global_cost_budget.monthly_limit_usd > 0 && (
              <CostBudgetBar
                label="This month"
                spent={dash.global_cost_budget.monthly_spent_usd}
                limit={dash.global_cost_budget.monthly_limit_usd}
                forecast={dash.global_cost_budget.monthly_forecast_usd}
              />
            )}
          </div>
        </section>
      )}

      {/* Per-pool monthly credit allowance (provider config monthly_credit_limit_usd) */}
      {creditPools.length > 0 && (
        <section className="mb-8">
          <h2 className="text-xs font-medium text-fg-subtle uppercase tracking-wide mb-3">Monthly credits</h2>
          <div className="bg-surface-raised rounded-lg border border-border p-4 flex flex-col gap-4">
            {creditPools.map((p) => (
              <MonthlyCreditRow key={p.pool} credit={p} label={p.provider_config_names.join(', ')} />
            ))}
          </div>
        </section>
      )}

      {/* Cost & usage */}
      {dash && dash.cost_total && (dash.cost_total.input_tokens > 0 || dash.cost_total.output_tokens > 0 || (dash.cost_by_provider?.length ?? 0) > 0) && (
        <section className="mb-8">
          <h2 className="text-xs font-medium text-fg-subtle uppercase tracking-wide mb-3">Cost &amp; usage</h2>
          <div className="bg-surface-raised rounded-lg border border-border p-4 mb-3">
            <div className="flex flex-wrap gap-6">
              <div>
                <div className="text-xs text-fg-subtle">Total cost</div>
                <div className="text-lg font-semibold text-fg">
                  {formatCost(dash.cost_total.cost_usd, dash.cost_total.unknown_count)}
                </div>
              </div>
              <div>
                <div className="text-xs text-fg-subtle">Input tokens</div>
                <div className="text-lg font-semibold text-fg">
                  {dash.cost_total.input_tokens.toLocaleString()}
                </div>
              </div>
              <div>
                <div className="text-xs text-fg-subtle">Output tokens</div>
                <div className="text-lg font-semibold text-fg">
                  {dash.cost_total.output_tokens.toLocaleString()}
                </div>
              </div>
            </div>
            <p className="text-xs text-fg-subtle mt-3">
              Counts every run that used tokens, whatever its ending (including cancelled and
              interrupted runs). claude and opencode report their own authoritative cost (which may be
              $0 under a subscription plan); codex_cli, antigravity and qwen_code are estimated from a
              token-based pricing table, as is a claude or qwen run that ended before the CLI reported
              its final figure. A run whose model has no price counts as unpriced and is shown as
              "unknown" or "+ n unpriced" instead of $0.00. Days are UTC.
            </p>
          </div>

          {dash.cost_by_provider && dash.cost_by_provider.length > 0 && (
            <div className="bg-surface-raised rounded-lg border border-border overflow-x-auto">
              <table className="w-full text-sm">
                <thead>
                  <tr className="text-xs text-fg-subtle border-b border-border">
                    <th className="text-left px-4 py-2">Provider</th>
                    <th className="text-right px-4 py-2">Runs</th>
                    <th className="text-right px-4 py-2">Input tok</th>
                    <th className="text-right px-4 py-2">Output tok</th>
                    <th className="text-right px-4 py-2">Cost</th>
                  </tr>
                </thead>
                <tbody>
                  {dash.cost_by_provider.map((p) => (
                    <tr key={p.provider || 'unattributed'} className="border-b border-border last:border-0">
                      <td className="px-4 py-2.5 text-fg">
                        {p.unattributed || !p.provider ? (
                          <span title="Runs with no recorded provider: older runs, or a provider config deleted before the provider was recorded.">
                            Unattributed (deleted provider or older runs)
                          </span>
                        ) : (
                          p.provider
                        )}
                      </td>
                      <td className="px-4 py-2.5 text-fg-muted text-xs text-right">{p.run_count.toLocaleString()}</td>
                      <td className="px-4 py-2.5 text-fg-muted text-xs text-right">{p.input_tokens.toLocaleString()}</td>
                      <td className="px-4 py-2.5 text-fg-muted text-xs text-right">{p.output_tokens.toLocaleString()}</td>
                      <td className="px-4 py-2.5 text-fg text-xs text-right">
                        {formatCost(p.cost_usd, p.unknown_count)}
                      </td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          )}

          {dash.cost_by_day && dash.cost_by_day.length > 0 && (
            <div className="bg-surface-raised rounded-lg border border-border overflow-x-auto mt-3">
              <table className="w-full text-sm">
                <thead>
                  <tr className="text-xs text-fg-subtle border-b border-border">
                    <th className="text-left px-4 py-2">Day (UTC)</th>
                    <th className="text-right px-4 py-2">Runs</th>
                    <th className="text-right px-4 py-2">Input tok</th>
                    <th className="text-right px-4 py-2">Output tok</th>
                    <th className="text-right px-4 py-2">Cost</th>
                    <th className="text-left px-4 py-2 w-32"></th>
                  </tr>
                </thead>
                <tbody>
                  {(() => {
                    const maxDayCost = Math.max(...dash.cost_by_day.map((d) => d.cost_usd), 0.0001)
                    return dash.cost_by_day.map((d) => (
                      <tr key={d.day} className="border-b border-border last:border-0">
                        <td className="px-4 py-2.5 text-fg text-xs">{d.day}</td>
                        <td className="px-4 py-2.5 text-fg-muted text-xs text-right">{d.run_count.toLocaleString()}</td>
                        <td className="px-4 py-2.5 text-fg-muted text-xs text-right">{d.input_tokens.toLocaleString()}</td>
                        <td className="px-4 py-2.5 text-fg-muted text-xs text-right">{d.output_tokens.toLocaleString()}</td>
                        <td className="px-4 py-2.5 text-fg text-xs text-right">
                          {formatCost(d.cost_usd, d.unknown_count)}
                        </td>
                        <td className="px-4 py-2.5">
                          <div className="w-28 h-1.5 rounded-full bg-surface-sunken overflow-hidden">
                            <div
                              className="h-full rounded-full bg-indigo-500"
                              style={{ width: `${(d.cost_usd / maxDayCost) * 100}%` }}
                            />
                          </div>
                        </td>
                      </tr>
                    ))
                  })()}
                </tbody>
              </table>
            </div>
          )}

          {dash.cost_by_repo && dash.cost_by_repo.length > 0 && (
            <div className="bg-surface-raised rounded-lg border border-border overflow-x-auto mt-3">
              <div className="px-4 pt-3 pb-1 text-xs text-fg-subtle">Cost by repo</div>
              <table className="w-full text-sm">
                <thead>
                  <tr className="text-xs text-fg-subtle border-b border-border">
                    <th className="text-left px-4 py-2">Repo</th>
                    <th className="text-right px-4 py-2">Runs</th>
                    <th className="text-right px-4 py-2">Input tok</th>
                    <th className="text-right px-4 py-2">Output tok</th>
                    <th className="text-right px-4 py-2">Cost</th>
                  </tr>
                </thead>
                <tbody>
                  {dash.cost_by_repo.map((rc) => (
                    <tr key={rc.repo_id} className="border-b border-border last:border-0">
                      <td className="px-4 py-2.5 text-fg">{rc.repo_name || rc.repo_id}</td>
                      <td className="px-4 py-2.5 text-fg-muted text-xs text-right">{rc.run_count.toLocaleString()}</td>
                      <td className="px-4 py-2.5 text-fg-muted text-xs text-right">{rc.input_tokens.toLocaleString()}</td>
                      <td className="px-4 py-2.5 text-fg-muted text-xs text-right">{rc.output_tokens.toLocaleString()}</td>
                      <td className="px-4 py-2.5 text-fg text-xs text-right">
                        {formatCost(rc.cost_usd, rc.unknown_count)}
                      </td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          )}

          {dash.cost_by_task && dash.cost_by_task.length > 0 && (
            <div className="bg-surface-raised rounded-lg border border-border overflow-x-auto mt-3">
              <div className="px-4 pt-3 pb-1 text-xs text-fg-subtle">Top tasks by cost</div>
              <table className="w-full text-sm">
                <thead>
                  <tr className="text-xs text-fg-subtle border-b border-border">
                    <th className="text-left px-4 py-2">Task</th>
                    <th className="text-right px-4 py-2">Input tok</th>
                    <th className="text-right px-4 py-2">Output tok</th>
                    <th className="text-right px-4 py-2">Cost</th>
                  </tr>
                </thead>
                <tbody>
                  {dash.cost_by_task.map((tc) => (
                    <tr key={tc.task_id} className="border-b border-border last:border-0">
                      <td className="px-4 py-2.5 text-fg">
                        <button
                          onClick={() => navigate(`/tasks/${tc.task_id}`)}
                          className="hover:text-slate-50 hover:underline truncate max-w-xs text-left"
                        >
                          {tc.task_title || tc.task_id}
                        </button>
                      </td>
                      <td className="px-4 py-2.5 text-fg-muted text-xs text-right">{tc.input_tokens.toLocaleString()}</td>
                      <td className="px-4 py-2.5 text-fg-muted text-xs text-right">{tc.output_tokens.toLocaleString()}</td>
                      <td className="px-4 py-2.5 text-fg text-xs text-right">
                        {formatCost(tc.cost_usd, tc.unknown_count)}
                      </td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          )}
        </section>
      )}

      {dash &&
        !cw.any &&
        !dash.claude_usage?.rate_limited &&
        !(dash.cost_total && (dash.cost_total.input_tokens > 0 || dash.cost_total.output_tokens > 0 || (dash.cost_by_provider?.length ?? 0) > 0)) && (
          <p className="text-sm text-fg-subtle">No usage data yet.</p>
        )}

      {!dash && (
        <p className="text-sm text-fg-muted">Loading…</p>
      )}
    </PageFrame>
  )
}
