package tasksource

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"github.com/myinisjap/agent-task-editor/backend/internal/storage/gen"
)

type baseEnv struct {
	q   *gen.Queries
	im  *Importer
	src *fakeSource
	ctx context.Context
	sdb *sql.DB
}

func newBaseEnv(t *testing.T, policy string) *baseEnv {
	t.Helper()
	db := openTestDB(t)
	q := gen.New(db.SQL())
	seedRepoWithSync(t, q, policy, "", "", 0)
	src := &fakeSource{items: []ExternalTask{
		{Ref: "acme/widgets#1", Title: "Title", Body: "body", URL: "https://github.com/acme/widgets/issues/1", Labels: []string{"bug"}},
	}}
	im := New(db.SQL(), &recordingPub{}, time.Minute, src)
	e := &baseEnv{sdb: db.SQL(), q: q, im: im, src: src, ctx: context.Background()}
	im.Sweep(e.ctx)
	return e
}

func (e *baseEnv) task(t *testing.T) gen.Task { return getTaskByRef(t, e.q, "acme/widgets#1") }

func (e *baseEnv) edit(t *testing.T, title, desc string) {
	t.Helper()
	task := e.task(t)
	if _, err := e.q.UpdateTaskFromSource(e.ctx, gen.UpdateTaskFromSourceParams{ID: task.ID, Title: title, Description: desc, Type: task.Type}); err != nil {
		t.Fatal(err)
	}
}

func (e *baseEnv) sweep() []string {
	pub := &recordingPub{}
	e.im.hub = pub
	e.im.Sweep(e.ctx)
	return pub.events
}

func TestBaselineSetOnCreate(t *testing.T) {
	e := newBaseEnv(t, "gate")
	task := e.task(t)
	b, err := e.q.GetTaskSourceBaseline(e.ctx, task.ID)
	if err != nil || b.Title != task.Title || b.Description != task.Description || b.Type != task.Type {
		t.Fatalf("baseline = %+v, %v", b, err)
	}
}

func TestPersonEditSurvivesUnchangedSweeps(t *testing.T) {
	e := newBaseEnv(t, "gate")
	orig := e.task(t)
	e.edit(t, orig.Title, orig.Description+"\n\nQ: scope?\nA: only api")
	want := e.task(t).Description
	for i := 0; i < 2; i++ {
		if ev := e.sweep(); len(ev) != 0 {
			t.Errorf("sweep %d events = %v", i, ev)
		}
		if got := e.task(t).Description; got != want {
			t.Fatalf("description overwritten: %q", got)
		}
	}
}

func TestUntouchedTaskTakesIssueChange(t *testing.T) {
	e := newBaseEnv(t, "gate")
	e.src.items[0].Title = "New"
	if ev := e.sweep(); len(ev) != 1 {
		t.Errorf("events = %v", ev)
	}
	task := e.task(t)
	if task.Title != "New" {
		t.Errorf("title = %q", task.Title)
	}
	b, _ := e.q.GetTaskSourceBaseline(e.ctx, task.ID)
	if b.Title != "New" {
		t.Errorf("baseline not moved: %+v", b)
	}
	if ev := e.sweep(); len(ev) != 0 {
		t.Errorf("repeat events = %v", ev)
	}
}

func TestPerFieldTitleAppliesDescriptionKept(t *testing.T) {
	e := newBaseEnv(t, "gate")
	orig := e.task(t)
	e.edit(t, orig.Title, "edited desc")
	e.src.items[0].Title = "New"
	e.sweep()
	task := e.task(t)
	if task.Title != "New" || task.Description != "edited desc" {
		t.Errorf("task = %q / %q", task.Title, task.Description)
	}
	if _, err := e.q.GetTaskSourcePending(e.ctx, task.ID); err == nil {
		t.Error("nothing should be held")
	}
}

func TestConflictHeldApplyAndDiscard(t *testing.T) {
	for _, apply := range []bool{true, false} {
		e := newBaseEnv(t, "gate")
		orig := e.task(t)
		e.edit(t, orig.Title, "edited desc")
		e.src.items[0].Body = "new body"
		if ev := e.sweep(); len(ev) != 1 {
			t.Errorf("events = %v", ev)
		}
		task := e.task(t)
		if task.Description != "edited desc" {
			t.Fatalf("overwritten: %q", task.Description)
		}
		p, err := e.q.GetTaskSourcePending(e.ctx, task.ID)
		if err != nil || p.Description == "edited desc" || p.Title != orig.Title {
			t.Fatalf("pending = %+v, %v", p, err)
		}
		if ev := e.sweep(); len(ev) != 0 {
			t.Errorf("repeat events = %v", ev)
		}
		// Simulate the handler's apply/discard.
		if apply {
			_, _ = e.q.UpdateTaskFromSource(e.ctx, gen.UpdateTaskFromSourceParams{ID: task.ID, Title: p.Title, Description: p.Description, Type: p.Type})
			_, _ = e.q.DeleteTaskSourcePending(e.ctx, task.ID)
		} else {
			_, _ = e.q.DismissTaskSourcePending(e.ctx, task.ID)
		}
		_ = e.q.UpsertTaskSourceBaseline(e.ctx, gen.UpsertTaskSourceBaselineParams{TaskID: task.ID, Title: p.SourceTitle, Description: p.SourceDescription, Type: p.SourceType})
		if ev := e.sweep(); len(ev) != 0 {
			t.Errorf("apply=%v: post events = %v", apply, ev)
		}
		if _, err := e.q.GetTaskSourcePending(e.ctx, task.ID); err == nil {
			t.Errorf("apply=%v: re-held", apply)
		}
		// A later different issue edit is offered again.
		e.src.items[0].Body = "newer body"
		e.sweep()
		_, perr := e.q.GetTaskSourcePending(e.ctx, task.ID)
		if apply && (perr == nil || e.task(t).Description == p.Description) {
			t.Errorf("apply: newer edit should apply directly, pending err=%v", perr)
		}
		if !apply && perr != nil {
			t.Errorf("discard: newer edit not held: %v", perr)
		}
	}
}

func TestRuleChangeDoesNotOverwriteEdit(t *testing.T) {
	// Simulated: a rule change alters the shaped text without an issue change.
	// The shaped text differs from the baseline, so the same logic applies.
	tk := fields{"T", "edited", "feature"}
	s := fields{"T", "PREFIX body", "feature"}
	b := fields{"T", "body", "feature"}
	w, h, nb := decideSync(tk, s, &b, false)
	if w != nil || h == nil || h.description != "PREFIX body" || nb != nil {
		t.Errorf("edited: %v %v %v", w, h, nb)
	}
	tk.description = "body"
	w, h, nb = decideSync(tk, s, &b, false)
	if w == nil || w.description != "PREFIX body" || h != nil || nb == nil {
		t.Errorf("untouched: %v %v %v", w, h, nb)
	}
}

func TestPreUpgradeTasks(t *testing.T) {
	e := newBaseEnv(t, "gate")
	task := e.task(t)
	if _, err := e.sdb.ExecContext(e.ctx, "DELETE FROM task_source_baseline"); err != nil {
		t.Fatal(err)
	}
	if ev := e.sweep(); len(ev) != 0 {
		t.Errorf("events = %v", ev)
	}
	if _, err := e.q.GetTaskSourceBaseline(e.ctx, task.ID); err != nil {
		t.Errorf("baseline not recorded: %v", err)
	}

	if _, err := e.sdb.ExecContext(e.ctx, "DELETE FROM task_source_baseline"); err != nil {
		t.Fatal(err)
	}
	e.src.items[0].Title = "Changed"
	e.sweep()
	if got := e.task(t); got.Title != task.Title {
		t.Errorf("pre-upgrade task overwritten: %q", got.Title)
	}
	p, err := e.q.GetTaskSourcePending(e.ctx, task.ID)
	if err != nil || p.Title != "Changed" {
		t.Errorf("pending = %+v, %v", p, err)
	}
	if ev := e.sweep(); len(ev) != 0 {
		t.Errorf("repeat events = %v", ev)
	}
}

func TestAlwaysPolicyKeepsEdit(t *testing.T) {
	e := newBaseEnv(t, "always")
	orig := e.task(t)
	e.edit(t, orig.Title, "mine")
	e.src.items[0].Body = "upstream"
	e.sweep()
	if got := e.task(t).Description; got != "mine" {
		t.Errorf("overwritten: %q", got)
	}
	if _, err := e.q.GetTaskSourcePending(e.ctx, orig.ID); err != nil {
		t.Errorf("not held: %v", err)
	}
}

func TestNeverPolicyDoesNothing(t *testing.T) {
	e := newBaseEnv(t, "never")
	e.src.items[0].Title = "x"
	if ev := e.sweep(); len(ev) != 0 {
		t.Errorf("events = %v", ev)
	}
}

func TestDecideSyncTable(t *testing.T) {
	b := fields{"T", "D", "bug"}
	cases := []struct {
		name         string
		t, s         fields
		base         *fields
		approved     bool
		wantW, wantH bool
		wantBase     bool
	}{
		{"no baseline differs holds", fields{"T", "x", "bug"}, fields{"T", "D", "bug"}, nil, false, false, true, false},
		{"untouched applies", b, fields{"N", "D", "bug"}, &b, false, true, false, true},
		{"conflict holds", fields{"T", "x", "bug"}, fields{"T", "y", "bug"}, &b, false, false, true, false},
		{"converged", fields{"T", "y", "bug"}, fields{"T", "y", "bug"}, &b, false, false, false, true},
		{"approved holds", b, fields{"N", "D", "bug"}, &b, true, false, true, false},
		{"mixed", fields{"T", "x", "bug"}, fields{"N", "y", "bug"}, &b, false, true, true, false},
	}
	for _, c := range cases {
		w, h, nb := decideSync(c.t, c.s, c.base, c.approved)
		if (w != nil) != c.wantW || (h != nil) != c.wantH || (nb != nil) != c.wantBase {
			t.Errorf("%s: w=%v h=%v nb=%v", c.name, w, h, nb)
		}
	}
}
