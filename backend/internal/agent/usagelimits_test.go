package agent

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/myinisjap/agent-task-editor/backend/internal/storage"
	"github.com/myinisjap/agent-task-editor/backend/internal/storage/gen"
)

func TestUsageLimitHolds(t *testing.T) {
	ctx := context.Background()
	db, err := storage.Open(filepath.Join(t.TempDir(), "u.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	q := gen.New(db.SQL())

	limit := 10.0
	mk := func(name string, lim *float64) gen.ProviderConfig {
		pc, err := q.CreateProviderConfig(ctx, gen.CreateProviderConfigParams{
			ID: uuid.NewString(), Name: name, Provider: "opencode", Model: "m", Env: "{}",
			MonthlyCreditLimitUsd: lim, CreditResetDay: 1,
		})
		if err != nil {
			t.Fatal(err)
		}
		return pc
	}
	known := mk("known", nil)
	unknown := mk("unknown", nil)
	credit := mk("credit", &limit)

	d := &Dispatcher{q: q, RateLimits: NewRateLimitRegistry()}
	if got, err := d.UsageLimitHolds(ctx); err != nil || len(got) != 0 || got == nil {
		t.Fatalf("empty: %v %v", got, err)
	}

	reset := time.Now().Add(time.Hour)
	d.RateLimits.Block(known.ID, reset)
	d.RateLimits.BlockUnknownReset(unknown.ID, AgentConfig{})
	d.RateLimits.EnableResetChecks()
	d.RateLimits.BlockUnknownReset(unknown.ID, AgentConfig{})
	d.refreshPoolCredits(ctx, []gen.ProviderConfig{credit})
	d.creditMu.Lock()
	d.creditState[credit.ID].Exhausted = true
	d.creditState[credit.ID].SpentUSD = 12
	d.creditMu.Unlock()

	got, err := d.UsageLimitHolds(ctx)
	if err != nil {
		t.Fatal(err)
	}
	by := map[string]UsageLimitHold{}
	for _, h := range got {
		by[h.Pool] = h
	}
	if h := by[known.ID]; h.Kind != UsageLimitRate || h.ResetsAt == nil || h.ProviderConfigNames[0] != "known" || h.Provider != "opencode" {
		t.Errorf("known: %+v", h)
	}
	if h, ok := by[unknown.ID]; !ok || h.ResetsAt != nil {
		t.Errorf("unknown reset must be nil: %+v", h)
	}
	if h := by[credit.ID]; h.Kind != UsageLimitCredits || h.LimitUSD != 10 || h.SpentUSD != 12 || h.ResetsAt == nil {
		t.Errorf("credit: %+v", h)
	}
}
