package distill

import (
	"context"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/myinisjap/agent-task-editor/backend/internal/storage"
	"github.com/myinisjap/agent-task-editor/backend/internal/storage/gen"
)

// Evidence kinds.
const (
	KindRejection      = "rejection"
	KindHumanReply     = "human_reply"
	KindReviewFeedback = "review_feedback"
	KindVerifyFailure  = "verify_failure"
	KindShouldHaveAsk  = "should_have_asked"
	KindCIFailure      = "ci_failure"
	KindReworkNotes    = "rework_notes"
)

// Evidence is one piece of what went wrong on a task. Text is untrusted.
type Evidence struct {
	TaskID string
	Title  string
	Kind   string
	Text   string
	At     time.Time
}

const (
	perSourceLimit    = 200
	minVerifyFailures = 2
	maxVerifyOutput   = 600
	maxCIText         = 800
	maxRunNotes       = 800
	maxCIEvidence     = 10
	maxReworkNotes    = 8
	ciMarker          = "GitHub Actions — failed checks"
)

// GatherEvidence collects a repo's evidence since a cutoff, human decisions
// first and then newest first, capped at MaxEvidence. Failed CI checks are
// paired with the notes of the run that handled them (ci_failure), and notes of
// runs that handled rework feedback appear as rework_notes (one per task). Moves made by the pr-feedback-sync and policy actors
// are not human decisions and never appear (the SQL excludes them).
func GatherEvidence(ctx context.Context, q *gen.Queries, repoID string, since time.Time) ([]Evidence, error) {
	s := storage.FormatTime(since)
	var out []Evidence

	rej, err := q.ListRepoRejectionNotes(ctx, gen.ListRepoRejectionNotesParams{RepoID: repoID, Since: s, MaxRows: perSourceLimit})
	if err != nil {
		return nil, err
	}
	for _, r := range rej {
		out = append(out, Evidence{TaskID: r.TaskID, Title: r.Title, Kind: KindRejection, Text: r.Note, At: r.CreatedAt})
	}

	replies, err := q.ListRepoHumanReplies(ctx, gen.ListRepoHumanRepliesParams{RepoID: repoID, Since: s, MaxRows: perSourceLimit})
	if err != nil {
		return nil, err
	}
	for _, r := range replies {
		text := r.Reply
		if q := strings.TrimSpace(r.Question); q != "" {
			text = "agent asked: " + q + " | human replied: " + r.Reply
		}
		at := time.Time{}
		if r.RepliedAt != nil {
			at = *r.RepliedAt
		}
		out = append(out, Evidence{TaskID: r.TaskID, Title: r.Title, Kind: KindHumanReply, Text: text, At: at})
	}

	// Feedback is copied onto later runs of the same task; keep one per text.
	// Rows are newest first. CI feedback is paired with the notes of the next
	// run of the task (the run that handled it); other feedback may also
	// yield one rework_notes item per task.
	fb, err := q.ListRepoRunFeedback(ctx, gen.ListRepoRunFeedbackParams{RepoID: repoID, Since: s, MaxRows: perSourceLimit})
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	ciIdx := map[string]int{} // dedupe key -> index in out
	ciCount := 0
	reworkTasks := map[string]bool{}
	reworkCount := 0
	for _, r := range fb {
		trimmed := strings.TrimSpace(r.Feedback)
		if i := strings.Index(trimmed, ciMarker); i >= 0 {
			pre := strings.TrimSpace(trimmed[:i])
			ci := strings.TrimSpace(trimmed[i:])
			if pre != "" {
				k := r.TaskID + "\x00" + pre
				if !seen[k] {
					seen[k] = true
					out = append(out, Evidence{TaskID: r.TaskID, Title: r.Title, Kind: KindReviewFeedback, Text: pre, At: r.CreatedAt})
				}
			}
			key := r.TaskID + "\x00ci\x00" + ci
			if idx, ok := ciIdx[key]; ok {
				// Older copy of the same feedback: fill in notes if still missing.
				if strings.TrimSpace(r.NextNotes) != "" && strings.HasSuffix(out[idx].Text, ciNoNotes) {
					out[idx].Text = ciText(ci, r.NextNotes)
				}
				continue
			}
			if ciCount >= maxCIEvidence {
				continue
			}
			ciCount++
			ciIdx[key] = len(out)
			out = append(out, Evidence{TaskID: r.TaskID, Title: r.Title, Kind: KindCIFailure, Text: ciText(ci, r.NextNotes), At: r.CreatedAt})
			continue
		}
		key := r.TaskID + "\x00" + trimmed
		if !seen[key] {
			seen[key] = true
			out = append(out, Evidence{TaskID: r.TaskID, Title: r.Title, Kind: KindReviewFeedback, Text: r.Feedback, At: r.CreatedAt})
		}
		if notes := strings.TrimSpace(r.NextNotes); notes != "" && !reworkTasks[r.TaskID] && reworkCount < maxReworkNotes {
			reworkTasks[r.TaskID] = true
			reworkCount++
			out = append(out, Evidence{TaskID: r.TaskID, Title: r.Title, Kind: KindReworkNotes, Text: "notes of the run that handled this feedback: " + tail(notes, maxRunNotes), At: r.CreatedAt})
		}
	}

	vf, err := q.ListRepoVerifyFailures(ctx, gen.ListRepoVerifyFailuresParams{RepoID: repoID, Since: s, MaxRows: perSourceLimit})
	if err != nil {
		return nil, err
	}
	counts := map[string]int{}
	for _, r := range vf {
		counts[r.TaskID]++
	}
	doneVerify := map[string]bool{}
	for _, r := range vf { // newest first: the latest failure represents the task
		if counts[r.TaskID] < minVerifyFailures || doneVerify[r.TaskID] {
			continue
		}
		doneVerify[r.TaskID] = true
		text := "verify command `" + r.Command + "` " + r.Status + " " + strconv.Itoa(counts[r.TaskID]) + " times; last output: " + tail(r.Output, maxVerifyOutput)
		out = append(out, Evidence{TaskID: r.TaskID, Title: r.Title, Kind: KindVerifyFailure, Text: text, At: r.CreatedAt})
	}

	sha, err := q.ListRepoShouldHaveAsked(ctx, gen.ListRepoShouldHaveAskedParams{RepoID: repoID, Since: s, MaxRows: perSourceLimit})
	if err != nil {
		return nil, err
	}
	for _, r := range sha {
		text := strings.TrimSpace(r.Note)
		if text == "" {
			text = "a person marked this task as one the autonomy policy should have asked about"
		}
		out = append(out, Evidence{TaskID: r.TaskID, Title: r.Title, Kind: KindShouldHaveAsk, Text: text, At: r.CreatedAt})
	}

	// Human decisions first, then failures, then rework notes; newest first
	// within a tier. The cap below can never crowd out a human item.
	sort.SliceStable(out, func(i, j int) bool {
		pi, pj := kindPriority(out[i].Kind), kindPriority(out[j].Kind)
		if pi != pj {
			return pi < pj
		}
		return out[i].At.After(out[j].At)
	})
	if len(out) > MaxEvidence {
		out = out[:MaxEvidence]
	}
	return out, nil
}

// tail returns the last n runes of s.
func tail(s string, n int) string {
	r := []rune(strings.TrimSpace(s))
	if len(r) <= n {
		return string(r)
	}
	return "…" + string(r[len(r)-n:])
}

const ciNoNotes = "fixer run notes: none"

func ciText(ci, notes string) string {
	n := ciNoNotes
	if strings.TrimSpace(notes) != "" {
		n = "fixer run notes: " + tail(notes, maxRunNotes)
	}
	return headTail(ci, maxCIText) + " | " + n
}

// headTail keeps the first ~250 runes (the check list) and the last
// remainder (where a log excerpt ends) of s, joined by "…".
func headTail(s string, n int) string {
	r := []rune(strings.TrimSpace(s))
	if len(r) <= n {
		return string(r)
	}
	head := 250
	if head > n/2 {
		head = n / 2
	}
	return string(r[:head]) + "…" + string(r[len(r)-(n-head):])
}

// kindPriority orders evidence for the cap: 0 human decisions, 1 failures, 2 rework notes.
func kindPriority(kind string) int {
	switch kind {
	case KindRejection, KindHumanReply, KindShouldHaveAsk:
		return 0
	case KindReworkNotes:
		return 2
	}
	return 1
}
