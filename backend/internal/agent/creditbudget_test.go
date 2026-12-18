package agent

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/myinisjap/agent-task-editor/backend/internal/storage"
	"github.com/myinisjap/agent-task-editor/backend/internal/storage/gen"
	"github.com/myinisjap/agent-task-editor/backend/internal/wsevent"
)

func utc(y int, m time.Month, d, h int) time.Time { return time.Date(y, m, d, h, 0, 0, 0, time.UTC) }

func TestCreditPeriod(t *testing.T) {
	est := time.FixedZone("EST", -5*3600)
	cases := []struct {
		name       string
		now        time.Time
		day        int
		start, end time.Time
	}{
		{"day1 mid-month", utc(2025, 3, 17, 10), 1, utc(2025, 3, 1, 0), utc(2025, 4, 1, 0)},
		{"day1 exactly at midnight", utc(2025, 3, 1, 0), 1, utc(2025, 3, 1, 0), utc(2025, 4, 1, 0)},
		{"day15 before reset", utc(2025, 3, 14, 23), 15, utc(2025, 2, 15, 0), utc(2025, 3, 15, 0)},
		{"day15 at reset", utc(2025, 3, 15, 0), 15, utc(2025, 3, 15, 0), utc(2025, 4, 15, 0)},
		{"year boundary", utc(2025, 1, 5, 0), 15, utc(2024, 12, 15, 0), utc(2025, 1, 15, 0)},
		{"december rolls into next year", utc(2024, 12, 20, 0), 15, utc(2024, 12, 15, 0), utc(2025, 1, 15, 0)},
		{"non-UTC input converted", time.Date(2025, 3, 14, 20, 0, 0, 0, est), 15, utc(2025, 3, 15, 0), utc(2025, 4, 15, 0)},
		{"zero clamps to 1", utc(2025, 3, 17, 0), 0, utc(2025, 3, 1, 0), utc(2025, 4, 1, 0)},
		{"29 clamps to 1", utc(2025, 3, 17, 0), 29, utc(2025, 3, 1, 0), utc(2025, 4, 1, 0)},
	}
	for _, c := range cases {
		s, e := creditPeriod(c.now, c.day)
		if !s.Equal(c.start) || !e.Equal(c.end) {
			t.Errorf("%s: got [%s, %s), want [%s, %s)", c.name, s, e, c.start, c.end)
		}
	}
}

func fptr(f float64) *float64 { return &f }

func mkPC(id, provider, env string, limit *float64, day int64) gen.ProviderConfig {
	return gen.ProviderConfig{ID: id, Name: "n-" + id, Provider: provider, Env: env, MonthlyCreditLimitUsd: limit, CreditResetDay: day}
}

func row(pc, day string, cost float64, unpriced int64) gen.SumRunCostByProviderConfigByDayRow {
	return gen.SumRunCostByProviderConfigByDayRow{ProviderConfigID: &pc, Day: day, CostUsd: cost, UnpricedCount: unpriced}
}

func TestComputePoolCredits(t *testing.T) {
	now := utc(2025, 3, 20, 12)

	t.Run("shared login pool sums spend and smallest limit wins with its reset day", func(t *testing.T) {
		pcs := []gen.ProviderConfig{
			mkPC("a", "claude", `{}`, fptr(500), 1),
			mkPC("b", "claude", `{}`, fptr(200), 15),
			mkPC("c", "claude", `{}`, nil, 1), // no own limit, still draws on the pool
		}
		rows := []gen.SumRunCostByProviderConfigByDayRow{
			row("a", "2025-03-16", 50, 1),
			row("b", "2025-03-18", 30, 2),
			row("c", "2025-03-19", 20, 0),
			row("a", "2025-03-14", 999, 9), // before the day-15 period start
		}
		got := computePoolCredits(pcs, rows, now)
		if len(got) != 1 {
			t.Fatalf("want one pool, got %d", len(got))
		}
		c := got["claude:login"]
		if c == nil {
			t.Fatalf("missing claude:login pool: %+v", got)
		}
		if c.LimitUSD != 200 || c.ResetDay != 15 {
			t.Errorf("limit/day = %v/%d, want 200/15", c.LimitUSD, c.ResetDay)
		}
		if c.SpentUSD != 100 || c.UnpricedRunCount != 3 {
			t.Errorf("spent/unpriced = %v/%d, want 100/3", c.SpentUSD, c.UnpricedRunCount)
		}
		if c.Percent != 50 || c.Exhausted {
			t.Errorf("percent/exhausted = %v/%v", c.Percent, c.Exhausted)
		}
		if !c.ResetsAt.Equal(utc(2025, 4, 15, 0)) {
			t.Errorf("resets_at = %v", c.ResetsAt)
		}
		if len(c.ProviderConfigIDs) != 3 {
			t.Errorf("ids = %v", c.ProviderConfigIDs)
		}
	})

	t.Run("own-credential config stays a separate pool", func(t *testing.T) {
		pcs := []gen.ProviderConfig{
			mkPC("a", "claude", `{}`, fptr(100), 1),
			mkPC("k", "claude", `{"ANTHROPIC_API_KEY":"x"}`, fptr(100), 1),
		}
		got := computePoolCredits(pcs, []gen.SumRunCostByProviderConfigByDayRow{row("k", "2025-03-10", 100, 0)}, now)
		if len(got) != 2 {
			t.Fatalf("want 2 pools, got %d", len(got))
		}
		if !got["k"].Exhausted || got["claude:login"].Exhausted || got["claude:login"].SpentUSD != 0 {
			t.Errorf("unexpected: k=%+v login=%+v", got["k"], got["claude:login"])
		}
	})

	t.Run("pools without a limit are omitted", func(t *testing.T) {
		pcs := []gen.ProviderConfig{mkPC("a", "claude", `{}`, nil, 1), mkPC("b", "codex_cli", `{}`, fptr(0), 1)}
		if got := computePoolCredits(pcs, nil, now); len(got) != 0 {
			t.Errorf("want none, got %v", got)
		}
	})

	t.Run("spend equal to limit is exhausted", func(t *testing.T) {
		pcs := []gen.ProviderConfig{mkPC("a", "opencode", `{}`, fptr(10), 1)}
		got := computePoolCredits(pcs, []gen.SumRunCostByProviderConfigByDayRow{row("a", "2025-03-01", 10, 0)}, now)
		if !got["a"].Exhausted || got["a"].Percent != 100 {
			t.Errorf("got %+v", got["a"])
		}
	})
}

func TestPoolCreditRefresh_PublishesOnTransitionOnly(t *testing.T) {
	ctx := context.Background()
	f, err := os.CreateTemp("", "credit-*.db")
	if err != nil {
		t.Fatal(err)
	}
	_ = f.Close()
	t.Cleanup(func() { _ = os.Remove(f.Name()) })
	db, err := storage.Open(f.Name())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	q := gen.New(db.SQL())

	wf, _ := q.CreateWorkflow(ctx, gen.CreateWorkflowParams{ID: uuid.NewString(), Name: "wf"})
	repoID := uuid.NewString()
	if _, err := q.CreateRepo(ctx, gen.CreateRepoParams{ID: repoID, Name: "r", Path: t.TempDir(), WorkflowID: &wf.ID}); err != nil {
		t.Fatal(err)
	}
	taskID := uuid.NewString()
	if _, err := q.CreateTask(ctx, gen.CreateTaskParams{ID: taskID, Title: "t", WorkflowID: wf.ID, RepoID: repoID, Label: "x"}); err != nil {
		t.Fatal(err)
	}
	limit := 10.0
	pc, err := q.CreateProviderConfig(ctx, gen.CreateProviderConfigParams{
		ID: uuid.NewString(), Name: "p", Provider: "fake", Model: "m", Env: "{}",
		MonthlyCreditLimitUsd: &limit, CreditResetDay: 1,
	})
	if err != nil {
		t.Fatal(err)
	}

	pub := &recordingPub{}
	d := &Dispatcher{q: q, Publisher: pub}
	pcs := []gen.ProviderConfig{pc}

	d.refreshPoolCredits(ctx, pcs)
	d.refreshPoolCredits(ctx, pcs)
	if n := pub.count(wsevent.TypeProviderCreditsChanged); n != 0 {
		t.Fatalf("no transition yet, got %d events", n)
	}
	if st := d.PoolCreditStatus(); len(st) != 1 || st[pc.ID].Exhausted {
		t.Fatalf("status = %+v", st)
	}

	runID := uuid.NewString()
	if _, err := q.CreateAgentRun(ctx, gen.CreateAgentRunParams{ID: runID, TaskID: taskID}); err != nil {
		t.Fatal(err)
	}
	if _, err := db.SQL().ExecContext(ctx, `UPDATE agent_runs SET provider_config_id = ?, cost_usd = 12, status = 'completed' WHERE id = ?`, pc.ID, runID); err != nil {
		t.Fatal(err)
	}
	d.refreshPoolCredits(ctx, pcs)
	d.refreshPoolCredits(ctx, pcs)
	if n := pub.count(wsevent.TypeProviderCreditsChanged); n != 1 {
		t.Fatalf("want exactly 1 event after exhaustion, got %d", n)
	}
	if st := d.PoolCreditStatus(); !st[pc.ID].Exhausted {
		t.Fatalf("expected exhausted: %+v", st[pc.ID])
	}

	// Limit removed: exhausted -> available again publishes once.
	pc.MonthlyCreditLimitUsd = nil
	d.refreshPoolCredits(ctx, []gen.ProviderConfig{pc})
	if n := pub.count(wsevent.TypeProviderCreditsChanged); n != 2 {
		t.Fatalf("want 2 events after clearing, got %d", n)
	}
}
