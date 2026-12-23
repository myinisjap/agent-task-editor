package agent_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/myinisjap/agent-task-editor/backend/internal/agent"
	"github.com/myinisjap/agent-task-editor/backend/internal/api/handlers"
	"github.com/myinisjap/agent-task-editor/backend/internal/needsme"
	"github.com/myinisjap/agent-task-editor/backend/internal/storage/gen"
	"github.com/myinisjap/agent-task-editor/backend/internal/workflow"
)

type runView map[string]any

func listRunsView(t *testing.T, q *gen.Queries, h *handlers.TasksHandler, taskID string) []runView {
	t.Helper()
	r := chi.NewRouter()
	r.Get("/tasks/{id}/runs", h.ListRuns)
	r.Get("/tasks/{id}/runs/{run_id}", h.GetRun)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/tasks/"+taskID+"/runs", nil))
	if rec.Code != 200 {
		t.Fatalf("list runs: %d %s", rec.Code, rec.Body.String())
	}
	var out []runView
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func needsMeFor(t *testing.T, q *gen.Queries, taskID string) (needsme.Item, bool) {
	t.Helper()
	items, err := needsme.Compute(context.Background(), q)
	if err != nil {
		t.Fatal(err)
	}
	for _, it := range items {
		if it.TaskID == taskID {
			return it, true
		}
	}
	return needsme.Item{}, false
}

func TestOpenQuestion_AgentQuestion_ThroughNeedsMeAndRuns(t *testing.T) {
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
	msg := "Which DB?\nPostgres or <b>SQLite</b>?"
	provider := &mockProvider{result: agent.Result{Status: "waiting_human", Message: &msg}}
	_, stop := startPool(t, pool)
	pool.Submit(buildJob(runID, taskID, agCfgID, wfs[0].ID, t.TempDir(), provider))
	waitForStatus(t, q, runID, "waiting_human")
	waitForEvent(t, pub, "task.needs_human")
	stop()

	run, _ := q.GetAgentRun(context.Background(), runID)
	if (run.Feedback != nil && *run.Feedback != "") || (run.Notes != nil && *run.Notes != "") {
		t.Fatalf("precondition: feedback/notes must be empty, got %v %v", run.Feedback, run.Notes)
	}

	it, ok := needsMeFor(t, q, taskID)
	if !ok || it.Reason != needsme.ReasonWaitingHuman || it.Message != msg || it.EscalationReason != "agent_question" {
		t.Fatalf("needs-me item = %+v ok=%v", it, ok)
	}

	h := handlers.NewTasksHandler(q, engine, t.TempDir(), nil, nil, nil)
	runs := listRunsView(t, q, h, taskID)
	if len(runs) != 1 || runs[0]["open_question"] != msg || runs[0]["id"] != runID || runs[0]["status"] != "waiting_human" {
		t.Fatalf("runs = %+v", runs)
	}

	// Answered: the reply is recorded and the task moves to a new run.
	reply := "SQLite"
	if err := q.RecordHumanReply(context.Background(), gen.RecordHumanReplyParams{RunID: runID, TaskID: taskID, Reply: &reply}); err != nil {
		t.Fatal(err)
	}
	if _, err := db.SQL().Exec("UPDATE tasks SET active_agent_run_id=NULL WHERE id=?", taskID); err != nil {
		t.Fatal(err)
	}
	open, err := q.ListOpenHumanQuestions(context.Background())
	if err != nil || len(open) != 0 {
		t.Fatalf("open questions after reply = %+v err=%v", open, err)
	}
	if _, ok := needsMeFor(t, q, taskID); ok {
		t.Error("answered question still in needs-me")
	}
	runs = listRunsView(t, q, h, taskID)
	if v, present := runs[0]["open_question"]; !present || v != nil {
		t.Errorf("open_question after answer = %v (present=%v), want null", v, present)
	}
}

func TestOpenQuestion_SystemEscalation_MaxTurns(t *testing.T) {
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
	provider := &mockProvider{result: agent.Result{Status: "failed"}, err: &agent.ErrMaxTurns{MaxTurns: 12}}
	_, stop := startPool(t, pool)
	pool.Submit(buildJobWithRetry(runID, taskID, agCfgID, wfs[0].ID, t.TempDir(), provider, 3, 30))
	waitForStatus(t, q, runID, "waiting_human")
	waitForEvent(t, pub, "task.needs_human")
	stop()

	it, ok := needsMeFor(t, q, taskID)
	if !ok || it.EscalationReason != "max_turns" || it.Message == "" {
		t.Fatalf("needs-me item = %+v ok=%v", it, ok)
	}
	h := handlers.NewTasksHandler(q, engine, t.TempDir(), nil, nil, nil)
	runs := listRunsView(t, q, h, taskID)
	if runs[0]["open_question"] != it.Message {
		t.Errorf("open_question = %v, want %q", runs[0]["open_question"], it.Message)
	}
}

func TestOpenQuestion_LegacyRunFallsBackToNotes(t *testing.T) {
	db := openAgentTestDB(t)
	q := gen.New(db.SQL())
	engine := workflow.New(db.SQL(), &testPub{})
	wfs, _ := q.ListWorkflows(context.Background())
	taskID, _, runID := seedJobFixtures(t, q, wfs[0].ID)
	if _, err := db.SQL().Exec("UPDATE agent_runs SET status='waiting_human', notes='legacy question' WHERE id=?", runID); err != nil {
		t.Fatal(err)
	}
	if err := q.SetTaskActiveRun(context.Background(), gen.SetTaskActiveRunParams{ActiveAgentRunID: &runID, ID: taskID}); err != nil {
		t.Fatal(err)
	}
	it, ok := needsMeFor(t, q, taskID)
	if !ok || it.Message != "legacy question" {
		t.Fatalf("item = %+v ok=%v", it, ok)
	}
	h := handlers.NewTasksHandler(q, engine, t.TempDir(), nil, nil, nil)
	runs := listRunsView(t, q, h, taskID)
	if runs[0]["open_question"] != "legacy question" {
		t.Errorf("open_question = %v", runs[0]["open_question"])
	}
}
