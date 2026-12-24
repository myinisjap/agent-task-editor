package agent

import "github.com/myinisjap/agent-task-editor/backend/internal/storage/gen"

// applyRunUsage copies everything a Result knows about a run's spend onto the
// SetAgentRunCompleted params: tokens, cost, the unpriced flag, the priced
// model, the turn count and the provider's cumulative session cost.
//
// Every writer of a run's final row must go through this one function.
// SetAgentRunCompleted overwrites every column, so a writer that forgets a
// field silently clobbers it, and a run that ends without recording
// session_cost_usd makes the next resumed run bill the earlier part again.
// A zero SessionCostUSD is sent as NULL, which keeps any stored value.
func applyRunUsage(p *gen.SetAgentRunCompletedParams, r Result) {
	p.InputTokens = r.InputTokens
	p.OutputTokens = r.OutputTokens
	p.CostUsd = r.CostUSD
	p.CostUnknown = 0
	if r.CostUnknown {
		p.CostUnknown = 1
	}
	p.CostModel = r.PricedModel
	// No split is known (NULL) unless the provider reported cache tokens; a
	// run with none is priced identically either way.
	p.CacheReadTokens, p.CacheWriteTokens = nil, nil
	if r.CacheReadTokens > 0 || r.CacheWriteTokens > 0 {
		rd, wr := r.CacheReadTokens, r.CacheWriteTokens
		p.CacheReadTokens, p.CacheWriteTokens = &rd, &wr
	}
	p.TurnsUsed = r.TurnsUsed
	p.SessionCostUsd = nil
	if r.SessionCostUSD > 0 {
		v := r.SessionCostUSD
		p.SessionCostUsd = &v
	}
}
