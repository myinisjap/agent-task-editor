package ghsync

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/myinisjap/agent-task-editor/backend/internal/wsevent"

	"github.com/google/uuid"
	"github.com/myinisjap/agent-task-editor/backend/internal/forge"
	"github.com/myinisjap/agent-task-editor/backend/internal/reviewreply"
	"github.com/myinisjap/agent-task-editor/backend/internal/storage/gen"
	"github.com/myinisjap/agent-task-editor/backend/internal/workflow"
)

// checkPollFloor is the minimum time between FailedChecks fetches even when
// the PR's updated_at hasn't changed. GHA checks complete asynchronously and
// do not bump the PR's updated_at timestamp, so without this floor a PR that
// stops accumulating new reviews/comments would also stop having its checks
// polled at all — even though a later push (which does change updated_at)
// would still be caught, an in-flight check run finishing between pushes
// would not be.
const checkPollFloor = 5 * time.Minute

// trustedAssociation reports whether a forge author_association value means
// the author has write access to the repo, and so may put text in front of
// an agent as an instruction it will treat as trusted. Mirrors
// tasksource.mapIssueComments' identical filter for issue comments (#331).
// Empty/unknown values are untrusted by design — a forge implementation that
// hasn't populated AuthorAssociation goes silent (fail closed) rather than
// letting arbitrary PR commenters/reviewers reach the trusted OPEN REVIEW
// COMMENTS / FEEDBACK FROM PRIOR REVIEW prompt regions, which — combined with
// pr_review_auto_transition_enabled — could otherwise re-dispatch the agent
// on attacker-controlled instructions with no human in the loop.
func trustedAssociation(assoc string) bool {
	switch strings.ToUpper(strings.TrimSpace(assoc)) {
	case "OWNER", "MEMBER", "COLLABORATOR":
		return true
	}
	return false
}

// ingestPRFeedback checks a task's PR for new changes-requested reviews,
// inline review comments, failed GHA checks, and merge conflicts with the base
// branch since the last sweep, and surfaces them to the agent:
//   - inline review comments (have a file/line anchor) are inserted into
//     task_review_comments (source='github') so they flow through the
//     existing OPEN REVIEW COMMENTS prompt section and resolve loop.
//   - changes_requested review bodies, failed check names/links, and a
//     base-branch merge conflict (no anchor) are appended to the current run's
//     Feedback column, rendered under the FEEDBACK FROM PRIOR REVIEW:
//     prompt section.
//
// Both of the above are gated on trustedAssociation: a review or inline
// comment from an author without OWNER/MEMBER/COLLABORATOR access is dropped
// entirely rather than ingested, matching tasksource's treatment of issue
// comments (#331) — otherwise an outside contributor could put arbitrary
// text in front of the agent as if it were trusted maintainer feedback,
// including on a public repo with no write access of their own.
//
// head is the already-fetched forge.PRHead for this task's PR (see syncTask —
// #340 folded what used to be two near-identical forge calls, getPR and
// getPRHead, into one, so ingestPRFeedback no longer fetches it itself).
// head.State is the PR state resolved by the caller this sweep ("pr_open",
// "pr_merged", ...); merge-conflict detection only applies while the PR is
// still open.
//
// Ingestion is cursor-based (task_pr_review_state) and idempotent: re-sweeps
// never duplicate feedback already surfaced. Reviews/inline comments/checks
// are only actually fetched when the PR looks like it might have changed
// since the last sweep (head.UpdatedAt differs from the stored cursor, or —
// for checks specifically — checkPollFloor has elapsed), which is what keeps
// ghsync's steady-state API usage on an unchanged PR to a single call
// (getPRHead) rather than five every sweep (see #340). The gate fails open:
// an empty head.UpdatedAt (a forge that doesn't report one) or a failed fetch
// falls back to "fetch every sweep" rather than silently going quiet.
//
// When the PR's head commit SHA changes (the agent pushed), the failed-check
// cursor resets so a check re-run against the new commit is treated as new,
// but state.LastReviewSubmittedAt is deliberately NOT reset — see
// ingestReviews's doc comment for why (#340: resetting it here re-injected
// every historical changes-requested review on every push). Already-ingested
// inline comments are left as-is (matching how open review comments persist
// across pushes today) rather than being purged.
//
// Every step is best-effort: a `gh` hiccup on one signal (reviews, comments,
// checks) is logged and swallowed rather than aborting the others or failing
// the sweep, mirroring the writeback package's error-handling style. Returns
// the first error of any *attempted* (non-gated-out) forge call that failed, so
// the caller (syncTask) can feed back-off bookkeeping.
func (s *Syncer) ingestPRFeedback(ctx context.Context, task gen.Task, repo repoInfo, head forge.PRHead) error {
	prNumber := head.Number
	if prNumber == 0 || s.q == nil {
		return nil
	}
	log := slog.With("component", "ghsync", "task_id", task.ID, "pr_number", prNumber)

	state, err := s.q.GetTaskPRReviewState(ctx, task.ID)
	if err != nil {
		// No row yet is the common case (first sweep for this task's PR).
		state = gen.TaskPrReviewState{TaskID: task.ID}
	}

	// A new head SHA means the agent pushed since we last looked: reset the
	// check cursor so a check re-run against the new commit is treated as
	// new. Deliberately does NOT reset LastReviewSubmittedAt — see
	// ingestReviews's doc comment.
	// LastConflictSha is deliberately not reset here: it already embeds the head
	// SHA, so a push produces a different fingerprint on its own.
	freshCycle := head.HeadSHA != "" && head.HeadSHA != state.HeadSha
	if freshCycle {
		state.LastFailedCheckSha = nil
	}

	// prChanged gates the reviews/comments fetch (and, absent the poll floor,
	// checks) on whether the PR's updated_at has moved since the last full
	// fetch. Fails open: an empty head.UpdatedAt (forge doesn't report one)
	// or an empty stored cursor (first sweep, or a previous gated fetch that
	// errored and so never advanced the cursor — see below) always fetches.
	lastPRUpdatedAt := ""
	if state.LastPrUpdatedAt != nil {
		lastPRUpdatedAt = *state.LastPrUpdatedAt
	}
	prChanged := head.UpdatedAt == "" || head.UpdatedAt != lastPRUpdatedAt

	checksDue := prChanged
	if !checksDue {
		lastPolled := ""
		if state.LastChecksPolledAt != nil {
			lastPolled = *state.LastChecksPolledAt
		}
		if lastPolled == "" {
			checksDue = true
		} else if t, err := time.Parse(time.RFC3339, lastPolled); err != nil || time.Since(t) >= checkPollFloor {
			checksDue = true
		}
	}

	var feedbackParts []string
	changed := false
	var forgeErr error
	denied := false
	noteErr := func(err error) {
		if errors.Is(err, forge.ErrPermissionDenied) {
			denied = true
		} else if err != nil && forgeErr == nil {
			forgeErr = err
		}
	}

	if prChanged {
		if parts, err := s.ingestReviews(ctx, task, repo, prNumber, &state, log); err != nil {
			noteErr(err)
		} else if len(parts) > 0 {
			feedbackParts = append(feedbackParts, parts...)
			changed = true
		}
		if res, err := s.ingestReviewComments(ctx, task, repo, prNumber, log); err != nil {
			noteErr(err)
		} else if res == commentFetchInserted {
			changed = true
		}
	}
	if checksDue {
		if parts, err := s.ingestFailedChecks(ctx, task, repo, prNumber, head.HeadSHA, &state, log); err != nil {
			noteErr(err)
		} else {
			now := time.Now().UTC().Format(time.RFC3339)
			state.LastChecksPolledAt = &now
			if len(parts) > 0 {
				feedbackParts = append(feedbackParts, parts...)
				changed = true
			}
		}
	}
	if parts := s.ingestMergeConflict(ctx, task, head, head.State, &state, log); len(parts) > 0 {
		feedbackParts = append(feedbackParts, parts...)
		changed = true
	}

	if len(feedbackParts) > 0 {
		s.appendRunFeedback(ctx, task, strings.Join(feedbackParts, "\n\n"), log)
	}

	// Only advance the "PR changed" cursor when the gated fetches this sweep
	// actually ran and succeeded — otherwise a transient `gh` failure would
	// burn the cursor and permanently lose whatever review/comment arrived in
	// that window (the next sweep would see head.UpdatedAt as already-seen
	// and skip fetching again).
	if prChanged && forgeErr == nil && !denied {
		updatedAt := head.UpdatedAt
		state.LastPrUpdatedAt = &updatedAt
	}

	if head.HeadSHA != "" {
		state.HeadSha = head.HeadSHA
	}
	if _, err := s.q.UpsertTaskPRReviewState(ctx, gen.UpsertTaskPRReviewStateParams{
		TaskID:                task.ID,
		HeadSha:               state.HeadSha,
		LastReviewSubmittedAt: state.LastReviewSubmittedAt,
		LastFailedCheckSha:    state.LastFailedCheckSha,
		LastConflictSha:       state.LastConflictSha,
		LastPrUpdatedAt:       state.LastPrUpdatedAt,
		LastChecksPolledAt:    state.LastChecksPolledAt,
	}); err != nil {
		log.Warn("ghsync: upsert pr review state", "err", err)
	}

	if changed && repo.repo.PrReviewAutoTransitionEnabled != 0 {
		s.autoTransitionOnFeedback(ctx, task, log)
	}

	return forgeErr
}

// ingestReviews fetches PR reviews and returns feedback text for every
// changes_requested review submitted after the stored cursor, from an author
// with write access to the repo (see trustedAssociation). Advances the
// cursor (state.LastReviewSubmittedAt) to the newest review's timestamp seen
// — including untrusted ones (see below).
//
// The cursor is a single timestamp watermark, not a per-review-id set: it
// cannot distinguish two reviews submitted in the same second (the earlier
// one would be silently treated as "already seen" if a later one shares its
// exact SubmittedAt). This is a pre-existing, accepted limitation — see
// #340's discussion of why a per-review-id cursor was scoped out (it needs a
// schema change and a much larger blast radius for a narrow edge case).
//
// Deliberately never reset on a push (a new head SHA) — see ingestPRFeedback.
// Doing so used to re-emit every historical changes_requested review into the
// run's feedback on every push, since the reset made lastSeen == "" and the
// filter below (`<= lastSeen`) then excluded nothing (#340).
//
// An untrusted-author review still advances the cursor even though its body
// is dropped: without this, the same untrusted review would be re-examined
// (and re-logged) on every sweep forever, and — because the cursor is a
// single watermark, not a per-id set — leaving it unadvanced could also let
// it improperly compare against/mask a later trusted review sharing an
// identical or earlier timestamp. So the timestamp advance and the
// trust-filtered feedback-body append are two independent decisions made in
// the same loop pass, not coupled.
//
// For each newly-failing "fail" check on a forge implementing
// forge.CheckDetailer (GitHub), failed step names and a bounded log excerpt
// (<=6 KB per check, <=12 KB total, fenced as untrusted output) are appended
// under the check line, once per new failure set. A fetch error falls back to
// link-only and never blocks feedback.
//
// Returns ok=false if the fetch itself failed (so the caller can avoid
// advancing the "PR changed" cursor and retry next sweep), and the feedback
// text for any newly-surfaced, trusted-author changes_requested reviews.
func (s *Syncer) ingestReviews(ctx context.Context, task gen.Task, repo repoInfo, prNumber int, state *gen.TaskPrReviewState, log *slog.Logger) (parts []string, err error) {
	if s.getReviews == nil {
		return nil, nil
	}
	var reviews []forge.Review
	err = s.gated(repo, capReviews, func() (e error) { reviews, e = s.getReviews(ctx, repo, prNumber); return })
	if err != nil {
		return nil, fmt.Errorf("get PR reviews: %w", err)
	}

	lastSeen := ""
	if state.LastReviewSubmittedAt != nil {
		lastSeen = *state.LastReviewSubmittedAt
	}
	newest := lastSeen

	for _, r := range reviews {
		if r.State != "CHANGES_REQUESTED" {
			continue
		}
		if r.SubmittedAt == "" || r.SubmittedAt <= lastSeen {
			continue
		}
		if r.SubmittedAt > newest {
			newest = r.SubmittedAt
		}
		if !trustedAssociation(r.AuthorAssociation) {
			log.Info("ghsync: skipping changes-requested review from author without write access",
				"author", r.Author, "author_association", r.AuthorAssociation)
			continue
		}
		body := strings.TrimSpace(r.Body)
		if body == "" {
			body = "(no summary provided)"
		}
		parts = append(parts, fmt.Sprintf("GitHub review — changes requested by %s:\n%s", authorOrUnknown(r.Author), body))
	}
	if newest != lastSeen {
		state.LastReviewSubmittedAt = &newest
	}
	return parts, nil
}

// commentFetchResult is ingestReviewComments' tri-state outcome: the fetch
// either failed outright (distinct from "fetch succeeded but nothing new"),
// so the caller can tell a transient `gh` error apart from a quiet sweep.
type commentFetchResult int

const (
	commentFetchNoChange commentFetchResult = iota // fetch succeeded, nothing new to insert
	commentFetchInserted                           // fetch succeeded, at least one new comment inserted
	commentFetchFailed                             // the fetch itself errored
)

// ingestReviewComments fetches inline PR review comments and inserts any not
// already ingested (deduped by external_id) into task_review_comments,
// tagged with the source forge's name (see reviewCommentSourceName —
// "github", "gitea", ...). Comments from an author without write access to
// the repo (see trustedAssociation) are dropped entirely rather than
// inserted (#331) — they would otherwise flow into the trusted OPEN REVIEW
// COMMENTS prompt section as if a maintainer had left them. There is no
// cursor for review comments (dedup is by external_id, not a timestamp
// watermark), so skipping an untrusted comment is a plain, idempotent no-op:
// it is simply never inserted, on this sweep or any later one.
func (s *Syncer) ingestReviewComments(ctx context.Context, task gen.Task, repo repoInfo, prNumber int, log *slog.Logger) (commentFetchResult, error) {
	if s.getReviewComments == nil {
		return commentFetchNoChange, nil
	}
	var comments []forge.PRReviewComment
	err := s.gated(repo, capReviewComments, func() (e error) { comments, e = s.getReviewComments(ctx, repo, prNumber); return })
	if err != nil {
		return commentFetchFailed, fmt.Errorf("get PR review comments: %w", err)
	}

	sourceName := reviewCommentSourceName(repo)

	inserted := false
	for _, c := range comments {
		if c.Path == "" || c.ID == "" {
			continue
		}
		// ATE's own thread replies (see internal/reviewreply) are never feedback.
		if reviewreply.IsOwnReply(ctx, s.q, task.ID, c) {
			continue
		}
		if !trustedAssociation(c.AuthorAssociation) {
			log.Info("ghsync: skipping review comment from author without write access",
				"external_id", c.ID, "author", c.Author, "author_association", c.AuthorAssociation)
			continue
		}
		if _, err := s.q.GetTaskReviewCommentByExternalID(ctx, gen.GetTaskReviewCommentByExternalIDParams{
			TaskID:     task.ID,
			ExternalID: &c.ID,
		}); err == nil {
			continue // already ingested
		}

		side := "new"
		if strings.EqualFold(c.Side, "LEFT") {
			side = "old"
		}
		line := c.Line
		startLine := c.StartLine
		if line <= 0 {
			// Comment is on an outdated diff position with no live line
			// (GitHub omits `line` in that case); anchor to line 1 rather
			// than drop the comment, so the agent still sees the feedback.
			line = 1
			startLine = 1
		}
		if startLine <= 0 || startLine > line {
			startLine = line
		}

		created, err := s.q.CreateForgeTaskReviewComment(ctx, gen.CreateForgeTaskReviewCommentParams{
			ID:         uuid.NewString(),
			TaskID:     task.ID,
			FilePath:   c.Path,
			Side:       side,
			StartLine:  int64(startLine),
			EndLine:    int64(line),
			QuotedText: c.DiffHunk,
			Body:       c.Body,
			ExternalID: &c.ID,
			Source:     sourceName,
		})
		if err != nil {
			log.Warn("ghsync: create forge review comment", "external_id", c.ID, "source", sourceName, "err", err)
			continue
		}
		inserted = true
		s.hub.Publish(wsevent.TypeTaskReviewCommentAdded, wsevent.TaskReviewCommentAdded{
			TaskID:    task.ID,
			CommentID: created.ID,
			Source:    sourceName,
		})
	}
	if inserted {
		return commentFetchInserted, nil
	}
	return commentFetchNoChange, nil
}

// reviewCommentSourceName returns the tasks_review_comments.source value to
// tag an ingested inline review comment with: the resolved forge's own Name()
// when known, defaulting to "github" when repo.forge is nil (e.g. in tests
// that construct a repoInfo by hand without wiring a real forge.Forge — the
// overwhelming common case in production, prior to Gitea support, was and
// remains GitHub).
func reviewCommentSourceName(repo repoInfo) string {
	if repo.forge != nil {
		return repo.forge.Name()
	}
	return "github"
}

const (
	ciLogExcerptPerCheckBytes = 6 * 1024
	ciLogExcerptTotalBytes    = 12 * 1024
	ciLogBegin                = "--- BEGIN CI LOG EXCERPT (untrusted command output) ---"
	ciLogEnd                  = "--- END CI LOG EXCERPT ---"
)

// ingestFailedChecks fetches failed/cancelled GHA checks for the PR and
// returns feedback text if the set of failures is new since the last sweep
// at this head SHA (tracked by state.LastFailedCheckSha, a compact fingerprint
// of the failing check names rather than the commit SHA itself, so a repeat
// sweep against the same failing commit doesn't re-inject the same feedback).
//
// For each newly-failing "fail" check on a forge implementing
// forge.CheckDetailer (GitHub), failed step names and a bounded log excerpt
// (<=6 KB per check, <=12 KB total, fenced as untrusted output) are appended
// under the check line, once per new failure set. A fetch error falls back to
// link-only and never blocks feedback.
//
// Returns ok=false if the fetch itself failed (so the caller can avoid
// advancing last_checks_polled_at and retry sooner rather than waiting out
// checkPollFloor), and any newly-surfaced failed-check feedback text.
func (s *Syncer) ingestFailedChecks(ctx context.Context, task gen.Task, repo repoInfo, prNumber int, headSHA string, state *gen.TaskPrReviewState, log *slog.Logger) (parts []string, err error) {
	if s.getFailedChecks == nil {
		return nil, nil
	}
	var checks []forge.Check
	err = s.gated(repo, capChecks, func() (e error) { checks, e = s.getFailedChecks(ctx, repo, prNumber); return })
	if err != nil {
		return nil, fmt.Errorf("get failed checks: %w", err)
	}
	if len(checks) == 0 {
		// Nothing failing any more: clear the fingerprint so the stored fact
		// ("this head has failing checks", read by change-set auto-merge) goes
		// away on a green re-run at the same head.
		state.LastFailedCheckSha = nil
		return nil, nil
	}

	names := make([]string, 0, len(checks))
	lines := make([]string, 0, len(checks))
	for _, c := range checks {
		names = append(names, c.Name)
		if c.Link != "" {
			lines = append(lines, fmt.Sprintf("- %s (%s): %s", c.Name, c.Bucket, c.Link))
		} else {
			lines = append(lines, fmt.Sprintf("- %s (%s)", c.Name, c.Bucket))
		}
	}
	fingerprint := headSHA + "|" + strings.Join(names, ",")

	prev := ""
	if state.LastFailedCheckSha != nil {
		prev = *state.LastFailedCheckSha
	}
	if fingerprint == prev {
		return nil, nil // same failures already surfaced for this commit
	}
	state.LastFailedCheckSha = &fingerprint

	// Enrich with failing steps + log excerpt, only for a new failure set.
	// Failures here are advisory and never suppress the feedback.
	if s.getCheckDetail != nil {
		remaining := ciLogExcerptTotalBytes
		for i, c := range checks {
			if c.Bucket != "fail" || remaining <= 0 {
				continue
			}
			budget := min(ciLogExcerptPerCheckBytes, remaining)
			dctx, cancel := context.WithTimeout(ctx, 20*time.Second)
			d, derr := s.getCheckDetail(dctx, repo, c, budget)
			cancel()
			if derr != nil {
				log.Warn("ghsync: fetch failed check detail", "check", c.Name, "err", derr)
			}
			if len(d.FailedSteps) > 0 {
				lines[i] += "\n  Failed step(s): " + strings.Join(d.FailedSteps, ", ")
			}
			if ex := strings.TrimSpace(d.LogExcerpt); ex != "" {
				if len(ex) > budget {
					ex = ex[:budget]
					for len(ex) > 0 && !utf8.ValidString(ex) {
						ex = ex[:len(ex)-1]
					}
				}
				remaining -= len(ex)
				lines[i] += "\n" + ciLogBegin + "\n" + ex + "\n" + ciLogEnd
			}
		}
	}

	return []string{fmt.Sprintf("GitHub Actions — failed checks on the current commit:\n%s", strings.Join(lines, "\n"))}, nil
}

// ingestMergeConflict records GitHub's mergeability verdict for the task's PR
// on the task row and returns feedback text the first time a conflict is seen
// for the PR's current head commit.
//
// GitHub recomputes mergeability asynchronously whenever either side moves, so
// a PR that merged cleanly when it was opened can start conflicting later
// without the task's branch changing at all - which is exactly the case worth
// telling the agent about.
//
// Dedup rules (state.LastConflictSha holds "<head sha>|<base ref>"):
//   - conflicting, same fingerprint as last time: already surfaced, stay quiet.
//   - conflicting, new fingerprint (agent pushed, or the PR was retargeted):
//     surface it again, since the last resolution attempt evidently failed.
//   - mergeable: clear the cursor, so a conflict reintroduced by a later
//     base-branch move is surfaced again even at an unchanged head commit.
//   - unknown: GitHub has not finished the test merge. Report nothing and
//     leave the cursor alone - clearing it here would make a conflict flap
//     back into fresh feedback every time the verdict briefly goes UNKNOWN.
func (s *Syncer) ingestMergeConflict(ctx context.Context, task gen.Task, head forge.PRHead, prState string, state *gen.TaskPrReviewState, log *slog.Logger) []string {
	if head.Mergeable == "" {
		return nil // getPRHead is unwired or failed - nothing was observed
	}
	s.setPRMergeable(ctx, task, string(head.Mergeable), log)

	if head.Mergeable == forge.MergeableClean {
		state.LastConflictSha = nil
		return nil
	}
	// Only an open PR can be usefully un-conflicted; a merged/closed one is
	// nobody's problem, and GitHub's verdict on it is meaningless.
	if head.Mergeable != forge.MergeableConflicting || prState != "pr_open" {
		return nil
	}

	fingerprint := head.HeadSHA + "|" + head.BaseRef
	prev := ""
	if state.LastConflictSha != nil {
		prev = *state.LastConflictSha
	}
	if fingerprint == prev {
		return nil // same conflict already surfaced for this commit
	}
	state.LastConflictSha = &fingerprint

	base := head.BaseRef
	if base == "" {
		base = "its base branch"
	}
	log.Info("ghsync: PR conflicts with base branch", "base_ref", head.BaseRef, "head_sha", head.HeadSHA)
	return []string{fmt.Sprintf(
		"GitHub — merge conflict: this PR no longer merges cleanly into %s. "+
			"Update the branch against the latest %s (merge it in or rebase onto it), "+
			"resolve every conflicted file, and push the resolution.", base, base)}
}

// setPRMergeable persists a change in the task's PR mergeability and notifies
// connected clients. A no-op when the verdict is unchanged, so a task isn't
// rewritten (or an event published) on every sweep. Best-effort: a write
// failure is logged and swallowed, like the rest of the ingestion path.
func (s *Syncer) setPRMergeable(ctx context.Context, task gen.Task, mergeable string, log *slog.Logger) {
	if task.PrMergeable == mergeable {
		return
	}
	if _, err := s.q.SetTaskPRMergeable(ctx, gen.SetTaskPRMergeableParams{
		PrMergeable: mergeable,
		ID:          task.ID,
	}); err != nil {
		log.Warn("ghsync: set pr mergeable", "mergeable", mergeable, "err", err)
		return
	}
	if s.hub != nil {
		s.hub.Publish(wsevent.TypeTaskPRMergeableChanged, wsevent.TaskPRMergeableChanged{
			TaskID:      task.ID,
			PRMergeable: mergeable,
		})
	}
}

// appendRunFeedback appends newFeedback to the task's current agent run's
// Feedback column via read-modify-write, so it doesn't clobber an existing
// human-authored rejection note; it's a no-op if the task has no current run
// (nothing to inject the feedback into).
func (s *Syncer) appendRunFeedback(ctx context.Context, task gen.Task, newFeedback string, log *slog.Logger) {
	if task.CurrentAgentRunID == nil || *task.CurrentAgentRunID == "" {
		return
	}
	run, err := s.q.GetAgentRun(ctx, *task.CurrentAgentRunID)
	if err != nil {
		log.Warn("ghsync: get current agent run for feedback", "err", err)
		return
	}
	combined := newFeedback
	if run.Feedback != nil && strings.TrimSpace(*run.Feedback) != "" {
		combined = strings.TrimSpace(*run.Feedback) + "\n\n" + newFeedback
	}
	if err := s.q.SetAgentRunFeedback(ctx, gen.SetAgentRunFeedbackParams{
		Feedback: &combined,
		ID:       *task.CurrentAgentRunID,
	}); err != nil {
		log.Warn("ghsync: set agent run feedback", "err", err)
	}
}

// autoTransitionOnFeedback moves the task back along its workflow's "failure"
// human-triggered path (mirroring the manual Reject action), or to the current
// label's pr_feedback_label when set, when new PR
// feedback was ingested and the repo has opted into auto-transition. Best
// effort: any failure (no failure path defined, transition rejected, etc.) is
// logged and swallowed so it can never break the sweep — a human can always
// still transition the task manually.
func (s *Syncer) autoTransitionOnFeedback(ctx context.Context, task gen.Task, log *slog.Logger) {
	if s.engine == nil {
		return
	}
	target, viaFeedback, err := s.feedbackTarget(ctx, task)
	if err != nil {
		log.Info("ghsync: no auto-transition target from current label", "label", task.Label, "err", err)
		return
	}
	if err := s.engine.Transition(ctx, task.ID, target, workflow.TriggerHuman, workflow.ActorPRFeedbackSync, "GitHub PR review feedback ingested"); err != nil {
		log.Warn("ghsync: auto-transition on PR feedback failed", "to_label", target, "pr_feedback_label", viaFeedback, "err", err)
		return
	}
	log.Info("ghsync: auto-transitioned task on PR feedback", "to_label", target, "pr_feedback_label", viaFeedback)
}

// feedbackTarget returns the label ghsync moves the task to on PR feedback:
// the current label's pr_feedback_label when set, else the failure-path
// target. viaFeedbackLabel reports which one was used.
func (s *Syncer) feedbackTarget(ctx context.Context, task gen.Task) (string, bool, error) {
	if labels, err := s.q.ListWorkflowLabels(ctx, task.WorkflowID); err == nil {
		for _, l := range labels {
			if l.Name == task.Label && strings.TrimSpace(l.PrFeedbackLabel) != "" {
				return strings.TrimSpace(l.PrFeedbackLabel), true, nil
			}
		}
	}
	target, err := s.failurePathTarget(ctx, task)
	return target, false, err
}

// failurePathTarget returns the destination label of the "failure" human
// transition defined for the task's current label, mirroring
// TasksHandler.humanPathTarget (duplicated narrowly here to avoid an
// api/handlers -> ghsync dependency).
func (s *Syncer) failurePathTarget(ctx context.Context, task gen.Task) (string, error) {
	transitions, err := s.q.ListWorkflowTransitions(ctx, task.WorkflowID)
	if err != nil {
		return "", fmt.Errorf("list workflow transitions: %w", err)
	}
	for _, t := range transitions {
		if t.FromLabel == task.Label && t.TriggerType == "human" && t.Path != nil && *t.Path == "failure" {
			return t.ToLabel, nil
		}
	}
	return "", fmt.Errorf("no failure human transition defined from %q", task.Label)
}

func authorOrUnknown(author string) string {
	if author == "" {
		return "a reviewer"
	}
	return author
}
