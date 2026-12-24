package providers

import (
	"context"
	"math"
	"testing"

	"github.com/myinisjap/agent-task-editor/backend/internal/storage/gen"
)

func TestRepriceUnknownRuns(t *testing.T) {
	db := openTestDB(t)
	q := gen.New(db.SQL())
	ctx := context.Background()
	exec := func(s string, a ...any) {
		t.Helper()
		if _, err := db.SQL().Exec(s, a...); err != nil {
			t.Fatalf("%s: %v", s, err)
		}
	}
	exec(`INSERT INTO workflows (id, name) VALUES ('wf','wf')`)
	exec(`INSERT INTO repos (id, name, path, workflow_id) VALUES ('r','r','/x','wf')`)
	exec(`INSERT INTO tasks (id, title, workflow_id, repo_id, label) VALUES ('t','t','wf','r','work')`)
	run := func(id, model string, in, out int64, read, write any) {
		exec(`INSERT INTO agent_runs (id, task_id, status, cost_unknown, cost_model, input_tokens, output_tokens, cache_read_tokens, cache_write_tokens) VALUES (?, 't', 'completed', 1, ?, ?, ?, ?, ?)`, id, model, in, out, read, write)
	}
	run("split", "claude-sonnet-4-6", 3_000_000, 1_000_000, 1_000_000, 1_000_000) // 1M plain + read + write
	run("legacy", "claude-sonnet-4-6", 1_000_000, 0, nil, nil)
	run("nomodel", "", 1_000_000, 0, nil, nil)
	run("unpriced", "model-nope", 1_000_000, 0, nil, nil)

	n, err := RepriceUnknownRuns(ctx, q, DBPriceResolver{Q: q}, "t")
	if err != nil || n != 2 {
		t.Fatalf("n=%d err=%v, want 2", n, err)
	}
	get := func(id string) (float64, int64) {
		r, err := q.GetAgentRun(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		return r.CostUsd, r.CostUnknown
	}
	// split: 3 + 0.30 + 3.75 + 15 = 22.05
	if c, u := get("split"); math.Abs(c-22.05) > 1e-9 || u != 0 {
		t.Errorf("split = %v/%d, want 22.05/0", c, u)
	}
	// legacy: all input at the full rate = 3
	if c, u := get("legacy"); math.Abs(c-3) > 1e-9 || u != 0 {
		t.Errorf("legacy = %v/%d, want 3/0", c, u)
	}
	for _, id := range []string{"nomodel", "unpriced"} {
		if _, u := get(id); u != 1 {
			t.Errorf("%s must stay flagged", id)
		}
	}
	// A task filter that matches nothing reprices nothing.
	if n, _ := RepriceUnknownRuns(ctx, q, DBPriceResolver{Q: q}, "other"); n != 0 {
		t.Errorf("other task repriced %d", n)
	}
}
