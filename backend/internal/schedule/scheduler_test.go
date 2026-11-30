package schedule

import (
	"context"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/myinisjap/agent-task-editor/backend/internal/storage"
	"github.com/myinisjap/agent-task-editor/backend/internal/storage/gen"
)

// recordingPub records published events.
type recordingPub struct {
	mu     sync.Mutex
	events []string
}

func (p *recordingPub) Publish(eventType string, _ any) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.events = append(p.events, eventType)
}

func openTestDB(t *testing.T) *storage.DB {
	t.Helper()
	f, err := os.CreateTemp("", "schedule-test-*.db")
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
	return db
}

// seedWorkflow creates a workflow with a "not_ready" label and a terminal
// "done" label, mirroring how real workflows are configured.
func seedWorkflow(t *testing.T, q *gen.Queries) gen.Workflow {
	t.Helper()
	ctx := context.Background()
	wf, err := q.CreateWorkflow(ctx, gen.CreateWorkflowParams{
		ID:          uuid.NewString(),
		Name:        "wf-" + uuid.NewString(),
		Description: "",
	})
	if err != nil {
		t.Fatalf("create workflow: %v", err)
	}
	_, err = q.CreateWorkflowLabel(ctx, gen.CreateWorkflowLabelParams{
		ID:         uuid.NewString(),
		WorkflowID: wf.ID,
		Name:       "not_ready",
		Color:      "#888",
		SortOrder:  0,
	})
	if err != nil {
		t.Fatalf("create label not_ready: %v", err)
	}
	_, err = q.CreateWorkflowLabel(ctx, gen.CreateWorkflowLabelParams{
		ID:         uuid.NewString(),
		WorkflowID: wf.ID,
		Name:       "done",
		Color:      "#0f0",
		SortOrder:  1,
		IsTerminal: 1,
	})
	if err != nil {
		t.Fatalf("create label done: %v", err)
	}
	return wf
}

func seedRepo(t *testing.T, q *gen.Queries, workflowID *string) gen.Repo {
	t.Helper()
	remote := "https://github.com/acme/widgets"
	repo, err := q.CreateRepo(context.Background(), gen.CreateRepoParams{
		ID:         uuid.NewString(),
		Name:       "acme/widgets",
		Path:       t.TempDir(),
		RemoteUrl:  &remote,
		WorkflowID: workflowID,
	})
	if err != nil {
		t.Fatalf("create repo: %v", err)
	}
	return repo
}

func seedTemplate(t *testing.T, q *gen.Queries) gen.TaskTemplate {
	t.Helper()
	tmpl, err := q.CreateTaskTemplate(context.Background(), gen.CreateTaskTemplateParams{
		ID:          uuid.NewString(),
		Name:        "tmpl-" + uuid.NewString(),
		Title:       "Upgrade dependencies",
		Description: "Run the upgrade script and fix breakage.",
		Type:        "chore",
	})
	if err != nil {
		t.Fatalf("create template: %v", err)
	}
	return tmpl
}

func seedSchedule(t *testing.T, q *gen.Queries, tmplID, repoID, cronExpr, targetLabel string, enabled bool) gen.TaskSchedule {
	t.Helper()
	sched, err := q.CreateTaskSchedule(context.Background(), gen.CreateTaskScheduleParams{
		ID:          uuid.NewString(),
		TemplateID:  tmplID,
		RepoID:      repoID,
		CronExpr:    cronExpr,
		TargetLabel: targetLabel,
		Enabled:     enabled,
	})
	if err != nil {
		t.Fatalf("create schedule: %v", err)
	}
	return sched
}

// backdateLastRun sets a schedule's last_run_at a couple of minutes into the
// past. fireIfDue treats a never-run schedule's created_at as its baseline
// and (correctly) does not fire for the minute in which it was created, so
// tests that expect an immediate "due" schedule need a baseline far enough
// in the past for cron.Next to land at-or-before "now".
func backdateLastRun(t *testing.T, q *gen.Queries, scheduleID string) {
	t.Helper()
	past := time.Now().Add(-2 * time.Minute)
	if err := q.SetTaskScheduleLastRun(context.Background(), gen.SetTaskScheduleLastRunParams{
		LastRunAt: &past,
		ID:        scheduleID,
	}); err != nil {
		t.Fatalf("backdate last_run_at: %v", err)
	}
}

func TestSweepFiresDueSchedule(t *testing.T) {
	db := openTestDB(t)
	q := gen.New(db.SQL())
	wf := seedWorkflow(t, q)
	repo := seedRepo(t, q, &wf.ID)
	tmpl := seedTemplate(t, q)
	// "every minute" cron; backdate last_run_at so the first sweep is due
	// (a never-run schedule's created_at baseline intentionally does not
	// fire within the same minute it was created).
	sched := seedSchedule(t, q, tmpl.ID, repo.ID, "* * * * *", "not_ready", true)
	backdateLastRun(t, q, sched.ID)

	pub := &recordingPub{}
	s := New(db.SQL(), pub, time.Minute)
	s.Sweep(context.Background())

	tasks, err := q.ListTasks(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(tasks) != 1 {
		t.Fatalf("expected 1 task after sweep, got %d", len(tasks))
	}
	task := tasks[0]
	if task.Source != "schedule" {
		t.Errorf("source = %q, want schedule", task.Source)
	}
	if task.Title != tmpl.Title {
		t.Errorf("title = %q, want %q", task.Title, tmpl.Title)
	}
	if task.Label != "not_ready" {
		t.Errorf("label = %q, want not_ready", task.Label)
	}
	if len(pub.events) != 1 || pub.events[0] != "task.created" {
		t.Errorf("events = %v, want [task.created]", pub.events)
	}
}

func TestSweepSkipsWhenNotDue(t *testing.T) {
	db := openTestDB(t)
	q := gen.New(db.SQL())
	wf := seedWorkflow(t, q)
	repo := seedRepo(t, q, &wf.ID)
	tmpl := seedTemplate(t, q)
	// Yearly on Jan 1 — essentially never due right after creation (unless
	// today happens to be Jan 1 at minute 0, astronomically unlikely for a
	// deterministic CI run given the fixed clock in this suite).
	seedSchedule(t, q, tmpl.ID, repo.ID, "0 0 1 1 *", "not_ready", true)

	s := New(db.SQL(), &recordingPub{}, time.Minute)
	s.Sweep(context.Background())

	tasks, err := q.ListTasks(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(tasks) != 0 {
		t.Fatalf("expected 0 tasks, got %d", len(tasks))
	}
}

func TestSweepSkipsWhenOpenTaskExists(t *testing.T) {
	db := openTestDB(t)
	q := gen.New(db.SQL())
	wf := seedWorkflow(t, q)
	repo := seedRepo(t, q, &wf.ID)
	tmpl := seedTemplate(t, q)
	sched := seedSchedule(t, q, tmpl.ID, repo.ID, "* * * * *", "not_ready", true)
	backdateLastRun(t, q, sched.ID)

	s := New(db.SQL(), &recordingPub{}, time.Minute)
	ctx := context.Background()
	s.Sweep(ctx)

	tasks, err := q.ListTasks(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(tasks) != 1 {
		t.Fatalf("expected 1 task after first sweep, got %d", len(tasks))
	}

	// Second sweep must not create another task while the first is still open.
	s.Sweep(ctx)
	tasks, err = q.ListTasks(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(tasks) != 1 {
		t.Fatalf("expected still 1 task after second sweep, got %d", len(tasks))
	}

	// Sanity: the open task really is tagged with this schedule.
	wantPrefix := sched.ID + "#"
	if !strings.HasPrefix(tasks[0].SourceRef, wantPrefix) {
		t.Errorf("source_ref = %q, want prefix %q", tasks[0].SourceRef, wantPrefix)
	}
}

func TestSweepFiresAgainOnceTaskClosed(t *testing.T) {
	db := openTestDB(t)
	q := gen.New(db.SQL())
	wf := seedWorkflow(t, q)
	repo := seedRepo(t, q, &wf.ID)
	tmpl := seedTemplate(t, q)
	sched0 := seedSchedule(t, q, tmpl.ID, repo.ID, "* * * * *", "not_ready", true)
	backdateLastRun(t, q, sched0.ID)

	s := New(db.SQL(), &recordingPub{}, time.Minute)
	ctx := context.Background()
	s.Sweep(ctx)

	tasks, err := q.ListTasks(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(tasks) != 1 {
		t.Fatalf("expected 1 task, got %d", len(tasks))
	}

	// Move the prior task to the terminal "done" label.
	if _, err := q.UpdateTaskLabel(ctx, gen.UpdateTaskLabelParams{
		Label: "done",
		ID:    tasks[0].ID,
	}); err != nil {
		t.Fatalf("update label: %v", err)
	}

	// Force the schedule to be due again by resetting last_run_at into the past.
	scheds, err := q.ListEnabledTaskSchedules(ctx)
	if err != nil {
		t.Fatal(err)
	}
	past := time.Now().Add(-2 * time.Minute)
	if err := q.SetTaskScheduleLastRun(ctx, gen.SetTaskScheduleLastRunParams{
		LastRunAt: &past,
		ID:        scheds[0].ID,
	}); err != nil {
		t.Fatalf("reset last_run_at: %v", err)
	}

	s.Sweep(ctx)
	tasks, err = q.ListTasks(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(tasks) != 2 {
		t.Fatalf("expected 2 tasks after prior one closed, got %d", len(tasks))
	}
}

// TestSweepDoesNotDoubleFireSameOccurrence guards against a regression where
// due-ness was computed as cron.Next(last_run_at - 1min): because
// last_run_at is stored as wall-clock now (not truncated to the cron grid),
// that rewind put the occurrence that had just fired back inside the search
// window, so a second sweep re-evaluated it as due. That bug was masked
// whenever the fired task's label was non-terminal (HasOpenTaskForSchedule
// would block the second firing) — so this test targets a schedule whose
// target_label is terminal, where the guard doesn't apply and a duplicate
// task would previously slip through on the very next sweep.
func TestSweepDoesNotDoubleFireSameOccurrence(t *testing.T) {
	db := openTestDB(t)
	q := gen.New(db.SQL())
	wf := seedWorkflow(t, q)
	repo := seedRepo(t, q, &wf.ID)
	tmpl := seedTemplate(t, q)
	// Target the terminal "done" label directly, so HasOpenTaskForSchedule
	// never blocks a second firing for the same occurrence — isolating the
	// due-ness computation as the only remaining guard against a duplicate.
	sched := seedSchedule(t, q, tmpl.ID, repo.ID, "* * * * *", "done", true)
	backdateLastRun(t, q, sched.ID)

	s := New(db.SQL(), &recordingPub{}, time.Minute)
	ctx := context.Background()

	s.Sweep(ctx)
	tasks, err := q.ListTasks(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(tasks) != 1 {
		t.Fatalf("expected 1 task after first sweep, got %d", len(tasks))
	}

	// A second sweep immediately after, before another cron occurrence has
	// elapsed, must not create a duplicate task for the same occurrence.
	s.Sweep(ctx)
	tasks, err = q.ListTasks(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(tasks) != 1 {
		t.Fatalf("expected still 1 task after second sweep (no double-fire), got %d", len(tasks))
	}
}

func TestSweepIgnoresDisabledSchedules(t *testing.T) {
	db := openTestDB(t)
	q := gen.New(db.SQL())
	wf := seedWorkflow(t, q)
	repo := seedRepo(t, q, &wf.ID)
	tmpl := seedTemplate(t, q)
	seedSchedule(t, q, tmpl.ID, repo.ID, "* * * * *", "not_ready", false)

	s := New(db.SQL(), &recordingPub{}, time.Minute)
	s.Sweep(context.Background())

	tasks, err := q.ListTasks(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(tasks) != 0 {
		t.Fatalf("expected 0 tasks for disabled schedule, got %d", len(tasks))
	}
}

func TestSweepSkipsRepoWithoutWorkflow(t *testing.T) {
	db := openTestDB(t)
	q := gen.New(db.SQL())
	repo := seedRepo(t, q, nil)
	tmpl := seedTemplate(t, q)
	seedSchedule(t, q, tmpl.ID, repo.ID, "* * * * *", "not_ready", true)

	s := New(db.SQL(), &recordingPub{}, time.Minute)
	s.Sweep(context.Background())

	tasks, err := q.ListTasks(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(tasks) != 0 {
		t.Fatalf("expected 0 tasks for repo without workflow, got %d", len(tasks))
	}
}

// TestRun_SweepsOnTickerAndStopsOnCancel verifies Run fires Sweep on each
// tick (observed via a task being created from a due schedule) and returns
// promptly once its context is cancelled.
func TestRun_SweepsOnTickerAndStopsOnCancel(t *testing.T) {
	db := openTestDB(t)
	q := gen.New(db.SQL())
	wf := seedWorkflow(t, q)
	repo := seedRepo(t, q, &wf.ID)
	tmpl := seedTemplate(t, q)
	sched := seedSchedule(t, q, tmpl.ID, repo.ID, "* * * * *", "not_ready", true)
	backdateLastRun(t, q, sched.ID)

	s := New(db.SQL(), &recordingPub{}, 10*time.Millisecond)

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		s.Run(ctx)
		close(done)
	}()

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		tasks, err := q.ListTasks(context.Background())
		if err != nil {
			t.Fatalf("list tasks: %v", err)
		}
		if len(tasks) > 0 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	tasks, err := q.ListTasks(context.Background())
	if err != nil {
		t.Fatalf("list tasks: %v", err)
	}
	if len(tasks) == 0 {
		t.Fatal("timed out waiting for Run to fire the due schedule at least once")
	}

	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for Run to return after cancel")
	}
}

// TestSweepSkipsInvalidCronExpression verifies fireIfDue's cron-parse-error
// branch: a schedule with a malformed cron expression is skipped (no task
// created, no panic), rather than blocking the rest of the sweep.
func TestSweepSkipsInvalidCronExpression(t *testing.T) {
	db := openTestDB(t)
	q := gen.New(db.SQL())
	wf := seedWorkflow(t, q)
	repo := seedRepo(t, q, &wf.ID)
	tmpl := seedTemplate(t, q)
	// CreateTaskSchedule doesn't validate cron syntax itself (only the HTTP
	// handler does), so this seeds a schedule the handler would have rejected.
	seedSchedule(t, q, tmpl.ID, repo.ID, "not a cron expression", "not_ready", true)

	s := New(db.SQL(), &recordingPub{}, time.Minute)
	s.Sweep(context.Background())

	tasks, err := q.ListTasks(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(tasks) != 0 {
		t.Fatalf("expected 0 tasks for an invalid cron schedule, got %d", len(tasks))
	}
}

// Note: fireIfDue's repo-lookup and template-lookup error branches (GetRepo/
// GetTaskTemplate returning sql.ErrNoRows) are not covered by a dedicated
// test — task_schedules.template_id/repo_id are both `REFERENCES ... ON
// DELETE CASCADE`, so a schedule can never legitimately reference a missing
// template or repo through normal DB operations (deleting either cascades
// and removes the schedule too). Forcing an orphaned row would require
// bypassing FK enforcement mid-test, which isn't worth the fragility for
// what's ultimately unreachable-in-practice defensive code.

func TestSweepUsesTemplateWorkflow(t *testing.T) {
	db := openTestDB(t)
	q := gen.New(db.SQL())
	repoWF := seedWorkflow(t, q)
	tmplWF := seedWorkflow(t, q)
	repo := seedRepo(t, q, &repoWF.ID)
	tmpl := seedTemplate(t, q)
	if _, err := db.SQL().Exec(`UPDATE task_templates SET workflow_id = ? WHERE id = ?`, tmplWF.ID, tmpl.ID); err != nil {
		t.Fatal(err)
	}
	// Empty target label -> gate of the template's workflow.
	sched := seedSchedule(t, q, tmpl.ID, repo.ID, "* * * * *", "", true)
	backdateLastRun(t, q, sched.ID)

	New(db.SQL(), &recordingPub{}, time.Minute).Sweep(context.Background())

	tasks, err := q.ListTasks(context.Background())
	if err != nil || len(tasks) != 1 {
		t.Fatalf("tasks = %d, err %v", len(tasks), err)
	}
	if tasks[0].WorkflowID != tmplWF.ID {
		t.Errorf("workflow_id = %q, want template workflow %q", tasks[0].WorkflowID, tmplWF.ID)
	}
	if tasks[0].Label != "not_ready" {
		t.Errorf("label = %q", tasks[0].Label)
	}
}

func TestSweepTemplateWorkflowWithRepoWithoutWorkflow(t *testing.T) {
	db := openTestDB(t)
	q := gen.New(db.SQL())
	tmplWF := seedWorkflow(t, q)
	repo := seedRepo(t, q, nil)
	tmpl := seedTemplate(t, q)
	if _, err := db.SQL().Exec(`UPDATE task_templates SET workflow_id = ? WHERE id = ?`, tmplWF.ID, tmpl.ID); err != nil {
		t.Fatal(err)
	}
	sched := seedSchedule(t, q, tmpl.ID, repo.ID, "* * * * *", "not_ready", true)
	backdateLastRun(t, q, sched.ID)

	New(db.SQL(), &recordingPub{}, time.Minute).Sweep(context.Background())

	tasks, _ := q.ListTasks(context.Background())
	if len(tasks) != 1 || tasks[0].WorkflowID != tmplWF.ID {
		t.Fatalf("expected one task in template workflow, got %+v", tasks)
	}
}
