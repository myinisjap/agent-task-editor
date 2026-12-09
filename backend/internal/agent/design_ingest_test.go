package agent

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/myinisjap/agent-task-editor/backend/internal/storage/gen"
)

func TestIngestDesign(t *testing.T) {
	fx := newDesignFixture(t)
	ctx := context.Background()
	p := &Pool{db: fx.db.SQL(), q: fx.q}
	tk := fx.task(t, fx.designWF)
	out := t.TempDir()
	put := func(rel, c string) {
		if err := os.MkdirAll(filepath.Dir(filepath.Join(out, rel)), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(out, rel), []byte(c), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := fx.q.CreateAgentRun(ctx, gen.CreateAgentRunParams{ID: "run-1", TaskID: tk.ID}); err != nil {
		t.Fatal(err)
	}
	job := Job{RunID: "run-1"}
	job.Input.Task.ID = tk.ID
	job.Input.DesignOutDir = out
	dr := &DesignRun{BaseSHA: "abc"}

	put("spec.md", "# spec")
	put("tasks.yaml", "tasks:\n  - id: T1\n    title: a\n    description: d\n  - id: T2\n    title: b\n    description: d\n    depends_on: [T1]\n")
	rev, err := p.ingestDesign(ctx, job, dr, "sum")
	if err != nil {
		t.Fatal(err)
	}
	if rev.Number != 1 || rev.Summary != "sum" || rev.BaseSha != "abc" || rev.RunID == nil || *rev.RunID != "run-1" {
		t.Fatalf("%+v", rev)
	}
	arts, _ := fx.q.ListDesignArtifacts(ctx, rev.ID)
	if len(arts) != 2 {
		t.Fatalf("artifacts %d", len(arts))
	}
	var n int
	var deps string
	if err := fx.db.SQL().QueryRow(`SELECT COUNT(*), MAX(CASE WHEN ordinal=2 THEN depends_on END) FROM design_proposed_tasks WHERE revision_id=?`, rev.ID).Scan(&n, &deps); err != nil || n != 2 || deps != "[1]" {
		t.Fatalf("tasks %d %q %v", n, deps, err)
	}
	if rev2, err := p.ingestDesign(ctx, job, dr, "s2"); err != nil || rev2.Number != 2 {
		t.Fatalf("second: %+v %v", rev2, err)
	}

	// Bad output writes nothing.
	put("tasks.yaml", "tasks:\n  - id: T1\n    title: a\n    description: d\n    depends_on: [T1]\n")
	if _, err := p.ingestDesign(ctx, job, dr, "x"); err == nil || !strings.Contains(err.Error(), "itself") {
		t.Fatalf("err %v", err)
	}
	var cnt int
	_ = fx.db.SQL().QueryRow(`SELECT COUNT(*) FROM design_revisions WHERE task_id=?`, tk.ID).Scan(&cnt)
	if cnt != 2 {
		t.Fatalf("revisions %d", cnt)
	}
}
