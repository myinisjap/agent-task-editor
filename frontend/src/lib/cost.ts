/**
 * Formats a spend figure together with the number of runs that had no known
 * price (the API's unknown_count). Those runs add nothing to the USD figure, so
 * showing a bare $0.00 would be wrong:
 *   - only unpriced runs, no priced cost  -> "unknown"
 *   - priced cost plus unpriced runs      -> "$1.50 + 2 unpriced"
 *   - otherwise                           -> "$1.50" (or "$0.00" for none)
 * `decimals` is 4 in the usage tables (small per-run costs) and 2 on summaries.
 */
export function formatCost(usd: number, unknownCount: number | undefined | null, decimals = 4): string {
  const unknown = unknownCount ?? 0
  if (unknown > 0 && usd <= 0) return 'unknown'
  const base = usd > 0 ? `$${usd.toFixed(decimals)}` : '$0.00'
  return unknown > 0 ? `${base} + ${unknown} unpriced` : base
}
