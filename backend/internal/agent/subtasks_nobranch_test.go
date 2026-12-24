package agent

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/myinisjap/agent-task-editor/backend/internal/storage/gen"
)

// noBranchEnv is setupCoordEnv with the parent reset to what a change set from
// New Task looks like: it never ran, so it has no branch or worktree.
func noBranchEnv(t *testing.T) (*SubtaskCoordinator, *gen.Queries, string, gen.Task, gen.Task) {
	t.Helper()
	coord, q, repo, parent, child := setupCoordEnv(t)
	ctx := context.Background()
	if err := RemoveWorktree(ctx, repo, parent.WorktreePath); err != nil {
		t.Fatal(err)
	}
	if err := DeleteLocalBranch(ctx, repo, parent.Branch); err != nil {
		t.Fatal(err)
	}
	if err := q.SetTaskWorktree(ctx, gen.SetTaskWorktreeParams{ID: parent.ID}); err != nil {
		t.Fatal(err)
	}
	parent, _ = q.GetTask(ctx, parent.ID)
	return coord, q, repo, parent, child
}

// commitFile writes+commits a file in the child's worktree.
func commitFile(t *testing.T, child gen.Task, name, content string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(child.WorktreePath, name), []byte(content), 0644); err != nil {
		t.Fatal(err)
	}
	gitIn(t, child.WorktreePath, "add", "-A")
	gitIn(t, child.WorktreePath, "-c", "user.name=test", "-c", "user.email=t@example.com", "commit", "-m", "work "+name)
}

func extraChild(t *testing.T, q *gen.Queries, repo string, parent gen.Task, title string) gen.Task {
	t.Helper()
	ctx := context.Background()
	c, err := q.CreateSubtask(ctx, gen.CreateSubtaskParams{
		ID: uuid.NewString(), Title: title, Type: "feature", Label: "done", RepoID: parent.RepoID, WorkflowID: parent.WorkflowID, ParentTaskID: &parent.ID,
	})
	if err != nil {
		t.Fatal(err)
	}
	wt, br, base, err := provisionWorktreeFrom(ctx, repo, c.ID, c.Title, "")
	if err != nil {
		t.Fatal(err)
	}
	_ = q.SetTaskWorktree(ctx, gen.SetTaskWorktreeParams{Branch: br, WorktreePath: wt, BaseRef: base, ID: c.ID})
	c, _ = q.GetTask(ctx, c.ID)
	return c
}

func TestCoordinator_NoParentBranchProvisionedOnMerge(t *testing.T) {
	coord, q, repo, parent, child1 := noBranchEnv(t)
	ctx := context.Background()
	child2 := extraChild(t, q, repo, parent, "child two")
	commitFile(t, child1, "one.txt", "1\n")
	commitFile(t, child2, "two.txt", "2\n")

	if err := coord.OnChildTerminal(ctx, child1, gen.Repo{Path: repo}); err != nil {
		t.Fatal(err)
	}
	p1, _ := q.GetTask(ctx, parent.ID)
	if p1.Branch == "" || p1.WorktreePath == "" {
		t.Fatalf("parent not provisioned: %+v", p1)
	}
	if err := coord.OnChildTerminal(ctx, child2, gen.Repo{Path: repo}); err != nil {
		t.Fatal(err)
	}
	p2, _ := q.GetTask(ctx, parent.ID)
	if p2.Branch != p1.Branch || p2.WorktreePath != p1.WorktreePath {
		t.Fatalf("branch changed: %q -> %q", p1.Branch, p2.Branch)
	}
	files := lsTree(t, repo, p2.Branch)
	for _, f := range []string{"one.txt", "two.txt"} {
		if !slices.Contains(files, f) {
			t.Fatalf("%s missing from parent branch: %v", f, files)
		}
	}
	for _, id := range []string{child1.ID, child2.ID} {
		c, _ := q.GetTask(ctx, id)
		if c.MergeStatus != "merged" {
			t.Fatalf("child %s merge_status=%q", id, c.MergeStatus)
		}
	}
	// A second merge of the same child is harmless: the branch is gone, so
	// only the status is rewritten and no extra commit appears.
	before := gitOut(t, repo, "rev-list", "--count", p2.Branch)
	_ = coord.mergeChild(ctx, repo, p2, child1)
	if after := gitOut(t, repo, "rev-list", "--count", p2.Branch); after != before {
		t.Fatalf("commit count changed %s -> %s", before, after)
	}
}

func TestCoordinator_NoParentBranchConflict(t *testing.T) {
	coord, q, repo, parent, child1 := noBranchEnv(t)
	ctx := context.Background()
	child2 := extraChild(t, q, repo, parent, "child two")
	commitFile(t, child1, "same.txt", "a\n")
	commitFile(t, child2, "same.txt", "b\n")
	_ = coord.OnChildTerminal(ctx, child1, gen.Repo{Path: repo})
	if err := coord.OnChildTerminal(ctx, child2, gen.Repo{Path: repo}); err != nil {
		t.Fatalf("conflict must not be an error: %v", err)
	}
	c2, _ := q.GetTask(ctx, child2.ID)
	if c2.MergeStatus != "merge_conflict" {
		t.Fatalf("merge_status=%q", c2.MergeStatus)
	}
	if cc := coord.BuildConflictContext(ctx, parent.ID); cc == nil || *cc == "" {
		t.Fatal("expected conflict context")
	}
}

func TestCoordinator_NoParentBranchProvisionFailureIsError(t *testing.T) {
	coord, q, repo, parent, child := noBranchEnv(t)
	ctx := context.Background()
	commitFile(t, child, "x.txt", "x\n")
	// A plain file where the parent's worktree dir would go makes provisioning fail.
	wtPath := filepath.Join(repo, worktreeDir, parent.ID)
	if err := os.WriteFile(wtPath, []byte("x"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := coord.OnChildTerminal(ctx, child, gen.Repo{Path: repo}); err == nil {
		t.Fatal("expected an error")
	}
	c, _ := q.GetTask(ctx, child.ID)
	if c.MergeStatus != "pending" {
		t.Fatalf("merge_status=%q, want pending", c.MergeStatus)
	}
	// Clearing the obstruction lets a retry succeed.
	_ = os.Remove(wtPath)
	if err := coord.OnChildTerminal(ctx, child, gen.Repo{Path: repo}); err != nil {
		t.Fatal(err)
	}
	c, _ = q.GetTask(ctx, child.ID)
	if c.MergeStatus != "merged" {
		t.Fatalf("merge_status=%q after retry", c.MergeStatus)
	}
}

func TestCoordinator_BadChildRefIsErrorNotConflict(t *testing.T) {
	coord, q, repo, parent, child := noBranchEnv(t)
	ctx := context.Background()
	commitFile(t, child, "x.txt", "x\n")
	bad := child
	bad.Branch = "no-such-branch"
	if err := coord.OnChildTerminal(ctx, bad, gen.Repo{Path: repo}); err == nil {
		t.Fatal("expected an error")
	}
	c, _ := q.GetTask(ctx, child.ID)
	if c.MergeStatus != "pending" {
		t.Fatalf("merge_status=%q, want pending", c.MergeStatus)
	}
	p, _ := q.GetTask(ctx, parent.ID)
	if out := gitOut(t, p.WorktreePath, "status", "--porcelain"); out != "" {
		t.Fatalf("parent worktree dirty: %q", out)
	}
}

func TestCoordinator_RecoverStuckMerges(t *testing.T) {
	coord, q, repo, parent, child := noBranchEnv(t)
	ctx := context.Background()
	coord.engine.OnTerminal = func(context.Context, gen.Task) error { return nil }
	commitFile(t, child, "x.txt", "x\n")

	// Child is terminal with merge_status '' and no queued effect: stuck.
	if n := coord.RecoverStuckMerges(ctx); n != 1 {
		t.Fatalf("recovered %d, want 1", n)
	}
	// Already queued: not requeued again.
	if n := coord.RecoverStuckMerges(ctx); n != 0 {
		t.Fatalf("recovered %d on second pass, want 0", n)
	}
	due, err := q.ListDueTaskSideEffects(ctx, gen.ListDueTaskSideEffectsParams{NextAt: time.Now().Add(time.Hour), Limit: 10})
	if err != nil || len(due) != 1 || due[0].TaskID != child.ID || due[0].Kind != "terminal" {
		t.Fatalf("due effects: %+v err=%v", due, err)
	}
	// The outbox then runs OnChildTerminal (simulated), which merges and unblocks.
	if err := coord.OnChildTerminal(ctx, child, gen.Repo{Path: repo}); err != nil {
		t.Fatal(err)
	}
	c, _ := q.GetTask(ctx, child.ID)
	if c.MergeStatus != "merged" {
		t.Fatalf("merge_status=%q", c.MergeStatus)
	}
	// No agent for the parent label, so the settled set auto-advances it.
	if p, _ := q.GetTask(ctx, parent.ID); p.Label != "testing" {
		t.Fatalf("parent label=%q, want testing", p.Label)
	}
}

func TestCoordinator_RestartMidMergeIsIdempotent(t *testing.T) {
	coord, q, repo, parent, child := noBranchEnv(t)
	ctx := context.Background()
	commitFile(t, child, "x.txt", "x\n")
	// Simulate a crash after the git merge but before merge_status was written:
	// merge by hand into a provisioned parent worktree.
	if err := coord.OnChildTerminal(ctx, child, gen.Repo{Path: repo}); err != nil {
		t.Fatal(err)
	}
	p, _ := q.GetTask(ctx, parent.ID)
	// Re-create the child's branch at the same commit and reset the status as if
	// the process died before recording it.
	coord.setMerge(ctx, child.ID, "")
	gitIn(t, repo, "branch", child.Branch, p.Branch)
	before := gitOut(t, repo, "rev-list", "--count", p.Branch)
	fresh := NewSubtaskCoordinator(q, coord.engine, noopPub{}, "test", "t@example.com")
	if err := fresh.OnChildTerminal(ctx, child, gen.Repo{Path: repo}); err != nil {
		t.Fatal(err)
	}
	if after := gitOut(t, repo, "rev-list", "--count", p.Branch); after != before {
		t.Fatalf("second merge added commits: %s -> %s", before, after)
	}
	c, _ := q.GetTask(ctx, child.ID)
	if c.MergeStatus != "merged" {
		t.Fatalf("merge_status=%q", c.MergeStatus)
	}
}
