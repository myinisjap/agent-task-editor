package agent

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/myinisjap/agent-task-editor/backend/internal/agent/runtime"
	"github.com/myinisjap/agent-task-editor/backend/internal/storage/gen"
)

const (
	// VerifyTryMaxOutputBytes caps the output captured from a try run.
	VerifyTryMaxOutputBytes = 64 * 1024
	// VerifyTryMaxLines caps the returned output tail.
	VerifyTryMaxLines = 200
)

// VerifyTryRunning is the in-flight status of a try (the final statuses reuse
// VerifyPass/Fail/Timeout/Error).
const VerifyTryRunning = "running"

// ErrVerifyTryRunning is returned by Start when a try is already in flight for the repo.
var ErrVerifyTryRunning = errors.New("a verify try is already running for this repo")

// VerifyTryState is the latest dry-run of a repo's verify command.
type VerifyTryState struct {
	ID             string     `json:"id"`
	RepoID         string     `json:"repo_id"`
	Command        string     `json:"command"`
	TimeoutSeconds int64      `json:"timeout_seconds"`
	Status         string     `json:"status"` // running|pass|fail|timeout|error
	ExitCode       *int       `json:"exit_code"`
	TimedOut       bool       `json:"timed_out"`
	DurationMS     int64      `json:"duration_ms"`
	OutputTail     string     `json:"output_tail"`
	Truncated      bool       `json:"truncated"`
	StartedAt      time.Time  `json:"started_at"`
	FinishedAt     *time.Time `json:"finished_at"`
}

// VerifyTryRunner runs one-off dry-runs of a verify command in a throwaway
// worktree of the repo's default branch, one per repo at a time.
type VerifyTryRunner struct {
	Verifier Verifier

	baseCtx context.Context
	mu      sync.Mutex
	latest  map[string]*VerifyTryState
	prep    func(ctx context.Context, pins []runtime.Pin, dir string) error
}

// NewVerifyTryRunner builds a runner; ctx bounds all background tries.
func NewVerifyTryRunner(ctx context.Context, v Verifier) *VerifyTryRunner {
	return &VerifyTryRunner{
		Verifier: v,
		baseCtx:  ctx,
		latest:   map[string]*VerifyTryState{},
		prep:     func(ctx context.Context, pins []runtime.Pin, dir string) error { return runtimePrep(ctx, pins, dir) },
	}
}

// Start launches a try and returns its initial (running) state.
func (r *VerifyTryRunner) Start(repo gen.Repo, command string, timeout time.Duration) (VerifyTryState, error) {
	r.mu.Lock()
	if cur := r.latest[repo.ID]; cur != nil && cur.Status == VerifyTryRunning {
		r.mu.Unlock()
		return VerifyTryState{}, ErrVerifyTryRunning
	}
	st := &VerifyTryState{
		ID:             "verify-try-" + uuid.NewString(),
		RepoID:         repo.ID,
		Command:        command,
		TimeoutSeconds: int64(timeout / time.Second),
		Status:         VerifyTryRunning,
		StartedAt:      time.Now().UTC(),
	}
	r.latest[repo.ID] = st
	out := *st
	r.mu.Unlock()

	go r.run(repo, st.ID, command, timeout)
	return out, nil
}

// Get returns a copy of the latest try for the repo.
func (r *VerifyTryRunner) Get(repoID string) (VerifyTryState, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	st := r.latest[repoID]
	if st == nil {
		return VerifyTryState{}, false
	}
	return *st, true
}

func (r *VerifyTryRunner) finish(repoID string, fn func(st *VerifyTryState)) {
	r.mu.Lock()
	defer r.mu.Unlock()
	st := r.latest[repoID]
	if st == nil {
		return
	}
	fn(st)
	now := time.Now().UTC()
	st.FinishedAt = &now
	st.DurationMS = now.Sub(st.StartedAt).Milliseconds()
}

func (r *VerifyTryRunner) fail(repoID, msg string) {
	r.finish(repoID, func(st *VerifyTryState) {
		st.Status = VerifyError
		st.OutputTail, st.Truncated = tailLines(msg, VerifyTryMaxLines)
	})
}

func (r *VerifyTryRunner) run(repo gen.Repo, id, command string, timeout time.Duration) {
	var wt string
	defer func() {
		if rec := recover(); rec != nil {
			slog.Error("verifytry: panic", "repo", repo.ID, "panic", rec)
			r.fail(repo.ID, fmt.Sprintf("internal error: %v", rec))
		}
		releaseScratchWorktree(repo.Path, id, wt)
	}()

	ctx := r.baseCtx
	if ctx == nil {
		ctx = context.Background()
	}

	lock := RepoGitLock(repo.Path)
	lock.Lock()
	pctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	path, _, err := provisionScratchWorktree(pctx, repo.Path, id)
	cancel()
	lock.Unlock()
	if err != nil {
		r.fail(repo.ID, "could not create scratch worktree: "+err.Error())
		return
	}
	wt = path

	spec, err := RuntimeSpecForRepo(repo, wt)
	if err != nil {
		r.fail(repo.ID, err.Error())
		return
	}
	if spec != nil && len(spec.Pins) > 0 {
		if err := r.prep(ctx, spec.Pins, wt); err != nil {
			r.fail(repo.ID, "runtime prep failed: "+err.Error())
			return
		}
	}
	if r.Verifier == nil {
		r.fail(repo.ID, "no verifier configured")
		return
	}
	res := r.Verifier.Verify(ctx, VerifyRequest{
		Command:        command,
		Dir:            wt,
		Timeout:        timeout,
		MaxOutputBytes: VerifyTryMaxOutputBytes,
		Runtime:        spec,
	})
	tail, trunc := tailLines(res.Output, VerifyTryMaxLines)
	r.finish(repo.ID, func(st *VerifyTryState) {
		st.Status = res.Status
		st.ExitCode = res.ExitCode
		st.TimedOut = res.Status == VerifyTimeout
		st.OutputTail = tail
		st.Truncated = trunc || res.Truncated
	})
}

// tailLines keeps the last n lines of s, reporting whether any were dropped.
func tailLines(s string, n int) (string, bool) {
	trimmed := strings.TrimRight(s, "\n")
	lines := strings.Split(trimmed, "\n")
	if len(lines) <= n {
		return s, false
	}
	return strings.Join(lines[len(lines)-n:], "\n"), true
}
