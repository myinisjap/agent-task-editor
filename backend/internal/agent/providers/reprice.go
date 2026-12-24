package providers

import (
	"context"

	"github.com/myinisjap/agent-task-editor/backend/internal/storage/gen"
)

// RepriceUnknownRuns prices runs that were flagged cost_unknown (no price
// existed for their model when they ran) now that resolver may have one. It
// covers one task when taskID is set, else every task, and returns how many
// runs it priced. A run without a recorded cost_model, or whose model is
// still unpriced, is left flagged.
//
// A run with a stored cache split (cache_read_tokens/cache_write_tokens, set
// by claude since migration 120) is priced per bucket. For a legacy run, or
// one from a provider that stores no split (e.g. codex, whose input_tokens
// already include cached tokens), all input_tokens are priced at the full
// input rate. That overestimates, which is the safe side for a cost limit.
func RepriceUnknownRuns(ctx context.Context, q *gen.Queries, resolver PriceResolver, taskID string) (int, error) {
	rows, err := q.ListCostUnknownRunsForReprice(ctx, taskID)
	if err != nil {
		return 0, err
	}
	n := 0
	for _, r := range rows {
		var cost float64
		var known bool
		if r.CacheReadTokens != nil && r.CacheWriteTokens != nil {
			read, write := *r.CacheReadTokens, *r.CacheWriteTokens
			plain := max(r.InputTokens-read-write, 0)
			cost, known = estimateClaudeCostUSD(ctx, resolver, r.CostModel, plain, read, write, r.OutputTokens)
		} else {
			cost, known = estimateCostUSDWithResolver(ctx, resolver, r.CostModel, r.InputTokens, r.OutputTokens)
		}
		if !known {
			continue
		}
		if err := q.RepriceAgentRun(ctx, gen.RepriceAgentRunParams{CostUsd: cost, ID: r.ID}); err != nil {
			return n, err
		}
		n++
	}
	return n, nil
}
