// Package ghsync polls each task's forge (GitHub, or a self-hosted Gitea —
// see internal/forge) for PR/MR status updates on eligible tasks and pushes
// real-time updates to connected WebSocket clients.
package ghsync

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/myinisjap/agent-task-editor/backend/internal/wsevent"

	"github.com/myinisjap/agent-task-editor/backend/internal/agent"
	"github.com/myinisjap/agent-task-editor/backend/internal/automerge"
	"github.com/myinisjap/agent-task-editor/backend/internal/forge"
	"github.com/myinisjap/agent-task-editor/backend/internal/metrics"
	"github.com/myinisjap/agent-task-editor/backend/internal/storage/gen"
	"github.com/myinisjap/agent-task-editor/backend/internal/workflow"
	"github.com/myinisjap/agent-task-editor/backend/internal/writeback"
)

// Publisher is satisfied by *ws.Hub — it sends events to all connected clients.
type Publisher interface {
	Publish(eventType string, payload any)
}

// Syncer polls all eligible tasks on a fixed interval and refreshes their
// PR/MR state against whichever forge (GitHub, a self-hosted Gitea, ...)
// each repo's remote resolves to. Eligible tasks are those that:
//   - have a branch set
//   - are not archived
//   - are not in a terminal PR state ("pr_merged" or "pr_closed")
type Syncer struct {
	q        *gen.Queries
	hub      Publisher
	interval time.Duration
	wb       *writeback.Writeback
	// engine drives the optional auto-transition-on-feedback behavior (see
	// pr_review.go's autoTransitionOnFeedback). Nil disables auto-transition
	// entirely, which keeps tests and non-transition setups simple — mirrors
	// how wb being nil disables write-back.
	engine *workflow.Engine

	// OnForeignChildPRChange, when non-nil, is called (synchronously, after the
	// child's merge_status was updated) with the parent task id whenever a
	// foreign child's PR state changed (ADR 0041), so the parent's readiness is
	// re-evaluated. Injected because the agent package owns the coordinator
	// and its per-parent lock (cmd/server wires SubtaskCoordinator.ReevaluateParent).
	// Lock order: syncMu -> parent lock; the coordinator never takes syncMu.
	OnForeignChildPRChange func(ctx context.Context, parentID string)

	// getPRHead resolves the PR head (number, head SHA, base ref,
	// mergeability, normalised state, URL, and last-updated timestamp) for a
	// branch — the single per-task forge call each sweep makes, backing both
	// PR-state sync (syncTask) and PR review/GHA-status feedback ingestion
	// (see pr_review.go). Prior to #340 this was two near-identical forge
	// calls (getPR + getPRHead); folding them into one call per task per
	// sweep is what keeps ghsync's API usage bounded. In production (see
	// New), this is a thin dispatcher that calls PRHead on whichever
	// forge.Forge repoInfo.forge was resolved to (see resolveRepoInfo) —
	// GitHub via ghclient, a self-hosted Gitea via internal/forge/gitea, or
	// any other forge.Forge registered in the future. Kept as an overridable
	// field (rather than calling repo.forge inline at every call site) so
	// existing tests can keep injecting a fake without needing a real
	// forge.Forge or DB-backed repo row.
	//
	// getReviews, getReviewComments, getFailedChecks back the rest of PR
	// review/GHA-status feedback ingestion (see pr_review.go). Default to
	// dispatching to repoInfo.forge the same way getPRHead does; overridable
	// in tests.
	getPRHead         func(ctx context.Context, repo repoInfo, branch string) (forge.PRHead, error)
	getReviews        func(ctx context.Context, repo repoInfo, prNumber int) ([]forge.Review, error)
	getReviewComments func(ctx context.Context, repo repoInfo, prNumber int) ([]forge.PRReviewComment, error)
	getFailedChecks   func(ctx context.Context, repo repoInfo, prNumber int) ([]forge.Check, error)
	// getCheckDetail fetches failing-step names and a log excerpt for one
	// failed check. nil, or a forge without forge.CheckDetailer, means no
	// detail (link-only feedback).
	getCheckDetail func(ctx context.Context, repo repoInfo, c forge.Check, maxBytes int) (forge.CheckDetail, error)
	// getChecks returns every check on the PR head (auto-merge eligibility).
	getChecks func(ctx context.Context, repo repoInfo, prNumber int) ([]forge.Check, error)

	// backoff tracks, per repo, consecutive forge-call failures observed
	// during sweeps, so a rate-limited or otherwise-failing repo's effective
	// poll interval lengthens instead of hammering the forge identically
	// every sweep (see backoff.go). Guarded by backoffMu. nil-safe: every
	// accessor tolerates a nil map, since tests construct Syncer literals
	// directly, bypassing New.
	backoffMu sync.Mutex
	backoff   map[string]*repoBackoff
	// taskBackoff is the per-task analogue: a task whose own PR lookup keeps
	// failing (while its repo is healthy) waits out a growing delay without
	// delaying its neighbours. Guarded by backoffMu; nil-safe.
	taskBackoff map[string]*repoBackoff
	// capDenied: repo+capability -> retry time for 403s (see capability.go).
	// Guarded by backoffMu; nil-safe.
	capDenied map[string]time.Time

	// syncMu serializes syncTask between the polling sweep and
	// webhook-triggered refreshes so they never process one task concurrently.
	syncMu sync.Mutex
	// webhookMu guards lastWebhook and pending (see webhook.go).
	webhookMu   sync.Mutex
	lastWebhook time.Time
	pending     map[string]bool
	// debounce delays webhook-triggered refreshes (webhookDebounce in
	// production; zero in tests).
	debounce time.Duration
}

// New creates a Syncer that polls on the given interval. engine may be nil,
// which disables the optional auto-transition-on-PR-feedback behavior (per-
// repo opt-in via pr_review_auto_transition_enabled) while still ingesting
// and surfacing PR review/GHA feedback.
//
// Unlike an earlier version of this Syncer (which always called
// ghclient.GitHub directly, regardless of which forge actually owned a
// repo's remote), the getPRHead/getReviews/getReviewComments/
// getFailedChecks funcs wired here dispatch to repoInfo.forge — the
// forge.Forge resolveRepoInfo already resolves per repo via forge.ForRemote
// — so PR-state sync, review/comment ingestion, and failed-check ingestion
// all work against whichever forge.Forge implementation actually recognises
// a given repo's remote, not just GitHub.
func New(db *sql.DB, hub Publisher, interval time.Duration, engine *workflow.Engine) *Syncer {
	return &Syncer{
		capDenied: map[string]time.Time{},
		q:           gen.New(db),
		hub:         hub,
		interval:    interval,
		wb:          writeback.New(gen.New(db)),
		engine:      engine,
		debounce:    webhookDebounce,
		backoff:     map[string]*repoBackoff{},
		taskBackoff: map[string]*repoBackoff{},
		getPRHead: func(ctx context.Context, repo repoInfo, branch string) (forge.PRHead, error) {
			return repo.forge.PRHead(ctx, repo.ghName, branch)
		},
		getReviews: func(ctx context.Context, repo repoInfo, prNumber int) ([]forge.Review, error) {
			return repo.forge.PRReviews(ctx, repo.ghName, prNumber)
		},
		getReviewComments: func(ctx context.Context, repo repoInfo, prNumber int) ([]forge.PRReviewComment, error) {
			return repo.forge.PRReviewComments(ctx, repo.ghName, prNumber)
		},
		getFailedChecks: func(ctx context.Context, repo repoInfo, prNumber int) ([]forge.Check, error) {
			return repo.forge.FailedChecks(ctx, repo.ghName, prNumber)
		},
		getCheckDetail: func(ctx context.Context, repo repoInfo, c forge.Check, maxBytes int) (forge.CheckDetail, error) {
			if repo.forge == nil {
				return forge.CheckDetail{}, nil
			}
			d, ok := repo.forge.(forge.CheckDetailer)
			if !ok {
				return forge.CheckDetail{}, nil
			}
			return d.FailedCheckDetail(ctx, repo.ghName, c, maxBytes)
		},
		getChecks: func(ctx context.Context, repo repoInfo, prNumber int) ([]forge.Check, error) {
			return repo.forge.PRChecks(ctx, repo.ghName, prNumber)
		},
	}
}

// Run sweeps on the configured interval until ctx is cancelled.
func (s *Syncer) Run(ctx context.Context) {
	ticker := time.NewTicker(s.interval)
	defer ticker.Stop()
	var lastSweep time.Time
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			// While webhooks are arriving, polling is only the fallback for
			// missed deliveries, so sweep at a longer interval.
			now := time.Now()
			if s.webhookRecent(now) && now.Sub(lastSweep) < webhookFallbackFactor*s.interval {
				continue
			}
			lastSweep = now
			s.sweep(ctx)
		}
	}
}

// sweep iterates all tasks and refreshes PR/MR state for eligible ones,
// against whichever forge (GitHub, a self-hosted Gitea, ...) each task's repo
// resolves to.
func (s *Syncer) sweep(ctx context.Context) {
	start := time.Now()
	defer func() { metrics.GhsyncSweepDurationSeconds.Observe(time.Since(start).Seconds()) }()

	log := slog.With("component", "ghsync")
	log.Info("ghsync: sweep start")
	// Only tasks worth polling: branch-bearing, not archived, and not already in
	// a terminal PR state (pr_merged/pr_closed). Filtering in SQL keeps the number
	// of forge API calls per sweep bounded by open work rather than the whole
	// table, so tasks that never get a PR (or whose PR closed unmerged) aren't
	// polled forever as the task table grows.
	tasks, err := s.q.ListGhSyncEligibleTasks(ctx)
	if err != nil {
		log.Warn("ghsync: list tasks failed", "err", err)
		return
	}

	// Build a per-repo cache of resolved repo info to avoid repeated DB queries.
	// Group tasks by repo, keeping first-seen repo order and the per-repo
	// newest-first order from the query.
	var repoOrder []string
	byRepo := map[string][]gen.Task{}
	eligible := make(map[string]bool, len(tasks))
	for _, task := range tasks {
		eligible[task.ID] = true
		if _, seen := byRepo[task.RepoID]; !seen {
			repoOrder = append(repoOrder, task.RepoID)
		}
		byRepo[task.RepoID] = append(byRepo[task.RepoID], task)
	}
	s.pruneTaskBackoff(eligible)

	now := time.Now()
	backedOffRepos := 0
	checked := 0
	skippedBackoff := 0
	skippedTaskBackoff := 0

	for _, repoID := range repoOrder {
		repoTasks := byRepo[repoID]
		info := s.resolveRepoInfo(ctx, repoID)
		if info.ghName == "" {
			continue // no registered forge recognises this repo's remote
		}

		// The repo's back-off is decided once, before any of its tasks run, so
		// a failure inside this sweep can never hide the repo's other tasks.
		if s.backoffActive(repoID, now) {
			backedOffRepos++
			skippedBackoff += len(repoTasks)
			failures, remaining := s.backoffStatus(repoID, now)
			log.Info("ghsync: repo in error backoff, skipping this sweep",
				"repo_id", repoID, "consecutive_failures", failures, "retry_in", remaining)
			continue
		}

		attempted, succeeded := 0, 0
		var repoErr error
		var repoKind forge.RepoWideKind
		var repoRetryAt time.Time
		var repoErrTask gen.Task
		for _, task := range repoTasks {
			if ctx.Err() != nil {
				return // shutdown: record nothing
			}
			if s.taskBackoffActive(task.ID, now) {
				skippedTaskBackoff++
				continue
			}
			attempted++
			checked++
			s.syncMu.Lock()
			err := s.syncTask(ctx, task, info)
			s.syncMu.Unlock()
			if err == nil {
				succeeded++
				s.clearTaskBackoff(task.ID)
				continue
			}
			if ctx.Err() != nil {
				return // cancelled mid-call: not a forge failure
			}
			if kind, retryAt := forge.ClassifyRepoWide(err); kind != "" {
				repoErr, repoKind, repoRetryAt, repoErrTask = err, kind, retryAt, task
				break // repo-wide: stop this repo only
			}
			s.recordTaskFailure(task.ID, now)
			n, wait := s.taskBackoffStatus(task.ID, now)
			log.Warn("ghsync: PR check failed for task",
				"repo_id", repoID, "task_id", task.ID, "branch", task.Branch, "pr", task.PrUrl,
				"reason", err, "consecutive_failures", n, "retry_in", wait)
		}

		// One result per repo.
		switch {
		case repoErr != nil:
			s.recordRepoFailure(repoID, now, repoRetryAt)
			_, wait := s.backoffStatus(repoID, now)
			log.Warn("ghsync: repo-wide forge error, stopping repo for this sweep",
				"repo_id", repoID, "task_id", repoErrTask.ID, "pr", repoErrTask.PrUrl,
				"kind", repoKind, "reason", repoErr, "retry_in", wait)
		case attempted > 0 && succeeded == 0:
			s.recordRepoFailure(repoID, now, time.Time{})
		case succeeded > 0:
			s.recordForgeSuccess(repoID)
		}
	}

	metrics.GhsyncReposBackedOff.Set(float64(backedOffRepos))
	s.retryMergeCleanups(ctx)
	log.Info("ghsync: sweep done", "total_tasks", len(tasks), "checked", checked,
		"skipped_backoff", skippedBackoff, "skipped_task_backoff", skippedTaskBackoff)
}

// repoInfo holds the resolved details for a task's repo needed during a sweep.
type repoInfo struct {
	ghName string   // canonical repo name (e.g. "org/repo"); empty means no supported forge recognised the remote
	path   string   // local filesystem path to the repo's main clone
	repo   gen.Repo // full repo row, needed by the writeback hooks (e.g. IssueWritebackEnabled)
	// forge is the forge.Forge implementation that recognised this repo's
	// remote URL (resolved once per repo per sweep via forge.ForRemote),
	// used by the getPR/getPRHead/getReviews/getReviewComments/
	// getFailedChecks dispatch funcs wired up in New. Nil in repoInfo zero
	// values and in tests that construct a repoInfo by hand without setting
	// it (those tests instead inject fixed getPR/etc. closures that ignore
	// this field entirely).
	forge forge.Forge
}

// resolveRepoInfo fetches the repo from DB and extracts its forge-name and
// forge.Forge implementation (via forge.ForRemote) plus local path. ghName
// is "" if the repo has no remote URL or no registered forge recognises it.
func (s *Syncer) resolveRepoInfo(ctx context.Context, repoID string) repoInfo {
	log := slog.With("component", "ghsync", "repo_id", repoID)
	repo, err := s.q.GetRepo(ctx, repoID)
	if err != nil {
		log.Warn("ghsync: get repo", "err", err)
		return repoInfo{}
	}
	if repo.RemoteUrl == nil || *repo.RemoteUrl == "" {
		return repoInfo{}
	}
	f, name, ok := forge.ForRemote(*repo.RemoteUrl)
	if !ok {
		return repoInfo{}
	}
	return repoInfo{ghName: name, path: repo.Path, repo: repo, forge: f}
}

// syncTask checks the PR state for a single task and updates it if changed.
// It also, independently of whether the state changed, ingests any new PR
// review feedback / failed GHA checks / base-branch merge conflicts for tasks
// with an open PR (see ingestPRFeedback in pr_review.go) — a task can sit on
// "pr_open" across many sweeps while new reviews/comments/check runs keep
// arriving and the base branch keeps moving underneath it.
//
// Makes exactly one forge call for PR state (getPRHead) — prior to #340 this
// was two near-identical calls (getPR + getPRHead); see the getPRHead field's
// doc comment.
//
// Returns the first forge error (wrapped with the failing operation) if the
// getPRHead call or any forge call inside ingestPRFeedback / auto-merge
// failed, so the caller can classify it and feed back-off bookkeeping (see
// backoff.go); nil otherwise. The remaining steps still run after a
// feedback/auto-merge error. A permission-denied (403) error from the
// follow-up calls is scoped to a capability: it is recorded per repo (see
// capability.go) and not returned, so it neither backs off the repo nor the
// task. A 403 from getPRHead is still returned and stays repo-wide.
// feedback/auto-merge error. The caller logs the error; syncTask does not.
func (s *Syncer) syncTask(ctx context.Context, task gen.Task, repo repoInfo) error {
	log := slog.With("component", "ghsync", "task_id", task.ID)
	head, err := s.getPRHead(ctx, repo, task.Branch)
	if err != nil {
		return fmt.Errorf("get PR head (branch %s): %w", task.Branch, err)
	}
	var firstErr error

	if head.Number != 0 {
		if err := s.ingestPRFeedback(ctx, task, repo, head); err != nil {
			firstErr = err
		}
	}

	if head.Number != 0 && head.State == "pr_open" {
		decision, amErr := s.reconcileAutoMerge(ctx, task, repo, head)
		if amErr != nil {
			if firstErr == nil && !errors.Is(amErr, forge.ErrPermissionDenied) {
				firstErr = amErr
			}
		} else {
			s.routeTerminalPRToFixer(ctx, task, repo, head, decision)
		}
	}

	state := head.State
	if state == task.GitState {
		return firstErr // no git-state change — nothing further to do
	}

	// Persist the new state, and the PR URL when the live query surfaced one.
	// Keep any previously stored URL if it didn't (e.g. state regressed to a
	// plain "pushed" branch), so we never blank out a valid link.
	storeURL := head.URL
	if storeURL == "" {
		storeURL = task.PrUrl
	}
	updated, err := s.q.SetTaskPR(ctx, gen.SetTaskPRParams{
		GitState: state,
		PrUrl:    storeURL,
		ID:       task.ID,
	})
	if err != nil {
		log.Warn("ghsync: update git state", "err", err)
		return firstErr
	}

	log.Info("ghsync: git state updated", "old_state", task.GitState, "new_state", state)

	s.hub.Publish(wsevent.TypeTaskGitStateChanged, wsevent.TaskGitStateChanged{
		TaskID:   task.ID,
		GitState: state,
		PRURL:    storeURL,
	})

	// A foreign subtask (ADR 0041) mirrors its PR state into merge_status.
	s.syncForeignChildMergeStatus(ctx, updated, log)

	// Status write-back to the source GitHub issue (opt-in per repo, no-op if
	// the task wasn't imported or the repo doesn't have it enabled). Both
	// hooks are idempotent via task-row flags, so it's safe to call them
	// unconditionally on every state change rather than only on the specific
	// transition that first satisfies their condition.
	if s.wb != nil {
		s.wb.OnPROpened(ctx, updated, repo.repo)
		s.wb.OnPRMerged(ctx, updated, repo.repo)
	}

	// Once GitHub confirms the PR is merged, the branch's work is preserved
	// upstream and is no longer needed locally — clean it up. Closed-without-
	// merge PRs are left alone so a human can still inspect/reopen the branch.
	if state == "pr_merged" || state == "pr_closed" {
		// The branch's work is upstream (or abandoned), so pending/failed
		// push and PR side effects can never be needed; drop them so they
		// don't linger in the Inbox. Write-back effects are left alone.
		if _, err := s.q.DeleteTaskAutoMerge(ctx, task.ID); err != nil {
			log.Warn("ghsync: clear auto-merge state", "err", err)
		}
		if n, err := s.q.DeleteMootTaskSideEffects(ctx, task.ID); err != nil {
			log.Warn("ghsync: clear moot side effects", "err", err)
		} else if n > 0 {
			s.hub.Publish(wsevent.TypeTaskUpdated, wsevent.TaskUpdated{ID: task.ID})
		}
	}
	if state == "pr_merged" {
		// Record the durable intent first, then try. A live run, a dirty
		// worktree or unpushed commits defer the cleanup; retryMergeCleanups
		// (end of every sweep) picks it up later.
		if err := s.q.MarkTaskMergeCleanupPending(ctx, gen.MarkTaskMergeCleanupPendingParams{MergedHeadSha: head.HeadSHA, ID: task.ID}); err != nil {
			log.Warn("ghsync: mark merge cleanup pending", "err", err)
		}
		s.tryMergedCleanup(ctx, task.ID, repo.path, head.HeadSHA)
		s.finishMergedTask(ctx, updated, log)
	}
	return firstErr
}

// funcSource adapts the Syncer's overridable forge getters to automerge.Source.
type funcSource struct {
	s    *Syncer
	repo repoInfo
}

func (f funcSource) PRChecks(ctx context.Context, n int) ([]forge.Check, error) {
	var out []forge.Check
	err := f.s.gated(f.repo, capChecks, func() (e error) { out, e = f.s.getChecks(ctx, f.repo, n); return })
	return out, err
}

func (f funcSource) PRReviews(ctx context.Context, n int) ([]forge.Review, error) {
	var out []forge.Review
	err := f.s.gated(f.repo, capReviews, func() (e error) { out, e = f.s.getReviews(ctx, f.repo, n); return })
	return out, err
}

// reconcileAutoMerge evaluates the repo's opt-in auto-merge policy for a task
// whose PR is open and, when eligible, queues the merge through the workflow
// engine's side-effect outbox. It runs on every PR refresh (polling sweep and
// webhook alike), never in a loop of its own. A no-op for repos with
// auto_merge_mode off. Returns an error if a forge call failed (for backoff).
func (s *Syncer) reconcileAutoMerge(ctx context.Context, task gen.Task, repo repoInfo, head forge.PRHead) (automerge.Decision, error) {
	if s.q == nil || s.getChecks == nil || s.getReviews == nil {
		return automerge.Decision{}, nil
	}
	if automerge.Mode(repo.repo) != automerge.ModeWhenGreen {
		// Off: drop any stale verdict left from when it was on.
		if _, err := s.q.DeleteTaskAutoMerge(ctx, task.ID); err != nil {
			slog.Warn("ghsync: clear auto-merge state", "task_id", task.ID, "err", err)
		}
		return automerge.Decision{}, nil
	}
	var enq automerge.Enqueuer
	if s.engine != nil {
		enq = s.engine
	}
	// Re-read the task: ingestPRFeedback may have moved it or changed its run.
	if fresh, err := s.q.GetTask(ctx, task.ID); err == nil {
		task = fresh
	}
	decision, err := automerge.Reconcile(ctx, s.q, enq, s.hub, funcSource{s: s, repo: repo}, repo.forge, task, repo.repo, head)
	if err != nil {
		return automerge.Decision{}, fmt.Errorf("auto-merge evaluation: %w", err)
	}
	return decision, nil
}

// tryMergedCleanup removes a merged task's worktree (if any is still
// attached) and deletes its local branch from the main clone at repoPath, but
// only when that can't destroy work: it is deferred (returns false, the
// merge_cleanup_pending flag stays set) while the task has a live run, while
// the worktree has uncommitted changes, or while the local branch has commits
// that are neither pushed nor part of the merged PR head (mergedHeadSHA).
// Returns true once there is nothing left to do (cleaned up, or nothing to
// clean), clearing the flag. Only the local branch is touched — any remote
// branch is left as-is. Best-effort: failures are logged, never propagated.
//
// The checks and the removal run under the repo git lock, and the live-run
// check is repeated under it, so a dispatch can't slip in between.
func (s *Syncer) tryMergedCleanup(ctx context.Context, taskID, repoPath, mergedHeadSHA string) bool {
	log := slog.With("component", "ghsync", "task_id", taskID)
	clearFlag := func() {
		if err := s.q.ClearTaskMergeCleanupPending(ctx, taskID); err != nil {
			log.Warn("ghsync: clear merge cleanup flag", "err", err)
		}
	}
	task, err := s.q.GetTask(ctx, taskID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			clearFlag()
			return true
		}
		log.Warn("ghsync: get task for merge cleanup", "err", err)
		return false
	}
	if task.Branch == "" || repoPath == "" {
		clearFlag()
		return true
	}
	if workflow.TaskRunIsLive(ctx, s.q, task) {
		log.Info("ghsync: merged task has a live run; deferring worktree/branch cleanup")
		return false
	}
	lock := agent.RepoGitLock(repoPath)
	lock.Lock()
	defer lock.Unlock()
	// Re-check under the lock (TOCTOU with dispatch and the safety-net commit).
	if fresh, err := s.q.GetTask(ctx, taskID); err == nil {
		task = fresh
	}
	if workflow.TaskRunIsLive(ctx, s.q, task) {
		log.Info("ghsync: merged task has a live run; deferring worktree/branch cleanup")
		return false
	}
	if task.WorktreePath != "" {
		dirty, err := agent.WorktreeDirty(ctx, task.WorktreePath)
		if err != nil {
			log.Warn("ghsync: check worktree for uncommitted changes; deferring cleanup", "err", err)
			return false
		}
		if dirty {
			log.Info("ghsync: merged task's worktree has uncommitted changes; deferring cleanup")
			return false
		}
	}
	n, err := agent.UnpushedCommitCount(ctx, repoPath, task.Branch, mergedHeadSHA)
	if err != nil {
		log.Warn("ghsync: count unpushed commits; deferring cleanup", "err", err)
		return false
	}
	if n > 0 {
		log.Warn("ghsync: merged task's branch has commits not pushed or in the merged PR; deferring cleanup", "branch", task.Branch, "commits", n)
		return false
	}
	if task.WorktreePath != "" {
		if err := agent.RemoveWorktree(ctx, repoPath, task.WorktreePath); err != nil {
			log.Warn("ghsync: remove worktree before branch delete", "err", err)
			// Continue anyway — branch delete below will fail loudly (and be
			// logged) if the worktree is in fact still attached.
		}
		// Clear the stale worktree_path regardless of the remove's outcome: the
		// row must not keep pointing at a directory this task will never use
		// again. See "Branch push failed" / git state pr_merged.
		if err := s.q.ClearTaskWorktreePath(ctx, task.ID); err != nil {
			log.Warn("ghsync: clear worktree_path", "err", err)
		}
	}
	if err := agent.DeleteLocalBranch(ctx, repoPath, task.Branch); err != nil {
		log.Warn("ghsync: delete local branch", "branch", task.Branch, "err", err)
		return false
	}
	log.Info("ghsync: deleted local branch after merge", "branch", task.Branch)
	clearFlag()
	s.hub.Publish(wsevent.TypeTaskUpdated, wsevent.TaskUpdated{ID: task.ID})
	return true
}

// retryMergeCleanups revisits merged tasks whose cleanup was deferred. It
// makes no forge calls, so it runs even for repos in error backoff. Once a
// task's cleanup completes it also runs finishMergedTask (idempotent), since
// pr_merged tasks no longer appear in ListGhSyncEligibleTasks and nothing
// else would move a task that was skipped for a live run to its terminal label.
func (s *Syncer) retryMergeCleanups(ctx context.Context) {
	rows, err := s.q.ListPendingMergeCleanups(ctx)
	if err != nil {
		slog.Warn("ghsync: list pending merge cleanups", "err", err)
		return
	}
	for _, row := range rows {
		s.syncMu.Lock()
		s.retryOneMergeCleanup(ctx, row.TaskID, row.MergedHeadSha)
		s.syncMu.Unlock()
	}
}

func (s *Syncer) retryOneMergeCleanup(ctx context.Context, taskID, headSHA string) {
	log := slog.With("component", "ghsync", "task_id", taskID)
	task, err := s.q.GetTask(ctx, taskID)
	if err != nil {
		return
	}
	repo, err := s.q.GetRepo(ctx, task.RepoID)
	if err != nil {
		log.Warn("ghsync: get repo for merge cleanup retry", "err", err)
		return
	}
	if !s.tryMergedCleanup(ctx, taskID, repo.Path, headSHA) {
		return
	}
	if fresh, err := s.q.GetTask(ctx, taskID); err == nil {
		s.finishMergedTask(ctx, fresh, log)
	}
}

// syncForeignChildMergeStatus mirrors a foreign child's PR state into its
// merge_status (ADR 0041): pr_open / merged / pr_closed. Home children and
// top-level tasks are untouched. After a change it asks OnForeignChildPRChange
// to re-evaluate the parent. Both the polling (sweep) and webhook
// (refreshTask) paths reach this through syncTask.
func (s *Syncer) syncForeignChildMergeStatus(ctx context.Context, task gen.Task, log *slog.Logger) {
	if !agent.IsSubtask(task) {
		return
	}
	parent, err := s.q.GetTask(ctx, *task.ParentTaskID)
	if err != nil || !agent.IsForeignChild(parent, task) {
		return
	}
	ms := agent.ForeignChildMergeStatus(task.GitState)
	if ms == task.MergeStatus {
		return
	}
	if _, err := s.q.SetTaskMergeStatus(ctx, gen.SetTaskMergeStatusParams{MergeStatus: ms, ID: task.ID}); err != nil {
		log.Warn("ghsync: set foreign child merge status", "err", err)
		return
	}
	s.hub.Publish(wsevent.TypeTaskUpdated, wsevent.TaskUpdated{ID: task.ID})
	s.hub.Publish(wsevent.TypeTaskUpdated, wsevent.TaskUpdated{ID: parent.ID})
	if s.OnForeignChildPRChange != nil {
		s.OnForeignChildPRChange(ctx, parent.ID)
	}
}
