package agent

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/myinisjap/agent-task-editor/backend/internal/storage/gen"
)

// setProviderCreditLimit sets a provider config's monthly credit limit.
func setProviderCreditLimit(t *testing.T, q *gen.Queries, pcID string, limit *float64) {
	t.Helper()
	ctx := context.Background()
	pc, err := q.GetProviderConfig(ctx, pcID)
	if err != nil {
		t.Fatalf("get provider config: %v", err)
	}
	if _, err := q.UpdateProviderConfig(ctx, gen.UpdateProviderConfigParams{
		Name: pc.Name, Provider: pc.Provider, Model: pc.Model, Env: pc.Env,
		MonthlyCreditLimitUsd: limit, CreditResetDay: 1, ID: pcID,
	}); err != nil {
		t.Fatalf("update provider config: %v", err)
	}
}

// seedSpend records a completed run costing cost on pcID, attached to a
// throwaway task on a non-pickup label.
func (h *e2eHarness) seedSpend(t *testing.T, wfID, repoID, pcID string, cost float64) {
	t.Helper()
	ctx := context.Background()
	taskID := uuid.NewString()
	if _, err := h.q.CreateTask(ctx, gen.CreateTaskParams{ID: taskID, Title: "spent", WorkflowID: wfID, RepoID: repoID, Label: "parked"}); err != nil {
		t.Fatalf("create spend task: %v", err)
	}
	runID := uuid.NewString()
	if _, err := h.q.CreateAgentRun(ctx, gen.CreateAgentRunParams{ID: runID, TaskID: taskID}); err != nil {
		t.Fatalf("create spend run: %v", err)
	}
	if _, err := h.sqlDB.ExecContext(ctx, `UPDATE agent_runs SET provider_config_id = ?, cost_usd = ?, status = 'completed' WHERE id = ?`, pcID, cost, runID); err != nil {
		t.Fatalf("seed spend: %v", err)
	}
}

// With the primary's monthly credits used up, the run starts on the fallback.
func TestE2E_Credit_ExhaustedPrimaryFallsBack(t *testing.T) {
	step := fakeStep{result: Result{Status: "completed", Outcome: "success"}, started: make(chan struct{}), release: make(chan struct{})}
	h := newE2EHarness(t, &fakeProvider{steps: []fakeStep{step}})
	wfID := seedE2EWorkflow(t, h.q)
	var taskID, fallbackPC string
	taskID, _, _, fallbackPC = h.seedTaskWithProviderList(t, wfID, func(_, primaryPC, _ string) {
		setProviderCreditLimit(t, h.q, primaryPC, fptr(50))
		repos, _ := h.q.ListRepos(context.Background())
		h.seedSpend(t, wfID, repos[0].ID, primaryPC, 50)
	})
	select {
	case <-step.started:
	case <-time.After(5 * time.Second):
		t.Fatal("provider was never invoked")
	}
	close(step.release)
	locked := h.pollTask(t, taskID, func(tk gen.Task) bool { return tk.ActiveAgentRunID != nil }, "run to be created")
	run, err := h.q.GetAgentRun(context.Background(), *locked.ActiveAgentRunID)
	if err != nil {
		t.Fatal(err)
	}
	if run.ProviderConfigID == nil || *run.ProviderConfigID != fallbackPC {
		t.Fatalf("run provider = %v, want fallback %q", run.ProviderConfigID, fallbackPC)
	}
}

// Unlimited (nil / 0) or under-limit primaries dispatch normally.
func TestE2E_Credit_UnderLimitOrUnlimitedDispatchesPrimary(t *testing.T) {
	for name, limit := range map[string]*float64{"null": nil, "zero": fptr(0), "under": fptr(100)} {
		t.Run(name, func(t *testing.T) {
			step := fakeStep{result: Result{Status: "completed", Outcome: "success"}, started: make(chan struct{}), release: make(chan struct{})}
			h := newE2EHarness(t, &fakeProvider{steps: []fakeStep{step}})
			wfID := seedE2EWorkflow(t, h.q)
			taskID, _, primaryPC, _ := h.seedTaskWithProviderList(t, wfID, func(_, primaryPC, _ string) {
				setProviderCreditLimit(t, h.q, primaryPC, limit)
				repos, _ := h.q.ListRepos(context.Background())
				h.seedSpend(t, wfID, repos[0].ID, primaryPC, 5)
			})
			select {
			case <-step.started:
			case <-time.After(5 * time.Second):
				t.Fatal("provider was never invoked")
			}
			close(step.release)
			locked := h.pollTask(t, taskID, func(tk gen.Task) bool { return tk.ActiveAgentRunID != nil }, "run to be created")
			run, _ := h.q.GetAgentRun(context.Background(), *locked.ActiveAgentRunID)
			if run.ProviderConfigID == nil || *run.ProviderConfigID != primaryPC {
				t.Fatalf("run provider = %v, want primary %q", run.ProviderConfigID, primaryPC)
			}
		})
	}
}

// Every provider out of credits: nothing is dispatched, retries are not
// spent, and the block reason reports credit_limit with the next reset.
func TestE2E_Credit_AllExhausted_NoDispatchNoRetrySpent(t *testing.T) {
	h := newE2EHarness(t, &fakeProvider{steps: []fakeStep{{result: Result{Status: "completed", Outcome: "success"}}}})
	wfID := seedE2EWorkflow(t, h.q)
	taskID, _, _, _ := h.seedTaskWithProviderList(t, wfID, func(_, primaryPC, fallbackPC string) {
		repos, _ := h.q.ListRepos(context.Background())
		for _, pc := range []string{primaryPC, fallbackPC} {
			setProviderCreditLimit(t, h.q, pc, fptr(20))
			h.seedSpend(t, wfID, repos[0].ID, pc, 25)
		}
	})
	h.waitForSweeps(t, 5)

	runs, _ := h.q.ListAgentRuns(context.Background(), taskID)
	if len(runs) != 0 {
		t.Fatalf("expected no runs, got %d", len(runs))
	}
	task, err := h.q.GetTask(context.Background(), taskID)
	if err != nil {
		t.Fatal(err)
	}
	if task.TransientRetryCount != 0 {
		t.Errorf("transient_retry_count = %d, want 0", task.TransientRetryCount)
	}

	r := NewBlockReasonResolver(h.q, h.pool, nil, h.disp)
	m, err := r.ResolveMany(context.Background(), []gen.Task{task})
	if err != nil {
		t.Fatal(err)
	}
	reason := m[taskID]
	if reason == nil || reason.Code != BlockCreditLimit {
		t.Fatalf("reason = %+v, want %s", reason, BlockCreditLimit)
	}
	if !strings.Contains(reason.Message, "Monthly credits used up") {
		t.Errorf("message = %q", reason.Message)
	}
	_, wantReset := creditPeriod(time.Now(), 1)
	if reason.ClearsAt == nil || !reason.ClearsAt.Equal(wantReset) {
		t.Errorf("clears_at = %v, want %v", reason.ClearsAt, wantReset)
	}
}
