package agent

import (
	"context"
	"sort"
	"time"
)

// Kinds of UsageLimitHold.
const (
	UsageLimitRate    = "rate_limit"
	UsageLimitCredits = "credits"
)

// UsageLimitHold is an account (usage pool) that dispatch is holding off on
// because it hit its provider usage limit or its monthly credit limit.
type UsageLimitHold struct {
	Pool                string   `json:"pool"`
	Provider            string   `json:"provider"`
	ProviderConfigIDs   []string `json:"provider_config_ids"`
	ProviderConfigNames []string `json:"provider_config_names"`
	Kind                string   `json:"kind"`
	// ResetsAt is nil when the reset time is unknown.
	ResetsAt *time.Time `json:"resets_at"`
	// SpentUSD/LimitUSD are set for credit holds only.
	SpentUSD float64 `json:"spent_usd"`
	LimitUSD float64 `json:"limit_usd"`
}

// UsageLimitHolds lists the usage pools currently held off: those blocked by
// a provider rate/usage limit and those over their monthly credit limit. One
// small query plus in-memory state; safe to call on every Health request.
func (d *Dispatcher) UsageLimitHolds(ctx context.Context) ([]UsageLimitHold, error) {
	pcs, err := d.q.ListProviderConfigs(ctx)
	if err != nil {
		return nil, err
	}
	type member struct{ id, name, provider string }
	members := map[string][]member{}
	for _, pc := range pcs {
		pool := usagePoolOf(pc)
		members[pool] = append(members[pool], member{pc.ID, pc.Name, pc.Provider})
	}
	fill := func(h *UsageLimitHold) {
		h.ProviderConfigIDs, h.ProviderConfigNames = []string{}, []string{}
		for _, m := range members[h.Pool] {
			h.ProviderConfigIDs = append(h.ProviderConfigIDs, m.id)
			h.ProviderConfigNames = append(h.ProviderConfigNames, m.name)
			h.Provider = m.provider
		}
	}

	var out []UsageLimitHold
	if d.RateLimits != nil {
		for _, b := range d.RateLimits.ActiveBlocks() {
			h := UsageLimitHold{Pool: b.Pool, Kind: UsageLimitRate}
			if !b.UnknownReset {
				until := b.Until
				h.ResetsAt = &until
			}
			fill(&h)
			if len(h.ProviderConfigIDs) == 0 {
				continue // pool no longer maps to any provider config
			}
			out = append(out, h)
		}
	}
	for _, c := range d.PoolCreditStatus() {
		if !c.Exhausted {
			continue
		}
		resets := c.ResetsAt
		h := UsageLimitHold{Pool: c.Pool, Kind: UsageLimitCredits, ResetsAt: &resets, SpentUSD: c.SpentUSD, LimitUSD: c.LimitUSD}
		fill(&h)
		out = append(out, h)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Pool != out[j].Pool {
			return out[i].Pool < out[j].Pool
		}
		return out[i].Kind < out[j].Kind
	})
	if out == nil {
		out = []UsageLimitHold{}
	}
	return out, nil
}
