package agent

import (
	"context"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/myinisjap/agent-task-editor/backend/internal/storage/gen"
)

func notesOf(t *testing.T, q *gen.Queries, id string) string {
	t.Helper()
	task, err := q.GetTask(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	return task.AgentNotes
}

func TestWriteTaskNotes(t *testing.T) {
	_, q, _, parent, _ := setupCoordEnv(t)
	ctx := context.Background()
	set := func(s string) {
		if _, err := q.UpdateTaskNotes(ctx, gen.UpdateTaskNotesParams{AgentNotes: s, ID: parent.ID}); err != nil {
			t.Fatal(err)
		}
	}
	set("PLAN by planner")
	if err := writeTaskNotes(ctx, q, parent.ID, "stage two", true); err != nil {
		t.Fatal(err)
	}
	if got := notesOf(t, q, parent.ID); got != "PLAN by planner\n\nstage two" {
		t.Fatalf("append: %q", got)
	}
	// A note a person added mid-run survives.
	set("PLAN\n\ndo not touch billing")
	if err := writeTaskNotes(ctx, q, parent.ID, "stage two", true); err != nil {
		t.Fatal(err)
	}
	if got := notesOf(t, q, parent.ID); got != "PLAN\n\ndo not touch billing\n\nstage two" {
		t.Fatalf("mid-run: %q", got)
	}
	// Replace still replaces.
	if err := writeTaskNotes(ctx, q, parent.ID, "only", false); err != nil {
		t.Fatal(err)
	}
	if got := notesOf(t, q, parent.ID); got != "only" {
		t.Fatalf("replace: %q", got)
	}
	// Appending to empty notes has no leading blank lines.
	set("")
	if err := writeTaskNotes(ctx, q, parent.ID, "first", true); err != nil {
		t.Fatal(err)
	}
	if got := notesOf(t, q, parent.ID); got != "first" {
		t.Fatalf("empty append: %q", got)
	}
	// Fan-out style append appears exactly once.
	set("PLAN")
	if err := writeTaskNotes(ctx, q, parent.ID, "## Automated review (fan-out)\nok", true); err != nil {
		t.Fatal(err)
	}
	if got := notesOf(t, q, parent.ID); strings.Count(got, "PLAN") != 1 || strings.Count(got, "Automated review") != 1 {
		t.Fatalf("fan-out: %q", got)
	}
}

func TestCapAgentNotes(t *testing.T) {
	if got := capAgentNotes("small"); got != "small" {
		t.Fatal(got)
	}
	var b strings.Builder
	b.WriteString("THE PLAN\n")
	for i := 0; b.Len() < 200<<10; i++ {
		b.WriteString("line é世 filler\n")
	}
	b.WriteString("NEWEST NOTE")
	got := capAgentNotes(b.String())
	if len(got) > maxAgentNotesBytes || !utf8.ValidString(got) {
		t.Fatalf("len %d valid %v", len(got), utf8.ValidString(got))
	}
	if !strings.HasPrefix(got, "THE PLAN\n") || !strings.HasSuffix(got, "NEWEST NOTE") || !strings.Contains(got, "intermediate notes trimmed") {
		t.Fatal("head/tail/marker missing")
	}
	again := capAgentNotes(got + "\n\nmore stuff that pushes it over" + strings.Repeat("x", 10<<10))
	if len(again) > maxAgentNotesBytes || !strings.HasPrefix(again, "THE PLAN\n") {
		t.Fatal("re-cap broke invariants")
	}
}
