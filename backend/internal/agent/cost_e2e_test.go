package agent_test

import (
	"context"
	"database/sql"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/myinisjap/agent-task-editor/backend/internal/agent"
	"github.com/myinisjap/agent-task-editor/backend/internal/agent/providers"
	"github.com/myinisjap/agent-task-editor/backend/internal/storage"
	"github.com/myinisjap/agent-task-editor/backend/internal/storage/gen"
	"github.com/myinisjap/agent-task-editor/backend/internal/workflow"
)

// These tests drive a real ClaudeRunner against a shell stub that speaks the
// CLI's stream-json, through the real Pool, into a real migrated SQLite DB,
// and assert on the stored agent_runs rows. Each scenario is one Claude
// session S whose true total is $6; its runs must be stored at their own
// shares, summing to exactly that.

type noopPub struct{}

func (noopPub) Publish(string, any) {}

const stubScript = `#!/bin/sh
case "$STUB_MODE" in
total2)
  echo '{"type":"result","subtype":"success","result":"done","session_id":"S","total_cost_usd":2,"usage":{"input_tokens":10,"output_tokens":20}}' ;;
total5_maxturns)
  echo '{"type":"result","subtype":"error_max_turns","is_error":true,"result":"max","session_id":"S","total_cost_usd":5,"usage":{"input_tokens":10,"output_tokens":20}}' ;;
total5_transient)
  echo '{"type":"result","subtype":"success","result":"x","session_id":"S","total_cost_usd":5,"usage":{"input_tokens":10,"output_tokens":20}}'
  echo "ECONNRESET: connection reset by peer" >&2
  exit 1 ;;
total6)
  echo '{"type":"result","subtype":"success","result":"done","session_id":"S","total_cost_usd":6,"usage":{"input_tokens":10,"output_tokens":20}}' ;;
hang)
  echo '{"type":"assistant","message":{"id":"m1","role":"assistant","usage":{"input_tokens":100000,"output_tokens":100000}},"session_id":"S"}'
  exec sleep 30 ;;
esac
`

type e2eEnv struct {
	db     *sql.DB
	seq    int
	q      *gen.Queries
	pool   *agent.Pool
	stub   string
	repo   string
	taskID string
}

func newCostE2E(t *testing.T) *e2eEnv {
	t.Helper()
	ctx := context.Background()
	f, err := os.CreateTemp("", "cost-e2e-*.db")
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

	dir := t.TempDir()
	stub := filepath.Join(dir, "claude-stub")
	if err := os.WriteFile(stub, []byte(stubScript), 0o755); err != nil {
		t.Fatal(err)
	}
	repo := filepath.Join(dir, "repo")
	if err := os.Mkdir(repo, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"init", "-b", "main"}, {"config", "user.email", "t@e.com"}, {"config", "user.name", "t"}, {"commit", "--allow-empty", "-m", "init"}} {
		if out, err := exec.Command("git", append([]string{"-C", repo}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}

	wf, err := q.CreateWorkflow(ctx, gen.CreateWorkflowParams{ID: uuid.NewString(), Name: "wf"})
	if err != nil {
		t.Fatal(err)
	}
	repoID := uuid.NewString()
	if _, err := q.CreateRepo(ctx, gen.CreateRepoParams{ID: repoID, Name: "r", Path: repo, WorkflowID: &wf.ID}); err != nil {
		t.Fatal(err)
	}
	taskID := uuid.NewString()
	if _, err := q.CreateTask(ctx, gen.CreateTaskParams{ID: taskID, Title: "t", WorkflowID: wf.ID, RepoID: repoID, Label: "ready"}); err != nil {
		t.Fatal(err)
	}

	pool := agent.NewPool(1, db.SQL(), workflow.New(db.SQL(), noopPub{}), noopPub{})
	pool.GitName, pool.GitEmail = "T", "t@e.com"
	pctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() { defer close(done); pool.Start(pctx) }()
	t.Cleanup(func() { cancel(); <-done })
	return &e2eEnv{db: db.SQL(), q: q, pool: pool, stub: stub, repo: repo, taskID: taskID}
}

type step struct {
	mode    string
	model   string
	cancel  bool    // cancel the run once it is streaming
	budget  float64 // mid-run cost budget (0 = none)
	timeout int64
}

// runStep creates a run that resumes session S (when resume), executes it
// through the pool and returns the stored row once it is terminal.
func (e *e2eEnv) runStep(t *testing.T, s step, resume bool) gen.AgentRun {
	t.Helper()
	ctx := context.Background()
	// A previous cancelled step leaves the task paused; the pool now honours
	// that right before the provider starts, so clear it first.
	_, _ = e.q.SetTaskPaused(ctx, gen.SetTaskPausedParams{Paused: 0, ID: e.taskID})
	runID := uuid.NewString()
	if _, err := e.q.CreateAgentRun(ctx, gen.CreateAgentRunParams{ID: runID, TaskID: e.taskID}); err != nil {
		t.Fatal(err)
	}
	// created_at has 1s resolution and the baseline lookup orders by it, so
	// give every run a distinct, increasing timestamp.
	e.seq++
	if _, err := e.db.ExecContext(ctx, `UPDATE agent_runs SET created_at = ? WHERE id = ?`,
		time.Now().UTC().Add(time.Duration(e.seq-10)*time.Minute).Format("2006-01-02 15:04:05"), runID); err != nil {
		t.Fatal(err)
	}
	in := agent.RunInput{
		RunID:    runID,
		Task:     agent.Task{ID: e.taskID, Title: "t"},
		RepoPath: e.repo,
		AgentConfig: agent.AgentConfig{
			Provider: "claude", Model: s.model, MaxRetries: 1, RetryBackoffSecs: 1,
			TimeoutSecs: 20, Env: map[string]string{"STUB_MODE": s.mode},
		},
		CostBudgetUSD: s.budget,
	}
	if s.timeout > 0 {
		in.AgentConfig.TimeoutSecs = s.timeout
	}
	if resume {
		in.ResumeSessionID = "S"
		// Same lookup as Dispatcher.sessionCostBaseline.
		if v, err := e.q.GetSessionCostBaseline(ctx, gen.GetSessionCostBaselineParams{TaskID: e.taskID, SessionID: "S"}); err == nil && v != nil {
			in.ResumeSessionCostUSD = *v
		}
	}
	if !e.pool.Submit(agent.Job{RunID: runID, Provider: &providers.ClaudeRunner{BinaryPath: e.stub}, Input: in}) {
		t.Fatal("submit rejected")
	}
	if s.cancel {
		deadline := time.Now().Add(10 * time.Second)
		time.Sleep(1500 * time.Millisecond) // let the stub stream its usage
		for !e.pool.Cancel(runID) {
			if time.Now().After(deadline) {
				t.Fatal("could not cancel run")
			}
			time.Sleep(50 * time.Millisecond)
		}
	}
	deadline := time.Now().Add(30 * time.Second)
	for {
		r, err := e.q.GetAgentRun(ctx, runID)
		if err != nil {
			t.Fatal(err)
		}
		switch r.Status {
		case "completed", "failed", "waiting_human", "cancelled", "interrupted":
			// Let post-write bookkeeping settle, then re-read.
			time.Sleep(200 * time.Millisecond)
			r, _ = e.q.GetAgentRun(ctx, runID)
			return r
		}
		if time.Now().After(deadline) {
			t.Fatalf("run stuck in %q", r.Status)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func TestCostE2E_SessionSumsToTrueCost(t *testing.T) {
	const priced, unpriced = "claude-opus-4-5", "no-such-model"
	// 100k in + 100k out at opus-4-5 ($5/$25 per 1M) estimates $3.00.
	cases := []struct {
		name     string
		first    step // run 1, a cold start
		second   *step
		wantCost []float64 // cost_usd of each run, in order (last run reports $6 total)
		wantUnk  []int64
		wantSess []float64 // session_cost_usd of each run, in order
	}{
		{"max turns", step{mode: "total5_maxturns"}, nil, []float64{5, 1}, []int64{0, 0}, []float64{5, 6}},
		{"transient error", step{mode: "total5_transient"}, nil, []float64{5, 1}, []int64{0, 0}, []float64{5, 6}},
		{"cancel, priced model", step{mode: "total2"}, &step{mode: "hang", model: priced, cancel: true}, []float64{2, 3, 1}, []int64{0, 0, 0}, []float64{2, 5, 6}},
		{"cancel, unpriced model", step{mode: "total2"}, &step{mode: "hang", model: unpriced, cancel: true}, []float64{2, 0, 4}, []int64{0, 1, 0}, []float64{2, 2, 6}},
		{"budget stop", step{mode: "total2"}, &step{mode: "hang", model: priced, budget: 1}, []float64{2, 3, 1}, []int64{0, 0, 0}, []float64{2, 5, 6}},
		{"timeout", step{mode: "total2"}, &step{mode: "hang", model: priced, timeout: 2}, []float64{2, 3, 1}, []int64{0, 0, 0}, []float64{2, 5, 6}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			e := newCostE2E(t)
			steps := []step{tc.first}
			if tc.second != nil {
				steps = append(steps, *tc.second)
			}
			steps = append(steps, step{mode: "total6"})
			var sum float64
			for i, s := range steps {
				r := e.runStep(t, s, i > 0)
				sum += r.CostUsd
				if math.Abs(r.CostUsd-tc.wantCost[i]) > 1e-6 {
					t.Errorf("run %d (%s): cost_usd = %v, want %v (status %s)", i+1, s.mode, r.CostUsd, tc.wantCost[i], r.Status)
				}
				if r.CostUnknown != tc.wantUnk[i] {
					t.Errorf("run %d: cost_unknown = %d, want %d", i+1, r.CostUnknown, tc.wantUnk[i])
				}
				if r.SessionCostUsd == nil || math.Abs(*r.SessionCostUsd-tc.wantSess[i]) > 1e-6 {
					var got any
					if r.SessionCostUsd != nil {
						got = *r.SessionCostUsd
					}
					t.Errorf("run %d: session_cost_usd = %v, want %v (status %s)", i+1, got, tc.wantSess[i], r.Status)
				}
			}
			if math.Abs(sum-6) > 1e-6 {
				t.Errorf("stored costs sum to %v, want the true session cost 6", sum)
			}
		})
	}
}
