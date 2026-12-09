package agent

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/myinisjap/agent-task-editor/backend/internal/storage/gen"
)

// addRun inserts a run with explicit status/notes and a strictly ordered
// created_at (age is seconds ago; larger = older).
func (fx *designFixture) addRun(t *testing.T, taskID, status string, notes *string, age int) string {
	t.Helper()
	id := uuid.NewString()
	if _, err := fx.q.CreateAgentRun(context.Background(), gen.CreateAgentRunParams{ID: id, TaskID: taskID}); err != nil {
		t.Fatal(err)
	}
	if _, err := fx.db.SQL().Exec(`UPDATE agent_runs SET status=?, notes=?, created_at=datetime('now', ?) WHERE id=?`,
		status, notes, fmt.Sprintf("-%d seconds", age), id); err != nil {
		t.Fatal(err)
	}
	return id
}

func TestLoadDesignPrevRejection(t *testing.T) {
	fx := newDesignFixture(t)
	d := &Dispatcher{q: fx.q}
	ctx := context.Background()
	rej := func(s string) *string { v := designIngestRejectedPrefix + s; return &v }
	other := "provider exploded"

	t.Run("none", func(t *testing.T) {
		tk := fx.task(t, fx.designWF)
		cur := fx.addRun(t, tk.ID, "running", nil, 0)
		if got := d.loadDesignPrevRejection(ctx, tk.ID, cur); got != "" {
			t.Fatalf("got %q", got)
		}
	})
	t.Run("rejected", func(t *testing.T) {
		tk := fx.task(t, fx.designWF)
		fx.addRun(t, tk.ID, "failed", rej(`tasks.yaml: task T1: repo "x" is not allowed`), 10)
		cur := fx.addRun(t, tk.ID, "running", nil, 0)
		if got := d.loadDesignPrevRejection(ctx, tk.ID, cur); got != `tasks.yaml: task T1: repo "x" is not allowed` {
			t.Fatalf("got %q", got)
		}
	})
	t.Run("interrupted skipped", func(t *testing.T) {
		tk := fx.task(t, fx.designWF)
		fx.addRun(t, tk.ID, "failed", rej("bad"), 20)
		fx.addRun(t, tk.ID, "interrupted", nil, 10)
		cur := fx.addRun(t, tk.ID, "running", nil, 0)
		if got := d.loadDesignPrevRejection(ctx, tk.ID, cur); got != "bad" {
			t.Fatalf("got %q", got)
		}
	})
	t.Run("previous succeeded", func(t *testing.T) {
		tk := fx.task(t, fx.designWF)
		fx.addRun(t, tk.ID, "failed", rej("old"), 20)
		fx.addRun(t, tk.ID, "completed", nil, 10)
		cur := fx.addRun(t, tk.ID, "running", nil, 0)
		if got := d.loadDesignPrevRejection(ctx, tk.ID, cur); got != "" {
			t.Fatalf("got %q", got)
		}
	})
	t.Run("other failure", func(t *testing.T) {
		tk := fx.task(t, fx.designWF)
		fx.addRun(t, tk.ID, "failed", &other, 10)
		cur := fx.addRun(t, tk.ID, "running", nil, 0)
		if got := d.loadDesignPrevRejection(ctx, tk.ID, cur); got != "" {
			t.Fatalf("got %q", got)
		}
	})
	t.Run("capped", func(t *testing.T) {
		tk := fx.task(t, fx.designWF)
		fx.addRun(t, tk.ID, "failed", rej(strings.Repeat("é", 5000)), 10)
		cur := fx.addRun(t, tk.ID, "running", nil, 0)
		got := d.loadDesignPrevRejection(ctx, tk.ID, cur)
		if !strings.HasSuffix(got, "…[truncated]") || len(got) > designPrevRejectionMaxBytes+len("…[truncated]") {
			t.Fatalf("len %d", len(got))
		}
	})
}
