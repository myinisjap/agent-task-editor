package handlers_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/myinisjap/agent-task-editor/backend/internal/agent"
	"github.com/myinisjap/agent-task-editor/backend/internal/api/handlers"
	"github.com/myinisjap/agent-task-editor/backend/internal/storage/gen"
)

// TestDashboardGet_ClaudeUsageUnavailableWithoutCredentials verifies the
// dashboard endpoint still returns 200 and reports claude_usage.available
// == false when no Claude OAuth credentials are present in the environment
// (the common CI/test case) — the live Anthropic usage fetch must never
// fail or block the overall /dashboard response.
func TestDashboardGet_ClaudeUsageUnavailableWithoutCredentials(t *testing.T) {
	// Point HOME somewhere without a ~/.claude/.credentials.json so
	// providers.ClaudeOAuthAccessToken() reliably returns "".
	t.Setenv("HOME", t.TempDir())
	_ = os.Unsetenv("ANTHROPIC_AUTH_TOKEN")

	db := openTestDB(t)
	q := gen.New(db.SQL())
	h := handlers.NewDashboardHandler(q, 5, nil)

	req := httptest.NewRequest(http.MethodGet, "/dashboard", nil)
	w := httptest.NewRecorder()
	h.Get(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
	}

	var body struct {
		ClaudeUsage struct {
			Available       bool    `json:"available"`
			FiveHourPercent float64 `json:"five_hour_percent"`
			WeeklyPercent   float64 `json:"weekly_percent"`
		} `json:"claude_usage"`
	}
	if err := json.NewDecoder(w.Body).Decode(&body); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if body.ClaudeUsage.Available {
		t.Errorf("expected claude_usage.available=false without credentials, got true")
	}
	if body.ClaudeUsage.FiveHourPercent != 0 || body.ClaudeUsage.WeeklyPercent != 0 {
		t.Errorf("expected zero-value percentages when unavailable, got %+v", body.ClaudeUsage)
	}
}

// TestDashboardGet_AgentConfigStats exercises the per-agent-config analytics
// table end to end: it seeds one agent config with a completed run (task
// ends on the terminal "done" label, with one transient retry recorded) and
// one failed run (task left on a non-terminal label), then asserts the
// aggregated success rate, duration, runs-per-task, retry snapshot, and
// token/cost fields all come back as expected.
func TestDashboardGet_AgentConfigStats(t *testing.T) {
	db := openTestDB(t)
	q := gen.New(db.SQL())
	ctx := context.Background()

	wfs, err := q.ListWorkflows(ctx)
	if err != nil || len(wfs) == 0 {
		t.Fatalf("list workflows: %v", err)
	}
	wfID := wfs[0].ID

	repoID := uuid.NewString()
	if _, err := q.CreateRepo(ctx, gen.CreateRepoParams{
		ID: repoID, Name: "repo", Path: t.TempDir(), WorkflowID: &wfID,
	}); err != nil {
		t.Fatalf("create repo: %v", err)
	}

	pc, err := q.CreateProviderConfig(ctx, gen.CreateProviderConfigParams{
		ID: uuid.NewString(), Name: "worker-provider", Provider: "claude", Model: "sonnet", Env: "{}",
	})
	if err != nil {
		t.Fatalf("create provider config: %v", err)
	}
	cfg, err := q.CreateAgentConfig(ctx, gen.CreateAgentConfigParams{
		ID: uuid.NewString(), Name: "worker", ProviderConfigID: pc.ID,
		Labels: `["work"]`, MaxTokens: 8192, TimeoutSecs: 600, MaxTurns: 50,
		EnabledPlugins: "[]", EnabledMcpServers: "[]", CommandAllowlist: "[]", CommandDenylist: "[]",
		MaxRetries: 3, RetryBackoffSecs: 30, ResumeSessions: 1, SubtasksEnabled: 0, MaxSubtasks: 10,
	})
	if err != nil {
		t.Fatalf("create agent config: %v", err)
	}
	// reviewerCfg contributes runs to doneTask but never has the *last* run
	// on it, so it exercises the difference between avg_runs_per_task's
	// proportional split (which must credit reviewerCfg) and the retry
	// fields' last-run attribution (which must not).
	reviewerCfg, err := q.CreateAgentConfig(ctx, gen.CreateAgentConfigParams{
		ID: uuid.NewString(), Name: "reviewer", ProviderConfigID: pc.ID,
		Labels: `["review"]`, MaxTokens: 8192, TimeoutSecs: 600, MaxTurns: 50,
		EnabledPlugins: "[]", EnabledMcpServers: "[]", CommandAllowlist: "[]", CommandDenylist: "[]",
		MaxRetries: 3, RetryBackoffSecs: 30, ResumeSessions: 1, SubtasksEnabled: 0, MaxSubtasks: 10,
	})
	if err != nil {
		t.Fatalf("create reviewer agent config: %v", err)
	}

	// Task 1: reaches the terminal "done" label after one transient retry,
	// with a single completed run under cfg.
	doneTask, err := q.CreateTask(ctx, gen.CreateTaskParams{
		ID: uuid.NewString(), Title: "done task", WorkflowID: wfID, RepoID: repoID, Label: "work",
	})
	if err != nil {
		t.Fatalf("create done task: %v", err)
	}
	if _, err := q.SetTaskTransientRetry(ctx, gen.SetTaskTransientRetryParams{
		TransientRetryCount: 1, ID: doneTask.ID,
	}); err != nil {
		t.Fatalf("set transient retry: %v", err)
	}
	// Two earlier runs under reviewerCfg on the same task, superseded by the
	// worker run below that actually lands it on "done". These must count
	// toward reviewerCfg's avg_runs_per_task (proportional split) but not
	// toward its retry snapshot (last-run attribution only credits worker).
	// created_at is forced strictly earlier than the worker run below —
	// CURRENT_TIMESTAMP has only 1s resolution, so back-to-back inserts in
	// the same test can otherwise tie and fall back to a random UUID
	// tiebreak, making "last run" nondeterministic.
	for i := 0; i < 2; i++ {
		reviewRun, err := q.CreateAgentRun(ctx, gen.CreateAgentRunParams{
			ID: uuid.NewString(), TaskID: doneTask.ID, AgentConfigID: &reviewerCfg.ID,
		})
		if err != nil {
			t.Fatalf("create review run: %v", err)
		}
		if _, err := q.SetAgentRunCompleted(ctx, gen.SetAgentRunCompletedParams{
			Status: "completed", InputTokens: 5, OutputTokens: 5, CostUsd: 0.001, ID: reviewRun.ID,
		}); err != nil {
			t.Fatalf("finalize review run: %v", err)
		}
		if _, err := db.SQL().ExecContext(ctx,
			`UPDATE agent_runs SET created_at = ? WHERE id = ?`,
			// Match CURRENT_TIMESTAMP's own format exactly: UTC, no zone
			// offset. Binding a time.Time directly writes a *local*-time
			// string with an offset ("2026-08-19 21:18:50-05:00"), which
			// string-compares against CURRENT_TIMESTAMP's UTC text rather
			// than comparing as instants — so in any timezone at or ahead of
			// UTC the "backdated" row sorts *after* the worker run and
			// silently flips last-run attribution.
			time.Now().UTC().Add(-time.Minute).Format("2006-01-02 15:04:05"), reviewRun.ID,
		); err != nil {
			t.Fatalf("backdate review run: %v", err)
		}
	}
	completedRun, err := q.CreateAgentRun(ctx, gen.CreateAgentRunParams{
		ID: uuid.NewString(), TaskID: doneTask.ID, AgentConfigID: &cfg.ID,
	})
	if err != nil {
		t.Fatalf("create completed run: %v", err)
	}
	// Set explicit started/completed timestamps (10s apart) so avg/p90
	// duration are deterministic instead of racing CURRENT_TIMESTAMP.
	started := time.Now().Add(-10 * time.Second)
	completed := time.Now()
	if _, err := db.SQL().ExecContext(ctx,
		`UPDATE agent_runs SET status = 'completed', started_at = ?, completed_at = ?, input_tokens = 100, output_tokens = 50, cost_usd = 0.01 WHERE id = ?`,
		started, completed, completedRun.ID,
	); err != nil {
		t.Fatalf("finalize completed run: %v", err)
	}
	if _, err := q.UpdateTaskLabel(ctx, gen.UpdateTaskLabelParams{
		Label: "done", CurrentAgentRunID: &completedRun.ID, ID: doneTask.ID,
	}); err != nil {
		t.Fatalf("move done task to done label: %v", err)
	}

	// Task 2: stays on a non-terminal label ("work") with one failed run
	// under the same config — should count toward run/failed totals but not
	// toward avg_runs_per_task or the retry snapshot (task never reached done).
	pendingTask, err := q.CreateTask(ctx, gen.CreateTaskParams{
		ID: uuid.NewString(), Title: "pending task", WorkflowID: wfID, RepoID: repoID, Label: "work",
	})
	if err != nil {
		t.Fatalf("create pending task: %v", err)
	}
	failedRun, err := q.CreateAgentRun(ctx, gen.CreateAgentRunParams{
		ID: uuid.NewString(), TaskID: pendingTask.ID, AgentConfigID: &cfg.ID,
	})
	if err != nil {
		t.Fatalf("create failed run: %v", err)
	}
	if _, err := q.SetAgentRunCompleted(ctx, gen.SetAgentRunCompletedParams{
		Status: "failed", InputTokens: 20, OutputTokens: 10, CostUsd: 0.002, ID: failedRun.ID,
	}); err != nil {
		t.Fatalf("finalize failed run: %v", err)
	}
	// Provider is recorded on the run at dispatch; seed it as dispatch would.
	if _, err := db.SQL().ExecContext(ctx, `UPDATE agent_runs SET provider = 'claude' WHERE agent_config_id = ?`, cfg.ID); err != nil {
		t.Fatalf("seed run provider: %v", err)
	}

	h := handlers.NewDashboardHandler(q, 5, nil)
	req := httptest.NewRequest(http.MethodGet, "/dashboard", nil)
	w := httptest.NewRecorder()
	h.Get(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
	}

	var body struct {
		AgentConfigStats []struct {
			AgentConfigID       string  `json:"agent_config_id"`
			AgentName           string  `json:"agent_name"`
			Provider            string  `json:"provider"`
			RunCount            int64   `json:"run_count"`
			CompletedCount      int64   `json:"completed_count"`
			FailedCount         int64   `json:"failed_count"`
			WaitingHumanCount   int64   `json:"waiting_human_count"`
			SuccessRatePercent  float64 `json:"success_rate_percent"`
			AvgDurationSecs     float64 `json:"avg_duration_secs"`
			P90DurationSecs     float64 `json:"p90_duration_secs"`
			AvgRunsPerTask      float64 `json:"avg_runs_per_task"`
			AvgTransientRetries float64 `json:"avg_transient_retries"`
			TasksWithRetries    int64   `json:"tasks_with_retries"`
			InputTokens         int64   `json:"input_tokens"`
			OutputTokens        int64   `json:"output_tokens"`
			CostUSD             float64 `json:"cost_usd"`
		} `json:"agent_config_stats"`
	}
	if err := json.NewDecoder(w.Body).Decode(&body); err != nil {
		t.Fatalf("decode response: %v", err)
	}

	if len(body.AgentConfigStats) != 2 {
		t.Fatalf("expected 2 agent config stats rows, got %d: %+v", len(body.AgentConfigStats), body.AgentConfigStats)
	}
	var row, reviewerRow *struct {
		AgentConfigID       string  `json:"agent_config_id"`
		AgentName           string  `json:"agent_name"`
		Provider            string  `json:"provider"`
		RunCount            int64   `json:"run_count"`
		CompletedCount      int64   `json:"completed_count"`
		FailedCount         int64   `json:"failed_count"`
		WaitingHumanCount   int64   `json:"waiting_human_count"`
		SuccessRatePercent  float64 `json:"success_rate_percent"`
		AvgDurationSecs     float64 `json:"avg_duration_secs"`
		P90DurationSecs     float64 `json:"p90_duration_secs"`
		AvgRunsPerTask      float64 `json:"avg_runs_per_task"`
		AvgTransientRetries float64 `json:"avg_transient_retries"`
		TasksWithRetries    int64   `json:"tasks_with_retries"`
		InputTokens         int64   `json:"input_tokens"`
		OutputTokens        int64   `json:"output_tokens"`
		CostUSD             float64 `json:"cost_usd"`
	}
	for i := range body.AgentConfigStats {
		switch body.AgentConfigStats[i].AgentConfigID {
		case cfg.ID:
			row = &body.AgentConfigStats[i]
		case reviewerCfg.ID:
			reviewerRow = &body.AgentConfigStats[i]
		}
	}
	if row == nil || reviewerRow == nil {
		t.Fatalf("expected rows for both worker and reviewer configs, got: %+v", body.AgentConfigStats)
	}

	if row.AgentConfigID != cfg.ID || row.AgentName != "worker" || row.Provider != "claude" {
		t.Errorf("unexpected identity fields: %+v", row)
	}
	if row.RunCount != 2 {
		t.Errorf("expected run_count=2, got %d", row.RunCount)
	}
	if row.CompletedCount != 1 || row.FailedCount != 1 || row.WaitingHumanCount != 0 {
		t.Errorf("unexpected outcome counts: completed=%d failed=%d waiting_human=%d",
			row.CompletedCount, row.FailedCount, row.WaitingHumanCount)
	}
	if row.SuccessRatePercent != 50 {
		t.Errorf("expected success_rate_percent=50, got %v", row.SuccessRatePercent)
	}
	// Only the completed run has both started_at/completed_at set (~10s
	// apart); the failed run has neither, so it's excluded from duration
	// averaging per RunStatsByAgentConfig's filtering.
	if row.AvgDurationSecs < 9 || row.AvgDurationSecs > 11 {
		t.Errorf("expected avg_duration_secs ~10, got %v", row.AvgDurationSecs)
	}
	if row.P90DurationSecs < 9 || row.P90DurationSecs > 11 {
		t.Errorf("expected p90_duration_secs ~10, got %v", row.P90DurationSecs)
	}
	// Only doneTask counts toward avg_runs_per_task/retries (it's the only
	// task on a terminal label). doneTask had 3 total runs: 1 under worker
	// (cfg) and 2 under reviewer (reviewerCfg). worker's proportional credit
	// is 1/3 of the task, so avg_runs_per_task = 1 run / (1/3 credit) = 3;
	// reviewer's credit is 2/3, so avg_runs_per_task = 2 runs / (2/3
	// credit) = 3 too (both configs' contributions average out to the
	// task's 3 total runs). The retry snapshot, by contrast, is attributed
	// entirely to worker as the *last* run's config — reviewer gets none of
	// it, despite contributing 2 of the task's 3 runs.
	if row.AvgRunsPerTask != 3 {
		t.Errorf("expected avg_runs_per_task=3 for worker, got %v", row.AvgRunsPerTask)
	}
	if row.AvgTransientRetries != 1 {
		t.Errorf("expected avg_transient_retries=1, got %v", row.AvgTransientRetries)
	}
	if row.TasksWithRetries != 1 {
		t.Errorf("expected tasks_with_retries=1, got %d", row.TasksWithRetries)
	}
	if reviewerRow.AvgRunsPerTask != 3 {
		t.Errorf("expected avg_runs_per_task=3 for reviewer, got %v", reviewerRow.AvgRunsPerTask)
	}
	if reviewerRow.AvgTransientRetries != 0 {
		t.Errorf("expected avg_transient_retries=0 for reviewer (last-run attribution excludes it), got %v", reviewerRow.AvgTransientRetries)
	}
	if reviewerRow.TasksWithRetries != 0 {
		t.Errorf("expected tasks_with_retries=0 for reviewer, got %d", reviewerRow.TasksWithRetries)
	}
	if row.InputTokens != 120 || row.OutputTokens != 60 {
		t.Errorf("unexpected token totals: input=%d output=%d", row.InputTokens, row.OutputTokens)
	}
	if row.CostUSD < 0.011 || row.CostUSD > 0.013 {
		t.Errorf("expected cost_usd ~0.012, got %v", row.CostUSD)
	}
}

// TestDashboardGet_InterventionQueueExcludesSupersededRuns verifies that a
// waiting_human run only appears in the dashboard's intervention_queue while
// it is still the task's active run. Replying to (or approving/rejecting) a
// waiting_human run dispatches a new run and repoints
// tasks.active_agent_run_id at it, but deliberately leaves the old run's
// status as 'waiting_human' as a historical record — that superseded run
// must not keep showing up as "needs your input" once a new run is active.
func TestDashboardGet_InterventionQueueExcludesSupersededRuns(t *testing.T) {
	db := openTestDB(t)
	q := gen.New(db.SQL())
	ctx := context.Background()

	wfs, err := q.ListWorkflows(ctx)
	if err != nil || len(wfs) == 0 {
		t.Fatalf("list workflows: %v", err)
	}
	wfID := wfs[0].ID

	repoID := uuid.NewString()
	if _, err := q.CreateRepo(ctx, gen.CreateRepoParams{
		ID: repoID, Name: "repo", Path: t.TempDir(), WorkflowID: &wfID,
	}); err != nil {
		t.Fatalf("create repo: %v", err)
	}

	// Task A: still has its waiting_human run as the active run (nobody has
	// replied yet) — should appear in the intervention queue.
	waitingTask, err := q.CreateTask(ctx, gen.CreateTaskParams{
		ID: uuid.NewString(), Title: "waiting task", WorkflowID: wfID, RepoID: repoID, Label: "work",
	})
	if err != nil {
		t.Fatalf("create waiting task: %v", err)
	}
	waitingRun, err := q.CreateAgentRun(ctx, gen.CreateAgentRunParams{
		ID: uuid.NewString(), TaskID: waitingTask.ID,
	})
	if err != nil {
		t.Fatalf("create waiting run: %v", err)
	}
	if _, err := q.UpdateAgentRunStatus(ctx, gen.UpdateAgentRunStatusParams{
		Status: "waiting_human", ID: waitingRun.ID,
	}); err != nil {
		t.Fatalf("set waiting run status: %v", err)
	}
	if err := q.SetTaskActiveRun(ctx, gen.SetTaskActiveRunParams{
		CurrentAgentRunID: &waitingRun.ID, ActiveAgentRunID: &waitingRun.ID, ID: waitingTask.ID,
	}); err != nil {
		t.Fatalf("set waiting task active run: %v", err)
	}

	// Task B: had a waiting_human run that a human already replied to, which
	// dispatched a new run now sitting at 'running' and holding
	// active_agent_run_id. The old run keeps its 'waiting_human' status per
	// ReplyRun's documented behavior, but must be excluded here.
	repliedTask, err := q.CreateTask(ctx, gen.CreateTaskParams{
		ID: uuid.NewString(), Title: "replied task", WorkflowID: wfID, RepoID: repoID, Label: "work",
	})
	if err != nil {
		t.Fatalf("create replied task: %v", err)
	}
	supersededRun, err := q.CreateAgentRun(ctx, gen.CreateAgentRunParams{
		ID: uuid.NewString(), TaskID: repliedTask.ID,
	})
	if err != nil {
		t.Fatalf("create superseded run: %v", err)
	}
	if _, err := q.UpdateAgentRunStatus(ctx, gen.UpdateAgentRunStatusParams{
		Status: "waiting_human", ID: supersededRun.ID,
	}); err != nil {
		t.Fatalf("set superseded run status: %v", err)
	}
	pc, err := q.CreateProviderConfig(ctx, gen.CreateProviderConfigParams{
		ID: uuid.NewString(), Name: "worker-provider", Provider: "claude", Model: "sonnet", Env: "{}",
	})
	if err != nil {
		t.Fatalf("create provider config: %v", err)
	}
	cfg, err := q.CreateAgentConfig(ctx, gen.CreateAgentConfigParams{
		ID: uuid.NewString(), Name: "worker", ProviderConfigID: pc.ID,
		Labels: `["work"]`, MaxTokens: 8192, TimeoutSecs: 600, MaxTurns: 50,
		EnabledPlugins: "[]", EnabledMcpServers: "[]", CommandAllowlist: "[]", CommandDenylist: "[]",
		MaxRetries: 3, RetryBackoffSecs: 30, ResumeSessions: 1, SubtasksEnabled: 0, MaxSubtasks: 10,
	})
	if err != nil {
		t.Fatalf("create agent config: %v", err)
	}
	newRun, err := q.CreateAgentRun(ctx, gen.CreateAgentRunParams{
		ID: uuid.NewString(), TaskID: repliedTask.ID, AgentConfigID: &cfg.ID,
	})
	if err != nil {
		t.Fatalf("create new run: %v", err)
	}
	if _, err := q.SetAgentRunStarted(ctx, newRun.ID); err != nil {
		t.Fatalf("start new run: %v", err)
	}
	if err := q.SetTaskActiveRun(ctx, gen.SetTaskActiveRunParams{
		CurrentAgentRunID: &newRun.ID, ActiveAgentRunID: &newRun.ID, ID: repliedTask.ID,
	}); err != nil {
		t.Fatalf("set replied task active run: %v", err)
	}

	h := handlers.NewDashboardHandler(q, 5, nil)
	req := httptest.NewRequest(http.MethodGet, "/dashboard", nil)
	w := httptest.NewRecorder()
	h.Get(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
	}

	var body struct {
		ActiveAgents []struct {
			RunID  string `json:"run_id"`
			TaskID string `json:"task_id"`
		} `json:"active_agents"`
		InterventionQueue []struct {
			RunID  string `json:"run_id"`
			TaskID string `json:"task_id"`
		} `json:"intervention_queue"`
	}
	if err := json.NewDecoder(w.Body).Decode(&body); err != nil {
		t.Fatalf("decode response: %v", err)
	}

	if len(body.InterventionQueue) != 1 || body.InterventionQueue[0].RunID != waitingRun.ID {
		t.Errorf("expected intervention_queue to contain only the still-active waiting run %q, got %+v",
			waitingRun.ID, body.InterventionQueue)
	}
	if len(body.ActiveAgents) != 1 || body.ActiveAgents[0].RunID != newRun.ID {
		t.Errorf("expected active_agents to contain only the new run %q, got %+v",
			newRun.ID, body.ActiveAgents)
	}
}

// TestDashboardGet_RepoConcurrency covers the repo_concurrency breakdown
// (issue #255): a repo with an explicit max_concurrent_runs override reports
// that value as its limit, a repo with no override falls back to the
// server's global MAX_WORKERS, and a repo with zero in-flight runs is
// omitted entirely.
func TestDashboardGet_RepoConcurrency(t *testing.T) {
	db := openTestDB(t)
	q := gen.New(db.SQL())
	ctx := context.Background()

	wfs, err := q.ListWorkflows(ctx)
	if err != nil || len(wfs) == 0 {
		t.Fatalf("list workflows: %v", err)
	}
	wfID := wfs[0].ID

	// Repo A: explicit cap of 1, one in-flight run.
	cappedLimit := int64(1)
	cappedRepoID := uuid.NewString()
	if _, err := q.CreateRepo(ctx, gen.CreateRepoParams{
		ID: cappedRepoID, Name: "capped-repo", Path: t.TempDir(), WorkflowID: &wfID,
		MaxConcurrentRuns: &cappedLimit,
	}); err != nil {
		t.Fatalf("create capped repo: %v", err)
	}
	cappedTask, err := q.CreateTask(ctx, gen.CreateTaskParams{
		ID: uuid.NewString(), Title: "capped task", WorkflowID: wfID, RepoID: cappedRepoID, Label: "work",
	})
	if err != nil {
		t.Fatalf("create capped task: %v", err)
	}
	cappedRun, err := q.CreateAgentRun(ctx, gen.CreateAgentRunParams{
		ID: uuid.NewString(), TaskID: cappedTask.ID,
	})
	if err != nil {
		t.Fatalf("create capped run: %v", err)
	}
	if err := q.SetTaskActiveRun(ctx, gen.SetTaskActiveRunParams{
		CurrentAgentRunID: &cappedRun.ID, ActiveAgentRunID: &cappedRun.ID, ID: cappedTask.ID,
	}); err != nil {
		t.Fatalf("set capped task active run: %v", err)
	}

	// Repo B: no override, one in-flight run — falls back to global MAX_WORKERS.
	defaultRepoID := uuid.NewString()
	if _, err := q.CreateRepo(ctx, gen.CreateRepoParams{
		ID: defaultRepoID, Name: "default-repo", Path: t.TempDir(), WorkflowID: &wfID,
	}); err != nil {
		t.Fatalf("create default repo: %v", err)
	}
	defaultTask, err := q.CreateTask(ctx, gen.CreateTaskParams{
		ID: uuid.NewString(), Title: "default task", WorkflowID: wfID, RepoID: defaultRepoID, Label: "work",
	})
	if err != nil {
		t.Fatalf("create default task: %v", err)
	}
	defaultRun, err := q.CreateAgentRun(ctx, gen.CreateAgentRunParams{
		ID: uuid.NewString(), TaskID: defaultTask.ID,
	})
	if err != nil {
		t.Fatalf("create default run: %v", err)
	}
	if err := q.SetTaskActiveRun(ctx, gen.SetTaskActiveRunParams{
		CurrentAgentRunID: &defaultRun.ID, ActiveAgentRunID: &defaultRun.ID, ID: defaultTask.ID,
	}); err != nil {
		t.Fatalf("set default task active run: %v", err)
	}

	// Repo C: no in-flight runs at all — must not appear in the response.
	idleRepoID := uuid.NewString()
	if _, err := q.CreateRepo(ctx, gen.CreateRepoParams{
		ID: idleRepoID, Name: "idle-repo", Path: t.TempDir(), WorkflowID: &wfID,
	}); err != nil {
		t.Fatalf("create idle repo: %v", err)
	}

	h := handlers.NewDashboardHandler(q, 5, nil)
	req := httptest.NewRequest(http.MethodGet, "/dashboard", nil)
	w := httptest.NewRecorder()
	h.Get(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
	}

	var body struct {
		RepoConcurrency []struct {
			RepoID   string `json:"repo_id"`
			RepoName string `json:"repo_name"`
			InUse    int64  `json:"in_use"`
			Limit    int    `json:"limit"`
		} `json:"repo_concurrency"`
	}
	if err := json.NewDecoder(w.Body).Decode(&body); err != nil {
		t.Fatalf("decode response: %v", err)
	}

	if len(body.RepoConcurrency) != 2 {
		t.Fatalf("expected 2 repo_concurrency rows (idle repo excluded), got %d: %+v",
			len(body.RepoConcurrency), body.RepoConcurrency)
	}

	byID := map[string]struct {
		InUse int64
		Limit int
	}{}
	for _, r := range body.RepoConcurrency {
		byID[r.RepoID] = struct {
			InUse int64
			Limit int
		}{r.InUse, r.Limit}
	}

	capped, ok := byID[cappedRepoID]
	if !ok {
		t.Fatalf("expected capped repo in response, got %+v", body.RepoConcurrency)
	}
	if capped.InUse != 1 || capped.Limit != 1 {
		t.Errorf("capped repo: expected in_use=1 limit=1 (repo-specific override), got in_use=%d limit=%d",
			capped.InUse, capped.Limit)
	}

	def, ok := byID[defaultRepoID]
	if !ok {
		t.Fatalf("expected default repo in response, got %+v", body.RepoConcurrency)
	}
	if def.InUse != 1 || def.Limit != 5 {
		t.Errorf("default repo: expected in_use=1 limit=5 (global MAX_WORKERS fallback), got in_use=%d limit=%d",
			def.InUse, def.Limit)
	}

	if _, ok := byID[idleRepoID]; ok {
		t.Errorf("expected idle repo (no in-flight runs) to be excluded from repo_concurrency")
	}
}

// TestDashboardCostByTask_GroupsByTask seeds two runs on one task and one run
// on another, then verifies CostByTask returns a per-task rollup summing
// tokens/cost across all of a task's runs (see SumUsageByTask).
func TestDashboardCostByTask_GroupsByTask(t *testing.T) {
	db := openTestDB(t)
	q := gen.New(db.SQL())
	ctx := context.Background()

	wfs, err := q.ListWorkflows(ctx)
	if err != nil || len(wfs) == 0 {
		t.Fatalf("list workflows: %v", err)
	}
	wfID := wfs[0].ID

	repoID := uuid.NewString()
	if _, err := q.CreateRepo(ctx, gen.CreateRepoParams{
		ID: repoID, Name: "repo", Path: t.TempDir(), WorkflowID: &wfID,
	}); err != nil {
		t.Fatalf("create repo: %v", err)
	}

	taskA, err := q.CreateTask(ctx, gen.CreateTaskParams{
		ID: uuid.NewString(), Title: "task A", WorkflowID: wfID, RepoID: repoID, Label: "work",
	})
	if err != nil {
		t.Fatalf("create task A: %v", err)
	}
	taskB, err := q.CreateTask(ctx, gen.CreateTaskParams{
		ID: uuid.NewString(), Title: "task B", WorkflowID: wfID, RepoID: repoID, Label: "work",
	})
	if err != nil {
		t.Fatalf("create task B: %v", err)
	}

	mkRun := func(taskID string, inTok, outTok int64, cost float64) {
		run, err := q.CreateAgentRun(ctx, gen.CreateAgentRunParams{ID: uuid.NewString(), TaskID: taskID})
		if err != nil {
			t.Fatalf("create run: %v", err)
		}
		if _, err := q.SetAgentRunCompleted(ctx, gen.SetAgentRunCompletedParams{
			Status: "completed", InputTokens: inTok, OutputTokens: outTok, CostUsd: cost, ID: run.ID,
		}); err != nil {
			t.Fatalf("finalize run: %v", err)
		}
	}
	mkRun(taskA.ID, 100, 50, 0.01)
	mkRun(taskA.ID, 200, 75, 0.02)
	mkRun(taskB.ID, 10, 5, 0.001)

	h := handlers.NewDashboardHandler(q, 5, nil)
	req := httptest.NewRequest(http.MethodGet, "/dashboard/cost-by-task", nil)
	w := httptest.NewRecorder()
	h.CostByTask(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
	}
	var rows []struct {
		TaskID       string  `json:"task_id"`
		InputTokens  int64   `json:"input_tokens"`
		OutputTokens int64   `json:"output_tokens"`
		CostUSD      float64 `json:"cost_usd"`
	}
	if err := json.NewDecoder(w.Body).Decode(&rows); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if len(rows) != 2 {
		t.Fatalf("expected 2 task cost rows, got %d: %+v", len(rows), rows)
	}
	byID := make(map[string]struct {
		InputTokens  int64
		OutputTokens int64
		CostUSD      float64
	}, len(rows))
	for _, row := range rows {
		byID[row.TaskID] = struct {
			InputTokens  int64
			OutputTokens int64
			CostUSD      float64
		}{row.InputTokens, row.OutputTokens, row.CostUSD}
	}
	a, ok := byID[taskA.ID]
	if !ok {
		t.Fatalf("expected task A in response, got %+v", rows)
	}
	if a.InputTokens != 300 || a.OutputTokens != 125 {
		t.Errorf("task A: expected input=300 output=125, got input=%d output=%d", a.InputTokens, a.OutputTokens)
	}
	if a.CostUSD < 0.029 || a.CostUSD > 0.031 {
		t.Errorf("task A: expected cost_usd ~0.03, got %v", a.CostUSD)
	}
	b, ok := byID[taskB.ID]
	if !ok {
		t.Fatalf("expected task B in response, got %+v", rows)
	}
	if b.InputTokens != 10 || b.OutputTokens != 5 {
		t.Errorf("task B: expected input=10 output=5, got input=%d output=%d", b.InputTokens, b.OutputTokens)
	}
}

// TestDashboardCostByTask_EmptyWhenNoRuns verifies the endpoint returns an
// empty (not null) array when there are no agent runs at all.
func TestDashboardCostByTask_EmptyWhenNoRuns(t *testing.T) {
	db := openTestDB(t)
	q := gen.New(db.SQL())
	h := handlers.NewDashboardHandler(q, 5, nil)

	req := httptest.NewRequest(http.MethodGet, "/dashboard/cost-by-task", nil)
	w := httptest.NewRecorder()
	h.CostByTask(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
	}
	var rows []map[string]any
	if err := json.NewDecoder(w.Body).Decode(&rows); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if len(rows) != 0 {
		t.Errorf("expected empty cost-by-task result, got %+v", rows)
	}
}

// TestDashboardGet_LabelCounts verifies the dashboard's label_counts map is
// computed from a per-label GROUP BY (CountAllTasksByLabel) rather than
// ListTasks, and that archived tasks are excluded — consistent with what
// the board shows by default.
func TestDashboardGet_LabelCounts(t *testing.T) {
	db := openTestDB(t)
	q := gen.New(db.SQL())
	ctx := context.Background()

	wfs, err := q.ListWorkflows(ctx)
	if err != nil || len(wfs) == 0 {
		t.Fatalf("list workflows: %v", err)
	}
	wfID := wfs[0].ID

	repoID := uuid.NewString()
	if _, err := q.CreateRepo(ctx, gen.CreateRepoParams{
		ID: repoID, Name: "repo", Path: t.TempDir(), WorkflowID: &wfID,
	}); err != nil {
		t.Fatalf("create repo: %v", err)
	}

	mk := func(label string) gen.Task {
		task, err := q.CreateTask(ctx, gen.CreateTaskParams{
			ID: uuid.NewString(), Title: "t", WorkflowID: wfID, RepoID: repoID, Label: label,
		})
		if err != nil {
			t.Fatalf("create task: %v", err)
		}
		return task
	}
	mk("backlog")
	mk("backlog")
	mk("in_progress")
	archived := mk("backlog")
	if _, err := q.SetTaskArchived(ctx, gen.SetTaskArchivedParams{Archived: 1, ID: archived.ID}); err != nil {
		t.Fatalf("archive task: %v", err)
	}

	h := handlers.NewDashboardHandler(q, 5, nil)
	req := httptest.NewRequest(http.MethodGet, "/dashboard", nil)
	w := httptest.NewRecorder()
	h.Get(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
	}
	var body struct {
		LabelCounts         map[string]int            `json:"label_counts"`
		WorkflowLabelCounts map[string]map[string]int `json:"workflow_label_counts"`
	}
	if err := json.NewDecoder(w.Body).Decode(&body); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if got := body.LabelCounts["backlog"]; got != 2 {
		t.Errorf("expected 2 non-archived 'backlog' tasks, got %d (full map: %+v)", got, body.LabelCounts)
	}
	if got := body.LabelCounts["in_progress"]; got != 1 {
		t.Errorf("expected 1 'in_progress' task, got %d (full map: %+v)", got, body.LabelCounts)
	}
	if got := body.WorkflowLabelCounts[wfID]["backlog"]; got != 2 {
		t.Errorf("expected 2 'backlog' tasks under workflow %s, got %d (full map: %+v)", wfID, got, body.WorkflowLabelCounts)
	}
}

// TestDashboardGet_CostByTaskTitles verifies the dashboard's top-N-by-cost
// table (cost_by_task) resolves task titles via a query scoped to just
// those task ids (ListTaskTitlesByIDs), rather than pulling every task row.
func TestDashboardGet_CostByTaskTitles(t *testing.T) {
	db := openTestDB(t)
	q := gen.New(db.SQL())
	ctx := context.Background()

	wfs, err := q.ListWorkflows(ctx)
	if err != nil || len(wfs) == 0 {
		t.Fatalf("list workflows: %v", err)
	}
	wfID := wfs[0].ID

	repoID := uuid.NewString()
	if _, err := q.CreateRepo(ctx, gen.CreateRepoParams{
		ID: repoID, Name: "repo", Path: t.TempDir(), WorkflowID: &wfID,
	}); err != nil {
		t.Fatalf("create repo: %v", err)
	}

	task, err := q.CreateTask(ctx, gen.CreateTaskParams{
		ID: uuid.NewString(), Title: "expensive task", WorkflowID: wfID, RepoID: repoID, Label: "work",
	})
	if err != nil {
		t.Fatalf("create task: %v", err)
	}
	run, err := q.CreateAgentRun(ctx, gen.CreateAgentRunParams{ID: uuid.NewString(), TaskID: task.ID})
	if err != nil {
		t.Fatalf("create run: %v", err)
	}
	if _, err := q.SetAgentRunCompleted(ctx, gen.SetAgentRunCompletedParams{
		Status: "completed", InputTokens: 100, OutputTokens: 50, CostUsd: 0.05, ID: run.ID,
	}); err != nil {
		t.Fatalf("finalize run: %v", err)
	}

	h := handlers.NewDashboardHandler(q, 5, nil)
	req := httptest.NewRequest(http.MethodGet, "/dashboard", nil)
	w := httptest.NewRecorder()
	h.Get(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
	}
	var body struct {
		CostByTask []struct {
			TaskID    string `json:"task_id"`
			TaskTitle string `json:"task_title"`
		} `json:"cost_by_task"`
	}
	if err := json.NewDecoder(w.Body).Decode(&body); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if len(body.CostByTask) != 1 {
		t.Fatalf("expected 1 cost_by_task row, got %d: %+v", len(body.CostByTask), body.CostByTask)
	}
	if body.CostByTask[0].TaskID != task.ID || body.CostByTask[0].TaskTitle != "expensive task" {
		t.Errorf("expected task %s titled %q, got %+v", task.ID, "expensive task", body.CostByTask[0])
	}
}

// TestDashboardGet_CostByRepo verifies the dashboard's cost_by_repo rollup
// groups agent_runs cost/tokens by the repo their task belongs to, joined
// through tasks (agent_runs has no repo_id of its own) -- the companion to
// cost_by_task for answering "which repo is expensive".
func TestDashboardGet_CostByRepo(t *testing.T) {
	db := openTestDB(t)
	q := gen.New(db.SQL())
	ctx := context.Background()

	wfs, err := q.ListWorkflows(ctx)
	if err != nil || len(wfs) == 0 {
		t.Fatalf("list workflows: %v", err)
	}
	wfID := wfs[0].ID

	repoA, err := q.CreateRepo(ctx, gen.CreateRepoParams{ID: uuid.NewString(), Name: "repo-a", Path: t.TempDir(), WorkflowID: &wfID})
	if err != nil {
		t.Fatalf("create repo A: %v", err)
	}
	repoB, err := q.CreateRepo(ctx, gen.CreateRepoParams{ID: uuid.NewString(), Name: "repo-b", Path: t.TempDir(), WorkflowID: &wfID})
	if err != nil {
		t.Fatalf("create repo B: %v", err)
	}

	taskA1, err := q.CreateTask(ctx, gen.CreateTaskParams{ID: uuid.NewString(), Title: "a1", WorkflowID: wfID, RepoID: repoA.ID, Label: "work"})
	if err != nil {
		t.Fatalf("create task a1: %v", err)
	}
	taskA2, err := q.CreateTask(ctx, gen.CreateTaskParams{ID: uuid.NewString(), Title: "a2", WorkflowID: wfID, RepoID: repoA.ID, Label: "work"})
	if err != nil {
		t.Fatalf("create task a2: %v", err)
	}
	taskB1, err := q.CreateTask(ctx, gen.CreateTaskParams{ID: uuid.NewString(), Title: "b1", WorkflowID: wfID, RepoID: repoB.ID, Label: "work"})
	if err != nil {
		t.Fatalf("create task b1: %v", err)
	}

	mkRun := func(taskID string, cost float64) {
		run, err := q.CreateAgentRun(ctx, gen.CreateAgentRunParams{ID: uuid.NewString(), TaskID: taskID})
		if err != nil {
			t.Fatalf("create run: %v", err)
		}
		if _, err := q.SetAgentRunCompleted(ctx, gen.SetAgentRunCompletedParams{
			Status: "completed", CostUsd: cost, ID: run.ID,
		}); err != nil {
			t.Fatalf("finalize run: %v", err)
		}
	}
	mkRun(taskA1.ID, 1.00)
	mkRun(taskA2.ID, 2.00)
	mkRun(taskB1.ID, 0.50)

	h := handlers.NewDashboardHandler(q, 5, nil)
	req := httptest.NewRequest(http.MethodGet, "/dashboard", nil)
	w := httptest.NewRecorder()
	h.Get(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
	}
	var body struct {
		CostByRepo []struct {
			RepoID   string  `json:"repo_id"`
			RepoName string  `json:"repo_name"`
			CostUSD  float64 `json:"cost_usd"`
			RunCount int64   `json:"run_count"`
		} `json:"cost_by_repo"`
	}
	if err := json.NewDecoder(w.Body).Decode(&body); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if len(body.CostByRepo) != 2 {
		t.Fatalf("expected 2 cost-by-repo rows, got %d: %+v", len(body.CostByRepo), body.CostByRepo)
	}
	byID := make(map[string]struct {
		Name  string
		Cost  float64
		Count int64
	}, len(body.CostByRepo))
	for _, row := range body.CostByRepo {
		byID[row.RepoID] = struct {
			Name  string
			Cost  float64
			Count int64
		}{row.RepoName, row.CostUSD, row.RunCount}
	}
	a, ok := byID[repoA.ID]
	if !ok {
		t.Fatalf("expected repo A in response, got %+v", body.CostByRepo)
	}
	if a.Name != "repo-a" || a.Cost != 3.00 || a.Count != 2 {
		t.Errorf("expected repo A name=repo-a cost=3.00 count=2, got %+v", a)
	}
	b, ok := byID[repoB.ID]
	if !ok {
		t.Fatalf("expected repo B in response, got %+v", body.CostByRepo)
	}
	if b.Name != "repo-b" || b.Cost != 0.50 || b.Count != 1 {
		t.Errorf("expected repo B name=repo-b cost=0.50 count=1, got %+v", b)
	}
}

// TestDashboardGet_GlobalCostBudget_OmittedWithoutCap verifies the
// global_cost_budget field is entirely absent when the wired dispatcher
// reports no daily/monthly cap configured -- a forecast against an
// unlimited budget is meaningless and shouldn't clutter the response.
func TestDashboardGet_GlobalCostBudget_OmittedWithoutCap(t *testing.T) {
	db := openTestDB(t)
	q := gen.New(db.SQL())
	disp := fakeDispatcherWithCost{status: agent.GlobalCostStatus{}}
	h := handlers.NewDashboardHandler(q, 5, disp)

	req := httptest.NewRequest(http.MethodGet, "/dashboard", nil)
	w := httptest.NewRecorder()
	h.Get(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
	}
	var body map[string]any
	if err := json.NewDecoder(w.Body).Decode(&body); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if _, ok := body["global_cost_budget"]; ok {
		t.Errorf("expected global_cost_budget to be omitted with no cap configured, got %v", body["global_cost_budget"])
	}
}

// TestDashboardGet_GlobalCostBudget_SurfacesStatusAndForecast verifies the
// dashboard renders the dispatcher's global cap/spend snapshot plus a
// nonzero forecast once at least one recorded day of cost exists and a cap
// is configured.
func TestDashboardGet_GlobalCostBudget_SurfacesStatusAndForecast(t *testing.T) {
	db := openTestDB(t)
	q := gen.New(db.SQL())
	ctx := context.Background()

	wfs, err := q.ListWorkflows(ctx)
	if err != nil || len(wfs) == 0 {
		t.Fatalf("list workflows: %v", err)
	}
	wfID := wfs[0].ID
	repoID := uuid.NewString()
	if _, err := q.CreateRepo(ctx, gen.CreateRepoParams{ID: repoID, Name: "repo", Path: t.TempDir(), WorkflowID: &wfID}); err != nil {
		t.Fatalf("create repo: %v", err)
	}
	task, err := q.CreateTask(ctx, gen.CreateTaskParams{ID: uuid.NewString(), Title: "t", WorkflowID: wfID, RepoID: repoID, Label: "work"})
	if err != nil {
		t.Fatalf("create task: %v", err)
	}
	run, err := q.CreateAgentRun(ctx, gen.CreateAgentRunParams{ID: uuid.NewString(), TaskID: task.ID})
	if err != nil {
		t.Fatalf("create run: %v", err)
	}
	if _, err := q.SetAgentRunCompleted(ctx, gen.SetAgentRunCompletedParams{
		Status: "completed", CostUsd: 3.50, ID: run.ID,
	}); err != nil {
		t.Fatalf("finalize run: %v", err)
	}

	disp := fakeDispatcherWithCost{status: agent.GlobalCostStatus{
		DailyLimitUSD: 10, DailySpentUSD: 3.50,
		MonthlyLimitUSD: 100, MonthlySpentUSD: 3.50,
	}}
	h := handlers.NewDashboardHandler(q, 5, disp)

	req := httptest.NewRequest(http.MethodGet, "/dashboard", nil)
	w := httptest.NewRecorder()
	h.Get(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
	}
	var body struct {
		GlobalCostBudget struct {
			DailyLimitUSD      float64  `json:"daily_limit_usd"`
			MonthlyLimitUSD    float64  `json:"monthly_limit_usd"`
			DailyForecastUSD   *float64 `json:"daily_forecast_usd"`
			MonthlyForecastUSD *float64 `json:"monthly_forecast_usd"`
		} `json:"global_cost_budget"`
	}
	if err := json.NewDecoder(w.Body).Decode(&body); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if body.GlobalCostBudget.DailyLimitUSD != 10 || body.GlobalCostBudget.MonthlyLimitUSD != 100 {
		t.Fatalf("expected the dispatcher's configured limits to pass through, got %+v", body.GlobalCostBudget)
	}
	if body.GlobalCostBudget.DailyForecastUSD == nil || *body.GlobalCostBudget.DailyForecastUSD < 3.50 {
		t.Errorf("expected a daily forecast >= today's already-recorded spend, got %v", body.GlobalCostBudget.DailyForecastUSD)
	}
	if body.GlobalCostBudget.MonthlyForecastUSD == nil || *body.GlobalCostBudget.MonthlyForecastUSD < 3.50 {
		t.Errorf("expected a monthly forecast >= this month's already-recorded spend, got %v", body.GlobalCostBudget.MonthlyForecastUSD)
	}
}

type todayEnv struct {
	t      *testing.T
	db     interface{ SQL() *sql.DB }
	q      *gen.Queries
	wfID   string
	repoID string
	done   string
}

func newTodayEnv(t *testing.T) *todayEnv {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	_ = os.Unsetenv("ANTHROPIC_AUTH_TOKEN")
	db := openTestDB(t)
	q := gen.New(db.SQL())
	ctx := context.Background()
	wfs, err := q.ListWorkflows(ctx)
	if err != nil || len(wfs) == 0 {
		t.Fatalf("list workflows: %v", err)
	}
	e := &todayEnv{t: t, db: db, q: q, wfID: wfs[0].ID, repoID: uuid.NewString()}
	if err := db.SQL().QueryRow(
		`SELECT name FROM workflow_labels WHERE workflow_id = ? AND is_terminal != 0 LIMIT 1`, e.wfID,
	).Scan(&e.done); err != nil {
		t.Fatalf("find terminal label: %v", err)
	}
	if _, err := q.CreateRepo(ctx, gen.CreateRepoParams{
		ID: e.repoID, Name: "repo", Path: t.TempDir(), WorkflowID: &e.wfID,
	}); err != nil {
		t.Fatalf("create repo: %v", err)
	}
	return e
}

func (e *todayEnv) exec(query string, args ...any) {
	e.t.Helper()
	if _, err := e.db.SQL().Exec(query, args...); err != nil {
		e.t.Fatalf("exec %q: %v", query, err)
	}
}

func (e *todayEnv) task() string {
	e.t.Helper()
	tk, err := e.q.CreateTask(context.Background(), gen.CreateTaskParams{
		ID: uuid.NewString(), Title: "t", WorkflowID: e.wfID, RepoID: e.repoID, Label: e.done,
	})
	if err != nil {
		e.t.Fatalf("create task: %v", err)
	}
	return tk.ID
}

func (e *todayEnv) history(taskID, toLabel, at string) {
	e.t.Helper()
	e.exec(`INSERT INTO task_label_history (id, task_id, from_label, to_label, trigger, created_at) VALUES (?, ?, NULL, ?, 'agent', ?)`,
		uuid.NewString(), taskID, toLabel, at)
}

// run inserts an agent run with the given started_at (nil = never started).
func (e *todayEnv) run(taskID string, startedAt any) string {
	e.t.Helper()
	id := uuid.NewString()
	e.exec(`INSERT INTO agent_runs (id, task_id, status, started_at) VALUES (?, ?, 'completed', ?)`, id, taskID, startedAt)
	return id
}

func (e *todayEnv) verify(taskID, status, at string) {
	e.t.Helper()
	runID := e.run(taskID, nil)
	e.exec(`INSERT INTO run_verifications (run_id, task_id, command, status, created_at) VALUES (?, ?, 'make test', ?, ?)`,
		runID, taskID, status, at)
}

type todayBody struct {
	Today struct {
		DoneCount    int64 `json:"done_count"`
		VerifyTotal  int64 `json:"verify_total"`
		VerifyPassed int64 `json:"verify_passed"`
		RunsStarted  int64 `json:"runs_started"`
	} `json:"today"`
}

func (e *todayEnv) get(now time.Time) todayBody {
	e.t.Helper()
	h := handlers.NewDashboardHandler(e.q, 5, nil)
	h.SetClock(func() time.Time { return now })
	w := httptest.NewRecorder()
	h.Get(w, httptest.NewRequest(http.MethodGet, "/dashboard", nil))
	if w.Code != http.StatusOK {
		e.t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
	}
	var b todayBody
	if err := json.NewDecoder(w.Body).Decode(&b); err != nil {
		e.t.Fatalf("decode: %v", err)
	}
	return b
}

// The "today" window is the UTC calendar day (same as the spend cap).
var todayNow = time.Date(2026, 3, 10, 9, 0, 0, 0, time.UTC)

const (
	tsBefore = "2026-03-09 23:59:59" // 1s before UTC midnight
	tsStart  = "2026-03-10 00:00:00" // exactly UTC midnight
	tsMid    = "2026-03-10 05:00:00"
	tsEnd    = "2026-03-11 00:00:00" // next UTC midnight (excluded)
)

func TestDashboardGet_Today_MidnightBoundaries(t *testing.T) {
	e := newTodayEnv(t)
	for _, ts := range []string{tsStart, tsMid} {
		e.history(e.task(), e.done, ts)
		e.run(e.task(), ts)
	}
	for _, ts := range []string{tsBefore, tsEnd} {
		e.history(e.task(), e.done, ts)
		e.run(e.task(), ts)
	}
	e.run(e.task(), nil) // never started
	// Non-terminal transition today is not "done".
	e.history(e.task(), "work", tsMid)

	e.verify(e.task(), "pass", tsStart)
	e.verify(e.task(), "pass", tsMid)
	e.verify(e.task(), "fail", tsMid)
	e.verify(e.task(), "timeout", tsMid)
	e.verify(e.task(), "pass", tsBefore) // excluded
	e.verify(e.task(), "pass", tsEnd)    // excluded

	b := e.get(todayNow)
	if b.Today.DoneCount != 2 {
		t.Errorf("done_count = %d, want 2", b.Today.DoneCount)
	}
	if b.Today.RunsStarted != 2 {
		t.Errorf("runs_started = %d, want 2", b.Today.RunsStarted)
	}
	if b.Today.VerifyTotal != 4 || b.Today.VerifyPassed != 2 {
		t.Errorf("verify = %d/%d, want 2/4", b.Today.VerifyPassed, b.Today.VerifyTotal)
	}
}

func TestDashboardGet_Today_DoneTwiceCountsOnce(t *testing.T) {
	e := newTodayEnv(t)
	a := e.task()
	e.history(a, e.done, "2026-03-10 01:00:00")
	e.history(a, "work", "2026-03-10 02:00:00")
	e.history(a, e.done, "2026-03-10 03:00:00")
	if got := e.get(todayNow).Today.DoneCount; got != 1 {
		t.Errorf("done_count = %d, want 1", got)
	}
	e.history(e.task(), e.done, "2026-03-10 04:00:00")
	if got := e.get(todayNow).Today.DoneCount; got != 2 {
		t.Errorf("done_count = %d, want 2", got)
	}
}

func TestDashboardGet_Today_ExcludesArchived(t *testing.T) {
	e := newTodayEnv(t)
	archived, live := e.task(), e.task()
	e.history(archived, e.done, "2026-03-10 01:00:00")
	e.history(live, e.done, "2026-03-10 01:00:00")
	e.exec(`UPDATE tasks SET archived = 1 WHERE id = ?`, archived)
	if got := e.get(todayNow).Today.DoneCount; got != 1 {
		t.Errorf("done_count = %d, want 1", got)
	}
}

// TestDashboardGet_RunCountsAndMaxWorkers verifies max_workers and the
// per-(workflow,label) active-run counts: only running / waiting_human active
// runs count; pending, blocked, paused, archived and superseded runs do not.
func TestDashboardGet_RunCountsAndMaxWorkers(t *testing.T) {
	db := openTestDB(t)
	q := gen.New(db.SQL())
	ctx := context.Background()

	wfs, err := q.ListWorkflows(ctx)
	if err != nil || len(wfs) == 0 {
		t.Fatalf("list workflows: %v", err)
	}
	wfID := wfs[0].ID
	repoID := uuid.NewString()
	if _, err := q.CreateRepo(ctx, gen.CreateRepoParams{ID: repoID, Name: "repo", Path: t.TempDir(), WorkflowID: &wfID}); err != nil {
		t.Fatalf("create repo: %v", err)
	}
	const label = "work"
	mk := func(status string, active bool) gen.Task {
		task, err := q.CreateTask(ctx, gen.CreateTaskParams{ID: uuid.NewString(), Title: "t", WorkflowID: wfID, RepoID: repoID, Label: label})
		if err != nil {
			t.Fatal(err)
		}
		if status == "" {
			return task
		}
		run, err := q.CreateAgentRun(ctx, gen.CreateAgentRunParams{ID: uuid.NewString(), TaskID: task.ID})
		if err != nil {
			t.Fatal(err)
		}
		if status != "pending" {
			if _, err := q.UpdateAgentRunStatus(ctx, gen.UpdateAgentRunStatusParams{Status: status, ID: run.ID}); err != nil {
				t.Fatal(err)
			}
		}
		if active {
			if err := q.SetTaskActiveRun(ctx, gen.SetTaskActiveRunParams{CurrentAgentRunID: &run.ID, ActiveAgentRunID: &run.ID, ID: task.ID}); err != nil {
				t.Fatal(err)
			}
		}
		return task
	}
	mk("pending", true)
	mk("running", true)
	mk("waiting_human", true)
	mk("", false)              // blocked / paused / held: no run
	mk("waiting_human", false) // superseded historical run
	arch := mk("running", true)
	if _, err := q.SetTaskArchived(ctx, gen.SetTaskArchivedParams{Archived: 1, ID: arch.ID}); err != nil {
		t.Fatal(err)
	}

	h := handlers.NewDashboardHandler(q, 5, nil)
	w := httptest.NewRecorder()
	h.Get(w, httptest.NewRequest(http.MethodGet, "/dashboard", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("got %d: %s", w.Code, w.Body.String())
	}
	var body struct {
		MaxWorkers int                       `json:"max_workers"`
		Totals     map[string]map[string]int `json:"workflow_label_counts"`
		Runs       map[string]map[string]struct {
			Running      int `json:"running"`
			WaitingHuman int `json:"waiting_human"`
		} `json:"workflow_label_run_counts"`
	}
	if err := json.NewDecoder(w.Body).Decode(&body); err != nil {
		t.Fatal(err)
	}
	if body.MaxWorkers != 5 {
		t.Errorf("max_workers = %d, want 5", body.MaxWorkers)
	}
	if got := body.Runs[wfID][label]; got.Running != 1 || got.WaitingHuman != 1 {
		t.Errorf("run counts = %+v, want running 1 waiting_human 1", got)
	}
	if got := body.Totals[wfID][label]; got != 5 {
		t.Errorf("total = %d, want 5 non-archived", got)
	}
}

func TestDashboardGet_RunCountsEmptyIsObject(t *testing.T) {
	db := openTestDB(t)
	h := handlers.NewDashboardHandler(gen.New(db.SQL()), 3, nil)
	w := httptest.NewRecorder()
	h.Get(w, httptest.NewRequest(http.MethodGet, "/dashboard", nil))
	if !strings.Contains(w.Body.String(), `"workflow_label_run_counts":{}`) {
		t.Errorf("want empty object, body: %s", w.Body.String())
	}
}
