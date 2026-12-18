package agent

import (
	"context"
	"fmt"
	"log/slog"
	"sort"
	"time"

	"github.com/myinisjap/agent-task-editor/backend/internal/storage/gen"
	"github.com/myinisjap/agent-task-editor/backend/internal/wsevent"
)

// Per-provider monthly credit limits.
//
// Most provider CLIs never report a monthly allowance, so ATE tracks it from
// its own runs: the sum of agent_runs.cost_usd for every provider config in a
// usage pool (see usagepool.go), over the current credit period. A provider
// config carries monthly_credit_limit_usd (NULL/0 = no limit) and
// credit_reset_day (1-28, UTC midnight). A pool whose spend has reached its
// limit is skipped by the dispatcher exactly like a rate-limited pool, so the
// fallback list takes over; no task retries are spent and runs already in
// flight are never cancelled.
//
// Spend is keyed on agent_runs.created_at (like SumCostForMonth), so a long
// run that started before a reset counts in the earlier period. Runs with an
// unknown cost (unpriced model) count as $0 and are surfaced as
// UnpricedRunCount so the figure is not trusted blindly.

// creditDayLayout is the date prefix of agent_runs.created_at.
const creditDayLayout = "2006-01-02"

// creditTimeLayout matches the agent_runs.created_at storage format.
const creditTimeLayout = "2006-01-02 15:04:05"

// creditPeriod returns the credit period [start, end) containing now for a
// reset day. The day is clamped to 1..28 (so every month has it); work is in
// UTC.
func creditPeriod(now time.Time, resetDay int) (start, end time.Time) {
	if resetDay < 1 || resetDay > 28 {
		resetDay = 1
	}
	now = now.UTC()
	c := time.Date(now.Year(), now.Month(), resetDay, 0, 0, 0, 0, time.UTC)
	if now.Before(c) {
		c = c.AddDate(0, -1, 0)
	}
	return c, c.AddDate(0, 1, 0)
}

// PoolCredit is the monthly credit state of one usage pool that has a limit.
type PoolCredit struct {
	Pool                string    `json:"pool"`
	ProviderConfigIDs   []string  `json:"provider_config_ids"`
	ProviderConfigNames []string  `json:"provider_config_names"`
	LimitUSD            float64   `json:"limit_usd"`
	SpentUSD            float64   `json:"spent_usd"`
	Percent             float64   `json:"percent"`
	ResetDay            int       `json:"reset_day"`
	PeriodStart         time.Time `json:"period_start"`
	ResetsAt            time.Time `json:"resets_at"`
	// UnpricedRunCount is the number of runs in the period with unknown cost
	// (counted as $0 in SpentUSD).
	UnpricedRunCount int64 `json:"unpriced_run_count"`
	Exhausted        bool  `json:"exhausted"`
}

// BlockMessage is the human-readable block reason for an exhausted pool.
func (c *PoolCredit) BlockMessage() string {
	return fmt.Sprintf("Monthly credits used up ($%.2f / $%.2f) until %s", c.SpentUSD, c.LimitUSD, c.ResetsAt.Format("Jan 2"))
}

// computePoolCredits derives the credit state of every pool that has a limit.
//
// The pool's limit is the smallest non-zero monthly_credit_limit_usd among its
// provider configs (NULL or <= 0 means "no limit"), and the pool's reset day is
// that of the config whose limit won (ties: the smallest reset day). Spend is
// summed over every config in the pool, including those without their own
// limit, since they draw on the same account. Pools with no limit are omitted.
func computePoolCredits(pcs []gen.ProviderConfig, rows []gen.SumRunCostByProviderConfigByDayRow, now time.Time) map[string]*PoolCredit {
	out := map[string]*PoolCredit{}
	poolOf := make(map[string]string, len(pcs))
	for _, pc := range pcs {
		pool := usagePoolOf(pc)
		poolOf[pc.ID] = pool
		pcr := out[pool]
		if pcr == nil {
			pcr = &PoolCredit{Pool: pool}
			out[pool] = pcr
		}
		pcr.ProviderConfigIDs = append(pcr.ProviderConfigIDs, pc.ID)
		pcr.ProviderConfigNames = append(pcr.ProviderConfigNames, pc.Name)
		if pc.MonthlyCreditLimitUsd == nil || *pc.MonthlyCreditLimitUsd <= 0 {
			continue
		}
		lim, day := *pc.MonthlyCreditLimitUsd, int(pc.CreditResetDay)
		if day < 1 || day > 28 {
			day = 1
		}
		if pcr.LimitUSD == 0 || lim < pcr.LimitUSD || (lim == pcr.LimitUSD && day < pcr.ResetDay) {
			pcr.LimitUSD, pcr.ResetDay = lim, day
		}
	}
	for pool, c := range out {
		if c.LimitUSD <= 0 {
			delete(out, pool)
			continue
		}
		c.PeriodStart, c.ResetsAt = creditPeriod(now, c.ResetDay)
	}
	for _, r := range rows {
		if r.ProviderConfigID == nil {
			continue
		}
		c := out[poolOf[*r.ProviderConfigID]]
		if c == nil || r.Day < c.PeriodStart.Format(creditDayLayout) {
			continue
		}
		c.SpentUSD += r.CostUsd
		c.UnpricedRunCount += r.UnpricedCount
	}
	for _, c := range out {
		c.Percent = c.SpentUSD / c.LimitUSD * 100
		c.Exhausted = c.SpentUSD >= c.LimitUSD
	}
	return out
}

// LoadPoolCredits lists provider configs and computes the credit state of
// every limited pool. The runs query is skipped when no config has a limit.
// It also returns the configs so callers can derive usage pools from the same
// read.
func LoadPoolCredits(ctx context.Context, q *gen.Queries, now time.Time) (map[string]*PoolCredit, []gen.ProviderConfig, error) {
	pcs, err := q.ListProviderConfigs(ctx)
	if err != nil {
		return nil, nil, err
	}
	credits, err := loadPoolCreditsFor(ctx, q, pcs, now)
	return credits, pcs, err
}

func loadPoolCreditsFor(ctx context.Context, q *gen.Queries, pcs []gen.ProviderConfig, now time.Time) (map[string]*PoolCredit, error) {
	var earliest time.Time
	for _, pc := range pcs {
		if pc.MonthlyCreditLimitUsd == nil || *pc.MonthlyCreditLimitUsd <= 0 {
			continue
		}
		s, _ := creditPeriod(now, int(pc.CreditResetDay))
		if earliest.IsZero() || s.Before(earliest) {
			earliest = s
		}
	}
	if earliest.IsZero() {
		return map[string]*PoolCredit{}, nil
	}
	rows, err := q.SumRunCostByProviderConfigByDay(ctx, earliest.Format(creditTimeLayout))
	if err != nil {
		return nil, err
	}
	return computePoolCredits(pcs, rows, now), nil
}

// refreshPoolCredits recomputes the per-sweep credit snapshot, stores it for
// PoolCreditStatus, and publishes provider.credits_changed for each pool whose
// exhausted state flipped since the previous sweep. A read error fails open
// (no pool is treated as exhausted), like the global cost cap's read errors.
func (d *Dispatcher) refreshPoolCredits(ctx context.Context, pcs []gen.ProviderConfig) map[string]*PoolCredit {
	credits, err := loadPoolCreditsFor(ctx, d.q, pcs, time.Now())
	if err != nil {
		slog.Warn("dispatcher: compute monthly credit usage, not enforcing credit limits this sweep", "component", "dispatcher", "err", err)
		credits = map[string]*PoolCredit{}
	}

	d.creditMu.Lock()
	prev := d.creditExhausted
	d.creditState = credits
	cur := make(map[string]bool, len(credits))
	var changed []*PoolCredit
	for pool, c := range credits {
		if c.Exhausted {
			cur[pool] = true
		}
		if prev != nil && c.Exhausted != prev[pool] {
			changed = append(changed, c)
		}
	}
	for pool := range prev {
		if _, ok := credits[pool]; !ok {
			// Limit removed (or pool gone) while exhausted.
			changed = append(changed, &PoolCredit{Pool: pool, ProviderConfigIDs: []string{}})
		}
	}
	d.creditExhausted = cur
	d.creditMu.Unlock()

	if d.Publisher != nil {
		sort.Slice(changed, func(i, j int) bool { return changed[i].Pool < changed[j].Pool })
		for _, c := range changed {
			d.Publisher.Publish(wsevent.TypeProviderCreditsChanged, wsevent.ProviderCreditsChanged{
				Pool:              c.Pool,
				ProviderConfigIDs: c.ProviderConfigIDs,
				Exhausted:         c.Exhausted,
				SpentUSD:          c.SpentUSD,
				LimitUSD:          c.LimitUSD,
				ResetsAt:          c.ResetsAt,
			})
		}
	}
	return credits
}

// PoolCreditStatus returns a copy of the latest per-sweep credit snapshot,
// keyed by usage pool (only pools with a limit). Empty before the first sweep.
func (d *Dispatcher) PoolCreditStatus() map[string]*PoolCredit {
	d.creditMu.Lock()
	defer d.creditMu.Unlock()
	out := make(map[string]*PoolCredit, len(d.creditState))
	for k, v := range d.creditState {
		cp := *v
		out[k] = &cp
	}
	return out
}
