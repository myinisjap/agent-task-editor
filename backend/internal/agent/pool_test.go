package agent_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/myinisjap/agent-task-editor/backend/internal/wsevent"

	"github.com/google/uuid"
	"github.com/myinisjap/agent-task-editor/backend/internal/agent"
	"github.com/myinisjap/agent-task-editor/backend/internal/metrics"
	"github.com/myinisjap/agent-task-editor/backend/internal/storage"
	"github.com/myinisjap/agent-task-editor/backend/internal/storage/gen"
	"github.com/myinisjap/agent-task-editor/backend/internal/workflow"
	"github.com/prometheus/client_golang/prometheus/testutil"
)

// pollDeadline bounds the wait helpers below (waitForStatus, waitForLabel,
// waitForTaskRetryCount). It mirrors the E2E harness's pollTask rationale:
// CI runs the whole module with -race, whose 10-20x slowdown on a loaded
// 2-core runner can starve the pool's worker/dispatch goroutines long enough
// that a tighter window produces a spurious timeout even though the logic
// under test is correct.
const pollDeadline = 15 * time.Second

// testPub records published event types and their payloads.
type testPub struct {
	mu       sync.Mutex
	events   []string
	payloads []map[string]any
}

func (p *testPub) Publish(eventType string, payload any) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.events = append(p.events, eventType)
	p.payloads = append(p.payloads, wsevent.ToMap(payload))
}

func (p *testPub) hasEvent(name string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, e := range p.events {
		if e == name {
			return true
		}
	}
	return false
}

// payloadsFor returns the payloads published under the given event name, in
// publish order.
func (p *testPub) payloadsFor(name string) []map[string]any {
	p.mu.Lock()
	defer p.mu.Unlock()
	var out []map[string]any
	for i, e := range p.events {
		if e == name {
			out = append(out, p.payloads[i])
		}
	}
	return out
}

// mockProvider returns a pre-configured Result immediately.
type mockProvider struct {
	result agent.Result
	err    error
}

func (p *mockProvider) Run(_ context.Context, _ agent.RunInput, _ chan<- agent.LogEntry) (agent.Result, error) {
	return p.result, p.err
}

// openAgentTestDB opens a seeded temp SQLite database.
func openAgentTestDB(t *testing.T) *storage.DB {
	t.Helper()
	f, err := os.CreateTemp("", "agent-test-*.db")
	if err != nil {
		t.Fatal(err)
	}
	_ = f.Close()
	t.Cleanup(func() { _ = os.Remove(f.Name()) })

	db, err := storage.Open(f.Name())
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	if err := storage.SeedDefaultWorkflow(context.Background(), db); err != nil {
		t.Fatalf("seed: %v", err)
	}
	return db
}

// seedJobFixtures creates the minimum DB rows needed for a pool job:
// workflow (already seeded), repo, task, agent config, and agent run.
func seedJobFixtures(t *testing.T, q *gen.Queries, wfID string) (taskID, agCfgID, runID string) {
	t.Helper()
	ctx := context.Background()

	repoID := uuid.NewString()
	_, err := q.CreateRepo(ctx, gen.CreateRepoParams{
		ID:         repoID,
		Name:       "repo",
		Path:       t.TempDir(),
		WorkflowID: &wfID,
	})
	if err != nil {
		t.Fatalf("create repo: %v", err)
	}

	taskID = uuid.NewString()
	_, err = q.CreateTask(ctx, gen.CreateTaskParams{
		ID:         taskID,
		Title:      "Pool test task",
		WorkflowID: wfID,
		RepoID:     repoID,
		Label:      "plan",
	})
	if err != nil {
		t.Fatalf("create task: %v", err)
	}

	pc, err := q.CreateProviderConfig(ctx, gen.CreateProviderConfigParams{
		ID:       uuid.NewString(),
		Name:     "mock-provider",
		Provider: "mock",
		Model:    "none",
		Env:      `{}`,
	})
	if err != nil {
		t.Fatalf("create provider config: %v", err)
	}

	agCfgID = uuid.NewString()
	_, err = q.CreateAgentConfig(ctx, gen.CreateAgentConfigParams{
		ID:               agCfgID,
		Name:             "mock-agent",
		ProviderConfigID: pc.ID,
		Labels:           `["plan"]`,
	})
	if err != nil {
		t.Fatalf("create agent config: %v", err)
	}

	runID = uuid.NewString()
	_, err = q.CreateAgentRun(ctx, gen.CreateAgentRunParams{
		ID:            runID,
		TaskID:        taskID,
		AgentConfigID: &agCfgID,
	})
	if err != nil {
		t.Fatalf("create agent run: %v", err)
	}
	return
}

func buildJob(runID, taskID, agCfgID, wfID, repoPath string, provider agent.Provider) agent.Job {
	return buildJobWithRetry(runID, taskID, agCfgID, wfID, repoPath, provider, 0, 0)
}

// buildJobWithRetry is like buildJob but lets tests configure the agent
// config's retry policy fields carried on the job's AgentConfig.
func buildJobWithRetry(runID, taskID, agCfgID, wfID, repoPath string, provider agent.Provider, maxRetries, retryBackoffSecs int64) agent.Job {
	return agent.Job{
		RunID:    runID,
		Provider: provider,
		Input: agent.RunInput{
			RunID: runID,
			Task:  agent.Task{ID: taskID, Title: "Pool test task", Label: "plan", WorkflowID: wfID},
			AgentConfig: agent.AgentConfig{
				ID:               agCfgID,
				Name:             "mock-agent",
				Provider:         "mock",
				MaxRetries:       maxRetries,
				RetryBackoffSecs: retryBackoffSecs,
			},
			RepoPath: repoPath,
		},
	}
}

// waitForStatus polls until the run has the expected status or times out.
func waitForStatus(t *testing.T, q *gen.Queries, runID, want string) {
	t.Helper()
	deadline := time.Now().Add(pollDeadline)
	for time.Now().Before(deadline) {
		run, err := q.GetAgentRun(context.Background(), runID)
		if err == nil && run.Status == want {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	run, _ := q.GetAgentRun(context.Background(), runID)
	t.Errorf("timed out waiting for run %s to reach status %q; current: %q", runID, want, run.Status)
}

// waitForEvent polls until pub has recorded an event of the given type.
func waitForEvent(t *testing.T, pub *testPub, name string) {
	t.Helper()
	deadline := time.Now().Add(pollDeadline)
	for time.Now().Before(deadline) {
		if pub.hasEvent(name) {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s event", name)
}

// waitForActiveRunCleared polls until the task's dispatch lock
// (active_agent_run_id) is released or times out.
func waitForActiveRunCleared(t *testing.T, q *gen.Queries, taskID string) {
	t.Helper()
	deadline := time.Now().Add(pollDeadline)
	for time.Now().Before(deadline) {
		task, err := q.GetTask(context.Background(), taskID)
		if err == nil && task.ActiveAgentRunID == nil {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Errorf("timed out waiting for task %s active_agent_run_id to clear", taskID)
}

// waitForLabel polls until the task has the expected label or times out.
// The run row flips to "completed" before the pool resolves the outcome and
// transitions the label, so callers must wait on the label itself rather
// than the run status to avoid racing the pool's post-completion work.
func waitForLabel(t *testing.T, q *gen.Queries, taskID, want string) {
	t.Helper()
	deadline := time.Now().Add(pollDeadline)
	for time.Now().Before(deadline) {
		task, err := q.GetTask(context.Background(), taskID)
		if err == nil && task.Label == want {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	task, _ := q.GetTask(context.Background(), taskID)
	t.Errorf("timed out waiting for task %s to reach label %q; current: %q", taskID, want, task.Label)
}

// startPool runs pool.Start in a goroutine and registers a cleanup that stops
// the pool and blocks until every worker goroutine has returned before the test
// tears down its temp repo/DB. Pool.Start blocks on its worker WaitGroup, so a
// returned Start means no worker is still running a safety-net `git status`
// against a directory that t.Cleanup is about to remove — the race that made
// these tests flaky. Returns the pool's context (some tests pass it on) and a
// stop func for tests that want to halt the pool mid-body before asserting;
// stop is idempotent and safe to call alongside the automatic cleanup.
func startPool(t *testing.T, pool *agent.Pool) (context.Context, func()) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); pool.Start(ctx) }()

	var once sync.Once
	stop := func() {
		once.Do(func() {
			cancel()
			select {
			case <-done:
			case <-time.After(10 * time.Second):
				t.Error("timed out waiting for pool workers to drain")
			}
		})
	}
	t.Cleanup(stop)
	return ctx, stop
}

// waitForTaskRetryCount polls until the task's transient_retry_count matches want.
func waitForTaskRetryCount(t *testing.T, q *gen.Queries, taskID string, want int64) {
	t.Helper()
	deadline := time.Now().Add(pollDeadline)
	for time.Now().Before(deadline) {
		task, err := q.GetTask(context.Background(), taskID)
		if err == nil && task.TransientRetryCount == want {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	task, _ := q.GetTask(context.Background(), taskID)
	t.Errorf("timed out waiting for task %s transient_retry_count to reach %d; current: %d", taskID, want, task.TransientRetryCount)
}

// TestReDispatch_PicksUpConfigChanges verifies a re-run resolves its agent
// config fresh from the DB each sweep — disabling the prior config and enabling
// another for the same label makes the next dispatch switch configs, rather than
// reusing whatever the previous run recorded.
func TestReDispatch_PicksUpConfigChanges(t *testing.T) {
	db := openAgentTestDB(t)
	q := gen.New(db.SQL())
	ctx := context.Background()

	pcA, err := q.CreateProviderConfig(ctx, gen.CreateProviderConfigParams{
		ID: uuid.NewString(), Name: "planner-A-provider", Provider: "mock", Model: "none", Env: `{}`,
	})
	if err != nil {
		t.Fatalf("create provider config A: %v", err)
	}
	pcB, err := q.CreateProviderConfig(ctx, gen.CreateProviderConfigParams{
		ID: uuid.NewString(), Name: "planner-B-provider", Provider: "mock", Model: "none", Env: `{}`,
	})
	if err != nil {
		t.Fatalf("create provider config B: %v", err)
	}

	// Config A: enabled, owns "plan". This is what the first run uses.
	cfgA := uuid.NewString()
	if _, err := q.CreateAgentConfig(ctx, gen.CreateAgentConfigParams{
		ID: cfgA, Name: "planner-A", ProviderConfigID: pcA.ID, Labels: `["plan"]`,
	}); err != nil {
		t.Fatalf("create config A: %v", err)
	}
	// Config B: also owns "plan", but starts disabled.
	cfgB := uuid.NewString()
	if _, err := q.CreateAgentConfig(ctx, gen.CreateAgentConfigParams{
		ID: cfgB, Name: "planner-B", ProviderConfigID: pcB.ID, Labels: `["plan"]`,
	}); err != nil {
		t.Fatalf("create config B: %v", err)
	}
	disable(t, q, cfgB)

	// First dispatch resolves config A (the only enabled "plan" config).
	first := dispatchPickConfig(t, q, "plan")
	if first == nil || first.ID != cfgA {
		t.Fatalf("first dispatch: want config A, got %v", first)
	}

	// Operator flips configs between runs: disable A, enable B.
	disable(t, q, cfgA)
	enable(t, q, cfgB)

	// Re-dispatch must switch to B, not reuse A from the prior run.
	second := dispatchPickConfig(t, q, "plan")
	if second == nil || second.ID != cfgB {
		t.Fatalf("re-dispatch: want config B, got %v", second)
	}
}

// dispatchPickConfig mirrors how the dispatcher selects a config each sweep:
// list enabled configs fresh, then match by the task's current label.
func dispatchPickConfig(t *testing.T, q *gen.Queries, label string) *gen.AgentConfig {
	t.Helper()
	configs, err := q.ListAgentConfigs(context.Background())
	if err != nil {
		t.Fatalf("list configs: %v", err)
	}
	for i := range configs {
		var labels []string
		_ = json.Unmarshal([]byte(configs[i].Labels), &labels)
		for _, l := range labels {
			if l == label {
				return &configs[i]
			}
		}
	}
	return nil
}

func disable(t *testing.T, q *gen.Queries, id string) { setEnabled(t, q, id, false) }
func enable(t *testing.T, q *gen.Queries, id string)  { setEnabled(t, q, id, true) }

func setEnabled(t *testing.T, q *gen.Queries, id string, enabled bool) {
	t.Helper()
	cur, err := q.GetAgentConfig(context.Background(), id)
	if err != nil {
		t.Fatalf("get config %s: %v", id, err)
	}
	var e int64
	if enabled {
		e = 1
	}
	if _, err := q.UpdateAgentConfig(context.Background(), gen.UpdateAgentConfigParams{
		ID: id, Name: cur.Name, ProviderConfigID: cur.ProviderConfigID,
		SystemPrompt: cur.SystemPrompt, Labels: cur.Labels,
		MaxTokens: cur.MaxTokens, TimeoutSecs: cur.TimeoutSecs, Enabled: e,
	}); err != nil {
		t.Fatalf("update config %s: %v", id, err)
	}
}

func TestPool_CompletedResult_TransitionsLabel(t *testing.T) {
	db := openAgentTestDB(t)
	pub := &testPub{}
	q := gen.New(db.SQL())
	engine := workflow.New(db.SQL(), pub)
	pool := agent.NewPool(1, db.SQL(), engine, pub)

	wfs, _ := q.ListWorkflows(context.Background())
	taskID, agCfgID, runID := seedJobFixtures(t, q, wfs[0].ID)

	provider := &mockProvider{result: agent.Result{Status: "completed", Outcome: "success"}}

	beforeCompleted := testutil.ToFloat64(metrics.RunTerminalTotal.WithLabelValues("completed"))

	_, stop := startPool(t, pool)

	pool.Submit(buildJob(runID, taskID, agCfgID, wfs[0].ID, t.TempDir(), provider))

	waitForLabel(t, q, taskID, "review-plan")
	waitForEvent(t, pub, "task.agent_started")
	waitForEvent(t, pub, "task.agent_done")
	stop()

	// Task label should have been transitioned
	task, _ := q.GetTask(context.Background(), taskID)
	if task.Label != "review-plan" {
		t.Errorf("expected label 'review-plan', got %q", task.Label)
	}

	// Events: agent_started + agent_done (label_changed also fired by engine)
	if !pub.hasEvent("task.agent_started") {
		t.Errorf("expected task.agent_started event")
	}
	if !pub.hasEvent("task.agent_done") {
		t.Errorf("expected task.agent_done event")
	}

	// ate_run_terminal_total{status="completed"} should have incremented by one.
	afterCompleted := testutil.ToFloat64(metrics.RunTerminalTotal.WithLabelValues("completed"))
	if afterCompleted-beforeCompleted != 1 {
		t.Errorf("expected RunTerminalTotal{completed} to increment by 1, got delta %v", afterCompleted-beforeCompleted)
	}
}

// TestPool_ResolvedComments_MarkedResolved verifies that when a completed run
// carries ResolvedComments (from the MCP resolve_comment tool), the pool marks
// the matching open review comments resolved with the run ID and note, and
// leaves unknown IDs alone.
func TestPool_ResolvedComments_MarkedResolved(t *testing.T) {
	db := openAgentTestDB(t)
	pub := &testPub{}
	q := gen.New(db.SQL())
	engine := workflow.New(db.SQL(), pub)
	pool := agent.NewPool(1, db.SQL(), engine, pub)

	wfs, _ := q.ListWorkflows(context.Background())
	taskID, agCfgID, runID := seedJobFixtures(t, q, wfs[0].ID)

	commentID := uuid.NewString()
	_, err := q.CreateTaskReviewComment(context.Background(), gen.CreateTaskReviewCommentParams{
		ID:        commentID,
		TaskID:    taskID,
		FilePath:  "main.go",
		Side:      "new",
		StartLine: 1,
		EndLine:   2,
		Body:      "fix this",
	})
	if err != nil {
		t.Fatalf("create review comment: %v", err)
	}

	provider := &mockProvider{result: agent.Result{
		Status:  "completed",
		Outcome: "success",
		ResolvedComments: []agent.ResolvedComment{
			{ID: commentID, Note: "used the helper"},
			{ID: "not-a-real-comment", Note: "ignored"},
		},
	}}

	_, stop := startPool(t, pool)

	pool.Submit(buildJob(runID, taskID, agCfgID, wfs[0].ID, t.TempDir(), provider))

	waitForLabel(t, q, taskID, "review-plan")
	waitForEvent(t, pub, "task.review_comments_changed")
	stop()

	c, err := q.GetTaskReviewComment(context.Background(), gen.GetTaskReviewCommentParams{ID: commentID, TaskID: taskID})
	if err != nil {
		t.Fatalf("get review comment: %v", err)
	}
	if c.Status != "resolved" {
		t.Errorf("expected comment resolved, got %q", c.Status)
	}
	if c.ResolutionNote == nil || *c.ResolutionNote != "used the helper" {
		t.Errorf("expected resolution note preserved, got %v", c.ResolutionNote)
	}
	if c.ResolvedByRunID == nil || *c.ResolvedByRunID != runID {
		t.Errorf("expected resolved_by_run_id %q, got %v", runID, c.ResolvedByRunID)
	}
	if !pub.hasEvent("task.review_comments_changed") {
		t.Errorf("expected task.review_comments_changed event")
	}
}

// TestPool_ResolvedComments_IgnoredOnFailure verifies that a failed run's
// claimed resolutions are NOT applied — the fixes never landed on the branch.
func TestPool_ResolvedComments_IgnoredOnFailure(t *testing.T) {
	db := openAgentTestDB(t)
	pub := &testPub{}
	q := gen.New(db.SQL())
	engine := workflow.New(db.SQL(), pub)
	pool := agent.NewPool(1, db.SQL(), engine, pub)

	wfs, _ := q.ListWorkflows(context.Background())
	taskID, agCfgID, runID := seedJobFixtures(t, q, wfs[0].ID)

	commentID := uuid.NewString()
	_, err := q.CreateTaskReviewComment(context.Background(), gen.CreateTaskReviewCommentParams{
		ID:        commentID,
		TaskID:    taskID,
		FilePath:  "main.go",
		Side:      "new",
		StartLine: 1,
		EndLine:   1,
		Body:      "fix this",
	})
	if err != nil {
		t.Fatalf("create review comment: %v", err)
	}

	provider := &mockProvider{result: agent.Result{
		Status:           "failed",
		ResolvedComments: []agent.ResolvedComment{{ID: commentID, Note: "claimed fix"}},
	}}

	_, stop := startPool(t, pool)

	pool.Submit(buildJob(runID, taskID, agCfgID, wfs[0].ID, t.TempDir(), provider))

	waitForStatus(t, q, runID, "failed")
	stop()

	c, err := q.GetTaskReviewComment(context.Background(), gen.GetTaskReviewCommentParams{ID: commentID, TaskID: taskID})
	if err != nil {
		t.Fatalf("get review comment: %v", err)
	}
	if c.Status != "open" {
		t.Errorf("expected comment to stay open after failed run, got %q", c.Status)
	}
}

func TestPool_FailedResult_SetsStatusFailed(t *testing.T) {
	db := openAgentTestDB(t)
	pub := &testPub{}
	q := gen.New(db.SQL())
	engine := workflow.New(db.SQL(), pub)
	pool := agent.NewPool(1, db.SQL(), engine, pub)

	wfs, _ := q.ListWorkflows(context.Background())
	taskID, agCfgID, runID := seedJobFixtures(t, q, wfs[0].ID)

	provider := &mockProvider{result: agent.Result{Status: "failed"}}

	beforeFailed := testutil.ToFloat64(metrics.RunTerminalTotal.WithLabelValues("failed"))
	beforeGenuine := testutil.ToFloat64(metrics.RunClassificationTotal.WithLabelValues(string(agent.ClassGenuine)))

	_, stop := startPool(t, pool)

	pool.Submit(buildJob(runID, taskID, agCfgID, wfs[0].ID, t.TempDir(), provider))

	waitForStatus(t, q, runID, "failed")
	// Stopping mid-finalize would legitimately rewrite the run as interrupted;
	// wait until finalization has published agent_done.
	waitForEvent(t, pub, wsevent.TypeTaskAgentDone)
	stop()

	run, _ := q.GetAgentRun(context.Background(), runID)
	if run.Status != "failed" {
		t.Errorf("expected status 'failed', got %q", run.Status)
	}

	afterFailed := testutil.ToFloat64(metrics.RunTerminalTotal.WithLabelValues("failed"))
	if afterFailed-beforeFailed != 1 {
		t.Errorf("expected RunTerminalTotal{failed} to increment by 1, got delta %v", afterFailed-beforeFailed)
	}
	afterGenuine := testutil.ToFloat64(metrics.RunClassificationTotal.WithLabelValues(string(agent.ClassGenuine)))
	if afterGenuine-beforeGenuine != 1 {
		t.Errorf("expected RunClassificationTotal{genuine} to increment by 1, got delta %v", afterGenuine-beforeGenuine)
	}
}

// insertFailureHistory records n prior agent-triggered (from→to) failure legs
// plus their (to→from) return legs, so failureLoopExceeded sees a task already
// bouncing along the same rework edge. No human rows and no other exit from
// `from` are inserted, so the walk never breaks early — the count is exactly n
// regardless of same-second timestamp ordering.
func insertFailureHistory(t *testing.T, q *gen.Queries, taskID, from, to string, n int) {
	t.Helper()
	ctx := context.Background()
	for i := 0; i < n; i++ {
		f := from
		if err := q.CreateTaskLabelHistory(ctx, gen.CreateTaskLabelHistoryParams{
			ID: uuid.NewString(), TaskID: taskID, FromLabel: &f, ToLabel: to, Trigger: "agent",
		}); err != nil {
			t.Fatalf("insert failure history: %v", err)
		}
		back := to
		if err := q.CreateTaskLabelHistory(ctx, gen.CreateTaskLabelHistoryParams{
			ID: uuid.NewString(), TaskID: taskID, FromLabel: &back, ToLabel: from, Trigger: "agent",
		}); err != nil {
			t.Fatalf("insert return history: %v", err)
		}
	}
}

// buildJobAtLabel is buildJob with the task's current label overridden (the pool
// resolves outcomes from job.Input.Task.Label).
func buildJobAtLabel(runID, taskID, agCfgID, wfID, repoPath, label string, provider agent.Provider) agent.Job {
	job := buildJob(runID, taskID, agCfgID, wfID, repoPath, provider)
	job.Input.Task.Label = label
	return job
}

// TestPool_FailureLoop_RoutesFeedbackAndTransitions verifies that a completed
// run with a "failure" outcome (below the loop threshold) routes the agent's
// summary onto the run as feedback for the next Worker AND still fires the
// rework transition (agent-review → work).
func TestPool_FailureLoop_RoutesFeedbackAndTransitions(t *testing.T) {
	db := openAgentTestDB(t)
	pub := &testPub{}
	q := gen.New(db.SQL())
	engine := workflow.New(db.SQL(), pub)
	pool := agent.NewPool(1, db.SQL(), engine, pub)

	wfs, _ := q.ListWorkflows(context.Background())
	taskID, agCfgID, runID := seedJobFixtures(t, q, wfs[0].ID)
	if _, err := db.SQL().Exec("UPDATE tasks SET label='agent-review' WHERE id=?", taskID); err != nil {
		t.Fatalf("move task label: %v", err)
	}
	// Two prior loops — below failureLoopThreshold, so this run should transition.
	insertFailureHistory(t, q, taskID, "agent-review", "work", 2)

	finding := "target_label is not validated against workflow labels (medium)"
	provider := &mockProvider{result: agent.Result{Status: "completed", Outcome: "failure", Message: &finding}}

	_, stop := startPool(t, pool)
	pool.Submit(buildJobAtLabel(runID, taskID, agCfgID, wfs[0].ID, t.TempDir(), "agent-review", provider))

	waitForLabel(t, q, taskID, "work")
	stop()

	run, _ := q.GetAgentRun(context.Background(), runID)
	if run.Feedback == nil || *run.Feedback != finding {
		t.Errorf("expected run feedback %q, got %v", finding, run.Feedback)
	}
}

// TestPool_FailureLoop_EscalatesAfterThreshold verifies that once the same
// agent-review → work failure path has already fired failureLoopThreshold times,
// the pool stops looping: it parks the run in waiting_human, leaves the task on
// agent-review (does NOT transition), re-locks the task, and asks for a human.
func TestPool_FailureLoop_EscalatesAfterThreshold(t *testing.T) {
	db := openAgentTestDB(t)
	pub := &testPub{}
	q := gen.New(db.SQL())
	engine := workflow.New(db.SQL(), pub)
	pool := agent.NewPool(1, db.SQL(), engine, pub)

	wfs, _ := q.ListWorkflows(context.Background())
	taskID, agCfgID, runID := seedJobFixtures(t, q, wfs[0].ID)
	if _, err := db.SQL().Exec("UPDATE tasks SET label='agent-review' WHERE id=?", taskID); err != nil {
		t.Fatalf("move task label: %v", err)
	}
	// Three prior loops == threshold, so this run must escalate instead of looping.
	insertFailureHistory(t, q, taskID, "agent-review", "work", 3)

	// Model the dispatcher having locked the task on this run (the pool unit-test
	// harness submits jobs directly, bypassing the dispatcher that normally sets
	// this). The escalation must LEAVE this lock in place.
	if err := q.SetTaskActiveRun(context.Background(), gen.SetTaskActiveRunParams{
		CurrentAgentRunID: &runID, ActiveAgentRunID: &runID, ID: taskID,
	}); err != nil {
		t.Fatalf("lock task on run: %v", err)
	}

	finding := "same medium issue, again"
	provider := &mockProvider{result: agent.Result{Status: "completed", Outcome: "failure", Message: &finding}}

	_, stop := startPool(t, pool)
	pool.Submit(buildJobAtLabel(runID, taskID, agCfgID, wfs[0].ID, t.TempDir(), "agent-review", provider))

	waitForStatus(t, q, runID, "waiting_human")

	// Task must NOT have moved to work — the loop is broken, not continued.
	task, _ := q.GetTask(context.Background(), taskID)
	if task.Label != "agent-review" {
		t.Errorf("expected task to stay on 'agent-review', got %q", task.Label)
	}
	// Still locked on this run (the escalation never clears the lock) so the
	// dispatcher won't re-pick it until a human acts.
	if task.ActiveAgentRunID == nil || *task.ActiveAgentRunID != runID {
		t.Errorf("expected task still locked on run %s, got %v", runID, task.ActiveAgentRunID)
	}
	waitForEvent(t, pub, "task.needs_human")
	stop()

	if !pub.hasEvent("task.needs_human") {
		t.Errorf("expected task.needs_human event on escalation")
	}
}

// TestPool_FailureLoop_EscalationPreservesCostUnknown verifies that
// escalateFailureLoop's re-write of the run row to waiting_human does not
// clobber a cost_unknown flag that was already set on the run's first
// persistence — SetAgentRunCompletedParams overwrites every column
// unconditionally, so omitting CostUnknown when re-persisting would
// silently reset it to false/0 (regression: it used to).
func TestPool_FailureLoop_EscalationPreservesCostUnknown(t *testing.T) {
	db := openAgentTestDB(t)
	pub := &testPub{}
	q := gen.New(db.SQL())
	engine := workflow.New(db.SQL(), pub)
	pool := agent.NewPool(1, db.SQL(), engine, pub)

	wfs, _ := q.ListWorkflows(context.Background())
	taskID, agCfgID, runID := seedJobFixtures(t, q, wfs[0].ID)
	if _, err := db.SQL().Exec("UPDATE tasks SET label='agent-review' WHERE id=?", taskID); err != nil {
		t.Fatalf("move task label: %v", err)
	}
	// Three prior loops == threshold, so this run must escalate.
	insertFailureHistory(t, q, taskID, "agent-review", "work", 3)

	if err := q.SetTaskActiveRun(context.Background(), gen.SetTaskActiveRunParams{
		CurrentAgentRunID: &runID, ActiveAgentRunID: &runID, ID: taskID,
	}); err != nil {
		t.Fatalf("lock task on run: %v", err)
	}

	finding := "same medium issue, again"
	provider := &mockProvider{result: agent.Result{
		Status: "completed", Outcome: "failure", Message: &finding,
		InputTokens: 1000, OutputTokens: 500, CostUSD: 0, CostUnknown: true,
	}}

	_, stop := startPool(t, pool)
	pool.Submit(buildJobAtLabel(runID, taskID, agCfgID, wfs[0].ID, t.TempDir(), "agent-review", provider))

	waitForStatus(t, q, runID, "waiting_human")
	stop()

	run, err := q.GetAgentRun(context.Background(), runID)
	if err != nil {
		t.Fatalf("get agent run: %v", err)
	}
	if run.CostUnknown != 1 {
		t.Errorf("expected cost_unknown=1 to survive the failure-loop escalation rewrite, got %d", run.CostUnknown)
	}
	if run.InputTokens != 1000 || run.OutputTokens != 500 {
		t.Errorf("expected token counts to survive the escalation rewrite, got in=%d out=%d", run.InputTokens, run.OutputTokens)
	}
}

// blockingProvider waits until its context is cancelled, mimicking a CLI
// subprocess that only returns once killed by exec.CommandContext.
type blockingProvider struct{}

func (blockingProvider) Run(ctx context.Context, _ agent.RunInput, _ chan<- agent.LogEntry) (agent.Result, error) {
	<-ctx.Done()
	return agent.Result{Status: "failed"}, ctx.Err()
}

// blockingProviderWithUsage behaves like blockingProvider but returns
// pre-accrued usage on cancellation, mimicking a killed run that had already
// spent money before the human cancelled it.
type blockingProviderWithUsage struct{ started chan struct{} }

func (b blockingProviderWithUsage) Run(ctx context.Context, _ agent.RunInput, _ chan<- agent.LogEntry) (agent.Result, error) {
	close(b.started)
	<-ctx.Done()
	return agent.Result{
		Status:       "failed",
		InputTokens:  750,
		OutputTokens: 300,
		CostUSD:      2.50,
		CostUnknown:  true,
	}, ctx.Err()
}

// TestPool_Cancel_MarksCancelledAndPauses verifies a human-requested cancel
// stops a running provider, records the run as "cancelled" (not failed), pauses
// the task, clears the active-run lock, and reports the run gone afterwards.
func TestPool_Cancel_MarksCancelledAndPauses(t *testing.T) {
	db := openAgentTestDB(t)
	pub := &testPub{}
	q := gen.New(db.SQL())
	engine := workflow.New(db.SQL(), pub)
	pool := agent.NewPool(1, db.SQL(), engine, pub)

	wfs, _ := q.ListWorkflows(context.Background())
	taskID, agCfgID, runID := seedJobFixtures(t, q, wfs[0].ID)

	// Mark the task's active run so the clear-on-cancel is observable.
	if err := q.SetTaskActiveRun(context.Background(), gen.SetTaskActiveRunParams{
		CurrentAgentRunID: &runID, ActiveAgentRunID: &runID, ID: taskID,
	}); err != nil {
		t.Fatalf("set active run: %v", err)
	}

	startPool(t, pool)

	pool.Submit(buildJob(runID, taskID, agCfgID, wfs[0].ID, t.TempDir(), blockingProvider{}))

	// Once the run is 'running' it is registered in the cancel registry.
	waitForStatus(t, q, runID, "running")
	if !pool.Cancel(runID) {
		t.Fatal("expected Cancel to find the active run")
	}

	waitForStatus(t, q, runID, "cancelled")
	// The run row flips to cancelled before the pool pauses the task and
	// releases the lock; wait for the lock, then for the agent_done event
	// (published after releaseLock).
	waitForActiveRunCleared(t, q, taskID)
	evDeadline := time.Now().Add(pollDeadline)
	for !pub.hasEvent("task.agent_done") && time.Now().Before(evDeadline) {
		time.Sleep(20 * time.Millisecond)
	}

	task, err := q.GetTask(context.Background(), taskID)
	if err != nil {
		t.Fatalf("get task: %v", err)
	}
	if task.Paused == 0 {
		t.Errorf("expected task to be paused after cancel")
	}
	if task.NextRetryAt != nil {
		t.Errorf("user cancel must not set a cooldown, got %v", task.NextRetryAt)
	}
	if _, active := pool.MemoryPressurePause(); active {
		t.Errorf("user cancel must not trip the memory pause")
	}
	if task.ActiveAgentRunID != nil {
		t.Errorf("expected active_agent_run_id cleared, got %q", *task.ActiveAgentRunID)
	}
	if !pub.hasEvent("task.agent_done") {
		t.Errorf("expected task.agent_done event")
	}
}

// TestPool_CancelForResourceConstraint_LeavesTaskUnpausedWithReasonNote
// verifies the memguard watchdog's cancel path is distinguishable from a
// human-requested stop: the run's notes explain it was a resource
// constraint (not "cancelled by user"), and the task is left unpaused so
// it's re-dispatched normally instead of sitting stuck until a human
// notices — a resource-constraint kill is not the task's fault.
func TestPool_CancelForResourceConstraint_LeavesTaskUnpausedWithReasonNote(t *testing.T) {
	db := openAgentTestDB(t)
	pub := &testPub{}
	q := gen.New(db.SQL())
	engine := workflow.New(db.SQL(), pub)
	pool := agent.NewPool(1, db.SQL(), engine, pub)

	wfs, _ := q.ListWorkflows(context.Background())
	taskID, agCfgID, runID := seedJobFixtures(t, q, wfs[0].ID)

	if err := q.SetTaskActiveRun(context.Background(), gen.SetTaskActiveRunParams{
		CurrentAgentRunID: &runID, ActiveAgentRunID: &runID, ID: taskID,
	}); err != nil {
		t.Fatalf("set active run: %v", err)
	}

	startPool(t, pool)

	pool.Submit(buildJob(runID, taskID, agCfgID, wfs[0].ID, t.TempDir(), blockingProvider{}))

	waitForStatus(t, q, runID, "running")
	if !pool.CancelForResourceConstraint(runID) {
		t.Fatal("expected CancelForResourceConstraint to find the active run")
	}

	waitForStatus(t, q, runID, "cancelled")
	// The run row flips to "cancelled" before the pool releases the dispatch
	// lock, so wait for the lock itself rather than racing that cleanup.
	waitForActiveRunCleared(t, q, taskID)

	task, err := q.GetTask(context.Background(), taskID)
	if err != nil {
		t.Fatalf("get task: %v", err)
	}
	if task.Paused != 0 {
		t.Errorf("expected task to remain unpaused after a resource-constraint cancel, so it's re-dispatched normally")
	}
	if task.ActiveAgentRunID != nil {
		t.Errorf("expected active_agent_run_id cleared, got %q", *task.ActiveAgentRunID)
	}
	if task.NextRetryAt == nil {
		t.Fatalf("expected a cooldown in next_retry_at after a memory-guard cancel")
	}
	if d := time.Until(*task.NextRetryAt); d < 55*time.Second || d > 62*time.Second {
		t.Errorf("expected ~60s cooldown, got %v", d)
	}
	if task.TransientRetryCount != 0 || task.ConsecutiveFailureCount != 0 {
		t.Errorf("memory cancel must not spend retry/failure budgets: transient=%d failures=%d", task.TransientRetryCount, task.ConsecutiveFailureCount)
	}
	pickups, err := q.ListAgentPickupTasks(context.Background())
	if err != nil {
		t.Fatalf("list pickups: %v", err)
	}
	for _, pt := range pickups {
		if pt.ID == taskID {
			t.Errorf("task in cooldown must not be eligible for pickup")
		}
	}

	// A second back-to-back cancel on the same task doubles the cooldown.
	run2 := uuid.NewString()
	if _, err := q.CreateAgentRun(context.Background(), gen.CreateAgentRunParams{ID: run2, TaskID: taskID, AgentConfigID: &agCfgID}); err != nil {
		t.Fatalf("create run 2: %v", err)
	}
	if err := q.SetTaskActiveRun(context.Background(), gen.SetTaskActiveRunParams{
		CurrentAgentRunID: &run2, ActiveAgentRunID: &run2, ID: taskID,
	}); err != nil {
		t.Fatalf("set active run 2: %v", err)
	}
	pool.Submit(buildJob(run2, taskID, agCfgID, wfs[0].ID, t.TempDir(), blockingProvider{}))
	waitForStatus(t, q, run2, "running")
	if !pool.CancelForResourceConstraint(run2) {
		t.Fatal("expected second cancel to find the active run")
	}
	waitForStatus(t, q, run2, "cancelled")
	waitForActiveRunCleared(t, q, taskID)
	task, _ = q.GetTask(context.Background(), taskID)
	if task.NextRetryAt == nil {
		t.Fatalf("expected cooldown after second cancel")
	}
	if d := time.Until(*task.NextRetryAt); d < 115*time.Second || d > 122*time.Second {
		t.Errorf("expected ~120s cooldown on repeat, got %v", d)
	}
	if _, active := pool.MemoryPressurePause(); active {
		t.Errorf("two cancels must not trip the global pause")
	}

	run, err := q.GetAgentRun(context.Background(), runID)
	if err != nil {
		t.Fatalf("get agent run: %v", err)
	}
	if run.Notes == nil || !strings.Contains(*run.Notes, "low on memory") {
		t.Errorf("expected run notes to explain the resource constraint, got %v", run.Notes)
	}
	if run.Notes != nil && strings.Contains(*run.Notes, "cancelled by user") {
		t.Errorf("expected run notes to NOT claim a user cancellation, got %q", *run.Notes)
	}
}

// TestPool_OldestRunID verifies the memguard watchdog's victim-selection
// query: "" when nothing is running, and the in-flight run's ID once one is
// registered.
func TestPool_OldestRunID(t *testing.T) {
	db := openAgentTestDB(t)
	pub := &testPub{}
	q := gen.New(db.SQL())
	engine := workflow.New(db.SQL(), pub)
	pool := agent.NewPool(1, db.SQL(), engine, pub)

	if got := pool.OldestRunID(); got != "" {
		t.Fatalf("expected no oldest run before any job starts, got %q", got)
	}

	wfs, _ := q.ListWorkflows(context.Background())
	taskID, agCfgID, runID := seedJobFixtures(t, q, wfs[0].ID)

	startPool(t, pool)
	pool.Submit(buildJob(runID, taskID, agCfgID, wfs[0].ID, t.TempDir(), blockingProvider{}))
	waitForStatus(t, q, runID, "running")

	if got := pool.OldestRunID(); got != runID {
		t.Errorf("expected oldest run %q, got %q", runID, got)
	}

	if !pool.Cancel(runID) {
		t.Fatal("expected Cancel to find the active run")
	}
	waitForStatus(t, q, runID, "cancelled")

	deadline := time.Now().Add(5 * time.Second)
	for pool.OldestRunID() != "" && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if got := pool.OldestRunID(); got != "" {
		t.Errorf("expected no oldest run after cancel, got %q", got)
	}
}

// TestPool_Cancel_PreservesUsage verifies that a cancelled run which had
// already accrued usage before the human stopped it persists that usage
// (including the cost_unknown flag, bool→int64 round-tripped) on the
// "cancelled" run row instead of recording it as free.
func TestPool_Cancel_PreservesUsage(t *testing.T) {
	db := openAgentTestDB(t)
	pub := &testPub{}
	q := gen.New(db.SQL())
	engine := workflow.New(db.SQL(), pub)
	pool := agent.NewPool(1, db.SQL(), engine, pub)

	wfs, _ := q.ListWorkflows(context.Background())
	taskID, agCfgID, runID := seedJobFixtures(t, q, wfs[0].ID)

	if err := q.SetTaskActiveRun(context.Background(), gen.SetTaskActiveRunParams{
		CurrentAgentRunID: &runID, ActiveAgentRunID: &runID, ID: taskID,
	}); err != nil {
		t.Fatalf("set active run: %v", err)
	}

	startPool(t, pool)

	started := make(chan struct{})
	pool.Submit(buildJob(runID, taskID, agCfgID, wfs[0].ID, t.TempDir(), blockingProviderWithUsage{started: started}))

	waitForStatus(t, q, runID, "running")
	// Cancelling before the provider is entered records no usage; wait for it.
	select {
	case <-started:
	case <-time.After(pollDeadline):
		t.Fatal("provider never started")
	}
	if !pool.Cancel(runID) {
		t.Fatal("expected Cancel to find the active run")
	}

	waitForStatus(t, q, runID, "cancelled")

	run, err := q.GetAgentRun(context.Background(), runID)
	if err != nil {
		t.Fatalf("get agent run: %v", err)
	}
	if run.InputTokens != 750 {
		t.Errorf("expected input_tokens=750, got %d", run.InputTokens)
	}
	if run.OutputTokens != 300 {
		t.Errorf("expected output_tokens=300, got %d", run.OutputTokens)
	}
	if run.CostUsd != 2.50 {
		t.Errorf("expected cost_usd=2.50, got %v", run.CostUsd)
	}
	if run.CostUnknown != 1 {
		t.Errorf("expected cost_unknown=1, got %d", run.CostUnknown)
	}
}

// TestPool_Saturated verifies Saturated() reports false while a single-worker
// pool is idle, true once its one slot is occupied by an in-flight run, and
// false again once that run finishes and the worker frees up.
func TestPool_Saturated(t *testing.T) {
	db := openAgentTestDB(t)
	pub := &testPub{}
	q := gen.New(db.SQL())
	engine := workflow.New(db.SQL(), pub)
	pool := agent.NewPool(1, db.SQL(), engine, pub)

	wfs, _ := q.ListWorkflows(context.Background())
	taskID, agCfgID, runID := seedJobFixtures(t, q, wfs[0].ID)

	if pool.Saturated() {
		t.Fatal("expected an idle pool to not be saturated")
	}

	startPool(t, pool)

	pool.Submit(buildJob(runID, taskID, agCfgID, wfs[0].ID, t.TempDir(), blockingProvider{}))

	waitForStatus(t, q, runID, "running")
	if !pool.Saturated() {
		t.Error("expected pool to be saturated while its only worker is busy")
	}

	if !pool.Cancel(runID) {
		t.Fatal("expected Cancel to find the active run")
	}
	waitForStatus(t, q, runID, "cancelled")

	// Give the worker goroutine a moment to unregister the finished run.
	deadline := time.Now().Add(2 * time.Second)
	for pool.Saturated() && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if pool.Saturated() {
		t.Error("expected pool to no longer be saturated once the run finished")
	}
}

func TestPool_WaitingHuman_PublishesEvent(t *testing.T) {
	db := openAgentTestDB(t)
	pub := &testPub{}
	q := gen.New(db.SQL())
	engine := workflow.New(db.SQL(), pub)
	pool := agent.NewPool(1, db.SQL(), engine, pub)

	wfs, _ := q.ListWorkflows(context.Background())
	taskID, agCfgID, runID := seedJobFixtures(t, q, wfs[0].ID)

	msg := "need approval"
	provider := &mockProvider{result: agent.Result{Status: "waiting_human", Message: &msg}}

	_, stop := startPool(t, pool)

	pool.Submit(buildJob(runID, taskID, agCfgID, wfs[0].ID, t.TempDir(), provider))

	waitForStatus(t, q, runID, "waiting_human")
	// task.needs_human is published after UpsertHumanQuestion in the finalize
	// path; stopping earlier can cancel ctx and drop the question row.
	waitForEvent(t, pub, "task.needs_human")
	stop()

	if err := q.RecordHumanReply(context.Background(), gen.RecordHumanReplyParams{RunID: runID, TaskID: taskID, Reply: &msg}); err != nil {
		t.Fatal(err)
	}
	rows, err := q.ListTaskHumanDecisions(context.Background(), taskID)
	if err != nil || len(rows) != 1 || rows[0].Question != "need approval" || rows[0].EscalationReason != "agent_question" {
		t.Errorf("human decision row = %+v err=%v", rows, err)
	}
}

func TestPool_Submit_DoesNotBlockWhenFull(t *testing.T) {
	db := openAgentTestDB(t)
	pub := &testPub{}
	q := gen.New(db.SQL())
	engine := workflow.New(db.SQL(), pub)

	// Pool with 0 workers — queue will fill
	pool := agent.NewPool(0, db.SQL(), engine, pub)

	wfs, _ := q.ListWorkflows(context.Background())
	taskID, agCfgID, runID := seedJobFixtures(t, q, wfs[0].ID)

	provider := &mockProvider{result: agent.Result{Status: "completed"}}
	job := buildJob(runID, taskID, agCfgID, wfs[0].ID, t.TempDir(), provider)

	// Flood the queue; Submit must never block
	done := make(chan struct{})
	go func() {
		for i := 0; i < 200; i++ {
			pool.Submit(job)
		}
		close(done)
	}()

	select {
	case <-done:
		// expected — all submits returned quickly
	case <-time.After(2 * time.Second):
		t.Error("Submit blocked when pool queue was full")
	}
}

func TestPool_TransientFailure_RetriesUnderCap(t *testing.T) {
	db := openAgentTestDB(t)
	pub := &testPub{}
	q := gen.New(db.SQL())
	engine := workflow.New(db.SQL(), pub)
	pool := agent.NewPool(1, db.SQL(), engine, pub)

	wfs, _ := q.ListWorkflows(context.Background())
	taskID, agCfgID, runID := seedJobFixtures(t, q, wfs[0].ID)

	provider := &mockProvider{err: &agent.ErrTransient{Cause: context.DeadlineExceeded}}

	_, stop := startPool(t, pool)

	// max_retries=3, base backoff 30s — well within the budget on the first failure.
	pool.Submit(buildJobWithRetry(runID, taskID, agCfgID, wfs[0].ID, t.TempDir(), provider, 3, 30))

	waitForStatus(t, q, runID, "failed")
	waitForTaskRetryCount(t, q, taskID, 1)
	stop()

	task, err := q.GetTask(context.Background(), taskID)
	if err != nil {
		t.Fatalf("get task: %v", err)
	}
	if task.TransientRetryCount != 1 {
		t.Errorf("expected transient_retry_count=1, got %d", task.TransientRetryCount)
	}
	if task.NextRetryAt == nil {
		t.Error("expected next_retry_at to be set")
	} else if !task.NextRetryAt.After(time.Now()) {
		t.Errorf("expected next_retry_at in the future, got %v", *task.NextRetryAt)
	}
	if task.ActiveAgentRunID != nil {
		t.Error("expected active_agent_run_id cleared so the task can be re-picked once eligible")
	}
	run, _ := q.GetAgentRun(context.Background(), runID)
	if run.Status != "failed" {
		t.Errorf("expected run status 'failed', got %q", run.Status)
	}
}

func TestPool_TransientFailure_EscalatesAfterMaxRetries(t *testing.T) {
	db := openAgentTestDB(t)
	pub := &testPub{}
	q := gen.New(db.SQL())
	engine := workflow.New(db.SQL(), pub)
	pool := agent.NewPool(1, db.SQL(), engine, pub)

	wfs, _ := q.ListWorkflows(context.Background())
	taskID, agCfgID, runID := seedJobFixtures(t, q, wfs[0].ID)

	// Pre-seed the task at the retry cap (max_retries=1) so this run should escalate.
	if _, err := q.SetTaskTransientRetry(context.Background(), gen.SetTaskTransientRetryParams{
		TransientRetryCount: 1,
		ID:                  taskID,
	}); err != nil {
		t.Fatalf("seed retry count: %v", err)
	}
	// Mirror a real dispatch: the dispatcher sets active_agent_run_id before
	// handing the job to the pool. seedJobFixtures doesn't do this, so set it
	// explicitly to verify handleTransientFailure leaves it locked on escalation.
	if err := q.SetTaskActiveRun(context.Background(), gen.SetTaskActiveRunParams{
		ActiveAgentRunID: &runID,
		ID:               taskID,
	}); err != nil {
		t.Fatalf("seed active run: %v", err)
	}

	provider := &mockProvider{err: &agent.ErrTransient{Cause: context.DeadlineExceeded}}

	_, stop := startPool(t, pool)

	pool.Submit(buildJobWithRetry(runID, taskID, agCfgID, wfs[0].ID, t.TempDir(), provider, 1, 1))

	waitForStatus(t, q, runID, "waiting_human")
	waitForEvent(t, pub, "task.needs_human")
	stop()

	if !pub.hasEvent("task.needs_human") {
		t.Error("expected task.needs_human event on retry-budget exhaustion")
	}

	task, err := q.GetTask(context.Background(), taskID)
	if err != nil {
		t.Fatalf("get task: %v", err)
	}
	// The counter resets on escalation so a human-triggered re-dispatch starts fresh.
	if task.TransientRetryCount != 0 {
		t.Errorf("expected transient_retry_count reset to 0 after escalation, got %d", task.TransientRetryCount)
	}
	if task.ActiveAgentRunID == nil {
		t.Error("expected active_agent_run_id to remain set (locked) while waiting_human")
	}
}

// TestPool_TransientFailure_PreservesUsage verifies that a transient-error
// run which had already accrued token usage/cost before failing persists
// that usage on the run row instead of recording it as free — regression
// coverage for the issue where handleTransientFailure only wrote Status/ID
// and silently zeroed out cost_usd/input_tokens/output_tokens/cost_unknown.
func TestPool_TransientFailure_PreservesUsage(t *testing.T) {
	db := openAgentTestDB(t)
	pub := &testPub{}
	q := gen.New(db.SQL())
	engine := workflow.New(db.SQL(), pub)
	pool := agent.NewPool(1, db.SQL(), engine, pub)

	wfs, _ := q.ListWorkflows(context.Background())
	taskID, agCfgID, runID := seedJobFixtures(t, q, wfs[0].ID)

	provider := &mockProvider{
		result: agent.Result{
			Status:       "failed",
			InputTokens:  1000,
			OutputTokens: 500,
			CostUSD:      4.00,
			CostUnknown:  true,
		},
		err: &agent.ErrTransient{Cause: context.DeadlineExceeded},
	}

	_, stop := startPool(t, pool)

	pool.Submit(buildJobWithRetry(runID, taskID, agCfgID, wfs[0].ID, t.TempDir(), provider, 3, 30))

	waitForStatus(t, q, runID, "failed")
	stop()

	run, err := q.GetAgentRun(context.Background(), runID)
	if err != nil {
		t.Fatalf("get agent run: %v", err)
	}
	if run.InputTokens != 1000 {
		t.Errorf("expected input_tokens=1000, got %d", run.InputTokens)
	}
	if run.OutputTokens != 500 {
		t.Errorf("expected output_tokens=500, got %d", run.OutputTokens)
	}
	if run.CostUsd != 4.00 {
		t.Errorf("expected cost_usd=4.00, got %v", run.CostUsd)
	}
	if run.CostUnknown != 1 {
		t.Errorf("expected cost_unknown=1, got %d", run.CostUnknown)
	}
}

// TestPool_RateLimit_PreservesUsage verifies that a rate-limited run which
// had already accrued usage before hitting the 429 persists that usage on
// the run row rather than recording it as free.
func TestPool_RateLimit_PreservesUsage(t *testing.T) {
	db := openAgentTestDB(t)
	pub := &testPub{}
	q := gen.New(db.SQL())
	engine := workflow.New(db.SQL(), pub)
	pool := agent.NewPool(1, db.SQL(), engine, pub)

	wfs, _ := q.ListWorkflows(context.Background())
	taskID, agCfgID, runID := seedJobFixtures(t, q, wfs[0].ID)

	provider := &mockProvider{
		result: agent.Result{
			Status:       "failed",
			InputTokens:  2000,
			OutputTokens: 250,
			CostUSD:      1.25,
		},
		err: &agent.ErrRateLimit{Message: "rate limited"},
	}

	_, stop := startPool(t, pool)

	pool.Submit(buildJobWithRetry(runID, taskID, agCfgID, wfs[0].ID, t.TempDir(), provider, 3, 30))

	waitForStatus(t, q, runID, "failed")
	stop()

	run, err := q.GetAgentRun(context.Background(), runID)
	if err != nil {
		t.Fatalf("get agent run: %v", err)
	}
	if run.InputTokens != 2000 {
		t.Errorf("expected input_tokens=2000, got %d", run.InputTokens)
	}
	if run.OutputTokens != 250 {
		t.Errorf("expected output_tokens=250, got %d", run.OutputTokens)
	}
	if run.CostUsd != 1.25 {
		t.Errorf("expected cost_usd=1.25, got %v", run.CostUsd)
	}
	if run.CostUnknown != 0 {
		t.Errorf("expected cost_unknown=0, got %d", run.CostUnknown)
	}
}

// TestPool_RateLimit_DoesNotSpendRetryBudget verifies that with the rate-limit
// registry wired (as in production) a rate-limited run blocks its agent
// config but releases the task without touching its transient retry budget,
// even when the task is already at the cap: the limit belongs to the
// provider account, so the dispatcher should fail over to another config (or
// wait for the block) rather than escalate the task to waiting_human.
func TestPool_RateLimit_DoesNotSpendRetryBudget(t *testing.T) {
	db := openAgentTestDB(t)
	pub := &testPub{}
	q := gen.New(db.SQL())
	engine := workflow.New(db.SQL(), pub)
	pool := agent.NewPool(1, db.SQL(), engine, pub)
	pool.RateLimits = agent.NewRateLimitRegistry()

	wfs, _ := q.ListWorkflows(context.Background())
	taskID, agCfgID, runID := seedJobFixtures(t, q, wfs[0].ID)

	// At the cap (max_retries=1): a transient failure here would escalate.
	if _, err := q.SetTaskTransientRetry(context.Background(), gen.SetTaskTransientRetryParams{
		TransientRetryCount: 1,
		ID:                  taskID,
	}); err != nil {
		t.Fatalf("seed retry count: %v", err)
	}
	if err := q.SetTaskActiveRun(context.Background(), gen.SetTaskActiveRunParams{
		ActiveAgentRunID: &runID,
		ID:               taskID,
	}); err != nil {
		t.Fatalf("seed active run: %v", err)
	}

	resetAt := time.Now().Add(2 * time.Hour)
	provider := &mockProvider{err: &agent.ErrRateLimit{ResetAt: resetAt, Message: "usage limit"}}

	_, stop := startPool(t, pool)
	pool.Submit(buildJobWithRetry(runID, taskID, agCfgID, wfs[0].ID, t.TempDir(), provider, 1, 30))
	waitForStatus(t, q, runID, "failed")
	stop()

	if pub.hasEvent("task.needs_human") {
		t.Error("rate limit must not escalate the task to waiting_human")
	}
	task, err := q.GetTask(context.Background(), taskID)
	if err != nil {
		t.Fatalf("get task: %v", err)
	}
	if task.TransientRetryCount != 1 {
		t.Errorf("expected transient_retry_count untouched at 1, got %d", task.TransientRetryCount)
	}
	if task.ActiveAgentRunID != nil {
		t.Error("expected active_agent_run_id cleared so another config can pick the task up")
	}
	if blocked, until := pool.RateLimits.IsBlocked(agCfgID); !blocked || !until.Equal(resetAt) {
		t.Errorf("expected config blocked until %v, got blocked=%v until=%v", resetAt, blocked, until)
	}
}

// TestPool_MaxTurns_EscalatesToWaitingHuman verifies that a run whose
// provider returns *agent.ErrMaxTurns escalates straight to waiting_human
// (no auto-retry, no re-dispatch), leaves the task's active-run lock set,
// publishes task.needs_human, leaves the transient-retry budget untouched,
// and records the run under the max_turns classification (distinguishable
// from genuine/transient/rate_limit) — the regression from the issue.
func TestPool_MaxTurns_EscalatesToWaitingHuman(t *testing.T) {
	db := openAgentTestDB(t)
	pub := &testPub{}
	q := gen.New(db.SQL())
	engine := workflow.New(db.SQL(), pub)
	pool := agent.NewPool(1, db.SQL(), engine, pub)

	wfs, _ := q.ListWorkflows(context.Background())
	taskID, agCfgID, runID := seedJobFixtures(t, q, wfs[0].ID)

	// Mirror a real dispatch: the dispatcher sets active_agent_run_id before
	// handing the job to the pool.
	if err := q.SetTaskActiveRun(context.Background(), gen.SetTaskActiveRunParams{
		ActiveAgentRunID: &runID,
		ID:               taskID,
	}); err != nil {
		t.Fatalf("seed active run: %v", err)
	}

	provider := &mockProvider{
		result: agent.Result{Status: "failed", SessionID: "resume-me"},
		err:    &agent.ErrMaxTurns{MaxTurns: 12},
	}

	beforeWaitingHuman := testutil.ToFloat64(metrics.RunTerminalTotal.WithLabelValues("waiting_human"))
	beforeMaxTurns := testutil.ToFloat64(metrics.RunClassificationTotal.WithLabelValues(string(agent.ClassMaxTurns)))

	_, stop := startPool(t, pool)

	// max_retries > 0 to prove the turn-limit escalation is NOT routed through
	// the transient-retry budget (which would bump/reset the counter).
	pool.Submit(buildJobWithRetry(runID, taskID, agCfgID, wfs[0].ID, t.TempDir(), provider, 3, 30))

	waitForStatus(t, q, runID, "waiting_human")
	waitForEvent(t, pub, "task.needs_human")
	waitForEvent(t, pub, "task.agent_done")
	stop()

	if !pub.hasEvent("task.needs_human") {
		t.Error("expected task.needs_human event on max-turns exhaustion")
	}
	if !pub.hasEvent("task.agent_done") {
		t.Error("expected task.agent_done event on max-turns exhaustion")
	}

	task, err := q.GetTask(context.Background(), taskID)
	if err != nil {
		t.Fatalf("get task: %v", err)
	}
	if task.ActiveAgentRunID == nil {
		t.Error("expected active_agent_run_id to remain set (locked) while waiting_human")
	}
	if task.TransientRetryCount != 0 {
		t.Errorf("expected transient_retry_count untouched (0) by a max-turns run, got %d", task.TransientRetryCount)
	}

	run, err := q.GetAgentRun(context.Background(), runID)
	if err != nil {
		t.Fatalf("get agent run: %v", err)
	}
	if run.Status != "waiting_human" {
		t.Errorf("expected run status waiting_human, got %q", run.Status)
	}
	if run.Notes == nil || !strings.Contains(*run.Notes, "turn limit") {
		t.Errorf("expected run notes to explain the turn-limit escalation, got %v", run.Notes)
	}

	afterWaitingHuman := testutil.ToFloat64(metrics.RunTerminalTotal.WithLabelValues("waiting_human"))
	if afterWaitingHuman-beforeWaitingHuman != 1 {
		t.Errorf("expected RunTerminalTotal{waiting_human} to increment by 1, got delta %v", afterWaitingHuman-beforeWaitingHuman)
	}
	afterMaxTurns := testutil.ToFloat64(metrics.RunClassificationTotal.WithLabelValues(string(agent.ClassMaxTurns)))
	if afterMaxTurns-beforeMaxTurns != 1 {
		t.Errorf("expected RunClassificationTotal{max_turns} to increment by 1, got delta %v", afterMaxTurns-beforeMaxTurns)
	}
}

func TestPool_GenuineFailure_DoesNotConsumeRetryBudget(t *testing.T) {
	db := openAgentTestDB(t)
	pub := &testPub{}
	q := gen.New(db.SQL())
	engine := workflow.New(db.SQL(), pub)
	pool := agent.NewPool(1, db.SQL(), engine, pub)

	wfs, _ := q.ListWorkflows(context.Background())
	taskID, agCfgID, runID := seedJobFixtures(t, q, wfs[0].ID)

	// A plain Result{Status:"failed"} with no error — the agent ran and decided
	// the task itself failed. This must not touch the retry counter.
	provider := &mockProvider{result: agent.Result{Status: "failed"}}

	_, stop := startPool(t, pool)

	pool.Submit(buildJobWithRetry(runID, taskID, agCfgID, wfs[0].ID, t.TempDir(), provider, 3, 30))

	waitForStatus(t, q, runID, "failed")
	stop()

	task, err := q.GetTask(context.Background(), taskID)
	if err != nil {
		t.Fatalf("get task: %v", err)
	}
	if task.TransientRetryCount != 0 {
		t.Errorf("expected transient_retry_count to stay 0 for a genuine failure, got %d", task.TransientRetryCount)
	}
	if task.NextRetryAt != nil {
		t.Errorf("expected next_retry_at to stay nil for a genuine failure, got %v", *task.NextRetryAt)
	}
}

// TestPool_PreStreamFailure_RoutesToTransientRetry verifies the fix for the
// infinite 5s re-dispatch loop: a genuine (non-transient) provider error that
// produced no logs, no session id, and zero usage — i.e. the provider errored
// before ever streaming any output, so hasLoginError's log-based auth-
// escalation net has nothing to inspect — must consume the transient-retry
// budget (bounded backoff) rather than falling through as a plain "failed"
// result that resets the budget and re-dispatches on the very next sweep.
func TestPool_PreStreamFailure_RoutesToTransientRetry(t *testing.T) {
	db := openAgentTestDB(t)
	pub := &testPub{}
	q := gen.New(db.SQL())
	engine := workflow.New(db.SQL(), pub)
	pool := agent.NewPool(1, db.SQL(), engine, pub)

	wfs, _ := q.ListWorkflows(context.Background())
	taskID, agCfgID, runID := seedJobFixtures(t, q, wfs[0].ID)

	// A genuine error (does not implement Transient(), not ErrMaxTurns/
	// ErrCostBudgetExceeded/ErrRateLimit) with a zero-value Result: no
	// session id, no usage, and — since no logs were ever written for this
	// run — no persisted logs either. Mirrors a provider failing to build
	// settings/args or spawn its subprocess before any stream output.
	provider := &mockProvider{err: errors.New("exec: failed to start subprocess")}

	_, stop := startPool(t, pool)

	pool.Submit(buildJobWithRetry(runID, taskID, agCfgID, wfs[0].ID, t.TempDir(), provider, 3, 30))

	waitForStatus(t, q, runID, "failed")
	waitForTaskRetryCount(t, q, taskID, 1)
	stop()

	task, err := q.GetTask(context.Background(), taskID)
	if err != nil {
		t.Fatalf("get task: %v", err)
	}
	if task.TransientRetryCount != 1 {
		t.Errorf("expected transient_retry_count=1 (pre-stream failure consumes retry budget), got %d", task.TransientRetryCount)
	}
	if task.NextRetryAt == nil {
		t.Error("expected next_retry_at to be set")
	} else if !task.NextRetryAt.After(time.Now()) {
		t.Errorf("expected next_retry_at in the future, got %v", *task.NextRetryAt)
	}
	if task.ActiveAgentRunID != nil {
		t.Error("expected active_agent_run_id cleared so the task can be re-picked once eligible (not immediately)")
	}
}

// TestPool_PreStreamFailure_EscalatesAfterMaxRetries verifies that once a
// pre-stream failure's retry budget is exhausted, the task escalates to
// waiting_human instead of looping forever — this is the terminal state that
// closes out the storm the fix addresses (100 runs/3h -> a few backed-off
// retries then a human handoff).
func TestPool_PreStreamFailure_EscalatesAfterMaxRetries(t *testing.T) {
	db := openAgentTestDB(t)
	pub := &testPub{}
	q := gen.New(db.SQL())
	engine := workflow.New(db.SQL(), pub)
	pool := agent.NewPool(1, db.SQL(), engine, pub)

	wfs, _ := q.ListWorkflows(context.Background())
	taskID, agCfgID, runID := seedJobFixtures(t, q, wfs[0].ID)

	// Pre-seed the task at the retry cap (max_retries=1) so this run should escalate.
	if _, err := q.SetTaskTransientRetry(context.Background(), gen.SetTaskTransientRetryParams{
		TransientRetryCount: 1,
		ID:                  taskID,
	}); err != nil {
		t.Fatalf("seed retry count: %v", err)
	}
	if err := q.SetTaskActiveRun(context.Background(), gen.SetTaskActiveRunParams{
		ActiveAgentRunID: &runID,
		ID:               taskID,
	}); err != nil {
		t.Fatalf("seed active run: %v", err)
	}

	provider := &mockProvider{err: errors.New("exec: failed to start subprocess")}

	_, stop := startPool(t, pool)

	pool.Submit(buildJobWithRetry(runID, taskID, agCfgID, wfs[0].ID, t.TempDir(), provider, 1, 1))

	waitForStatus(t, q, runID, "waiting_human")
	waitForEvent(t, pub, "task.needs_human")
	stop()

	if !pub.hasEvent("task.needs_human") {
		t.Error("expected task.needs_human event on retry-budget exhaustion")
	}

	task, err := q.GetTask(context.Background(), taskID)
	if err != nil {
		t.Fatalf("get task: %v", err)
	}
	if task.ActiveAgentRunID == nil {
		t.Error("expected active_agent_run_id to remain set (locked) while waiting_human")
	}
}

// TestPool_GenuineFailureWithLogs_DoesNotRouteToTransientRetry verifies the
// counterpart to the pre-stream-failure fix: a genuine provider error where
// the run DID stream real work (logs were persisted) before failing must
// still take the plain "failed" / immediate-re-dispatch path, not the
// transient-retry path — only a failure with zero streamed evidence is a
// pre-stream failure.
func TestPool_GenuineFailureWithLogs_DoesNotRouteToTransientRetry(t *testing.T) {
	db := openAgentTestDB(t)
	pub := &testPub{}
	q := gen.New(db.SQL())
	engine := workflow.New(db.SQL(), pub)
	pool := agent.NewPool(1, db.SQL(), engine, pub)

	wfs, _ := q.ListWorkflows(context.Background())
	taskID, agCfgID, runID := seedJobFixtures(t, q, wfs[0].ID)

	// Persist a log entry for this run before submitting the job, so
	// isPreStreamFailure sees non-empty logs (ListAgentLogs is keyed by
	// run id, independent of the pool's own log-persistence goroutine).
	if err := q.CreateAgentLog(context.Background(), gen.CreateAgentLogParams{
		ID:         uuid.NewString(),
		AgentRunID: runID,
		Timestamp:  time.Now(),
		Type:       "stdout",
		Content:    "some real provider output",
	}); err != nil {
		t.Fatalf("seed log: %v", err)
	}

	provider := &mockProvider{err: errors.New("exec: exit status 1")}

	_, stop := startPool(t, pool)

	pool.Submit(buildJobWithRetry(runID, taskID, agCfgID, wfs[0].ID, t.TempDir(), provider, 3, 30))

	waitForStatus(t, q, runID, "failed")
	stop()

	task, err := q.GetTask(context.Background(), taskID)
	if err != nil {
		t.Fatalf("get task: %v", err)
	}
	if task.TransientRetryCount != 0 {
		t.Errorf("expected transient_retry_count to stay 0 (genuine failure with logs must not consume retry budget), got %d", task.TransientRetryCount)
	}
	if task.ActiveAgentRunID != nil {
		t.Error("expected active_agent_run_id cleared (immediate re-dispatch, same as any other genuine failure)")
	}
}

func TestPool_Success_ResetsRetryCount(t *testing.T) {
	db := openAgentTestDB(t)
	pub := &testPub{}
	q := gen.New(db.SQL())
	engine := workflow.New(db.SQL(), pub)
	pool := agent.NewPool(1, db.SQL(), engine, pub)

	wfs, _ := q.ListWorkflows(context.Background())
	taskID, agCfgID, runID := seedJobFixtures(t, q, wfs[0].ID)

	// Simulate prior transient failures having bumped the counter.
	if _, err := q.SetTaskTransientRetry(context.Background(), gen.SetTaskTransientRetryParams{
		TransientRetryCount: 2,
		ID:                  taskID,
	}); err != nil {
		t.Fatalf("seed retry count: %v", err)
	}

	provider := &mockProvider{result: agent.Result{Status: "completed", Outcome: "success"}}

	_, stop := startPool(t, pool)

	pool.Submit(buildJobWithRetry(runID, taskID, agCfgID, wfs[0].ID, t.TempDir(), provider, 3, 30))

	waitForStatus(t, q, runID, "completed")
	stop()

	task, err := q.GetTask(context.Background(), taskID)
	if err != nil {
		t.Fatalf("get task: %v", err)
	}
	if task.TransientRetryCount != 0 {
		t.Errorf("expected transient_retry_count reset to 0 after a successful run, got %d", task.TransientRetryCount)
	}
}

// TestListAgentPickupTasks_ExcludesFutureNextRetryAt verifies the dispatcher's
// pickup query skips tasks that are in a backed-off transient-retry window
// (next_retry_at in the future), and picks them back up once that time has
// passed or been cleared.
func TestListAgentPickupTasks_ExcludesFutureNextRetryAt(t *testing.T) {
	db := openAgentTestDB(t)
	q := gen.New(db.SQL())

	wfs, err := q.ListWorkflows(context.Background())
	if err != nil || len(wfs) == 0 {
		t.Fatalf("list workflows: %v", err)
	}
	taskID, _, _ := seedJobFixtures(t, q, wfs[0].ID)

	// No active run and no next_retry_at — task should be pickup-eligible.
	tasks, err := q.ListAgentPickupTasks(context.Background())
	if err != nil {
		t.Fatalf("list pickup tasks: %v", err)
	}
	if !containsTaskID(tasks, taskID) {
		t.Fatalf("expected task %s to be pickup-eligible before any retry scheduling", taskID)
	}

	// Schedule a future retry — task should now be excluded.
	//
	// Store the timestamp in a negative-offset zone (America/Chicago) rather
	// than the runner's local zone. This is the adversarial case that regressed:
	// the stock sqlite3 driver serialized time.Time in its zone (e.g.
	// "2026-07-13T20:00:00-05:00"), while CURRENT_TIMESTAMP is space-separated
	// UTC ("2026-07-14 01:00:00"), so a future instant could sort lexically
	// BEFORE the UTC "now" string. storage now converts every bound time.Time to
	// canonical UTC. Pinning the zone here makes the test fail if that
	// normalization is reverted,
	// regardless of the CI runner's own timezone (which would otherwise mask it).
	chicago, err := time.LoadLocation("America/Chicago")
	if err != nil {
		t.Fatalf("LoadLocation: %v", err)
	}
	future := time.Now().Add(1 * time.Hour).In(chicago)
	if _, err := q.SetTaskTransientRetry(context.Background(), gen.SetTaskTransientRetryParams{
		TransientRetryCount: 1,
		NextRetryAt:         &future,
		ID:                  taskID,
	}); err != nil {
		t.Fatalf("set transient retry: %v", err)
	}
	tasks, err = q.ListAgentPickupTasks(context.Background())
	if err != nil {
		t.Fatalf("list pickup tasks: %v", err)
	}
	if containsTaskID(tasks, taskID) {
		t.Fatalf("expected task %s to be excluded while next_retry_at is in the future", taskID)
	}

	// A past next_retry_at should make it eligible again.
	past := time.Now().Add(-1 * time.Minute)
	if _, err := q.SetTaskTransientRetry(context.Background(), gen.SetTaskTransientRetryParams{
		TransientRetryCount: 1,
		NextRetryAt:         &past,
		ID:                  taskID,
	}); err != nil {
		t.Fatalf("set transient retry: %v", err)
	}
	tasks, err = q.ListAgentPickupTasks(context.Background())
	if err != nil {
		t.Fatalf("list pickup tasks: %v", err)
	}
	if !containsTaskID(tasks, taskID) {
		t.Fatalf("expected task %s to be pickup-eligible once next_retry_at has passed", taskID)
	}

	// Resetting clears next_retry_at entirely — also eligible.
	if _, err := q.ResetTaskTransientRetry(context.Background(), taskID); err != nil {
		t.Fatalf("reset transient retry: %v", err)
	}
	tasks, err = q.ListAgentPickupTasks(context.Background())
	if err != nil {
		t.Fatalf("list pickup tasks: %v", err)
	}
	if !containsTaskID(tasks, taskID) {
		t.Fatalf("expected task %s to be pickup-eligible after reset", taskID)
	}
}

// TestListAgentPickupTasks_OrdersByPriorityThenCreatedAt verifies the
// dispatcher's pickup query returns eligible tasks ordered by priority
// descending (urgent, high, normal, low) and, within the same priority,
// oldest-created first.
func TestListAgentPickupTasks_OrdersByPriorityThenCreatedAt(t *testing.T) {
	db := openAgentTestDB(t)
	q := gen.New(db.SQL())
	ctx := context.Background()

	wfs, err := q.ListWorkflows(ctx)
	if err != nil || len(wfs) == 0 {
		t.Fatalf("list workflows: %v", err)
	}
	wfID := wfs[0].ID

	repoID := uuid.NewString()
	if _, err := q.CreateRepo(ctx, gen.CreateRepoParams{
		ID:         repoID,
		Name:       "repo",
		Path:       t.TempDir(),
		WorkflowID: &wfID,
	}); err != nil {
		t.Fatalf("create repo: %v", err)
	}

	// Create tasks in a deliberately mixed order: normal, low, urgent, high,
	// then a second normal-priority task created after the first normal one
	// to verify the created_at ASC tiebreak within a priority level.
	var seq int
	mkTask := func(title string, priority int64) string {
		id := uuid.NewString()
		if _, err := q.CreateTask(ctx, gen.CreateTaskParams{
			ID:         id,
			Title:      title,
			WorkflowID: wfID,
			RepoID:     repoID,
			Label:      "plan",
			Priority:   priority,
		}); err != nil {
			t.Fatalf("create task %s: %v", title, err)
		}
		// Stagger created_at explicitly so ordering is deterministic without
		// relying on wall-clock delays between inserts.
		ts := fmt.Sprintf("2020-01-01 00:00:%02d", seq)
		if _, err := db.SQL().Exec(`UPDATE tasks SET created_at = ? WHERE id = ?`, ts, id); err != nil {
			t.Fatalf("stagger created_at for %s: %v", title, err)
		}
		seq++
		return id
	}

	normal1 := mkTask("normal-1", 0)
	low := mkTask("low", -1)
	urgent := mkTask("urgent", 2)
	high := mkTask("high", 1)
	normal2 := mkTask("normal-2", 0)

	tasks, err := q.ListAgentPickupTasks(ctx)
	if err != nil {
		t.Fatalf("list pickup tasks: %v", err)
	}

	var gotOrder []string
	for _, tk := range tasks {
		switch tk.ID {
		case normal1, low, urgent, high, normal2:
			gotOrder = append(gotOrder, tk.ID)
		}
	}

	wantOrder := []string{urgent, high, normal1, normal2, low}
	if len(gotOrder) != len(wantOrder) {
		t.Fatalf("expected %d fixture tasks in pickup order, got %d: %v", len(wantOrder), len(gotOrder), gotOrder)
	}
	for i, id := range wantOrder {
		if gotOrder[i] != id {
			t.Errorf("position %d: expected task %s, got %s (full order %v)", i, id, gotOrder[i], gotOrder)
		}
	}
}

func containsTaskID(tasks []gen.Task, taskID string) bool {
	for _, t := range tasks {
		if t.ID == taskID {
			return true
		}
	}
	return false
}

// initGitRepo creates a minimal git repo (with an initial commit) suitable
// for use as a job's RepoPath in safety-net-commit tests.
func initGitRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	run := func(args ...string) {
		cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %s: %v: %s", strings.Join(args, " "), err, out)
		}
	}
	run("init", "-b", "main")
	run("config", "user.email", "t@example.com")
	run("config", "user.name", "test")
	if err := os.WriteFile(filepath.Join(dir, "README.md"), []byte("hi\n"), 0644); err != nil {
		t.Fatal(err)
	}
	run("add", "-A")
	run("commit", "-m", "init")
	return dir
}

// TestPool_SafetyNetCommit_HumanReadableMessage verifies that when the pool
// captures uncommitted agent work on run completion, the resulting commit
// message leads with the task title (not bare UUIDs) and demotes the task
// and run IDs to trailer lines.
func TestPool_SafetyNetCommit_HumanReadableMessage(t *testing.T) {
	db := openAgentTestDB(t)
	pub := &testPub{}
	q := gen.New(db.SQL())
	engine := workflow.New(db.SQL(), pub)
	pool := agent.NewPool(1, db.SQL(), engine, pub)
	pool.GitName = "Test User"
	pool.GitEmail = "test@example.com"

	wfs, _ := q.ListWorkflows(context.Background())
	taskID, agCfgID, runID := seedJobFixtures(t, q, wfs[0].ID)

	repoPath := initGitRepo(t)
	// Leave an uncommitted change in the repo for the pool's safety-net
	// commit to pick up.
	if err := os.WriteFile(filepath.Join(repoPath, "agent-work.txt"), []byte("work\n"), 0644); err != nil {
		t.Fatal(err)
	}
	run := func(args ...string) {
		cmd := exec.Command("git", append([]string{"-C", repoPath}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %s: %v: %s", strings.Join(args, " "), err, out)
		}
	}
	run("add", "-A")

	provider := &mockProvider{result: agent.Result{Status: "completed", Outcome: "success"}}
	job := buildJob(runID, taskID, agCfgID, wfs[0].ID, repoPath, provider)
	// buildJob's Task doesn't set RepoPath (only Input.RepoPath); the pool
	// keys its git lock off Task.RepoPath, so set both to the same repo.
	job.Input.Task.RepoPath = repoPath

	_, stop := startPool(t, pool)

	pool.Submit(job)

	waitForLabel(t, q, taskID, "review-plan")
	stop()

	out, err := exec.Command("git", "-C", repoPath, "log", "-1", "--format=%B").CombinedOutput()
	if err != nil {
		t.Fatalf("git log: %v: %s", err, out)
	}
	msg := string(out)

	if !strings.HasPrefix(msg, "Pool test task (safety-net commit)") {
		t.Errorf("expected message to start with task title, got:\n%s", msg)
	}
	if !strings.Contains(msg, "Task: "+taskID) {
		t.Errorf("expected Task trailer with task id %q, got:\n%s", taskID, msg)
	}
	if !strings.Contains(msg, "Agent-Run: "+runID) {
		t.Errorf("expected Agent-Run trailer with run id %q, got:\n%s", runID, msg)
	}
}

// logStreamingProvider writes a single log entry to the provided channel
// before returning its configured Result, exercising the pool's
// persistLogs goroutine (mockProvider ignores the channel entirely).
type logStreamingProvider struct {
	result agent.Result
	err    error
}

func (p *logStreamingProvider) Run(_ context.Context, _ agent.RunInput, logCh chan<- agent.LogEntry) (agent.Result, error) {
	logCh <- agent.LogEntry{Type: agent.LogStdout, Content: "hello from provider", At: time.Now()}
	return p.result, p.err
}

// TestPool_PersistLogs_PublishedEntryIDMatchesPersistedRow verifies that the
// "agent.log" WS payload published for a live log entry carries the same id
// as the corresponding agent_logs row, so frontend clients can dedupe live
// entries against agent.log_replay / paginated log reads by id alone (#341).
func TestPool_PersistLogs_PublishedEntryIDMatchesPersistedRow(t *testing.T) {
	db := openAgentTestDB(t)
	pub := &testPub{}
	q := gen.New(db.SQL())
	engine := workflow.New(db.SQL(), pub)
	pool := agent.NewPool(1, db.SQL(), engine, pub)

	wfs, _ := q.ListWorkflows(context.Background())
	taskID, agCfgID, runID := seedJobFixtures(t, q, wfs[0].ID)

	provider := &logStreamingProvider{result: agent.Result{Status: "completed", Outcome: "success"}}

	_, stop := startPool(t, pool)

	pool.Submit(buildJob(runID, taskID, agCfgID, wfs[0].ID, t.TempDir(), provider))

	waitForStatus(t, q, runID, "completed")
	stop()

	logs, err := q.ListAgentLogs(context.Background(), runID)
	if err != nil {
		t.Fatalf("list agent logs: %v", err)
	}
	if len(logs) != 1 {
		t.Fatalf("expected exactly 1 persisted log row, got %d", len(logs))
	}
	persistedID := logs[0].ID
	if persistedID == "" {
		t.Fatal("expected persisted log row to have a non-empty id")
	}

	payloads := pub.payloadsFor("agent.log")
	if len(payloads) != 1 {
		t.Fatalf("expected exactly 1 agent.log publish, got %d", len(payloads))
	}
	entry, ok := payloads[0]["entry"].(map[string]any)
	if !ok {
		t.Fatalf("expected agent.log payload to have an 'entry' map, got %#v", payloads[0])
	}
	publishedID, _ := entry["id"].(string)
	if publishedID == "" {
		t.Fatal("expected published agent.log entry to carry a non-empty id")
	}
	if publishedID != persistedID {
		t.Errorf("published entry id %q does not match persisted row id %q", publishedID, persistedID)
	}
}

// humanMovingProvider simulates a human MoveLabel landing after the run is
// done: it moves the task (and clears the lock, as UpdateTaskLabel does)
// before returning its completed result.
type humanMovingProvider struct {
	db     *sql.DB
	taskID string
	to     string
	result agent.Result
}

func (p *humanMovingProvider) Run(ctx context.Context, _ agent.RunInput, _ chan<- agent.LogEntry) (agent.Result, error) {
	_, err := p.db.ExecContext(ctx, `UPDATE tasks SET label = ?, active_agent_run_id = NULL WHERE id = ?`, p.to, p.taskID)
	return p.result, err
}

// TestPool_HumanMoveBeforeOutcome_OutcomeNotApplied: a human moves the task to
// a label that also has a matching agent edge; the agent's outcome (resolved
// against the dispatch label) must not be applied on top of it.
func TestPool_HumanMoveBeforeOutcome_OutcomeNotApplied(t *testing.T) {
	db := openAgentTestDB(t)
	pub := &testPub{}
	q := gen.New(db.SQL())
	engine := workflow.New(db.SQL(), pub)
	pool := agent.NewPool(1, db.SQL(), engine, pub)
	ctx := context.Background()

	wfs, _ := q.ListWorkflows(ctx)
	taskID, agCfgID, runID := seedJobFixtures(t, q, wfs[0].ID)
	// plan --success--> review-plan is the dispatch-label edge; add the same
	// target from "work" so the stale outcome would be valid there.
	if _, err := q.CreateWorkflowTransition(ctx, gen.CreateWorkflowTransitionParams{
		ID: uuid.NewString(), WorkflowID: wfs[0].ID, FromLabel: "work", ToLabel: "review-plan", TriggerType: "agent",
	}); err != nil {
		t.Fatalf("create edge: %v", err)
	}
	if err := q.SetTaskActiveRun(ctx, gen.SetTaskActiveRunParams{ID: taskID, CurrentAgentRunID: &runID, ActiveAgentRunID: &runID}); err != nil {
		t.Fatalf("set active run: %v", err)
	}

	provider := &humanMovingProvider{db: db.SQL(), taskID: taskID, to: "work",
		result: agent.Result{Status: "completed", Outcome: "success"}}
	_, stop := startPool(t, pool)
	pool.Submit(buildJob(runID, taskID, agCfgID, wfs[0].ID, t.TempDir(), provider))
	waitForStatus(t, q, runID, "completed")
	waitForActiveRunCleared(t, q, taskID)
	time.Sleep(200 * time.Millisecond) // give a (wrong) transition time to land
	stop()

	task, _ := q.GetTask(ctx, taskID)
	if task.Label != "work" {
		t.Errorf("task must stay on the human's label 'work', got %q", task.Label)
	}
	if task.ActiveAgentRunID != nil {
		t.Errorf("expected lock cleared, got %q", *task.ActiveAgentRunID)
	}
}

// TestPool_PromptTooLarge_EscalatesWithoutRetry: a provider returning
// *agent.ErrPromptTooLarge escalates to waiting_human with the message on the
// run notes, and is neither retried nor counted as a failure.
func TestPool_PromptTooLarge_EscalatesWithoutRetry(t *testing.T) {
	db := openAgentTestDB(t)
	pub := &testPub{}
	q := gen.New(db.SQL())
	engine := workflow.New(db.SQL(), pub)
	pool := agent.NewPool(1, db.SQL(), engine, pub)

	wfs, _ := q.ListWorkflows(context.Background())
	taskID, agCfgID, runID := seedJobFixtures(t, q, wfs[0].ID)
	if err := q.SetTaskActiveRun(context.Background(), gen.SetTaskActiveRunParams{ActiveAgentRunID: &runID, ID: taskID}); err != nil {
		t.Fatal(err)
	}
	provider := &mockProvider{
		result: agent.Result{Status: "failed"},
		err:    &agent.ErrPromptTooLarge{CLI: "claude", Bytes: 139 * 1024, Limit: 120 * 1024, BiggestPart: "source comments", BiggestBytes: 100 * 1024},
	}
	_, stop := startPool(t, pool)
	pool.Submit(buildJobWithRetry(runID, taskID, agCfgID, wfs[0].ID, t.TempDir(), provider, 3, 30))
	waitForStatus(t, q, runID, "waiting_human")
	stop()

	task, err := q.GetTask(context.Background(), taskID)
	if err != nil {
		t.Fatal(err)
	}
	if task.TransientRetryCount != 0 || task.ConsecutiveFailureCount != 0 {
		t.Errorf("retry=%d failures=%d, want both 0", task.TransientRetryCount, task.ConsecutiveFailureCount)
	}
	run, _ := q.GetAgentRun(context.Background(), runID)
	if run.Notes == nil || !strings.Contains(*run.Notes, "source comments") {
		t.Errorf("notes = %v", run.Notes)
	}
}
