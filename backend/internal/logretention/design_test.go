package logretention_test

import (
	"context"
	"fmt"
	"testing"

	"github.com/google/uuid"

	"github.com/myinisjap/agent-task-editor/backend/internal/design"
	"github.com/myinisjap/agent-task-editor/backend/internal/logretention"
	"github.com/myinisjap/agent-task-editor/backend/internal/storage"
	"github.com/myinisjap/agent-task-editor/backend/internal/storage/gen"
)

type designFixture struct {
	db     *storage.DB
	q      *gen.Queries
	wfID   string
	repoID string
}

func newDesignFixture(t *testing.T) *designFixture {
	t.Helper()
	db := openTestDB(t)
	q := gen.New(db.SQL())
	wfs, err := q.ListWorkflows(context.Background())
	if err != nil || len(wfs) == 0 {
		t.Fatalf("workflows: %v", err)
	}
	f := &designFixture{db: db, q: q, wfID: wfs[0].ID, repoID: uuid.NewString()}
	if _, err := q.CreateRepo(context.Background(), gen.CreateRepoParams{
		ID: f.repoID, Name: "r-" + f.repoID, Path: t.TempDir(), WorkflowID: &f.wfID,
	}); err != nil {
		t.Fatal(err)
	}
	return f
}

func (f *designFixture) task(t *testing.T) string {
	t.Helper()
	id := uuid.NewString()
	if _, err := f.q.CreateTask(context.Background(), gen.CreateTaskParams{
		ID: id, Title: "t", WorkflowID: f.wfID, RepoID: f.repoID, Label: "plan",
	}); err != nil {
		t.Fatal(err)
	}
	return id
}

// revisions creates n revisions (numbers 1..n) each with a.md + b.png and
// returns their ids indexed by number-1.
func (f *designFixture) revisions(t *testing.T, taskID string, n int) []string {
	t.Helper()
	ctx := context.Background()
	ids := make([]string, n)
	for i := 1; i <= n; i++ {
		id := uuid.NewString()
		ids[i-1] = id
		if _, err := f.q.CreateDesignRevision(ctx, gen.CreateDesignRevisionParams{
			ID: id, TaskID: taskID, Number: int64(i), TotalBytes: 30, CreatedAt: "2026-01-01T00:00:00Z",
		}); err != nil {
			t.Fatal(err)
		}
		for _, a := range []struct{ path, kind string }{{"a.md", "markdown"}, {"b.png", "image"}} {
			if err := f.q.CreateDesignArtifact(ctx, gen.CreateDesignArtifactParams{
				ID: uuid.NewString(), RevisionID: id, Path: a.path, Kind: a.kind,
				Content: []byte("0123456789"), Size: 10, Sha256: fmt.Sprint(i, a.path),
			}); err != nil {
				t.Fatal(err)
			}
		}
	}
	return ids
}

func (f *designFixture) count(t *testing.T, revID string) (total, markdown int) {
	t.Helper()
	row := f.db.SQL().QueryRow(`SELECT COUNT(*), COALESCE(SUM(kind='markdown'),0) FROM design_artifacts WHERE revision_id = ?`, revID)
	if err := row.Scan(&total, &markdown); err != nil {
		t.Fatal(err)
	}
	return
}

func (f *designFixture) pruner(keep int) *logretention.Pruner {
	return logretention.NewWithSettingsFunc(f.q, "", func() logretention.Settings { return logretention.Settings{DesignRevisionsKeep: keep} })
}

func TestRunOnce_DesignRevisions_PrunesOld(t *testing.T) {
	f := newDesignFixture(t)
	task := f.task(t)
	other := f.task(t)
	ids := f.revisions(t, task, 13)
	otherIDs := f.revisions(t, other, 3)

	// Days=0 and ArchiveRetentionDays=0: design pruning must still run.
	if err := f.pruner(10).RunOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	for i, id := range ids {
		total, md := f.count(t, id)
		if i < 3 {
			if total != 1 || md != 1 {
				t.Errorf("rev %d: want only markdown, got total=%d md=%d", i+1, total, md)
			}
			var bytes int64
			_ = f.db.SQL().QueryRow(`SELECT total_bytes FROM design_revisions WHERE id=?`, id).Scan(&bytes)
			if bytes != 10 {
				t.Errorf("rev %d total_bytes=%d want 10", i+1, bytes)
			}
		} else if total != 2 {
			t.Errorf("rev %d should be untouched, total=%d", i+1, total)
		}
	}
	for _, id := range otherIDs {
		if total, _ := f.count(t, id); total != 2 {
			t.Errorf("other task's revision pruned")
		}
	}

	// Idempotent.
	revs, arts, err := pruneCount(f, 10)
	if err != nil || revs != 0 || arts != 0 {
		t.Errorf("second run: %d %d %v", revs, arts, err)
	}
}

func pruneCount(f *designFixture, keep int) (int64, int64, error) {
	return design.PruneRevisions(context.Background(), f.q, keep, 50)
}

func TestRunOnce_DesignRevisions_Protected(t *testing.T) {
	f := newDesignFixture(t)
	ctx := context.Background()
	task := f.task(t)
	referrer := f.task(t)
	ids := f.revisions(t, task, 13)

	if _, err := f.db.SQL().ExecContext(ctx,
		`INSERT INTO design_approvals (id, task_id, revision_id, actor_id, target_workflow_id, target_label, created_task_ids, created_at)
		 VALUES (?, ?, ?, 'u', ?, 'plan', '[]', '2026-01-01T00:00:00Z')`,
		uuid.NewString(), task, ids[1], f.wfID); err != nil {
		t.Fatal(err)
	}
	if _, err := f.db.SQL().ExecContext(ctx,
		`INSERT INTO design_references (task_id, referenced_task_id, revision_id, created_at) VALUES (?, ?, ?, '2026-01-01T00:00:00Z')`,
		referrer, task, ids[2]); err != nil {
		t.Fatal(err)
	}
	if _, err := f.db.SQL().ExecContext(ctx,
		`UPDATE tasks SET design_revision_id = ? WHERE id = ?`, ids[0], referrer); err != nil {
		t.Fatal(err)
	}

	if err := f.pruner(10).RunOnce(ctx); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 3; i++ {
		if total, _ := f.count(t, ids[i]); total != 2 {
			t.Errorf("protected rev %d was pruned", i+1)
		}
	}
}

func TestRunOnce_DesignRevisions_ZeroDisables(t *testing.T) {
	f := newDesignFixture(t)
	ids := f.revisions(t, f.task(t), 13)
	if err := f.pruner(0).RunOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	if total, _ := f.count(t, ids[0]); total != 2 {
		t.Errorf("keep=0 should not prune")
	}
}
