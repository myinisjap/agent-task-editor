// Package reviewbrief builds the deterministic "review brief" shown to a human
// when a task reaches a human gate: risk flags computed from the branch diff,
// plus a summary of verification, runs and the last agent summary. It makes no
// LLM calls; flags are advisory only.
package reviewbrief

import (
	"context"
	"errors"
	"os/exec"
	"strings"

	"github.com/myinisjap/agent-task-editor/backend/internal/gitcmd"
	"github.com/myinisjap/agent-task-editor/backend/internal/storage/gen"
)

// GitDir returns the directory git commands for the task should run in: the
// task's worktree when it still exists, else the repo's main clone (terminal
// tasks have their worktree removed but the branch is kept).
func GitDir(ctx context.Context, q *gen.Queries, task gen.Task) (string, error) {
	if task.WorktreePath != "" && gitcmd.DirExists(task.WorktreePath) {
		return task.WorktreePath, nil
	}
	repo, err := q.GetRepo(ctx, task.RepoID)
	if err != nil {
		return "", err
	}
	return repo.Path, nil
}

// BranchHead resolves branch to its commit sha with a read-only rev-parse. gone
// is true when the ref does not resolve (e.g. deleted after a merge).
func BranchHead(ctx context.Context, gitDir, branch string) (sha string, gone bool, err error) {
	out, err := gitcmd.Output(ctx, gitDir, "rev-parse", "--verify", "--quiet", branch+"^{commit}")
	if err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) && ee.ExitCode() == 1 {
			return "", true, nil
		}
		return "", false, err
	}
	sha = strings.TrimSpace(string(out))
	if sha == "" {
		return "", true, nil
	}
	return sha, false, nil
}

// TaskDiff returns the diff of branch against its merge-base with baseRef
// (falling back to baseRef itself when no merge-base is found).
func TaskDiff(ctx context.Context, gitDir, baseRef, branch string) (string, error) {
	mb, err := gitcmd.Output(ctx, gitDir, "merge-base", baseRef, branch)
	base := baseRef
	if err == nil {
		if s := strings.TrimSpace(string(mb)); s != "" {
			base = s
		}
	}
	out, err := gitcmd.Output(ctx, gitDir, "diff", base, branch, "--")
	if err != nil {
		return "", err
	}
	return string(out), nil
}
