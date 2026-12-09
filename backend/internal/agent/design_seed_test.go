package agent

import (
	"context"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/myinisjap/agent-task-editor/backend/internal/storage/gen"
)

// seedFixture: a design task with approved revision and two build tasks.
func seedFixture(t *testing.T, status, savePath string) (*designFixture, *Dispatcher, []gen.Task) {
	fx := newDesignFixture(t)
	ctx := context.Background()
	dt := fx.task(t, fx.designWF)
	fx.revision(t, dt.ID, map[string]string{"spec.md": "# Spec\n", "mockups/a.html": "<p>hi</p>"})
	rev, _ := fx.q.GetLatestDesignRevision(ctx, dt.ID)
	var tasks []gen.Task
	var ids []string
	for _, n := range []string{"one", "two"} {
		b, err := fx.q.CreateTask(ctx, gen.CreateTaskParams{ID: uuid.NewString(), Title: "build-" + n, WorkflowID: fx.buildWF, RepoID: fx.repoID, Label: "ready", Attachments: "[]"})
		if err != nil {
			t.Fatal(err)
		}
		if err := fx.q.SetTaskDesignOrigin(ctx, gen.SetTaskDesignOriginParams{DesignTaskID: &dt.ID, DesignRevisionID: &rev.ID, ID: b.ID}); err != nil {
			t.Fatal(err)
		}
		b, _ = fx.q.GetTask(ctx, b.ID)
		tasks = append(tasks, b)
		ids = append(ids, `"`+b.ID+`"`)
	}
	if _, err := fx.q.CreateDesignApproval(ctx, gen.CreateDesignApprovalParams{ID: uuid.NewString(), TaskID: dt.ID, RevisionID: rev.ID,
		TargetWorkflowID: fx.buildWF, TargetLabel: "ready", CreatedTaskIds: "[" + strings.Join(ids, ",") + "]",
		SaveToRepo: 1, SavePath: savePath, SaveStatus: status, CreatedAt: "2024-01-01T00:00:00Z"}); err != nil {
		t.Fatal(err)
	}
	return fx, &Dispatcher{q: fx.q, db: fx.db.SQL()}, tasks
}

func setupWT(t *testing.T, fx *designFixture, d *Dispatcher, task gen.Task) string {
	repo, _ := fx.q.GetRepo(context.Background(), fx.repoID)
	res, err := d.worktreeSetup(task, repo, nil, "", "", slog.Default())(context.Background())
	if err != nil {
		t.Fatalf("worktreeSetup must not fail: %v", err)
	}
	return res.Path
}

func seedStatus(t *testing.T, fx *designFixture) (string, string) {
	var s, e string
	if err := fx.db.SQL().QueryRow(`SELECT save_status, save_error FROM design_approvals`).Scan(&s, &e); err != nil {
		t.Fatal(err)
	}
	return s, e
}

func TestDesignSeed_FirstTaskCommits(t *testing.T) {
	fx, d, tasks := seedFixture(t, "waiting_task", "docs/designs/x")
	wt := setupWT(t, fx, d, tasks[0])
	b, err := os.ReadFile(filepath.Join(wt, "docs/designs/x/spec.md"))
	if err != nil || string(b) != "# Spec\n" {
		t.Fatalf("spec not seeded: %v %q", err, b)
	}
	out, _ := exec.Command("git", "-C", wt, "log", "-1", "--format=%s").Output()
	if !strings.HasPrefix(string(out), "Add approved design:") {
		t.Errorf("commit subject = %q", out)
	}
	if s, _ := seedStatus(t, fx); s != "committed" {
		t.Errorf("status = %s", s)
	}
}

func TestDesignSeed_SecondTaskNoSeed(t *testing.T) {
	fx, d, tasks := seedFixture(t, "waiting_task", "docs/designs/x")
	wt := setupWT(t, fx, d, tasks[1])
	if _, err := os.Stat(filepath.Join(wt, "docs/designs/x/spec.md")); err == nil {
		t.Error("second task must not be seeded")
	}
	if s, _ := seedStatus(t, fx); s != "waiting_task" {
		t.Errorf("status = %s", s)
	}
}

func TestDesignSeed_OtherStatusNoSeed(t *testing.T) {
	fx, d, tasks := seedFixture(t, "pending", "docs/designs/x")
	wt := setupWT(t, fx, d, tasks[0])
	if _, err := os.Stat(filepath.Join(wt, "docs/designs/x/spec.md")); err == nil {
		t.Error("must not seed when status is not waiting_task")
	}
}

func TestDesignSeed_ConflictMarksFailed(t *testing.T) {
	// README.md is an existing non-design file; using it as the save dir fails.
	fx, d, tasks := seedFixture(t, "waiting_task", "README.md")
	setupWT(t, fx, d, tasks[0])
	s, e := seedStatus(t, fx)
	if s != "failed" || e == "" {
		t.Errorf("status=%s err=%q", s, e)
	}
}
