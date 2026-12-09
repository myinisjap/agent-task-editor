package storage

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/myinisjap/agent-task-editor/backend/internal/storage/gen"
	"github.com/myinisjap/agent-task-editor/backend/internal/workflow"
)

func openSeedDB(t *testing.T) (*DB, context.Context) {
	t.Helper()
	db, err := Open(t.TempDir() + "/seed.db")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db, context.Background()
}

func validateSeeded(t *testing.T, ctx context.Context, q *gen.Queries, wf gen.Workflow) {
	t.Helper()
	labels, _ := q.ListWorkflowLabels(ctx, wf.ID)
	trs, _ := q.ListWorkflowTransitions(ctx, wf.ID)
	var target *workflow.DesignTarget
	if wf.DesignTargetWorkflowID != nil {
		tw, err := q.GetWorkflow(ctx, *wf.DesignTargetWorkflowID)
		if err != nil {
			t.Fatal(err)
		}
		tl, _ := q.ListWorkflowLabels(ctx, tw.ID)
		target = &workflow.DesignTarget{Kind: tw.Kind, Labels: tl}
	}
	if err := workflow.ValidateDesignWorkflow(wf.Kind, labels, trs, wf.DesignTargetWorkflowID, wf.DesignTargetLabel, target); err != nil {
		t.Fatalf("seeded design workflow invalid: %v", err)
	}
}

func TestSeedDesignWorkflow(t *testing.T) {
	db, ctx := openSeedDB(t)
	if err := SeedDefaultWorkflow(ctx, db); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		if err := SeedDesignWorkflow(ctx, db); err != nil {
			t.Fatal(err)
		}
	}
	q := gen.New(db.SQL())
	if n, _ := q.CountWorkflows(ctx); n != 2 {
		t.Fatalf("want 2 workflows, got %d", n)
	}
	wf, err := q.GetWorkflowByName(ctx, DesignWorkflowName)
	if err != nil {
		t.Fatal(err)
	}
	def, _ := q.GetWorkflowByName(ctx, "Default")
	if wf.Kind != "design" || wf.DesignSavePath != "docs/designs/{slug}/" {
		t.Errorf("kind/save path: %q %q", wf.Kind, wf.DesignSavePath)
	}
	if wf.DesignTargetWorkflowID == nil || *wf.DesignTargetWorkflowID != def.ID ||
		wf.DesignTargetLabel == nil || *wf.DesignTargetLabel != "work" {
		t.Errorf("target not Default/work: %v %v", wf.DesignTargetWorkflowID, wf.DesignTargetLabel)
	}
	labels, _ := q.ListWorkflowLabels(ctx, wf.ID)
	if len(labels) != 5 {
		t.Fatalf("want 5 labels, got %d", len(labels))
	}
	for _, l := range labels {
		wantGate := l.Name == "design-review"
		wantIgnore := l.Name == "idea" || l.Name == "design-review"
		if (l.DesignGate == 1) != wantGate || (l.AgentIgnore == 1) != wantIgnore || (l.IsTerminal == 1) != (l.Name == "approved") {
			t.Errorf("label %s flags wrong: %+v", l.Name, l)
		}
	}
	if trs, _ := q.ListWorkflowTransitions(ctx, wf.ID); len(trs) != 6 {
		t.Errorf("want 6 transitions, got %d", len(trs))
	}
	validateSeeded(t, ctx, q, wf)

	// Deleted stays deleted.
	if err := q.DeleteWorkflow(ctx, wf.ID); err != nil {
		t.Fatal(err)
	}
	if err := SeedDesignWorkflow(ctx, db); err != nil {
		t.Fatal(err)
	}
	if n, _ := q.CountWorkflows(ctx); n != 1 {
		t.Errorf("design workflow recreated after delete: %d workflows", n)
	}
}

func TestSeedDesignWorkflow_ExistingNameUntouched(t *testing.T) {
	db, ctx := openSeedDB(t)
	q := gen.New(db.SQL())
	if _, err := q.CreateWorkflow(ctx, gen.CreateWorkflowParams{ID: uuid.NewString(), Name: "Design"}); err != nil {
		t.Fatal(err)
	}
	if err := SeedDesignWorkflow(ctx, db); err != nil {
		t.Fatal(err)
	}
	wf, _ := q.GetWorkflowByName(ctx, "Design")
	if wf.Kind == "design" {
		t.Error("user workflow modified")
	}
	if labels, _ := q.ListWorkflowLabels(ctx, wf.ID); len(labels) != 0 {
		t.Error("labels added to user workflow")
	}
	if n, _ := q.HasSeedMarker(ctx, designSeedMarker); n == 0 {
		t.Error("marker not added")
	}
}

func TestSeedDesignWorkflow_NoDefaultFallsBack(t *testing.T) {
	db, ctx := openSeedDB(t)
	q := gen.New(db.SQL())
	if err := SeedDefaultWorkflow(ctx, db); err != nil {
		t.Fatal(err)
	}
	def, _ := q.GetWorkflowByName(ctx, "Default")
	if _, err := db.SQL().ExecContext(ctx, `UPDATE workflows SET name='Renamed' WHERE id=?`, def.ID); err != nil {
		t.Fatal(err)
	}
	if err := SeedDesignWorkflow(ctx, db); err != nil {
		t.Fatal(err)
	}
	wf, _ := q.GetWorkflowByName(ctx, DesignWorkflowName)
	if wf.DesignTargetWorkflowID == nil || *wf.DesignTargetWorkflowID != def.ID {
		t.Errorf("want fallback to renamed workflow, got %v", wf.DesignTargetWorkflowID)
	}
	validateSeeded(t, ctx, q, wf)
}

func TestSeedDesignWorkflow_NoTarget(t *testing.T) {
	db, ctx := openSeedDB(t)
	q := gen.New(db.SQL())
	if err := SeedDesignWorkflow(ctx, db); err != nil {
		t.Fatal(err)
	}
	wf, _ := q.GetWorkflowByName(ctx, DesignWorkflowName)
	if wf.DesignTargetWorkflowID != nil || wf.DesignTargetLabel != nil {
		t.Error("expected nil target")
	}
	validateSeeded(t, ctx, q, wf)
}
