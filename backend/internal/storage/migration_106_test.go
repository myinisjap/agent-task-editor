package storage

import (
	"context"
	"testing"

	"github.com/golang-migrate/migrate/v4"
	"github.com/golang-migrate/migrate/v4/database/sqlite3"
	"github.com/golang-migrate/migrate/v4/source/iofs"
	"github.com/google/uuid"
	"github.com/myinisjap/agent-task-editor/backend/internal/storage/gen"
)

type m106Env struct {
	db   *DB
	q    *gen.Queries
	wfID string
	repo string
}

func newM106Env(t *testing.T) *m106Env {
	t.Helper()
	db, err := Open(t.TempDir() + "/m106.db")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	ctx := context.Background()
	if err := SeedDefaultWorkflow(ctx, db); err != nil {
		t.Fatal(err)
	}
	q := gen.New(db.SQL())
	wfs, _ := q.ListWorkflows(ctx)
	repo, err := q.CreateRepo(ctx, gen.CreateRepoParams{ID: uuid.NewString(), Name: "r", Path: "/tmp/r-" + uuid.NewString(), WorkflowID: &wfs[0].ID})
	if err != nil {
		t.Fatal(err)
	}
	return &m106Env{db: db, q: q, wfID: wfs[0].ID, repo: repo.ID}
}

func (e *m106Env) task(t *testing.T) gen.Task {
	t.Helper()
	tk, err := e.q.CreateTask(context.Background(), gen.CreateTaskParams{ID: uuid.NewString(), Title: "t", WorkflowID: e.wfID, RepoID: e.repo, Label: "work"})
	if err != nil {
		t.Fatal(err)
	}
	return tk
}

func TestMigration106_Defaults(t *testing.T) {
	e := newM106Env(t)
	ctx := context.Background()
	wf, err := e.q.GetWorkflow(ctx, e.wfID)
	if err != nil {
		t.Fatal(err)
	}
	if wf.Kind != "build" || wf.DesignSavePath != "docs/designs/{slug}/" || wf.DesignTargetWorkflowID != nil || wf.DesignTargetLabel != nil {
		t.Fatalf("unexpected workflow defaults: %+v", wf)
	}
	labels, _ := e.q.ListWorkflowLabels(ctx, e.wfID)
	for _, l := range labels {
		if l.DesignGate != 0 {
			t.Fatalf("label %s design_gate = %d", l.Name, l.DesignGate)
		}
	}
	if _, err := e.q.UpdateWorkflowDesignSettings(ctx, gen.UpdateWorkflowDesignSettingsParams{ID: e.wfID, Kind: "bogus", DesignSavePath: "x"}); err == nil {
		t.Fatal("expected kind CHECK violation")
	}
	tk := e.task(t)
	if tk.DesignTaskID != nil || tk.DesignRevisionID != nil {
		t.Fatalf("tasks_full design columns should be NULL: %+v", tk)
	}
}

func TestMigration106_DesignContentAndFKs(t *testing.T) {
	e := newM106Env(t)
	ctx := context.Background()
	design, build := e.task(t), e.task(t)
	now := "2026-01-01T00:00:00Z"

	n, err := e.q.NextDesignRevisionNumber(ctx, design.ID)
	if err != nil || n != 1 {
		t.Fatalf("next number = %d, %v", n, err)
	}
	rev, err := e.q.CreateDesignRevision(ctx, gen.CreateDesignRevisionParams{ID: uuid.NewString(), TaskID: design.ID, Number: n, Summary: "s", CreatedAt: now})
	if err != nil {
		t.Fatal(err)
	}
	if n2, _ := e.q.NextDesignRevisionNumber(ctx, design.ID); n2 != 2 {
		t.Fatalf("next number after insert = %d", n2)
	}
	if _, err := e.q.CreateDesignRevision(ctx, gen.CreateDesignRevisionParams{ID: uuid.NewString(), TaskID: design.ID, Number: 1, CreatedAt: now}); err == nil {
		t.Fatal("duplicate (task, number) should fail")
	}
	if err := e.q.CreateDesignArtifact(ctx, gen.CreateDesignArtifactParams{ID: uuid.NewString(), RevisionID: rev.ID, Path: "spec.md", Kind: "markdown", Content: []byte("# hi"), Size: 4, Sha256: "abc"}); err != nil {
		t.Fatal(err)
	}
	arts, err := e.q.ListDesignArtifacts(ctx, rev.ID)
	if err != nil || len(arts) != 1 || arts[0].Path != "spec.md" {
		t.Fatalf("artifacts = %+v, %v", arts, err)
	}
	full, err := e.q.GetDesignArtifact(ctx, gen.GetDesignArtifactParams{RevisionID: rev.ID, Path: "spec.md"})
	if err != nil || string(full.Content) != "# hi" {
		t.Fatalf("artifact = %+v, %v", full, err)
	}
	// related_repo_ids defaults to '[]' when omitted.
	if _, err := e.db.SQL().Exec(`INSERT INTO design_proposed_tasks (id, revision_id, ordinal, title, description) VALUES ('p1', ?, 1, 't', 'd')`, rev.ID); err != nil {
		t.Fatal(err)
	}
	pts, err := e.q.ListDesignProposedTasks(ctx, rev.ID)
	if err != nil || len(pts) != 1 || pts[0].RelatedRepoIds != "[]" || pts[0].Type != "feature" {
		t.Fatalf("proposed tasks = %+v, %v", pts, err)
	}
	if _, err := e.q.CreateDesignApproval(ctx, gen.CreateDesignApprovalParams{ID: uuid.NewString(), TaskID: design.ID, RevisionID: rev.ID, ActorID: "u", TargetWorkflowID: e.wfID, TargetLabel: "work", CreatedTaskIds: "[]", SaveStatus: "none", CreatedAt: now}); err != nil {
		t.Fatal(err)
	}
	if a, err := e.q.GetDesignApprovalForTask(ctx, design.ID); err != nil || a.SaveStatus != "none" {
		t.Fatalf("approval = %+v, %v", a, err)
	}
	if got, err := e.q.GetLatestDesignRevision(ctx, design.ID); err != nil || got.ID != rev.ID {
		t.Fatalf("latest = %+v, %v", got, err)
	}

	// Reference: referenced task delete is RESTRICTed.
	if err := e.q.CreateDesignReference(ctx, gen.CreateDesignReferenceParams{TaskID: build.ID, ReferencedTaskID: design.ID, RevisionID: rev.ID, CreatedAt: now}); err != nil {
		t.Fatal(err)
	}
	if by, _ := e.q.ListDesignReferencedBy(ctx, design.ID); len(by) != 1 {
		t.Fatalf("referenced by = %d", len(by))
	}
	if _, err := e.db.SQL().Exec(`DELETE FROM tasks WHERE id = ?`, design.ID); err == nil {
		t.Fatal("deleting a referenced design task should be restricted")
	}
	if _, err := e.db.SQL().Exec(`DELETE FROM design_references`); err != nil {
		t.Fatal(err)
	}

	// design_task_id link and ON DELETE SET NULL.
	if err := e.q.SetTaskDesignOrigin(ctx, gen.SetTaskDesignOriginParams{DesignTaskID: &design.ID, DesignRevisionID: &rev.ID, ID: build.ID}); err != nil {
		t.Fatal(err)
	}
	if ts, err := e.q.ListTasksByDesignTask(ctx, &design.ID); err != nil || len(ts) != 1 || ts[0].ID != build.ID {
		t.Fatalf("by design task = %+v, %v", ts, err)
	}
	if _, err := e.db.SQL().Exec(`DELETE FROM tasks WHERE id = ?`, design.ID); err != nil {
		t.Fatal(err)
	}
	got, _ := e.q.GetTask(ctx, build.ID)
	if got.DesignTaskID != nil {
		t.Fatalf("design_task_id should be NULL after design task delete, got %v", *got.DesignTaskID)
	}
	for _, tbl := range []string{"design_revisions", "design_artifacts", "design_proposed_tasks", "design_approvals"} {
		var c int
		if err := e.db.SQL().QueryRow(`SELECT COUNT(*) FROM ` + tbl).Scan(&c); err != nil || c != 0 {
			t.Fatalf("%s should cascade to empty: %d %v", tbl, c, err)
		}
	}
}

func TestMigration106_DownStep(t *testing.T) {
	e := newM106Env(t)
	driver, err := sqlite3.WithInstance(e.db.SQL(), &sqlite3.Config{})
	if err != nil {
		t.Fatal(err)
	}
	src, err := iofs.New(migrationsFS, "migrations")
	if err != nil {
		t.Fatal(err)
	}
	m, err := migrate.NewWithInstance("iofs", src, "sqlite3", driver)
	if err != nil {
		t.Fatal(err)
	}
	if err := m.Migrate(105); err != nil {
		t.Fatalf("down to 105: %v", err)
	}
	var c int
	if err := e.db.SQL().QueryRow(`SELECT COUNT(*) FROM pragma_table_info('workflows') WHERE name IN ('kind','design_save_path')`).Scan(&c); err != nil || c != 0 {
		t.Fatalf("workflows columns remain: %d %v", c, err)
	}
	if err := e.db.SQL().QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE name LIKE 'design_%'`).Scan(&c); err != nil || c != 0 {
		t.Fatalf("design objects remain: %d %v", c, err)
	}
	if _, err := e.db.SQL().Exec(`SELECT * FROM tasks_full LIMIT 1`); err != nil {
		t.Fatalf("tasks_full broken after down: %v", err)
	}
	if err := m.Up(); err != nil {
		t.Fatalf("re-up: %v", err)
	}
}
