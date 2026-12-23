package agent

import (
	"context"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/myinisjap/agent-task-editor/backend/internal/storage/gen"
)

const (
	maxAgentNotesBytes   = 64 << 10
	agentNotesHeadBytes  = 24 << 10
	notesCASAttempts     = 5
	agentNotesTrimMarker = "\n\n[… %d bytes of intermediate notes trimmed to keep notes under 64 KiB …]\n\n"
)

// writeTaskNotes stores a run's notes on the task. Replace mode overwrites;
// append mode joins to the task's current notes (so notes from earlier stages
// and notes a person added during the run survive) with a compare-and-swap
// retry so concurrent writers are not lost. The result is capped.
func writeTaskNotes(ctx context.Context, q *gen.Queries, taskID, notes string, appendMode bool) error {
	if !appendMode {
		_, err := q.UpdateTaskNotes(ctx, gen.UpdateTaskNotesParams{AgentNotes: capAgentNotes(notes), ID: taskID})
		return err
	}
	for i := 0; i < notesCASAttempts; i++ {
		t, err := q.GetTask(ctx, taskID)
		if err != nil {
			return err
		}
		next := notes
		if strings.TrimSpace(t.AgentNotes) != "" {
			next = t.AgentNotes + "\n\n" + notes
		}
		ok, err := q.CompareAndSetTaskNotes(ctx, taskID, t.AgentNotes, capAgentNotes(next))
		if err != nil {
			return err
		}
		if ok {
			return nil
		}
	}
	return fmt.Errorf("append task notes: concurrent updates, gave up after %d attempts", notesCASAttempts)
}

// capAgentNotes bounds notes to maxAgentNotesBytes.
// Note: the head (oldest text) is kept because it holds the planner's plan,
// which later stages, outside_plan_scope and the cross-repo parent plan read
// from the start of the notes; the newest tail fills the remaining budget and
// the middle is dropped. Idempotent: re-capping keeps the same head.
func capAgentNotes(s string) string {
	if len(s) <= maxAgentNotesBytes {
		return s
	}
	marker := fmt.Sprintf(agentNotesTrimMarker, len(s))
	// Reserve room for a marker with a large byte count.
	budget := maxAgentNotesBytes - len(marker) - 16
	headLen := agentNotesHeadBytes
	tailLen := budget - headLen
	head := s[:headLen]
	for len(head) > 0 && !utf8.ValidString(head) {
		head = head[:len(head)-1]
	}
	if i := strings.LastIndex(head, "\n"); i > headLen/2 {
		head = head[:i]
	}
	tail := s[len(s)-tailLen:]
	for len(tail) > 0 && !utf8.ValidString(tail) {
		tail = tail[1:]
	}
	if i := strings.Index(tail, "\n"); i >= 0 && i < tailLen/2 {
		tail = tail[i+1:]
	}
	trimmed := len(s) - len(head) - len(tail)
	return head + fmt.Sprintf(agentNotesTrimMarker, trimmed) + tail
}
