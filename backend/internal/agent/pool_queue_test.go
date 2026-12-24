package agent

import (
	"context"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/myinisjap/agent-task-editor/backend/internal/storage"
	"github.com/myinisjap/agent-task-editor/backend/internal/storage/gen"
	"github.com/myinisjap/agent-task-editor/backend/internal/workflow"
)

// queueFixture is a dispatcher + pool over the e2e workflow ("ready" ->
// "next"). The pool is NOT started unless the test starts it, so queued jobs
// stay queued and can be inspected.
type queueFixture struct {
	db     *storage.DB
	q      *gen.Queries
	pool   *Pool
	disp   *Dispatcher
	prov   *orderProvider
	wfID   string
	repoID string
	cfg    gen.AgentConfig
}

// orderProvider records the task IDs it was started for, in order, and can
// hold chosen tasks until released. It returns success once released or when
// its context is cancelled.
type orderProvider struct {
	mu      sync.Mutex
	started []string
	hold    map[string]chan struct{} // task id -> release channel
	linger  time.Duration            // wait this long (or until ctx done) before finishing
	ctxDone map[string]bool          // task id -> ctx was cancelled while running
}

func (p *orderProvider) Run(ctx context.Context, in RunInput, _ chan<- LogEntry) (Result, error) {
	p.mu.Lock()
	p.started = append(p.started, in.Task.ID)
	ch := p.hold[in.Task.ID]
	p.mu.Unlock()
	if ch != nil {
		<-ch
	}
	if p.linger > 0 {
		select {
		case <-ctx.Done():
			p.mu.Lock()
			p.ctxDone[in.Task.ID] = true
			p.mu.Unlock()
			return Result{Status: "failed"}, ctx.Err()
		case <-time.After(p.linger):
		}
	}
	return Result{Status: "completed", Outcome: "success"}, nil
}

func (p *orderProvider) startedIDs() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]string(nil), p.started...)
}

func newQueueFixture(t *testing.T, workers int) *queueFixture {
	t.Helper()
	f, err := os.CreateTemp("", "pool-queue-*.db")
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
	pub := &recordingPub{}
	engine := workflow.New(db.SQL(), pub)
	pool := NewPool(workers, db.SQL(), engine, pub)
	pool.GitName, pool.GitEmail = "T", "t@e.com"
	prov := &orderProvider{hold: map[string]chan struct{}{}, ctxDone: map[string]bool{}}
	d := NewDispatcher(db.SQL(), pool, engine, func(AgentConfig) Provider { return prov })
	d.Publisher = pub

	wfID := seedE2EWorkflow(t, q)
	ctx := context.Background()
	repoID := uuid.NewString()
	if _, err := q.CreateRepo(ctx, gen.CreateRepoParams{ID: repoID, Name: "repo", Path: initRepo(t), WorkflowID: &wfID}); err != nil {
		t.Fatal(err)
	}
	pc, err := q.CreateProviderConfig(ctx, gen.CreateProviderConfigParams{ID: uuid.NewString(), Name: "p", Provider: "fake", Model: "none", Env: `{}`})
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := q.CreateAgentConfig(ctx, gen.CreateAgentConfigParams{
		ID: uuid.NewString(), Name: "fake-agent", ProviderConfigID: pc.ID, Labels: `["ready"]`, MaxRetries: 0, RetryBackoffSecs: 1,
	})
	if err != nil {
		t.Fatal(err)
	}
	return &queueFixture{db: db, q: q, pool: pool, disp: d, prov: prov, wfID: wfID, repoID: repoID, cfg: cfg}
}

func (f *queueFixture) start(t *testing.T) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); f.pool.Start(ctx) }()
	t.Cleanup(func() {
		f.pool.Shutdown(2 * time.Second)
		cancel()
		<-done
	})
}

func (f *queueFixture) task(t *testing.T, prio int64) gen.Task {
	t.Helper()
	tk, err := f.q.CreateTask(context.Background(), gen.CreateTaskParams{
		ID: uuid.NewString(), Title: "t", Type: "task", Label: "ready", RepoID: f.repoID, WorkflowID: f.wfID,
		Attachments: "[]", Priority: prio,
	})
	if err != nil {
		t.Fatal(err)
	}
	return tk
}

func (f *queueFixture) runs(t *testing.T, status string) int {
	t.Helper()
	var n int
	err := f.db.SQL().QueryRow(`SELECT COUNT(*) FROM agent_runs WHERE status = ?`, status).Scan(&n)
	if err != nil {
		t.Fatal(err)
	}
	return n
}

func waitQueue(t *testing.T, msg string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", msg)
}

func (f *queueFixture) runStatus(runID string) string {
	r, err := f.q.GetAgentRun(context.Background(), runID)
	if err != nil {
		return "?"
	}
	return r.Status
}

func (f *queueFixture) startManual(t *testing.T, tk gen.Task) string {
	t.Helper()
	runID, err := f.disp.startRun(context.Background(), tk, f.cfg, runOptions{})
	if err != nil {
		t.Fatalf("startRun: %v", err)
	}
	return runID
}

// Urgent first with all workers busy, driven through the sweep: while the one
// worker is busy the sweep creates no run rows; once it frees up the highest
// priority task is claimed even though it was created last.
func TestQueue_SweepClaimsOnlyWhatCanStart_UrgentFirst(t *testing.T) {
	f := newQueueFixture(t, 1)
	low := f.task(t, 0)
	gate := make(chan struct{})
	f.prov.hold[low.ID] = gate
	f.start(t)
	f.disp.sweep(context.Background())
	waitQueue(t, "first task running", func() bool { return len(f.prov.startedIDs()) == 1 })

	mid := f.task(t, 1)
	urgent := f.task(t, 9)
	for i := 0; i < 3; i++ {
		f.disp.sweep(context.Background())
	}
	if n := f.runs(t, "pending"); n != 0 {
		t.Fatalf("pending runs = %d while the worker is busy, want 0", n)
	}
	if n := f.runs(t, "failed"); n != 0 {
		t.Fatalf("failed runs = %d, want 0", n)
	}
	var total int
	_ = f.db.SQL().QueryRow(`SELECT COUNT(*) FROM agent_runs`).Scan(&total)
	if total != 1 {
		t.Fatalf("agent_runs rows = %d, want 1 (no row without room)", total)
	}

	close(gate)
	waitQueue(t, "slot free", func() bool { return f.pool.HasCapacity() && f.runs(t, "running") == 0 })
	f.disp.sweep(context.Background())
	waitQueue(t, "second task started", func() bool { return len(f.prov.startedIDs()) >= 2 })
	if got := f.prov.startedIDs()[1]; got != urgent.ID {
		t.Fatalf("second task started = %s, want urgent %s (mid=%s)", got, urgent.ID, mid.ID)
	}
}

// Queued jobs start in priority order (human first), regardless of arrival.
func TestQueue_StartsInPriorityOrder(t *testing.T) {
	f := newQueueFixture(t, 1)
	blocker := f.task(t, 0)
	gate := make(chan struct{})
	f.prov.hold[blocker.ID] = gate
	f.start(t)
	f.startManual(t, blocker)
	waitQueue(t, "blocker running", func() bool { return len(f.prov.startedIDs()) == 1 })

	low, high, mid := f.task(t, 1), f.task(t, 9), f.task(t, 5)
	f.startManual(t, low)
	f.startManual(t, high)
	f.startManual(t, mid)
	ids := f.pool.QueuedRunIDs()
	if len(ids) != 3 {
		t.Fatalf("queued = %d, want 3", len(ids))
	}
	close(gate)
	waitQueue(t, "all started", func() bool { return len(f.prov.startedIDs()) == 4 })
	got := f.prov.startedIDs()[1:]
	want := []string{high.ID, mid.ID, low.ID}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("start order = %v, want %v", got, want)
		}
	}
}

// A full pool never produces failed runs, however many sweeps run.
func TestQueue_FullPool_NoFailedRuns(t *testing.T) {
	f := newQueueFixture(t, 2) // pool not started: reserved slots become queued jobs
	var tasks []gen.Task
	for i := 0; i < 6; i++ {
		tasks = append(tasks, f.task(t, int64(i)))
	}
	for i := 0; i < 5; i++ {
		f.disp.sweep(context.Background())
	}
	if n := f.runs(t, "failed"); n != 0 {
		t.Fatalf("failed runs = %d, want 0", n)
	}
	if n := f.runs(t, "pending"); n != 2 {
		t.Fatalf("pending runs = %d, want exactly the pool capacity (2)", n)
	}
	locked := 0
	for _, tk := range tasks {
		cur, _ := f.q.GetTask(context.Background(), tk.ID)
		if cur.ActiveAgentRunID != nil {
			locked++
			if cur.Priority < 4 {
				t.Errorf("task with priority %d claimed ahead of more urgent ones", cur.Priority)
			}
		}
	}
	if locked != 2 {
		t.Fatalf("locked tasks = %d, want 2", locked)
	}
}

// Cancelling or pausing a run that is still queued stops it before it starts.
func TestQueue_CancelAndPausePendingRun(t *testing.T) {
	for _, mode := range []string{"cancel", "pause"} {
		t.Run(mode, func(t *testing.T) {
			f := newQueueFixture(t, 1)
			blocker := f.task(t, 0)
			gate := make(chan struct{})
			f.prov.hold[blocker.ID] = gate
			f.start(t)
			f.startManual(t, blocker)
			waitQueue(t, "blocker running", func() bool { return len(f.prov.startedIDs()) == 1 })

			victim := f.task(t, 0)
			runID := f.startManual(t, victim)
			if got := f.runStatus(runID); got != "pending" {
				t.Fatalf("status = %s, want pending", got)
			}
			var ok bool
			if mode == "cancel" {
				ok = f.pool.Cancel(runID)
			} else {
				ok = f.pool.CancelIfNotStarted(runID)
			}
			if !ok {
				t.Fatal("cancel of a queued run returned false")
			}
			if got := f.runStatus(runID); got != "cancelled" {
				t.Fatalf("status = %s, want cancelled", got)
			}
			cur, _ := f.q.GetTask(context.Background(), victim.ID)
			if cur.ActiveAgentRunID != nil {
				t.Error("lock not released")
			}
			if cur.Paused != 1 {
				t.Error("task not paused")
			}
			if f.pool.Cancel(runID) {
				t.Error("second cancel should report false")
			}
			close(gate)
			waitQueue(t, "pool idle", func() bool { return f.pool.HasCapacity() })
			time.Sleep(100 * time.Millisecond)
			for _, id := range f.prov.startedIDs() {
				if id == victim.ID {
					t.Fatal("provider ran for a cancelled pending run")
				}
			}
		})
	}
}

// Cancel racing the worker that pops the job: the run always ends cancelled
// and the provider is either never invoked or sees its context cancelled.
func TestQueue_CancelRacingStart(t *testing.T) {
	f := newQueueFixture(t, 1)
	f.prov.linger = 5 * time.Second
	f.start(t)
	for i := 0; i < 25; i++ {
		tk := f.task(t, 0)
		runID := f.startManual(t, tk)
		var wg sync.WaitGroup
		var ok bool
		wg.Add(1)
		go func() { defer wg.Done(); ok = f.pool.Cancel(runID) }()
		wg.Wait()
		if !ok {
			t.Fatalf("iter %d: Cancel returned false for a live run", i)
		}
		waitQueue(t, "run to end", func() bool {
			s := f.runStatus(runID)
			return s != "pending" && s != "running"
		})
		if s := f.runStatus(runID); s != "cancelled" {
			t.Fatalf("iter %d: status = %s, want cancelled", i, s)
		}
		f.prov.mu.Lock()
		ran := false
		for _, id := range f.prov.started {
			if id == tk.ID {
				ran = true
			}
		}
		cancelled := f.prov.ctxDone[tk.ID]
		f.prov.mu.Unlock()
		if ran && !cancelled {
			t.Fatalf("iter %d: provider ran to completion despite cancel", i)
		}
		waitQueue(t, "slot free", func() bool { return f.pool.HasCapacity() })
	}
}

// A pause that lands after dispatch but before the provider starts stops the run.
func TestQueue_PauseBeforeProviderStops(t *testing.T) {
	f := newQueueFixture(t, 1)
	tk := f.task(t, 0)
	ctx := context.Background()
	runID := uuid.NewString()
	if _, err := f.q.CreateAgentRun(ctx, gen.CreateAgentRunParams{ID: runID, TaskID: tk.ID}); err != nil {
		t.Fatal(err)
	}
	if err := f.q.SetTaskActiveRun(ctx, gen.SetTaskActiveRunParams{CurrentAgentRunID: &runID, ActiveAgentRunID: &runID, ID: tk.ID}); err != nil {
		t.Fatal(err)
	}
	job := Job{
		RunID: runID, Provider: f.prov,
		Input: RunInput{RunID: runID, Task: Task{ID: tk.ID, Label: "ready", WorkflowID: f.wfID}, AgentConfig: AgentConfig{ID: f.cfg.ID, Name: "a", Provider: "fake"}, RepoPath: t.TempDir()},
		SelectSkills: func(context.Context, string) ([]SkillRef, []string) {
			_, _ = f.q.SetTaskPaused(ctx, gen.SetTaskPausedParams{Paused: 1, ID: tk.ID})
			return nil, nil
		},
	}
	f.start(t)
	if !f.pool.Submit(job) {
		t.Fatal("submit refused")
	}
	waitQueue(t, "run cancelled", func() bool { return f.runStatus(runID) == "cancelled" })
	if len(f.prov.startedIDs()) != 0 {
		t.Fatal("provider invoked for a paused task")
	}
}

// A person's reply is never refused because the pool is full, and starts
// ahead of queued sweep work.
func TestQueue_ReplyWhilePoolFull(t *testing.T) {
	f := newQueueFixture(t, 1) // not started
	waiting := f.task(t, 0)
	ctx := context.Background()
	wrun := uuid.NewString()
	if _, err := f.q.CreateAgentRun(ctx, gen.CreateAgentRunParams{ID: wrun, TaskID: waiting.ID, AgentConfigID: &f.cfg.ID}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.q.UpdateAgentRunStatus(ctx, gen.UpdateAgentRunStatusParams{Status: "waiting_human", ID: wrun}); err != nil {
		t.Fatal(err)
	}
	if err := f.q.SetTaskActiveRun(ctx, gen.SetTaskActiveRunParams{CurrentAgentRunID: &wrun, ActiveAgentRunID: &wrun, ID: waiting.ID}); err != nil {
		t.Fatal(err)
	}
	urgent := f.task(t, 9)
	f.disp.sweep(ctx) // takes the single slot for `urgent`
	if f.pool.HasCapacity() {
		t.Fatal("pool should be full")
	}
	replyRun, err := f.disp.DispatchReply(ctx, waiting.ID, "go ahead")
	if err != nil {
		t.Fatalf("DispatchReply on a full pool: %v", err)
	}
	ids := f.pool.QueuedRunIDs()
	if len(ids) != 2 || ids[0] != replyRun {
		t.Fatalf("queue = %v, want reply run %s first", ids, replyRun)
	}
	_ = urgent
	f.start(t)
	waitQueue(t, "both started", func() bool { return len(f.prov.startedIDs()) == 2 })
	if f.prov.startedIDs()[0] != waiting.ID {
		t.Fatalf("reply did not start first: %v", f.prov.startedIDs())
	}
}

// Boot recovery interrupts pending runs; the sweep then re-dispatches them in
// priority order up to capacity.
func TestQueue_RestartWithPendingRuns(t *testing.T) {
	f := newQueueFixture(t, 2)
	var tasks []gen.Task
	for _, p := range []int64{1, 8, 5} {
		tasks = append(tasks, f.task(t, p))
	}
	ctx := context.Background()
	for _, tk := range tasks {
		f.startManual(t, tk) // pending + locked, never started (pool not running)
	}
	if n := f.runs(t, "pending"); n != 3 {
		t.Fatalf("pending = %d, want 3", n)
	}
	// "Restart": a fresh pool/dispatcher over the same DB.
	if _, err := storage.RecoverInterruptedRuns(ctx, f.db); err != nil {
		t.Fatal(err)
	}
	if n := f.runs(t, "interrupted"); n != 3 {
		t.Fatalf("interrupted = %d, want 3", n)
	}
	pool2 := NewPool(2, f.db.SQL(), workflow.New(f.db.SQL(), &recordingPub{}), &recordingPub{})
	d2 := NewDispatcher(f.db.SQL(), pool2, workflow.New(f.db.SQL(), &recordingPub{}), func(AgentConfig) Provider { return f.prov })
	d2.sweep(ctx)
	d2.sweep(ctx)
	if n := f.runs(t, "pending"); n != 2 {
		t.Fatalf("pending after restart sweep = %d, want 2", n)
	}
	for _, tk := range tasks {
		cur, _ := f.q.GetTask(ctx, tk.ID)
		if cur.Priority == 1 && cur.ActiveAgentRunID != nil {
			t.Error("lowest priority task was claimed before higher ones")
		}
		if cur.Priority != 1 && cur.ActiveAgentRunID == nil {
			t.Errorf("priority %d task not re-dispatched", cur.Priority)
		}
	}
}

// A lost dispatch claim must give its slot back.
func TestQueue_ConflictDoesNotLeakReservation(t *testing.T) {
	f := newQueueFixture(t, 1)
	tk := f.task(t, 0)
	stale := tk
	// Someone else claims the task first.
	other := uuid.NewString()
	ctx := context.Background()
	if _, err := f.q.CreateAgentRun(ctx, gen.CreateAgentRunParams{ID: other, TaskID: tk.ID}); err != nil {
		t.Fatal(err)
	}
	if err := f.q.SetTaskActiveRun(ctx, gen.SetTaskActiveRunParams{CurrentAgentRunID: &other, ActiveAgentRunID: &other, ID: tk.ID}); err != nil {
		t.Fatal(err)
	}
	if !f.pool.Reserve() {
		t.Fatal("reserve failed")
	}
	_, err := f.disp.startRun(ctx, stale, f.cfg, runOptions{reserved: true})
	if err == nil {
		t.Fatal("expected a dispatch conflict")
	}
	if !f.pool.HasCapacity() {
		t.Fatal("reservation leaked after a failed startRun")
	}
}

