package providers

import (
	"context"
	"fmt"
)

// costWatchdog projects a run's total cost (prior-runs spend plus this run's
// cumulative token usage, priced via resolver) as incremental usage arrives,
// and reports when that projection crosses the task's warning threshold or
// hard budget. It is deliberately a pure, side-effect-free accumulator — the
// caller (claude.go/qwen.go's stdout scan loop) owns cancelling the
// subprocess and constructing agent.ErrCostBudgetExceeded.
//
// Cost here is an *estimate*: it is derived from incremental token counts via
// the pricing table (see pricing.go), not the provider's own authoritative
// billed cost, which (for claude/qwen) is only known once the run's terminal
// "result" event arrives — too late for a mid-run kill switch to use. Under a
// subscription plan where the real marginal cost is $0, this estimate can
// still be nonzero and can still trigger a kill; operators relying on budgets
// under a subscription should size MaxCostUSD generously or leave it unset.
// See docs/agents.md's "Cost Budgets" section.
type costWatchdog struct {
	budget    float64
	spent     float64
	warnRatio float64
	resolver  PriceResolver
	model     string // the model the run is priced by (see observeReportedModel)

	configured    string
	checked       bool
	noPriceLogged bool
	warned        bool
}

// newCostWatchdog constructs a watchdog for one run. budget<=0 disables the
// watchdog entirely (observe always reports no warn/exceeded). warnRatio<=0
// or >1 disables the early warning but leaves the hard kill switch active.
func newCostWatchdog(budget, spent, warnRatio float64, resolver PriceResolver, model string) *costWatchdog {
	return &costWatchdog{budget: budget, spent: spent, warnRatio: warnRatio, resolver: resolver, model: model, configured: model}
}

// active reports whether this watchdog can do anything useful — i.e. a
// budget is configured. Callers should skip the pricing lookup entirely
// (and thus never risk misclassifying an unpriced model as $0 exceeded) when
// this is false.
func (w *costWatchdog) active() bool {
	return w != nil && w.budget > 0
}

// observeReportedModel records the model the CLI reported (the stream-json
// "system"/"init" event) and picks the model the run is priced by. The
// reported model wins when it has a price, even when a model is configured:
// the configured name may be a short alias ("sonnet", "opus", "haiku") that
// has no price row. Otherwise the configured model is kept if priced. When
// neither is priced, w.model becomes the reported id (so the run's recorded
// cost_model is the real id) and unenforceable=true is returned exactly once
// and only when a budget is set, so the caller can log that the limit can't
// be enforced. It updates the model even when the watchdog is inactive (no
// budget), so a cancelled run's partial cost is still priced correctly.
// Pass reported="" (see checkPriced) when no init event has arrived.
func (w *costWatchdog) observeReportedModel(ctx context.Context, reported string) (unenforceable bool) {
	if w == nil {
		return false
	}
	w.checked = true
	w.model = pickPricedModel(ctx, w.resolver, reported, w.configured)
	resolver := w.resolver
	if resolver == nil {
		resolver = defaultPriceResolver{}
	}
	if _, _, ok := resolver.Price(ctx, w.model); ok {
		return false
	}
	if w.noPriceLogged || !w.active() {
		return false
	}
	w.noPriceLogged = true
	return true
}

// checkPriced is observeReportedModel for a run whose CLI has not reported a
// model yet: called before the first usage observation so an unpriced
// configured model is still reported once. A no-op after the first call.
func (w *costWatchdog) checkPriced(ctx context.Context) (unenforceable bool) {
	if w == nil || w.checked {
		return false
	}
	return w.observeReportedModel(ctx, "")
}

// unpricedMessage is the one-line run-log entry written when the limit can't
// be enforced because neither the reported nor the configured model has a
// price.
func (w *costWatchdog) unpricedMessage() string {
	return fmt.Sprintf("cost watchdog: no price for model %q (configured %q) - the cost limit ($%.2f) can't be enforced for this run; add a price at Configuration -> Pricing", w.model, w.configured, w.budget)
}

// observe takes the run's *cumulative* token usage so far (not a per-message
// delta — see claude.go/qwen.go, which track a running total across
// assistant-message events, deduping by message.id) and returns the current
// projected total cost, whether this call newly crosses the warning
// threshold (fires at most once per watchdog instance), and whether it
// crosses the hard budget.
//
// cacheReadTokens/cacheWriteTokens are claude/qwen's cache_read_input_tokens/
// cache_creation_input_tokens counters — additional to inputTokens, not a
// subset of it (see runUsage) — priced at their own resolver rates via
// estimateClaudeCostUSD (cache reads well below, cache writes somewhat
// above, the full input rate) rather than at the full input rate, which used
// to over-project cost by several times on a typical cache-heavy agent run.
// Callers with no cache counters to report (or a provider that doesn't
// distinguish them) pass 0 for both, which is equivalent to the old
// input/output-only projection.
//
// known=false (model not in the pricing table) always reports
// (0, false, false) — an unpriced model can't be projected, so the watchdog
// is a silent no-op rather than risking a false-positive kill from a bogus
// $0/$∞ estimate.
func (w *costWatchdog) observe(ctx context.Context, inputTokens, cacheReadTokens, cacheWriteTokens, outputTokens int64) (projected float64, warn bool, exceeded bool) {
	if !w.active() {
		return 0, false, false
	}
	incremental, known := estimateClaudeCostUSD(ctx, w.resolver, w.model, inputTokens, cacheReadTokens, cacheWriteTokens, outputTokens)
	if !known {
		return 0, false, false
	}
	projected = w.spent + incremental
	if w.warnRatio > 0 && w.warnRatio <= 1 && !w.warned && projected >= w.warnRatio*w.budget {
		w.warned = true
		warn = true
	}
	exceeded = projected >= w.budget
	return projected, warn, exceeded
}
