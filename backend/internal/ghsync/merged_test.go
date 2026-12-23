package ghsync

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/myinisjap/agent-task-editor/backend/internal/forge"
	"github.com/myinisjap/agent-task-editor/backend/internal/storage/gen"
	"github.com/myinisjap/agent-task-editor/backend/internal/workflow"
)

// newMergedTestWorkflow seeds "work" plus a terminal "done" label, with no
// transition between them, like a board whose only route to done is review.
func newMergedTestWorkflow(t *testing.T, q *gen.Queries) string {
	t.Helper()
	ctx := context.Background()
	wfID := uuid.NewString()
	if _, err := q.CreateWorkflow(ctx, gen.CreateWorkflowParams{ID: wfID, Name: "Merged", Description: ""}); err != nil {
		t.Fatalf("create workflow: %v", err)
	}
	for i, l := range []struct {
		name     string
		terminal int64
	}{{"work", 0}, {"done", 1}} {
		if _, err := q.CreateWorkflowLabel(ctx, gen.CreateWorkflowLabelParams{
			ID: uuid.NewString(), WorkflowID: wfID, Name: l.name, Color: "#000", SortOrder: int64(i), IsTerminal: l.terminal,
		}); err != nil {
			t.Fatalf("create label %s: %v", l.name, err)
		}
	}
	return wfID
}

// setActiveRun gives task an active run in the given status.
func setActiveRun(t *testing.T, q *gen.Queries, taskID, status string) string {
	t.Helper()
	ctx := context.Background()
	run, err := q.CreateAgentRun(ctx, gen.CreateAgentRunParams{ID: uuid.NewString(), TaskID: taskID})
	if err != nil {
		t.Fatalf("create run: %v", err)
	}
	switch status {
	case "running":
		if _, err := q.SetAgentRunStarted(ctx, run.ID); err != nil {
			t.Fatalf("start run: %v", err)
		}
	default:
		if _, err := q.SetAgentRunCompleted(ctx, gen.SetAgentRunCompletedParams{Status: status, ID: run.ID}); err != nil {
			t.Fatalf("complete run: %v", err)
		}
	}
	if err := q.SetTaskActiveRun(ctx, gen.SetTaskActiveRunParams{CurrentAgentRunID: &run.ID, ActiveAgentRunID: &run.ID, ID: taskID}); err != nil {
		t.Fatalf("set active run: %v", err)
	}
	return run.ID
}

func mergedSyncer(t *testing.T) (*Syncer, *gen.Queries, string, string) {
	t.Helper()
	getPRHead := func(ctx context.Context, repo repoInfo, branch string) (forge.PRHead, error) {
		return fakePRHead("pr_merged", "https://github.com/acme/widgets/pull/1", 1), nil
	}
	s, q, _ := newTestSyncerFull(t, getPRHead, nil, nil, nil, true)
	wfID := newMergedTestWorkflow(t, q)
	repoID := newTestRepo(t, q, wfID, t.TempDir(), ghURL())
	return s, q, wfID, repoID
}

func TestSyncTask_MergedMovesWaitingTaskToTerminalLabel(t *testing.T) {
	ctx := context.Background()
	s, q, wfID, repoID := mergedSyncer(t)
	task := newTestTask(t, q, repoID, wfID, "work", "", "", "pr_open", "")
	setActiveRun(t, q, task.ID, "waiting_human")
	task, _ = q.GetTask(ctx, task.ID)

	_ = s.syncTask(ctx, task, repoInfo{ghName: "acme/widgets"})

	got, err := q.GetTask(ctx, task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Label != "done" {
		t.Fatalf("label = %q, want done", got.Label)
	}
	if got.ActiveAgentRunID != nil {
		t.Errorf("active_agent_run_id = %v, want cleared", *got.ActiveAgentRunID)
	}
	hist, err := q.ListTaskLabelHistory(ctx, task.ID)
	if err != nil || len(hist) == 0 {
		t.Fatalf("label history: %v, %d rows", err, len(hist))
	}
	last := hist[len(hist)-1]
	if last.Note == nil || *last.Note != workflow.ForcedNotePrefix+": "+mergedNote {
		t.Errorf("history note = %v, want the PR-merged note", last.Note)
	}
}

func TestSyncTask_MergedLeavesTaskWithLiveRun(t *testing.T) {
	ctx := context.Background()
	s, q, wfID, repoID := mergedSyncer(t)
	task := newTestTask(t, q, repoID, wfID, "work", "", "", "pr_open", "")
	runID := setActiveRun(t, q, task.ID, "running")
	task, _ = q.GetTask(ctx, task.ID)

	_ = s.syncTask(ctx, task, repoInfo{ghName: "acme/widgets"})

	got, err := q.GetTask(ctx, task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Label != "work" {
		t.Errorf("label = %q, want work (live run must not be moved under)", got.Label)
	}
	if got.ActiveAgentRunID == nil || *got.ActiveAgentRunID != runID {
		t.Errorf("active_agent_run_id = %v, want %s kept", got.ActiveAgentRunID, runID)
	}
}

func TestSyncTask_MergedWithoutEngineLeavesLabel(t *testing.T) {
	ctx := context.Background()
	getPRHead := func(ctx context.Context, repo repoInfo, branch string) (forge.PRHead, error) {
		return fakePRHead("pr_merged", "https://github.com/acme/widgets/pull/1", 1), nil
	}
	s, q, _ := newTestSyncerFull(t, getPRHead, nil, nil, nil, false)
	wfID := newMergedTestWorkflow(t, q)
	repoID := newTestRepo(t, q, wfID, t.TempDir(), ghURL())
	task := newTestTask(t, q, repoID, wfID, "work", "", "", "pr_open", "")

	_ = s.syncTask(ctx, task, repoInfo{ghName: "acme/widgets"})

	if got, _ := q.GetTask(ctx, task.ID); got.Label != "work" {
		t.Errorf("label = %q, want work", got.Label)
	}
}

// --- deferred merge cleanup (never delete a worktree under a live agent) ---

func gitIn(t *testing.T, dir string, args ...string) string {
	t.Helper()
	out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v: %s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

// commitInWorktree makes a commit in wt and returns its SHA.
func commitInWorktree(t *testing.T, wt, file string) string {
	t.Helper()
	if err := os.WriteFile(filepath.Join(wt, file), []byte(file), 0o644); err != nil {
		t.Fatal(err)
	}
	gitIn(t, wt, "add", "-A")
	gitIn(t, wt, "-c", "user.email=t@example.com", "-c", "user.name=t", "commit", "-m", file)
	return gitIn(t, wt, "rev-parse", "HEAD")
}

// mergedCleanupFixture builds a real repo + worktree for a task whose PR
// reports merged with head SHA headSHA (set by the caller via *headSHA).
func mergedCleanupFixture(t *testing.T, headSHA *string) (s *Syncer, q *gen.Queries, task gen.Task, repoPath, wtPath, branch string) {
	t.Helper()
	repoPath = initRepo(t)
	branch = "feature-branch"
	wtPath = filepath.Join(t.TempDir(), "wt")
	gitWorktreeAdd(t, repoPath, branch, wtPath)
	getPRHead := func(ctx context.Context, repo repoInfo, br string) (forge.PRHead, error) {
		h := fakePRHead("pr_merged", "https://github.com/acme/widgets/pull/1", 1)
		h.HeadSHA = *headSHA
		return h, nil
	}
	s, q, _ = newTestSyncerFull(t, getPRHead, nil, nil, nil, true)
	wfID := newMergedTestWorkflow(t, q)
	repoID := newTestRepo(t, q, wfID, repoPath, ghURL())
	task = newTestTask(t, q, repoID, wfID, "work", branch, wtPath, "pr_open", "")
	return
}

func pendingFlag(t *testing.T, q *gen.Queries, taskID string) bool {
	t.Helper()
	rows, err := q.ListPendingMergeCleanups(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range rows {
		if r.TaskID == taskID {
			return true
		}
	}
	return false
}

func TestSyncTask_MergedDuringLiveRun_DefersCleanupThenRetries(t *testing.T) {
	ctx := context.Background()
	var sha string
	s, q, task, repoPath, wtPath, branch := mergedCleanupFixture(t, &sha)
	sha = commitInWorktree(t, wtPath, "work.txt")
	runID := setActiveRun(t, q, task.ID, "running")
	task, _ = q.GetTask(ctx, task.ID)

	_ = s.syncTask(ctx, task, repoInfo{ghName: "acme/widgets", path: repoPath})

	got, _ := q.GetTask(ctx, task.ID)
	if got.GitState != "pr_merged" {
		t.Errorf("git_state = %q, want pr_merged", got.GitState)
	}
	if _, err := os.Stat(wtPath); err != nil {
		t.Errorf("worktree must survive a live run: %v", err)
	}
	if !branchExists(t, repoPath, branch) {
		t.Error("branch must survive a live run")
	}
	if got.WorktreePath != wtPath {
		t.Errorf("worktree_path = %q, want kept", got.WorktreePath)
	}
	if !pendingFlag(t, q, task.ID) {
		t.Error("merge_cleanup_pending should be set")
	}

	// Run ends; the next sweep's retry cleans up and moves the task on.
	if _, err := q.SetAgentRunCompleted(ctx, gen.SetAgentRunCompletedParams{Status: "completed", ID: runID}); err != nil {
		t.Fatal(err)
	}
	s.retryMergeCleanups(ctx)

	if _, err := os.Stat(wtPath); !os.IsNotExist(err) {
		t.Errorf("worktree should be removed after the run ended, stat err = %v", err)
	}
	if branchExists(t, repoPath, branch) {
		t.Error("branch should be deleted after the run ended")
	}
	if pendingFlag(t, q, task.ID) {
		t.Error("flag should be cleared")
	}
	if got, _ := q.GetTask(ctx, task.ID); got.Label != "done" {
		t.Errorf("label = %q, want done after retry", got.Label)
	}
}

func TestSyncTask_MergedDirtyWorktree_Deferred(t *testing.T) {
	ctx := context.Background()
	var sha string
	s, q, task, repoPath, wtPath, branch := mergedCleanupFixture(t, &sha)
	sha = commitInWorktree(t, wtPath, "work.txt")
	if err := os.WriteFile(filepath.Join(wtPath, "scratch.txt"), []byte("wip"), 0o644); err != nil {
		t.Fatal(err)
	}

	_ = s.syncTask(ctx, task, repoInfo{ghName: "acme/widgets", path: repoPath})

	if _, err := os.Stat(wtPath); err != nil {
		t.Errorf("dirty worktree must survive: %v", err)
	}
	if !branchExists(t, repoPath, branch) || !pendingFlag(t, q, task.ID) {
		t.Error("branch must survive and flag stay set")
	}
}

func TestSyncTask_MergedUnpushedCommitAfterHead_Deferred(t *testing.T) {
	ctx := context.Background()
	var sha string
	s, q, task, repoPath, wtPath, branch := mergedCleanupFixture(t, &sha)
	sha = commitInWorktree(t, wtPath, "work.txt")
	commitInWorktree(t, wtPath, "after-merge.txt")

	_ = s.syncTask(ctx, task, repoInfo{ghName: "acme/widgets", path: repoPath})

	if _, err := os.Stat(wtPath); err != nil {
		t.Errorf("worktree with unpushed commit must survive: %v", err)
	}
	if !branchExists(t, repoPath, branch) || !pendingFlag(t, q, task.ID) {
		t.Error("branch must survive and flag stay set")
	}
}

func TestSyncTask_MergedSquashStyle_CleanedUpImmediately(t *testing.T) {
	ctx := context.Background()
	var sha string
	s, q, task, repoPath, wtPath, branch := mergedCleanupFixture(t, &sha)
	// Tip == PR head, commits not reachable from base (squash merge).
	sha = commitInWorktree(t, wtPath, "work.txt")

	_ = s.syncTask(ctx, task, repoInfo{ghName: "acme/widgets", path: repoPath})

	if _, err := os.Stat(wtPath); !os.IsNotExist(err) {
		t.Errorf("worktree should be removed, stat err = %v", err)
	}
	if branchExists(t, repoPath, branch) {
		t.Error("branch should be deleted")
	}
	if pendingFlag(t, q, task.ID) {
		t.Error("flag should be cleared")
	}
}
