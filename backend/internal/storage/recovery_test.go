package storage_test

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/myinisjap/agent-task-editor/backend/internal/storage"
	"github.com/myinisjap/agent-task-editor/backend/internal/storage/gen"
)

func TestRecoverInterruptedRuns(t *testing.T) {
	ctx := context.Background()
	db, err := storage.Open(filepath.Join(t.TempDir(), "r.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	if err := storage.SeedDefaultWorkflow(ctx, db); err != nil {
		t.Fatal(err)
	}
	sq := db.SQL()
	var wf string
	if err := sq.QueryRow(`SELECT id FROM workflows LIMIT 1`).Scan(&wf); err != nil {
		t.Fatal(err)
	}
	exec := func(q string, a ...any) {
		t.Helper()
		if _, err := sq.Exec(q, a...); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	exec(`INSERT INTO repos (id,name,path,workflow_id) VALUES ('repo1','repo','/tmp/repo1',?)`, wf)
	exec(`INSERT INTO tasks (id,title,description,type,label,repo_id,workflow_id,consecutive_failure_count,transient_retry_count,active_agent_run_id) VALUES ('t1','t','','feature','work','repo1',?,2,1,'r1')`, wf)
	exec(`INSERT INTO agent_runs (id,task_id,status) VALUES ('r1','t1','running'),('r2','t1','pending'),('r3','t1','completed'),('r4','t1','failed')`)

	n, err := storage.RecoverInterruptedRuns(ctx, db)
	if err != nil || n != 2 {
		t.Fatalf("n=%d err=%v, want 2", n, err)
	}
	want := map[string]string{"r1": "interrupted", "r2": "interrupted", "r3": "completed", "r4": "failed"}
	for id, st := range want {
		var got string
		if err := sq.QueryRow(`SELECT status FROM agent_runs WHERE id=?`, id).Scan(&got); err != nil || got != st {
			t.Errorf("%s status=%q err=%v want %q", id, got, err, st)
		}
	}
	var active *string
	var fails, trans int
	if err := sq.QueryRow(`SELECT active_agent_run_id, consecutive_failure_count, transient_retry_count FROM tasks WHERE id='t1'`).Scan(&active, &fails, &trans); err != nil {
		t.Fatal(err)
	}
	if active != nil || fails != 2 || trans != 1 {
		t.Errorf("active=%v fails=%d trans=%d; want nil,2,1", active, fails, trans)
	}
}

func TestRecoverInterruptedRuns_KeepsWaitingHumanLock(t *testing.T) {
	ctx := context.Background()
	db, err := storage.Open(filepath.Join(t.TempDir(), "r.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	if err := storage.SeedDefaultWorkflow(ctx, db); err != nil {
		t.Fatal(err)
	}
	sq := db.SQL()
	var wf string
	if err := sq.QueryRow(`SELECT id FROM workflows LIMIT 1`).Scan(&wf); err != nil {
		t.Fatal(err)
	}
	exec := func(q string, a ...any) {
		t.Helper()
		if _, err := sq.Exec(q, a...); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	exec(`INSERT INTO repos (id,name,path,workflow_id) VALUES ('repo1','repo','/tmp/repo1',?)`, wf)
	runs := map[string]string{"t1": "running", "t2": "pending", "t3": "completed", "t5": "waiting_human"}
	for id, st := range runs {
		rid := "r" + id[1:]
		exec(`INSERT INTO tasks (id,title,description,type,label,repo_id,workflow_id,active_agent_run_id) VALUES (?,'t','','feature','work','repo1',?,?)`, id, wf, rid)
		exec(`INSERT INTO agent_runs (id,task_id,status) VALUES (?,?,?)`, rid, id, st)
	}
	exec(`INSERT INTO tasks (id,title,description,type,label,repo_id,workflow_id,active_agent_run_id) VALUES ('t4','t','','feature','work','repo1',?,'missing')`, wf)

	n, err := storage.RecoverInterruptedRuns(ctx, db)
	if err != nil || n != 2 {
		t.Fatalf("n=%d err=%v, want 2", n, err)
	}
	for _, id := range []string{"t1", "t2", "t3", "t4", "t5"} {
		var active *string
		if err := sq.QueryRow(`SELECT active_agent_run_id FROM tasks WHERE id=?`, id).Scan(&active); err != nil {
			t.Fatal(err)
		}
		if id == "t5" {
			if active == nil || *active != "r5" {
				t.Errorf("t5 lock=%v, want r5", active)
			}
		} else if active != nil {
			t.Errorf("%s lock=%v, want released", id, *active)
		}
	}
	var st string
	if err := sq.QueryRow(`SELECT status FROM agent_runs WHERE id='r5'`).Scan(&st); err != nil || st != "waiting_human" {
		t.Errorf("r5 status=%q err=%v", st, err)
	}
}

func TestRecoverInterruptedRuns_WaitingHumanNotDispatchable(t *testing.T) {
	ctx := context.Background()
	db, err := storage.Open(filepath.Join(t.TempDir(), "r.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	if err := storage.SeedDefaultWorkflow(ctx, db); err != nil {
		t.Fatal(err)
	}
	sq := db.SQL()
	var wf, from string
	if err := sq.QueryRow(`SELECT id FROM workflows LIMIT 1`).Scan(&wf); err != nil {
		t.Fatal(err)
	}
	if err := sq.QueryRow(`SELECT from_label FROM workflow_transitions WHERE workflow_id=? AND trigger_type IN ('agent','both') LIMIT 1`, wf).Scan(&from); err != nil {
		t.Skipf("no agent transition: %v", err)
	}
	for _, q := range []string{
		`INSERT INTO repos (id,name,path,workflow_id) VALUES ('repo1','repo','/tmp/repo1',?)`,
	} {
		if _, err := sq.Exec(q, wf); err != nil {
			t.Fatal(err)
		}
	}
	for id, st := range map[string]string{"t1": "running", "t5": "waiting_human"} {
		rid := "r" + id[1:]
		if _, err := sq.Exec(`INSERT INTO tasks (id,title,description,type,label,repo_id,workflow_id,active_agent_run_id) VALUES (?,'t','','feature',?,'repo1',?,?)`, id, from, wf, rid); err != nil {
			t.Fatal(err)
		}
		if _, err := sq.Exec(`INSERT INTO agent_runs (id,task_id,status) VALUES (?,?,?)`, rid, id, st); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := storage.RecoverInterruptedRuns(ctx, db); err != nil {
		t.Fatal(err)
	}
	tasks, err := gen.New(sq).ListAgentPickupTasks(ctx)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]bool{}
	for _, tk := range tasks {
		got[tk.ID] = true
	}
	if got["t5"] {
		t.Error("waiting_human task must not be dispatchable")
	}
	if !got["t1"] {
		t.Errorf("interrupted task should be dispatchable; got %v", got)
	}
}

func TestRecoverInterruptedRuns_ClearsFinalizing(t *testing.T) {
	ctx := context.Background()
	db, err := storage.Open(filepath.Join(t.TempDir(), "r.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	if err := storage.SeedDefaultWorkflow(ctx, db); err != nil {
		t.Fatal(err)
	}
	sq := db.SQL()
	var wf string
	if err := sq.QueryRow(`SELECT id FROM workflows LIMIT 1`).Scan(&wf); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`INSERT INTO repos (id,name,path,workflow_id) VALUES ('repo1','repo','/tmp/repo1','` + wf + `')`,
		`INSERT INTO tasks (id,title,description,type,label,repo_id,workflow_id,active_agent_run_id) VALUES ('t1','t','','feature','work','repo1','` + wf + `','r1')`,
		`INSERT INTO agent_runs (id,task_id,status,cost_usd,completed_at,finalizing_since) VALUES ('r1','t1','completed',1.5,'2024-01-01 00:00:00',CURRENT_TIMESTAMP)`,
	} {
		if _, err := sq.Exec(q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	if _, err := storage.RecoverInterruptedRuns(ctx, db); err != nil {
		t.Fatal(err)
	}
	var status string
	var fin, active *string
	var cost float64
	var done string
	if err := sq.QueryRow(`SELECT status, finalizing_since, cost_usd, completed_at FROM agent_runs WHERE id='r1'`).Scan(&status, &fin, &cost, &done); err != nil {
		t.Fatal(err)
	}
	if status != "completed" || fin != nil || cost != 1.5 || done == "" {
		t.Errorf("status=%q fin=%v cost=%v done=%q", status, fin, cost, done)
	}
	if err := sq.QueryRow(`SELECT active_agent_run_id FROM tasks WHERE id='t1'`).Scan(&active); err != nil || active != nil {
		t.Errorf("lock not cleared: %v err=%v", active, err)
	}
}

func TestRecoverInterruptedClones(t *testing.T) {
	ctx := context.Background()
	db, err := storage.Open(filepath.Join(t.TempDir(), "c.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	sq := db.SQL()
	for _, q := range []string{
		`INSERT INTO repos (id,name,path,clone_status) VALUES ('c1','a','/tmp/a','cloning')`,
		`INSERT INTO repos (id,name,path,clone_status) VALUES ('c2','b','/tmp/b','ready')`,
	} {
		if _, err := sq.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	rows, err := storage.RecoverInterruptedClones(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || rows[0].ID != "c1" || rows[0].Path != "/tmp/a" {
		t.Fatalf("rows = %+v", rows)
	}
	q := gen.New(sq)
	r1, _ := q.GetRepo(ctx, "c1")
	if r1.CloneStatus != "error" || r1.CloneError == "" {
		t.Errorf("c1 = %q / %q", r1.CloneStatus, r1.CloneError)
	}
	r2, _ := q.GetRepo(ctx, "c2")
	if r2.CloneStatus != "ready" {
		t.Errorf("ready repo changed: %q", r2.CloneStatus)
	}
}

// Import must skip repos that are not ready (cloning or failed).
func TestListIssueSyncRepos_SkipsNotReady(t *testing.T) {
	ctx := context.Background()
	db, err := storage.Open(filepath.Join(t.TempDir(), "i.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	sq := db.SQL()
	for _, q := range []string{
		`INSERT INTO repos (id,name,path,issue_sync_enabled,clone_status) VALUES ('s1','a','/tmp/a',1,'error')`,
		`INSERT INTO repos (id,name,path,issue_sync_enabled,clone_status) VALUES ('s2','b','/tmp/b',1,'cloning')`,
		`INSERT INTO repos (id,name,path,issue_sync_enabled,clone_status) VALUES ('s3','c','/tmp/c',1,'ready')`,
		`INSERT INTO repos (id,name,path,pr_review_enabled,remote_url,clone_status) VALUES ('p1','d','/tmp/d',1,'https://github.com/o/r','error')`,
	} {
		if _, err := sq.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	q := gen.New(sq)
	repos, err := q.ListIssueSyncRepos(ctx)
	if err != nil || len(repos) != 1 || repos[0].ID != "s3" {
		t.Fatalf("ListIssueSyncRepos = %+v, %v", repos, err)
	}
	pr, err := q.ListPRReviewRepos(ctx)
	if err != nil || len(pr) != 0 {
		t.Fatalf("ListPRReviewRepos = %+v, %v", pr, err)
	}
}
