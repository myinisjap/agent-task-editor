package agent

import (
	"context"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/myinisjap/agent-task-editor/backend/internal/storage/gen"
)

func (h *e2eHarness) seedFlaggedRun(t *testing.T, taskID, cfgID, model string, in, out int64) string {
	t.Helper()
	ctx := context.Background()
	id := uuid.NewString()
	if _, err := h.q.CreateAgentRun(ctx, gen.CreateAgentRunParams{ID: id, TaskID: taskID, AgentConfigID: &cfgID}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.q.SetAgentRunCompleted(ctx, gen.SetAgentRunCompletedParams{
		Status: "completed", CostUnknown: 1, CostModel: model, InputTokens: in, OutputTokens: out, ID: id,
	}); err != nil {
		t.Fatal(err)
	}
	return id
}

// A flagged run stops blocking once its model has a price: the dispatcher
// reprices before totalling, so the total is right and dispatch proceeds. A
// flagged run with no recorded model keeps blocking with its own message.
func TestCheckCostBudget_RepricesFlaggedRuns(t *testing.T) {
	h := newE2EHarness(t, &fakeProvider{})
	wfID := seedE2EWorkflow(t, h.q)
	ctx := context.Background()

	taskID, cfgID := h.seedTaskWithBudgets(t, wfID, 0, 10)
	runID := h.seedFlaggedRun(t, taskID, cfgID, "model-x", 1_000_000, 0)
	task, _ := h.q.GetTask(ctx, taskID)
	cfg, err := h.q.GetAgentConfig(ctx, cfgID)
	if err != nil {
		t.Fatal(err)
	}

	// No price yet: blocks, naming the model and what to do.
	if skip, err := h.disp.checkCostBudget(ctx, task, cfg, experimentArm{}); err != nil || !skip {
		t.Fatalf("unpriced: skip=%v err=%v, want skip", skip, err)
	}
	run, _ := h.q.GetAgentRun(ctx, *mustTask(t, h, taskID).ActiveAgentRunID)
	if run.Notes == nil || !strings.Contains(*run.Notes, "model-x") || !strings.Contains(*run.Notes, "then Retry") {
		t.Errorf("notes = %v", run.Notes)
	}

	// A price appears: the next check reprices ($2/1M in) and proceeds.
	d := NewDispatcher(h.sqlDB, h.pool, h.engine, func(AgentConfig) Provider { return &fakeProvider{} })
	d.RepriceUnknownRuns = func(ctx context.Context, tid string) (int, error) {
		rows, err := h.q.ListCostUnknownRunsForReprice(ctx, tid)
		if err != nil {
			return 0, err
		}
		for _, r := range rows {
			if r.CostModel == "model-x" {
				_ = h.q.RepriceAgentRun(ctx, gen.RepriceAgentRunParams{CostUsd: float64(r.InputTokens) / 1e6 * 2, ID: r.ID})
			}
		}
		return len(rows), nil
	}
	if skip, err := d.checkCostBudget(ctx, task, cfg, experimentArm{}); err != nil || skip {
		t.Fatalf("priced: skip=%v err=%v, want dispatch", skip, err)
	}
	got, _ := h.q.GetAgentRun(ctx, runID)
	if got.CostUsd != 2 || got.CostUnknown != 0 {
		t.Errorf("run cost=%v unknown=%v, want 2/0", got.CostUsd, got.CostUnknown)
	}

}

func TestCheckCostBudget_FlaggedRunWithoutModelKeepsBlocking(t *testing.T) {
	h := newE2EHarness(t, &fakeProvider{})
	wfID := seedE2EWorkflow(t, h.q)
	ctx := context.Background()
	d := h.disp
	taskID2, cfgID2 := h.seedTaskWithBudgets(t, wfID, 0, 10)
	h.seedFlaggedRun(t, taskID2, cfgID2, "", 1000, 0)
	task2, _ := h.q.GetTask(ctx, taskID2)
	cfg2, _ := h.q.GetAgentConfig(ctx, cfgID2)
	if skip, err := d.checkCostBudget(ctx, task2, cfg2, experimentArm{}); err != nil || !skip {
		t.Fatalf("no model: skip=%v err=%v, want skip", skip, err)
	}
	run2, _ := h.q.GetAgentRun(ctx, *mustTask(t, h, taskID2).ActiveAgentRunID)
	if run2.Notes == nil || !strings.Contains(*run2.Notes, "no recorded model") {
		t.Errorf("notes = %v", run2.Notes)
	}
}

func mustTask(t *testing.T, h *e2eHarness, id string) gen.Task {
	t.Helper()
	tk, err := h.q.GetTask(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	return tk
}

func TestCostUnknownMessage(t *testing.T) {
	if m := costUnknownMessage(2, 0, []string{"a", "b"}); m != "cost budget cannot be enforced: 2 run(s) have unknown cost - add a price for a, b at Configuration -> Pricing, then Retry" {
		t.Errorf("with model: %q", m)
	}
	if m := costUnknownMessage(0, 3, nil); !strings.Contains(m, "3 run(s) have unknown cost and no recorded model") {
		t.Errorf("no model: %q", m)
	}
}
