package agent

import (
	"context"
	"database/sql"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/myinisjap/agent-task-editor/backend/internal/storage"
	"github.com/myinisjap/agent-task-editor/backend/internal/storage/gen"
)

// blockReasonFixture is a minimal workflow (label "ready" with an
// agent-triggered success transition to "next") plus a repo, used to build
// tasks that ARE dispatch candidates so BlockReasonResolver has something to
// evaluate. Modeled on wipFixture in dispatcher_wip_test.go. agentIgnore/
// nextWipLimit/nextWipHard let individual tests opt into the SQL-gate/WIP
// states that must be baked in at label-creation time (there is no
// UpdateWorkflowLabel query — labels are recreated wholesale elsewhere).
type blockReasonFixture struct {
	q          *gen.Queries
	db         *sql.DB
	workflowID string
	repoID     string
}

type blockReasonFixtureOpts struct {
	agentIgnoreReady bool
	nextWipLimit     *int64
	nextWipHard      bool
}

func newBlockReasonFixture(t *testing.T) *blockReasonFixture {
	t.Helper()
	return newBlockReasonFixtureWithOpts(t, blockReasonFixtureOpts{})
}

func newBlockReasonFixtureWithOpts(t *testing.T, opts blockReasonFixtureOpts) *blockReasonFixture {
	t.Helper()
	ctx := context.Background()

	f, err := os.CreateTemp("", "blockreason-*.db")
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
	q := gen.New(db.SQL())

	wf, err := q.CreateWorkflow(ctx, gen.CreateWorkflowParams{ID: uuid.NewString(), Name: "br-test-" + uuid.NewString()})
	if err != nil {
		t.Fatalf("create workflow: %v", err)
	}

	agentIgnore := int64(0)
	if opts.agentIgnoreReady {
		agentIgnore = 1
	}
	if _, err := q.CreateWorkflowLabel(ctx, gen.CreateWorkflowLabelParams{
		ID: uuid.NewString(), WorkflowID: wf.ID, Name: "ready", Color: "#000", SortOrder: 0,
		AgentIgnore: agentIgnore,
	}); err != nil {
		t.Fatalf("create label ready: %v", err)
	}
	nextHard := int64(0)
	if opts.nextWipHard {
		nextHard = 1
	}
	if _, err := q.CreateWorkflowLabel(ctx, gen.CreateWorkflowLabelParams{
		ID: uuid.NewString(), WorkflowID: wf.ID, Name: "next", Color: "#000", SortOrder: 1,
		WipLimit: opts.nextWipLimit, WipLimitHard: nextHard,
	}); err != nil {
		t.Fatalf("create label next: %v", err)
	}
	sp := func(s string) *string { return &s }
	if _, err := q.CreateWorkflowTransition(ctx, gen.CreateWorkflowTransitionParams{
		ID: uuid.NewString(), WorkflowID: wf.ID, FromLabel: "ready", ToLabel: "next", TriggerType: "agent", Path: sp("success"),
	}); err != nil {
		t.Fatalf("create transition: %v", err)
	}

	repo, err := q.CreateRepo(ctx, gen.CreateRepoParams{
		ID: uuid.NewString(), Name: "repo", Path: "/tmp/br-repo-" + uuid.NewString(),
	})
	if err != nil {
		t.Fatalf("create repo: %v", err)
	}

	return &blockReasonFixture{q: q, db: db.SQL(), workflowID: wf.ID, repoID: repo.ID}
}

func (f *blockReasonFixture) newTask(t *testing.T, label string) gen.Task {
	t.Helper()
	task, err := f.q.CreateTask(context.Background(), gen.CreateTaskParams{
		ID: uuid.NewString(), Title: "t", Type: "task", Label: label,
		RepoID: f.repoID, WorkflowID: f.workflowID, Attachments: "[]",
	})
	if err != nil {
		t.Fatalf("create task: %v", err)
	}
	return task
}

// setRepoMaxConcurrentRuns updates the fixture's repo's concurrency limit.
func (f *blockReasonFixture) setRepoMaxConcurrentRuns(t *testing.T, limit int64) {
	t.Helper()
	ctx := context.Background()
	repo, err := f.q.GetRepo(ctx, f.repoID)
	if err != nil {
		t.Fatalf("get repo: %v", err)
	}
	if _, err := f.q.UpdateRepo(ctx, gen.UpdateRepoParams{
		Name: repo.Name, Path: repo.Path, RemoteUrl: repo.RemoteUrl, WorkflowID: repo.WorkflowID,
		IssueSyncLabel: repo.IssueSyncLabel, IssueSyncUpdatePolicy: repo.IssueSyncUpdatePolicy,
		IssueSyncGoneAction: repo.IssueSyncGoneAction, IssueSyncGoneLabel: repo.IssueSyncGoneLabel,
		IssueWritebackLabel: repo.IssueWritebackLabel, MaxConcurrentRuns: &limit, ID: repo.ID,
	}); err != nil {
		t.Fatalf("set repo max_concurrent_runs: %v", err)
	}
}

// createEnabledConfig creates a provider config + enabled agent config
// matching the given label, returning the agent config id.
func (f *blockReasonFixture) createEnabledConfig(t *testing.T, label string) string {
	t.Helper()
	ctx := context.Background()
	pc, err := f.q.CreateProviderConfig(ctx, gen.CreateProviderConfigParams{
		ID: uuid.NewString(), Name: "test-provider", Provider: "fake", Model: "none", Env: `{}`,
	})
	if err != nil {
		t.Fatalf("create provider config: %v", err)
	}
	cfg, err := f.q.CreateAgentConfig(ctx, gen.CreateAgentConfigParams{
		ID: uuid.NewString(), Name: "fake-agent", ProviderConfigID: pc.ID,
		Labels: `["` + label + `"]`, MaxRetries: 1, RetryBackoffSecs: 1,
	})
	if err != nil {
		t.Fatalf("create agent config: %v", err)
	}
	return cfg.ID
}

func resolveOne(t *testing.T, r *BlockReasonResolver, task gen.Task) *BlockReason {
	t.Helper()
	m, err := r.ResolveMany(context.Background(), []gen.Task{task})
	if err != nil {
		t.Fatalf("ResolveMany: %v", err)
	}
	return m[task.ID]
}

func TestBlockReasonResolver_NotACandidate(t *testing.T) {
	f := newBlockReasonFixture(t)
	r := NewBlockReasonResolver(f.q, nil, nil, nil)

	t.Run("archived task has no reason", func(t *testing.T) {
		task := f.newTask(t, "ready")
		task, err := f.q.SetTaskArchived(context.Background(), gen.SetTaskArchivedParams{Archived: 1, ID: task.ID})
		if err != nil {
			t.Fatalf("archive: %v", err)
		}
		if reason := resolveOne(t, r, task); reason != nil {
			t.Fatalf("expected no block reason for archived task, got %+v", reason)
		}
	})

	t.Run("already-running task has no reason", func(t *testing.T) {
		task := f.newTask(t, "ready")
		runID := uuid.NewString()
		if _, err := f.q.CreateAgentRun(context.Background(), gen.CreateAgentRunParams{ID: runID, TaskID: task.ID}); err != nil {
			t.Fatalf("create run: %v", err)
		}
		if err := f.q.SetTaskActiveRun(context.Background(), gen.SetTaskActiveRunParams{
			CurrentAgentRunID: &runID, ActiveAgentRunID: &runID, ID: task.ID,
		}); err != nil {
			t.Fatalf("lock task: %v", err)
		}
		task, err := f.q.GetTask(context.Background(), task.ID)
		if err != nil {
			t.Fatalf("get task: %v", err)
		}
		if reason := resolveOne(t, r, task); reason != nil {
			t.Fatalf("expected no block reason for already-running task, got %+v", reason)
		}
	})

	t.Run("non-agent-triggerable label has no reason", func(t *testing.T) {
		task := f.newTask(t, "next") // "next" has no outgoing agent transition
		if reason := resolveOne(t, r, task); reason != nil {
			t.Fatalf("expected no block reason for non-pickup label, got %+v", reason)
		}
	})
}

func TestBlockReasonResolver_Paused(t *testing.T) {
	f := newBlockReasonFixture(t)
	r := NewBlockReasonResolver(f.q, nil, nil, nil)

	task := f.newTask(t, "ready")
	task, err := f.q.SetTaskPaused(context.Background(), gen.SetTaskPausedParams{Paused: 1, ID: task.ID})
	if err != nil {
		t.Fatalf("pause: %v", err)
	}
	reason := resolveOne(t, r, task)
	if reason == nil || reason.Code != BlockPaused {
		t.Fatalf("expected %q, got %+v", BlockPaused, reason)
	}
}

func TestBlockReasonResolver_AgentIgnore(t *testing.T) {
	f := newBlockReasonFixtureWithOpts(t, blockReasonFixtureOpts{agentIgnoreReady: true})
	r := NewBlockReasonResolver(f.q, nil, nil, nil)
	task := f.newTask(t, "ready")
	reason := resolveOne(t, r, task)
	if reason == nil || reason.Code != BlockAgentIgnore {
		t.Fatalf("expected %q, got %+v", BlockAgentIgnore, reason)
	}
}

func TestBlockReasonResolver_Dependency(t *testing.T) {
	ctx := context.Background()
	f := newBlockReasonFixture(t)
	blocker := f.newTask(t, "ready")
	task := f.newTask(t, "ready")
	if err := f.q.CreateTaskDependency(ctx, gen.CreateTaskDependencyParams{
		TaskID: task.ID, DependsOnTaskID: blocker.ID,
	}); err != nil {
		t.Fatalf("create dependency: %v", err)
	}

	r := NewBlockReasonResolver(f.q, nil, nil, nil)
	reason := resolveOne(t, r, task)
	if reason == nil || reason.Code != BlockDependency {
		t.Fatalf("expected %q, got %+v", BlockDependency, reason)
	}
	details, ok := reason.Detail.([]blockerDetail)
	if !ok || len(details) != 1 || details[0].TaskID != blocker.ID {
		t.Fatalf("expected detail to name blocker %q, got %+v", blocker.ID, reason.Detail)
	}
}

func TestBlockReasonResolver_RetryBackoff(t *testing.T) {
	f := newBlockReasonFixture(t)
	task := f.newTask(t, "ready")
	// Timestamps are stored at second precision (storage.FormatTime).
	future := time.Now().Add(time.Hour).Truncate(time.Second)
	task, err := f.q.SetTaskTransientRetry(context.Background(), gen.SetTaskTransientRetryParams{
		TransientRetryCount: 2, NextRetryAt: &future, ID: task.ID,
	})
	if err != nil {
		t.Fatalf("set retry: %v", err)
	}

	r := NewBlockReasonResolver(f.q, nil, nil, nil)
	reason := resolveOne(t, r, task)
	if reason == nil || reason.Code != BlockRetryBackoff {
		t.Fatalf("expected %q, got %+v", BlockRetryBackoff, reason)
	}
	if reason.ClearsAt == nil || !reason.ClearsAt.Equal(future) {
		t.Fatalf("expected ClearsAt %v, got %v", future, reason.ClearsAt)
	}
}

func TestBlockReasonResolver_NoConfig(t *testing.T) {
	f := newBlockReasonFixture(t)
	task := f.newTask(t, "ready")

	r := NewBlockReasonResolver(f.q, nil, nil, nil)
	reason := resolveOne(t, r, task)
	if reason == nil || reason.Code != BlockNoConfig {
		t.Fatalf("expected %q, got %+v", BlockNoConfig, reason)
	}
}

func TestBlockReasonResolver_RepoConcurrency(t *testing.T) {
	ctx := context.Background()
	f := newBlockReasonFixture(t)
	f.createEnabledConfig(t, "ready")
	f.setRepoMaxConcurrentRuns(t, 1)

	// Occupy the repo's only slot with a different, already-running task.
	running := f.newTask(t, "ready")
	runID := uuid.NewString()
	if _, err := f.q.CreateAgentRun(ctx, gen.CreateAgentRunParams{ID: runID, TaskID: running.ID}); err != nil {
		t.Fatalf("create run: %v", err)
	}
	if err := f.q.SetTaskActiveRun(ctx, gen.SetTaskActiveRunParams{
		CurrentAgentRunID: &runID, ActiveAgentRunID: &runID, ID: running.ID,
	}); err != nil {
		t.Fatalf("lock running task: %v", err)
	}

	task := f.newTask(t, "ready")
	r := NewBlockReasonResolver(f.q, nil, nil, nil)
	reason := resolveOne(t, r, task)
	if reason == nil || reason.Code != BlockRepoConcurrency {
		t.Fatalf("expected %q, got %+v", BlockRepoConcurrency, reason)
	}
}

func TestBlockReasonResolver_RateLimited(t *testing.T) {
	f := newBlockReasonFixture(t)
	cfgID := f.createEnabledConfig(t, "ready")
	task := f.newTask(t, "ready")

	rl := NewRateLimitRegistry()
	until := time.Now().Add(30 * time.Minute)
	rl.Block(poolOfAgentConfig(t, f.q, cfgID), until)

	r := NewBlockReasonResolver(f.q, nil, rl, nil)
	reason := resolveOne(t, r, task)
	if reason == nil || reason.Code != BlockRateLimited {
		t.Fatalf("expected %q, got %+v", BlockRateLimited, reason)
	}
	if reason.ClearsAt == nil || !reason.ClearsAt.Equal(until) {
		t.Fatalf("expected ClearsAt %v, got %v", until, reason.ClearsAt)
	}
}

func TestBlockReasonResolver_CostBudgetExhausted(t *testing.T) {
	ctx := context.Background()
	f := newBlockReasonFixture(t)
	cfgID := f.createEnabledConfig(t, "ready")
	task := f.newTask(t, "ready")

	if _, err := f.q.UpdateTask(ctx, gen.UpdateTaskParams{
		Title: task.Title, Description: task.Description, Type: task.Type, RepoID: task.RepoID,
		MaxCostUsd: 1.0, ID: task.ID,
	}); err != nil {
		t.Fatalf("set task budget: %v", err)
	}

	runID := uuid.NewString()
	if _, err := f.q.CreateAgentRun(ctx, gen.CreateAgentRunParams{ID: runID, TaskID: task.ID, AgentConfigID: &cfgID}); err != nil {
		t.Fatalf("create prior run: %v", err)
	}
	if _, err := f.q.SetAgentRunCompleted(ctx, gen.SetAgentRunCompletedParams{
		Status: "completed", CostUsd: 2.0, ID: runID,
	}); err != nil {
		t.Fatalf("complete prior run: %v", err)
	}

	task, err := f.q.GetTask(ctx, task.ID)
	if err != nil {
		t.Fatalf("get task: %v", err)
	}
	r := NewBlockReasonResolver(f.q, nil, nil, nil)
	reason := resolveOne(t, r, task)
	if reason == nil || reason.Code != BlockCostBudget {
		t.Fatalf("expected %q, got %+v", BlockCostBudget, reason)
	}

	// Read-only guarantee: no phantom run/lock was created by the resolver.
	fresh, err := f.q.GetTask(ctx, task.ID)
	if err != nil {
		t.Fatalf("get task after resolve: %v", err)
	}
	if fresh.ActiveAgentRunID != nil {
		t.Fatalf("resolver must not write: expected active_agent_run_id to stay nil, got %v", fresh.ActiveAgentRunID)
	}
	runs, err := f.q.ListAgentRuns(ctx, task.ID)
	if err != nil {
		t.Fatalf("list runs: %v", err)
	}
	if len(runs) != 1 {
		t.Fatalf("resolver must not write: expected exactly the 1 seeded run, got %d", len(runs))
	}
}

// TestBlockReasonResolver_CostBudgetUnenforceable covers the OTHER
// checkCostBudget branch not exercised by
// TestBlockReasonResolver_CostBudgetExhausted: spend is still UNDER budget,
// but at least one run is flagged cost_unknown (a model with no resolvable
// price), so the accumulated spend can't be trusted — this mirrors
// Dispatcher.checkCostBudget's own "cost-unknown" escalation path (see its
// doc comment in dispatcher.go) but as a read-only preview.
func TestBlockReasonResolver_CostBudgetUnenforceable(t *testing.T) {
	ctx := context.Background()
	f := newBlockReasonFixture(t)
	cfgID := f.createEnabledConfig(t, "ready")
	task := f.newTask(t, "ready")

	if _, err := f.q.UpdateTask(ctx, gen.UpdateTaskParams{
		Title: task.Title, Description: task.Description, Type: task.Type, RepoID: task.RepoID,
		MaxCostUsd: 10.0, ID: task.ID,
	}); err != nil {
		t.Fatalf("set task budget: %v", err)
	}

	runID := uuid.NewString()
	if _, err := f.q.CreateAgentRun(ctx, gen.CreateAgentRunParams{ID: runID, TaskID: task.ID, AgentConfigID: &cfgID}); err != nil {
		t.Fatalf("create prior run: %v", err)
	}
	// Well under the $10 budget, but flagged cost_unknown: tokens were spent
	// on a model with no resolvable price, so cost_usd = 0 understates the
	// true spend rather than reflecting a genuinely free run.
	if _, err := f.q.SetAgentRunCompleted(ctx, gen.SetAgentRunCompletedParams{
		Status: "completed", CostUsd: 0, CostUnknown: 1, ID: runID,
	}); err != nil {
		t.Fatalf("complete prior run: %v", err)
	}

	task, err := f.q.GetTask(ctx, task.ID)
	if err != nil {
		t.Fatalf("get task: %v", err)
	}
	r := NewBlockReasonResolver(f.q, nil, nil, nil)
	reason := resolveOne(t, r, task)
	if reason == nil || reason.Code != BlockCostBudget {
		t.Fatalf("expected %q, got %+v", BlockCostBudget, reason)
	}
	detail, ok := reason.Detail.(map[string]any)
	if !ok {
		t.Fatalf("expected map[string]any detail, got %T: %+v", reason.Detail, reason.Detail)
	}
	if unknownRuns, ok := detail["unknown_runs"].(int64); !ok || unknownRuns != 1 {
		t.Fatalf("expected detail.unknown_runs == 1, got %+v", detail["unknown_runs"])
	}

	// Read-only guarantee, same as the exhausted-budget case above.
	fresh, err := f.q.GetTask(ctx, task.ID)
	if err != nil {
		t.Fatalf("get task after resolve: %v", err)
	}
	if fresh.ActiveAgentRunID != nil {
		t.Fatalf("resolver must not write: expected active_agent_run_id to stay nil, got %v", fresh.ActiveAgentRunID)
	}
	runs, err := f.q.ListAgentRuns(ctx, task.ID)
	if err != nil {
		t.Fatalf("list runs: %v", err)
	}
	if len(runs) != 1 {
		t.Fatalf("resolver must not write: expected exactly the 1 seeded run, got %d", len(runs))
	}
}

func TestBlockReasonResolver_WIPLimit(t *testing.T) {
	limit := int64(1)
	f := newBlockReasonFixtureWithOpts(t, blockReasonFixtureOpts{nextWipLimit: &limit, nextWipHard: true})
	f.createEnabledConfig(t, "ready")
	f.newTask(t, "next") // fills the WIP limit of "next"

	task := f.newTask(t, "ready")
	r := NewBlockReasonResolver(f.q, nil, nil, nil)
	reason := resolveOne(t, r, task)
	if reason == nil || reason.Code != BlockWIPLimit {
		t.Fatalf("expected %q, got %+v", BlockWIPLimit, reason)
	}
}

// TestBlockReasonResolver_Ordering pins the resolution order: a task that is
// both paused and rate-limited must report "paused" (the first gate), not
// "rate_limited" — clearing paused might still leave it rate-limited, but
// reporting only one reason at a time keeps the UI honest about what to fix
// first. See BlockReasonResolver.resolveOne's doc comment for the full order.
func TestBlockReasonResolver_Ordering(t *testing.T) {
	f := newBlockReasonFixture(t)
	cfgID := f.createEnabledConfig(t, "ready")
	task := f.newTask(t, "ready")
	task, err := f.q.SetTaskPaused(context.Background(), gen.SetTaskPausedParams{Paused: 1, ID: task.ID})
	if err != nil {
		t.Fatalf("pause: %v", err)
	}

	rl := NewRateLimitRegistry()
	rl.Block(poolOfAgentConfig(t, f.q, cfgID), time.Now().Add(time.Hour))

	r := NewBlockReasonResolver(f.q, nil, rl, nil)
	reason := resolveOne(t, r, task)
	if reason == nil || reason.Code != BlockPaused {
		t.Fatalf("expected paused to take priority over rate_limited, got %+v", reason)
	}
}

// TestBlockReasonResolver_GlobalCostBudget_Tripped verifies a task that would
// otherwise dispatch cleanly reports cost_budget_global once the shared
// Dispatcher's global daily/monthly spend ceiling has tripped (see
// checkGlobalCostBudget), previewing the same state the dispatcher itself
// would act on without writing anything.
func TestBlockReasonResolver_GlobalCostBudget_Tripped(t *testing.T) {
	f := newBlockReasonFixture(t)
	f.createEnabledConfig(t, "ready")
	task := f.newTask(t, "ready")

	d := NewDispatcher(f.db, &Pool{maxWorkers: 1}, nil, nil)
	d.MaxDailyCostUSD = 1
	// Seed a run carrying enough cost to exceed the cap, against the same
	// task the resolver will check (task_id is FK-enforced by agent_runs).
	runID := uuid.NewString()
	if _, err := f.q.CreateAgentRun(context.Background(), gen.CreateAgentRunParams{ID: runID, TaskID: task.ID}); err != nil {
		t.Fatalf("create agent run: %v", err)
	}
	if _, err := f.q.SetAgentRunCompleted(context.Background(), gen.SetAgentRunCompletedParams{
		Status: "completed", CostUsd: 5, ID: runID,
	}); err != nil {
		t.Fatalf("complete agent run: %v", err)
	}
	if tripped := d.refreshGlobalCostStatus(context.Background()); !tripped {
		t.Fatal("expected the seeded spend to trip the global daily cap")
	}

	r := NewBlockReasonResolver(f.q, nil, nil, d)
	reason := resolveOne(t, r, task)
	if reason == nil || reason.Code != BlockCostBudgetGlobal {
		t.Fatalf("expected %q, got %+v", BlockCostBudgetGlobal, reason)
	}
}

// TestBlockReasonResolver_GlobalCostBudget_NotTrippedIsAbsent verifies a task
// reports no block reason when the wired dispatcher's global cap is
// configured but not yet tripped — the normal, common case.
func TestBlockReasonResolver_GlobalCostBudget_NotTrippedIsAbsent(t *testing.T) {
	f := newBlockReasonFixture(t)
	f.createEnabledConfig(t, "ready")
	task := f.newTask(t, "ready")

	d := NewDispatcher(f.db, &Pool{maxWorkers: 1}, nil, nil)
	d.MaxDailyCostUSD = 1000
	if tripped := d.refreshGlobalCostStatus(context.Background()); tripped {
		t.Fatal("expected no spend recorded to leave the cap untripped")
	}

	r := NewBlockReasonResolver(f.q, nil, nil, d)
	reason := resolveOne(t, r, task)
	if reason != nil {
		t.Fatalf("expected no block reason, got %+v", reason)
	}
}

// TestBlockReasonResolver_GlobalCostBudget_TakesPriorityOverCostBudget
// verifies cost_budget_global is reported ahead of the per-task cost_budget
// reason when both would otherwise apply — the global halt affects every
// task at once, so it's more informative to surface first (see resolveOne's
// doc comment).
func TestBlockReasonResolver_GlobalCostBudget_TakesPriorityOverCostBudget(t *testing.T) {
	f := newBlockReasonFixture(t)
	cfgID := f.createEnabledConfig(t, "ready")
	task := f.newTask(t, "ready")
	// Give the task its own exhausted per-task budget too.
	updated, err := f.q.UpdateTask(context.Background(), gen.UpdateTaskParams{
		Title: task.Title, Description: task.Description, Type: task.Type, RepoID: task.RepoID,
		MaxCostUsd: 1, ID: task.ID,
	})
	if err != nil {
		t.Fatalf("set task max_cost_usd: %v", err)
	}
	task = updated

	runID := uuid.NewString()
	if _, err := f.q.CreateAgentRun(context.Background(), gen.CreateAgentRunParams{ID: runID, TaskID: task.ID, AgentConfigID: &cfgID}); err != nil {
		t.Fatalf("create agent run: %v", err)
	}
	if _, err := f.q.SetAgentRunCompleted(context.Background(), gen.SetAgentRunCompletedParams{
		Status: "completed", CostUsd: 5, ID: runID,
	}); err != nil {
		t.Fatalf("complete agent run: %v", err)
	}

	d := NewDispatcher(f.db, &Pool{maxWorkers: 1}, nil, nil)
	d.MaxDailyCostUSD = 1
	if tripped := d.refreshGlobalCostStatus(context.Background()); !tripped {
		t.Fatal("expected the seeded spend to trip the global daily cap")
	}

	r := NewBlockReasonResolver(f.q, nil, nil, d)
	reason := resolveOne(t, r, task)
	if reason == nil || reason.Code != BlockCostBudgetGlobal {
		t.Fatalf("expected global cost budget to take priority, got %+v", reason)
	}
}

// TestBlockReasonResolver_GlobalCostBudget_NilDispatcherNeverBlocks verifies
// a nil dispatcher (e.g. a caller that hasn't wired one) is treated as "no
// global ceiling configured" rather than panicking or always blocking.
func TestBlockReasonResolver_GlobalCostBudget_NilDispatcherNeverBlocks(t *testing.T) {
	f := newBlockReasonFixture(t)
	f.createEnabledConfig(t, "ready")
	task := f.newTask(t, "ready")

	r := NewBlockReasonResolver(f.q, nil, nil, nil)
	reason := resolveOne(t, r, task)
	if reason != nil {
		t.Fatalf("expected no block reason with a nil dispatcher, got %+v", reason)
	}
}

func TestBlockReasonResolver_NoResolverIsNilSafe(t *testing.T) {
	// blockReasonMap in the handlers package guards on a nil resolver; this
	// just documents that ResolveMany itself is safe to call with an empty
	// task slice (used when no tasks are on the page).
	f := newBlockReasonFixture(t)
	r := NewBlockReasonResolver(f.q, nil, nil, nil)
	m, err := r.ResolveMany(context.Background(), nil)
	if err != nil {
		t.Fatalf("ResolveMany with no tasks: %v", err)
	}
	if m != nil {
		t.Fatalf("expected nil map for empty input, got %+v", m)
	}
}

// A pool out of monthly credits blocks with credit_limit; mixed with a
// rate-limited provider the code stays rate_limited with the earliest clear.
func TestBlockReasonResolver_CheckRateLimited_Credits(t *testing.T) {
	soon := time.Now().Add(time.Hour).Truncate(time.Second)
	later := soon.Add(48 * time.Hour)
	cfgA := &gen.AgentConfig{ID: "a", ProviderConfigID: "pa"}
	cfgB := &gen.AgentConfig{ID: "b", ProviderConfigID: "pb"}
	state := &blockSharedState{
		pools: usagePools{"pa": "poolA", "pb": "poolB"},
		credits: map[string]*PoolCredit{
			"poolA": {Pool: "poolA", LimitUSD: 10, SpentUSD: 10, ResetsAt: later, Exhausted: true},
			"poolB": {Pool: "poolB", LimitUSD: 5, SpentUSD: 6, ResetsAt: soon, Exhausted: true},
		},
	}

	r := &BlockReasonResolver{}
	_, reason := r.checkRateLimited(context.Background(), []*gen.AgentConfig{cfgA, cfgB}, "ready", state)
	if reason == nil || reason.Code != BlockCreditLimit {
		t.Fatalf("reason = %+v, want credit_limit", reason)
	}
	if reason.ClearsAt == nil || !reason.ClearsAt.Equal(soon) {
		t.Errorf("clears_at = %v, want %v", reason.ClearsAt, soon)
	}
	if !strings.Contains(reason.Message, "Monthly credits used up ($6.00 / $5.00)") {
		t.Errorf("message = %q", reason.Message)
	}

	// Mixed: poolA rate-limited (sooner than credit reset), poolB out of credits.
	rl := NewRateLimitRegistry()
	rlUntil := soon.Add(-30 * time.Minute)
	rl.Block("poolA", rlUntil)
	r = &BlockReasonResolver{rateLimits: rl}
	_, reason = r.checkRateLimited(context.Background(), []*gen.AgentConfig{cfgA, cfgB}, "ready", state)
	if reason == nil || reason.Code != BlockRateLimited {
		t.Fatalf("mixed reason = %+v, want rate_limited", reason)
	}
	if reason.ClearsAt == nil || reason.ClearsAt.After(rlUntil.Add(time.Second)) {
		t.Errorf("mixed clears_at = %v, want ~%v (the earliest)", reason.ClearsAt, rlUntil)
	}

	// A provider with credits left is chosen.
	state.credits["poolB"].Exhausted = false
	if cand, reason := r.checkRateLimited(context.Background(), []*gen.AgentConfig{cfgA, cfgB}, "ready", state); reason != nil || cand != cfgB {
		t.Errorf("want cfgB chosen, got %v / %+v", cand, reason)
	}
}

func TestBlockReasonResolver_RepoNotReady_HeldThenReleased(t *testing.T) {
	ctx := context.Background()
	f := newBlockReasonFixture(t)
	f.createEnabledConfig(t, "ready")
	task := f.newTask(t, "ready")
	r := NewBlockReasonResolver(f.q, nil, nil, nil)

	for _, tc := range []struct{ status, errMsg, wantMsg string }{
		{"cloning", "", "repo is still cloning"},
		{"error", "git clone failed: nope", "repo clone failed: git clone failed: nope"},
	} {
		if err := f.q.SetRepoCloneStatus(ctx, gen.SetRepoCloneStatusParams{CloneStatus: tc.status, CloneError: tc.errMsg, ID: f.repoID}); err != nil {
			t.Fatal(err)
		}
		reason := resolveOne(t, r, task)
		if reason == nil || reason.Code != BlockRepoNotReady || !strings.HasPrefix(reason.Message, tc.wantMsg) {
			t.Fatalf("%s: got %+v", tc.status, reason)
		}
		// The dispatcher holds the task too: it returns before touching the
		// pool (nil here) and starts no run.
		d := &Dispatcher{q: f.q}
		d.dispatch(ctx, task, nil, usagePools{}, nil, map[string]int64{}, nil)
		var runs int
		_ = f.db.QueryRow(`SELECT COUNT(*) FROM agent_runs WHERE task_id = ?`, task.ID).Scan(&runs)
		if runs != 0 {
			t.Fatalf("%s: a run was started on a repo that is not ready", tc.status)
		}
	}

	if err := f.q.SetRepoCloneStatus(ctx, gen.SetRepoCloneStatusParams{CloneStatus: "ready", ID: f.repoID}); err != nil {
		t.Fatal(err)
	}
	if reason := resolveOne(t, r, task); reason != nil && reason.Code == BlockRepoNotReady {
		t.Fatalf("still blocked after the clone succeeded: %+v", reason)
	}
}

// The unenforceable-budget preview uses the same two messages as the
// dispatcher: one naming the unpriced model, one for runs with no model.
func TestBlockReasonResolver_CostBudgetUnenforceableMessages(t *testing.T) {
	for _, tc := range []struct {
		model, want string
		noModel     int64
	}{
		{"claude-x", "add a price for claude-x at Configuration -> Pricing, then Retry", 0},
		{"", "have unknown cost and no recorded model", 1},
	} {
		ctx := context.Background()
		f := newBlockReasonFixture(t)
		cfgID := f.createEnabledConfig(t, "ready")
		task := f.newTask(t, "ready")
		if _, err := f.q.UpdateTask(ctx, gen.UpdateTaskParams{
			Title: task.Title, Description: task.Description, Type: task.Type, RepoID: task.RepoID,
			MaxCostUsd: 10.0, ID: task.ID,
		}); err != nil {
			t.Fatal(err)
		}
		runID := uuid.NewString()
		if _, err := f.q.CreateAgentRun(ctx, gen.CreateAgentRunParams{ID: runID, TaskID: task.ID, AgentConfigID: &cfgID}); err != nil {
			t.Fatal(err)
		}
		if _, err := f.q.SetAgentRunCompleted(ctx, gen.SetAgentRunCompletedParams{
			Status: "completed", CostUnknown: 1, CostModel: tc.model, InputTokens: 10, ID: runID,
		}); err != nil {
			t.Fatal(err)
		}
		task, _ = f.q.GetTask(ctx, task.ID)
		reason := resolveOne(t, NewBlockReasonResolver(f.q, nil, nil, nil), task)
		if reason == nil || !strings.Contains(reason.Message, tc.want) {
			t.Fatalf("model %q: got %+v, want message containing %q", tc.model, reason, tc.want)
		}
		if d := reason.Detail.(map[string]any); d["unknown_runs_no_model"] != tc.noModel {
			t.Errorf("unknown_runs_no_model = %v, want %d", d["unknown_runs_no_model"], tc.noModel)
		}
	}
}
