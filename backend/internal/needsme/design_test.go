package needsme

import (
	"context"
	"os"
	"testing"

	"github.com/google/uuid"
	"github.com/myinisjap/agent-task-editor/backend/internal/storage"
	"github.com/myinisjap/agent-task-editor/backend/internal/storage/gen"
)

func designWF() WorkflowDef {
	return WorkflowDef{
		Labels: []gen.WorkflowLabel{
			{Name: "design", AgentIgnore: 0},
			{Name: "design-review", AgentIgnore: 1, DesignGate: 1},
			{Name: "parked", AgentIgnore: 1},
			{Name: "done", IsTerminal: 1},
		},
		Transitions: []gen.WorkflowTransition{
			{FromLabel: "design", ToLabel: "design-review", TriggerType: "agent"},
			{FromLabel: "design-review", ToLabel: "done", TriggerType: "human"},
			{FromLabel: "design-review", ToLabel: "design", TriggerType: "human"},
			{FromLabel: "parked", ToLabel: "design", TriggerType: "human"},
		},
	}
}

func TestClassify_DesignGateIsHumanGate(t *testing.T) {
	it, ok := Classify(gen.Task{Label: "design-review"}, nil, designWF(), nil, nil)
	if !ok || it.Reason != ReasonHumanGate {
		t.Fatalf("design gate: got (%+v, %v)", it, ok)
	}
	if _, ok := Classify(gen.Task{Label: "parked"}, nil, designWF(), nil, nil); ok {
		t.Fatal("plain agent_ignore label must not be a gate")
	}
	if !isDesignGate(designWF(), "design-review") || isDesignGate(designWF(), "parked") {
		t.Fatal("isDesignGate wrong")
	}
}

func TestCompute_DesignSummary(t *testing.T) {
	f, err := os.CreateTemp("", "nm-*.db")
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
	ctx := context.Background()
	if err := storage.SeedDefaultWorkflow(ctx, db); err != nil {
		t.Fatal(err)
	}
	if err := storage.SeedDesignWorkflow(ctx, db); err != nil {
		t.Fatal(err)
	}
	q := gen.New(db.SQL())
	wfs, _ := q.ListWorkflows(ctx)
	var wf string
	for _, w := range wfs {
		if w.Kind == "design" {
			wf = w.ID
		}
	}
	if wf == "" {
		t.Fatal("no design workflow seeded")
	}
	repo := uuid.NewString()
	if _, err := q.CreateRepo(ctx, gen.CreateRepoParams{ID: repo, Name: "r", Path: t.TempDir(), WorkflowID: &wf}); err != nil {
		t.Fatal(err)
	}
	tk, err := q.CreateTask(ctx, gen.CreateTaskParams{ID: uuid.NewString(), Title: "d", WorkflowID: wf, RepoID: repo, Label: "design-review"})
	if err != nil {
		t.Fatal(err)
	}
	// No revision yet: still a gate item, no summary.
	items, err := Compute(ctx, q)
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 1 || items[0].Reason != ReasonHumanGate || items[0].Design != nil {
		t.Fatalf("before revision: %+v", items)
	}
	rev, err := q.CreateDesignRevision(ctx, gen.CreateDesignRevisionParams{ID: uuid.NewString(), TaskID: tk.ID, Number: 1, Summary: "s", CreatedAt: "2025-01-01T00:00:00Z"})
	if err != nil {
		t.Fatal(err)
	}
	for p, k := range map[string]string{"a.md": "markdown", "b.md": "markdown", "m.html": "html", "s.png": "image", "n.txt": "text"} {
		if err := q.CreateDesignArtifact(ctx, gen.CreateDesignArtifactParams{ID: uuid.NewString(), RevisionID: rev.ID, Path: p, Kind: k, Content: []byte("x"), Size: 1, Sha256: "x"}); err != nil {
			t.Fatal(err)
		}
	}
	for i := int64(0); i < 3; i++ {
		if err := q.CreateDesignProposedTask(ctx, gen.CreateDesignProposedTaskParams{ID: uuid.NewString(), RevisionID: rev.ID, Ordinal: i, Title: "t", Type: "feature", RelatedRepoIds: "[]", DependsOn: "[]", FileScope: "[]", ArtifactRefs: "[]"}); err != nil {
			t.Fatal(err)
		}
	}
	items, err = Compute(ctx, q)
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 1 || items[0].Design == nil {
		t.Fatalf("items: %+v", items)
	}
	if d := *items[0].Design; d != (DesignSummary{Revision: 1, Docs: 2, Mockups: 2, ProposedTasks: 3}) {
		t.Fatalf("summary: %+v", d)
	}
}
