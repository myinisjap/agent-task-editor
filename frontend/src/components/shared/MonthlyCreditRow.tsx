import type { ProviderCreditUsage } from '../../api/client'

/**
 * One "Monthly credits" row for a usage pool with a limit:
 * "$used / $limit (N%) · resets <Mon D>", amber at >=80%, red at >=100%.
 * Spend is tracked from ATE's own run costs; unpriced runs count as $0, so a
 * hint is shown when some runs in the period had unknown cost.
 */
export default function MonthlyCreditRow({ credit, label = 'Monthly credits' }: { credit: ProviderCreditUsage; label?: string }) {
  const percent = credit.limit_usd > 0 ? (credit.spent_usd / credit.limit_usd) * 100 : 0
  const bar = Math.min(100, Math.max(0, percent))
  const barColor = percent >= 100 ? 'bg-red-500' : percent >= 80 ? 'bg-amber-500' : 'bg-emerald-500'
  const textColor = percent >= 100 ? 'text-danger' : percent >= 80 ? 'text-warning' : 'text-fg-muted'
  const resets = new Date(credit.resets_at).toLocaleDateString(undefined, { month: 'short', day: 'numeric', timeZone: 'UTC' })

  return (
    <div data-testid="monthly-credit-row">
      <div className="flex items-center justify-between mb-1.5 gap-3">
        <span className="text-sm text-fg-muted">{label}</span>
        <span className={`text-sm font-semibold ${textColor}`}>
          ${credit.spent_usd.toFixed(2)} / ${credit.limit_usd.toFixed(2)} ({percent.toFixed(0)}%) · resets {resets}
        </span>
      </div>
      <div className="w-full h-2 rounded-full bg-surface-sunken overflow-hidden">
        <div className={`h-full rounded-full ${barColor}`} style={{ width: `${bar}%` }} />
      </div>
      {credit.unpriced_run_count > 0 && (
        <div className="text-xs text-warning mt-1">
          Some runs unpriced ({credit.unpriced_run_count}) — counted as $0, so actual spend may be higher.
        </div>
      )}
    </div>
  )
}
