package agent

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func initRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	run := func(args ...string) {
		cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %s: %v: %s", strings.Join(args, " "), err, out)
		}
	}
	run("init", "-b", "main")
	// Keep git from detaching gc/maintenance that writes into .git after the
	// command returns (races TempDir removal).
	run("config", "gc.auto", "0")
	run("config", "maintenance.auto", "false")
	run("config", "user.email", "t@example.com")
	run("config", "user.name", "test")
	if err := os.WriteFile(filepath.Join(dir, "README.md"), []byte("hi\n"), 0644); err != nil {
		t.Fatal(err)
	}
	run("add", "-A")
	run("commit", "-m", "init")
	return dir
}

func TestBranchNameIsSlugOnly(t *testing.T) {
	got := branchName("3f9a1c2b-dead-beef", "Fix: Login/Redirect Bug!!")
	if strings.ContainsAny(got, " /:_!") {
		t.Fatalf("branch name has illegal chars: %q", got)
	}
	if !strings.HasPrefix(got, "ate-fix-log") {
		t.Fatalf("unexpected branch name: %q", got)
	}
	if !strings.HasSuffix(got, "-3f9a1c2b") {
		t.Fatalf("short id missing: %q", got)
	}
	if len(got) > 20 {
		t.Fatalf("branch name too long (%d > 20): %q", len(got), got)
	}
}

func TestProvisionRejectsUnsafeTaskID(t *testing.T) {
	repo := initRepo(t)
	for _, id := range []string{"..", ".", "../evil", "a/b", "a\\b", "", "x;rm -rf"} {
		if _, _, _, err := provisionWorktree(context.Background(), repo, id, "t"); err == nil {
			t.Errorf("expected error for unsafe id %q, got nil", id)
		}
	}
}

func TestProvisionIsIdempotentAndDiffsTaskWork(t *testing.T) {
	ctx := context.Background()
	repo := initRepo(t)

	wt1, branch, base, err := provisionWorktree(ctx, repo, "task-1234abcd", "Add a feature")
	if err != nil {
		t.Fatalf("provision: %v", err)
	}
	// Second call returns the same worktree, doesn't error on existing dir.
	wt2, _, _, err := provisionWorktree(ctx, repo, "task-1234abcd", "Add a feature")
	if err != nil {
		t.Fatalf("re-provision: %v", err)
	}
	if wt1 != wt2 {
		t.Fatalf("worktree path not stable: %q vs %q", wt1, wt2)
	}

	// Agent leaves an uncommitted change; safety-net commits it.
	if err := os.WriteFile(filepath.Join(wt1, "new.txt"), []byte("work\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := commitIfDirty(ctx, wt1, "task work", "Test User", "test@example.com"); err != nil {
		t.Fatalf("commit: %v", err)
	}
	// Clean tree → no-op, no error.
	if err := commitIfDirty(ctx, wt1, "noop", "Test User", "test@example.com"); err != nil {
		t.Fatalf("commit on clean tree: %v", err)
	}

	diff, err := diffAgainstBase(ctx, wt1, base, branch)
	if err != nil {
		t.Fatalf("diff: %v", err)
	}
	if !strings.Contains(diff, "new.txt") || !strings.Contains(diff, "+work") {
		t.Fatalf("diff missing task work:\n%s", diff)
	}

	// After teardown the worktree is gone, but the branch is kept in the main
	// clone — diffing from the repo dir must still show the task's work. This is
	// what the /tasks/{id}/diff handler falls back to for terminal tasks.
	if err := RemoveWorktree(ctx, repo, wt1); err != nil {
		t.Fatalf("remove worktree: %v", err)
	}
	if _, err := os.Stat(wt1); !os.IsNotExist(err) {
		t.Fatalf("worktree dir should be gone")
	}
	diff2, err := diffAgainstBase(ctx, repo, base, branch)
	if err != nil {
		t.Fatalf("diff from main clone after teardown: %v", err)
	}
	if !strings.Contains(diff2, "new.txt") || !strings.Contains(diff2, "+work") {
		t.Fatalf("post-teardown diff missing task work:\n%s", diff2)
	}
}

func branchExists(t *testing.T, repo, branch string) bool {
	t.Helper()
	out, err := exec.Command("git", "-C", repo, "branch", "--list", branch).CombinedOutput()
	if err != nil {
		t.Fatalf("git branch --list: %v: %s", err, out)
	}
	return strings.TrimSpace(string(out)) != ""
}

func TestDeleteLocalBranch(t *testing.T) {
	ctx := context.Background()
	repo := initRepo(t)

	wt, branch, _, err := provisionWorktree(ctx, repo, "task-5678abcd", "Some change")
	if err != nil {
		t.Fatalf("provision: %v", err)
	}
	if !branchExists(t, repo, branch) {
		t.Fatalf("expected branch %q to exist after provisioning", branch)
	}

	// Branch is still checked out in the worktree — deleting it now should fail
	// because git refuses to delete a branch attached to a live worktree.
	if err := DeleteLocalBranch(ctx, repo, branch); err == nil {
		t.Fatalf("expected error deleting branch while worktree still attached")
	}

	if err := RemoveWorktree(ctx, repo, wt); err != nil {
		t.Fatalf("remove worktree: %v", err)
	}

	if err := DeleteLocalBranch(ctx, repo, branch); err != nil {
		t.Fatalf("delete local branch: %v", err)
	}
	if branchExists(t, repo, branch) {
		t.Fatalf("expected branch %q to be deleted", branch)
	}

	// Idempotent: deleting again (branch already gone) is not an error.
	if err := DeleteLocalBranch(ctx, repo, branch); err != nil {
		t.Fatalf("delete already-deleted branch should be a no-op: %v", err)
	}

	// Deleting a branch that never existed is also not an error.
	if err := DeleteLocalBranch(ctx, repo, "never-existed-branch"); err != nil {
		t.Fatalf("delete nonexistent branch should be a no-op: %v", err)
	}

	// Empty branch name is a no-op.
	if err := DeleteLocalBranch(ctx, repo, ""); err != nil {
		t.Fatalf("delete empty branch name should be a no-op: %v", err)
	}
}

// withGitRunner temporarily swaps the package-level gitRunner seam for fn,
// restoring the original (runGit) in a t.Cleanup. See worktree.go's
// `var gitRunner = runGit` — the seam that lets tests simulate a hung/failing
// git call without shelling out to a real process (this is what unblocks the
// #246 regression coverage: previously no test exercised gitTimeout at all).
func withGitRunner(t *testing.T, fn func(ctx context.Context, dir string, args ...string) ([]byte, error)) {
	t.Helper()
	orig := gitRunner
	gitRunner = fn
	t.Cleanup(func() { gitRunner = orig })
}

// TestPushBranch_InvokesGitPushWithArgs verifies PushBranch shells out to
// `git push -u origin <branch>` via the injectable gitRunner seam, and
// propagates a wrapped error (including combined output) on failure. Direct
// coverage for PushBranch (agent/worktree.go), which was previously 0%
// covered — it writes to user repos, so exercising it only through the seam
// (never a real `git push`) is deliberate.
func TestPushBranch_InvokesGitPushWithArgs(t *testing.T) {
	var gotArgs []string
	withGitRunner(t, func(ctx context.Context, dir string, args ...string) ([]byte, error) {
		gotArgs = args
		return []byte("ok"), nil
	})

	if err := PushBranch(context.Background(), "/some/worktree", "task-123-branch"); err != nil {
		t.Fatalf("PushBranch: unexpected error: %v", err)
	}
	want := []string{"push", "-u", "origin", "task-123-branch"}
	if len(gotArgs) != len(want) {
		t.Fatalf("git args = %v, want %v", gotArgs, want)
	}
	for i, w := range want {
		if gotArgs[i] != w {
			t.Fatalf("git args = %v, want %v", gotArgs, want)
		}
	}
}

// TestPushBranch_PropagatesGitFailure verifies a failing gitRunner surfaces
// as an error carrying the combined output (e.g. a rejected push).
func TestPushBranch_PropagatesGitFailure(t *testing.T) {
	withGitRunner(t, func(ctx context.Context, dir string, args ...string) ([]byte, error) {
		return []byte("! [rejected] task-branch -> task-branch (non-fast-forward)"), errFakeGit
	})

	err := PushBranch(context.Background(), "/some/worktree", "task-branch")
	if err == nil {
		t.Fatal("expected an error from a failing git push")
	}
	if !strings.Contains(err.Error(), "rejected") {
		t.Errorf("expected the combined output in the error, got: %v", err)
	}
}

// TestGit_TimeoutWrapsAsErrTransient verifies that when the injected
// gitRunner doesn't return before gitTimeout elapses, git() wraps the
// resulting context.DeadlineExceeded as *agent.ErrTransient (via SetGitTimeout
// to keep the test fast) — this is the #246 regression: a hung git call
// (e.g. a stalled remote or credential prompt) must be classified as
// transient/retryable infrastructure trouble, not a genuine task failure.
func TestGit_TimeoutWrapsAsErrTransient(t *testing.T) {
	origTimeout := gitTimeout
	SetGitTimeout(50 * time.Millisecond)
	t.Cleanup(func() { gitTimeout = origTimeout })

	withGitRunner(t, func(ctx context.Context, dir string, args ...string) ([]byte, error) {
		// Simulate a hung git process: block until the context (bound by
		// gitTimeout) is cancelled, exactly like a stalled remote/credential
		// prompt would.
		<-ctx.Done()
		return nil, ctx.Err()
	})

	_, err := git(context.Background(), "/some/worktree", "push", "-u", "origin", "branch")
	if err == nil {
		t.Fatal("expected a timeout error")
	}
	var te *ErrTransient
	if !errors.As(err, &te) {
		t.Fatalf("want *ErrTransient, got %v (%T)", err, err)
	}
}

// TestSetGitTimeout_IgnoresNonPositive verifies SetGitTimeout leaves the
// existing timeout unchanged when given a zero or negative duration (guards
// against a misconfiguration silently disabling the timeout).
func TestSetGitTimeout_IgnoresNonPositive(t *testing.T) {
	origTimeout := gitTimeout
	t.Cleanup(func() { gitTimeout = origTimeout })

	SetGitTimeout(5 * time.Second)
	if gitTimeout != 5*time.Second {
		t.Fatalf("gitTimeout = %v, want 5s", gitTimeout)
	}
	SetGitTimeout(0)
	if gitTimeout != 5*time.Second {
		t.Fatalf("SetGitTimeout(0) changed gitTimeout to %v, want unchanged 5s", gitTimeout)
	}
	SetGitTimeout(-1 * time.Second)
	if gitTimeout != 5*time.Second {
		t.Fatalf("SetGitTimeout(negative) changed gitTimeout to %v, want unchanged 5s", gitTimeout)
	}
}

// errFakeGit is a small sentinel error used by the fake gitRunner in
// TestPushBranch_PropagatesGitFailure.
var errFakeGit = errors.New("git exited 1")

// TestRemoveWorktree_MissingDirIsNoOp verifies RemoveWorktree succeeds
// (running `git worktree prune` instead of `git worktree remove`) when the
// worktree directory has already been removed by something else — e.g.
// ghsync's tryMergedCleanup running ahead of the workflow engine's
// OnTerminal hook. Previously this failed with "git worktree remove: ...
// cannot change to '<path>': No such file or directory", which is the root
// cause of the "Branch push failed" bug on an already-merged task.
func TestRemoveWorktree_MissingDirIsNoOp(t *testing.T) {
	ctx := context.Background()
	repo := initRepo(t)

	wt, _, _, err := provisionWorktree(ctx, repo, "task-gone-1234", "Some change")
	if err != nil {
		t.Fatalf("provision: %v", err)
	}
	// Simulate something else (ghsync) already having torn down the worktree.
	if err := RemoveWorktree(ctx, repo, wt); err != nil {
		t.Fatalf("first remove: %v", err)
	}
	if _, err := os.Stat(wt); !os.IsNotExist(err) {
		t.Fatalf("worktree dir should be gone after first remove")
	}

	// Calling RemoveWorktree again for the now-missing directory must not
	// error — it has nothing to do beyond pruning stale administration state.
	if err := RemoveWorktree(ctx, repo, wt); err != nil {
		t.Fatalf("RemoveWorktree on an already-missing dir should be a no-op, got: %v", err)
	}
}

func TestWorktreeDirtyAndUnpushedCommitCount(t *testing.T) {
	ctx := context.Background()
	repo := initRepo(t)
	wt := filepath.Join(t.TempDir(), "wt")
	if out, err := exec.Command("git", "-C", repo, "worktree", "add", "-b", "feat", wt).CombinedOutput(); err != nil {
		t.Fatalf("worktree add: %v: %s", err, out)
	}
	commit := func(name string) string {
		t.Helper()
		if err := os.WriteFile(filepath.Join(wt, name), []byte(name), 0o644); err != nil {
			t.Fatal(err)
		}
		for _, args := range [][]string{{"add", "-A"}, {"commit", "-m", name}} {
			if out, err := exec.Command("git", append([]string{"-C", wt}, args...)...).CombinedOutput(); err != nil {
				t.Fatalf("git %v: %v: %s", args, err, out)
			}
		}
		out, _ := exec.Command("git", "-C", wt, "rev-parse", "HEAD").Output()
		return strings.TrimSpace(string(out))
	}

	// Missing directory is clean.
	if d, err := WorktreeDirty(ctx, filepath.Join(t.TempDir(), "nope")); err != nil || d {
		t.Errorf("missing dir: dirty=%v err=%v", d, err)
	}
	if d, err := WorktreeDirty(ctx, wt); err != nil || d {
		t.Errorf("clean: dirty=%v err=%v", d, err)
	}
	if err := os.WriteFile(filepath.Join(wt, "u.txt"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if d, err := WorktreeDirty(ctx, wt); err != nil || !d {
		t.Errorf("untracked file: dirty=%v err=%v", d, err)
	}
	_ = os.Remove(filepath.Join(wt, "u.txt"))

	// Squash-style: tip == merged head, not on base: nothing unpushed.
	head := commit("a.txt")
	if n, err := UnpushedCommitCount(ctx, repo, "feat", head); err != nil || n != 0 {
		t.Errorf("tip==head: n=%d err=%v", n, err)
	}
	// Without a known head the commit is unpushed.
	if n, err := UnpushedCommitCount(ctx, repo, "feat", ""); err != nil || n != 1 {
		t.Errorf("no head sha: n=%d err=%v", n, err)
	}
	// A commit after the merged head is unpushed.
	commit("b.txt")
	if n, err := UnpushedCommitCount(ctx, repo, "feat", head); err != nil || n != 1 {
		t.Errorf("after head: n=%d err=%v", n, err)
	}
	// Missing branch counts 0.
	if n, err := UnpushedCommitCount(ctx, repo, "gone", head); err != nil || n != 0 {
		t.Errorf("missing branch: n=%d err=%v", n, err)
	}
}

func TestChatWorktreeWork(t *testing.T) {
	ctx := context.Background()
	newWT := func(t *testing.T) (string, string) {
		repo := initRepo(t)
		wt, _, _, err := ProvisionChatWorktree(ctx, repo, "chat-1234abcd", "chat")
		if err != nil {
			t.Fatal(err)
		}
		return repo, wt
	}
	write := func(t *testing.T, p, c string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(p), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(c), 0644); err != nil {
			t.Fatal(err)
		}
	}

	t.Run("clean", func(t *testing.T) {
		_, wt := newWT(t)
		w := ChatWorktreeWork(ctx, wt, ChatWorktreeAteFiles)
		if w.AtRisk() || w.Branch == "" {
			t.Fatalf("want clean with branch, got %+v", w)
		}
	})
	t.Run("modified", func(t *testing.T) {
		_, wt := newWT(t)
		write(t, filepath.Join(wt, "README.md"), "changed\n")
		w := ChatWorktreeWork(ctx, wt, nil)
		if w.ModifiedCount != 1 || len(w.Files) != 1 || w.Files[0] != "README.md" {
			t.Fatalf("got %+v", w)
		}
	})
	t.Run("untracked", func(t *testing.T) {
		_, wt := newWT(t)
		write(t, filepath.Join(wt, "dir", "new.txt"), "x")
		w := ChatWorktreeWork(ctx, wt, nil)
		if w.UntrackedCount != 1 || w.Files[0] != "dir/new.txt" {
			t.Fatalf("got %+v", w)
		}
	})
	t.Run("ignored only is clean", func(t *testing.T) {
		repo, wt := newWT(t)
		write(t, filepath.Join(repo, ".git", "info", "exclude"), "*.log\n")
		write(t, filepath.Join(wt, "a.log"), "x")
		if w := ChatWorktreeWork(ctx, wt, nil); w.AtRisk() {
			t.Fatalf("got %+v", w)
		}
	})
	t.Run("ate file only is clean", func(t *testing.T) {
		_, wt := newWT(t)
		write(t, filepath.Join(wt, ".agents", "mcp_config.json"), "{}")
		if w := ChatWorktreeWork(ctx, wt, ChatWorktreeAteFiles); w.AtRisk() {
			t.Fatalf("got %+v", w)
		}
		if w := ChatWorktreeWork(ctx, wt, nil); !w.AtRisk() {
			t.Fatalf("expected at risk without ignore list")
		}
	})
	t.Run("unique commit counted", func(t *testing.T) {
		_, wt := newWT(t)
		write(t, filepath.Join(wt, "c.txt"), "c")
		gitIn(t, wt, "add", "-A")
		gitIn(t, wt, "commit", "-m", "my work")
		w := ChatWorktreeWork(ctx, wt, nil)
		if w.UnpushedCommits != 1 || len(w.CommitSubjects) != 1 || w.CommitSubjects[0] != "my work" {
			t.Fatalf("got %+v", w)
		}
	})
	t.Run("commit on another branch not counted", func(t *testing.T) {
		_, wt := newWT(t)
		write(t, filepath.Join(wt, "c.txt"), "c")
		gitIn(t, wt, "add", "-A")
		gitIn(t, wt, "commit", "-m", "my work")
		gitIn(t, wt, "branch", "elsewhere")
		if w := ChatWorktreeWork(ctx, wt, nil); w.AtRisk() {
			t.Fatalf("got %+v", w)
		}
	})
	t.Run("missing dir clean", func(t *testing.T) {
		if w := ChatWorktreeWork(ctx, filepath.Join(t.TempDir(), "nope"), nil); w.AtRisk() {
			t.Fatalf("got %+v", w)
		}
	})
	t.Run("not a git dir", func(t *testing.T) {
		w := ChatWorktreeWork(ctx, t.TempDir(), nil)
		if w.CheckError == "" || !w.AtRisk() {
			t.Fatalf("got %+v", w)
		}
	})
}
