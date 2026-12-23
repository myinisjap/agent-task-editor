package ghsync

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/myinisjap/agent-task-editor/backend/internal/wsevent"

	"github.com/google/uuid"
	"github.com/myinisjap/agent-task-editor/backend/internal/forge"
	"github.com/myinisjap/agent-task-editor/backend/internal/storage"
	"github.com/myinisjap/agent-task-editor/backend/internal/storage/gen"
	"github.com/myinisjap/agent-task-editor/backend/internal/writeback"
)

// errTestForgeFailure is a sentinel error used by tests to simulate a forge
// call failure (e.g. getPRHead) without depending on any particular forge
// package's error type.
var errTestForgeFailure = errors.New("simulated forge failure")

// fakeHub records every Publish call for assertions.
type fakeHub struct {
	calls []publishCall
}

type publishCall struct {
	eventType string
	payload   map[string]any
}

func (f *fakeHub) Publish(eventType string, payload any) {
	f.calls = append(f.calls, publishCall{eventType: eventType, payload: wsevent.ToMap(payload)})
}

// initRepo creates a minimal git repo with one commit, mirroring
// internal/agent/worktree_test.go's helper of the same name (duplicated
// here to avoid depending on that package's unexported surface).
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
	run("config", "user.email", "t@example.com")
	run("config", "user.name", "test")
	if err := os.WriteFile(filepath.Join(dir, "README.md"), []byte("hi\n"), 0644); err != nil {
		t.Fatal(err)
	}
	run("add", "-A")
	run("commit", "-m", "init")
	return dir
}

// gitWorktreeAdd creates a new branch + worktree off of the repo at
// repoPath, at wtPath.
func gitWorktreeAdd(t *testing.T, repoPath, branch, wtPath string) {
	t.Helper()
	cmd := exec.Command("git", "-C", repoPath, "worktree", "add", "-b", branch, wtPath)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git worktree add: %v: %s", err, out)
	}
}

// branchExists reports whether the given local branch still exists in the
// repo at repoPath.
func branchExists(t *testing.T, repoPath, branch string) bool {
	t.Helper()
	cmd := exec.Command("git", "-C", repoPath, "branch", "--list", branch)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git branch --list: %v: %s", err, out)
	}
	return strings.TrimSpace(string(out)) != ""
}

// newTestSyncer sets up a Syncer backed by a temp sqlite DB and the given
// fake getPRHead function, bypassing New (which wires the real ghclient call).
// fakeWriteback records calls made through the writeback seam, for tests
// that want to assert ghsync fires the write-back hooks at the right times
// without shelling out to a real (or even faked) `gh` binary.
type fakeWriteback struct {
	labelCalls   []string
	commentCalls []string
	closeCalls   []string
}

func newTestSyncer(t *testing.T, getPRHead func(ctx context.Context, repo repoInfo, branch string) (forge.PRHead, error)) (*Syncer, *gen.Queries, *fakeHub) {
	t.Helper()
	s, q, hub, _ := newTestSyncerWithWriteback(t, getPRHead)
	return s, q, hub
}

// fakePRHead builds a forge.PRHead out of the (state, url, number) tuple
// most tests care about, for brevity at call sites that don't need to set
// HeadSHA/UpdatedAt/etc.
func fakePRHead(state, url string, number int) forge.PRHead {
	return forge.PRHead{Number: number, State: state, URL: url}
}

// newTestSyncerWithWriteback is like newTestSyncer but also wires a
// writeback.Writeback backed by fake gh-calling functions, and returns the
// fake so tests can assert on what write-back actions fired.
func newTestSyncerWithWriteback(t *testing.T, getPRHead func(ctx context.Context, repo repoInfo, branch string) (forge.PRHead, error)) (*Syncer, *gen.Queries, *fakeHub, *fakeWriteback) {
	t.Helper()
	f, err := os.CreateTemp("", "ghsync-*.db")
	if err != nil {
		t.Fatal(err)
	}
	_ = f.Close()
	t.Cleanup(func() { _ = os.Remove(f.Name()) })

	db, err := storage.Open(f.Name())
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	q := gen.New(db.SQL())
	hub := &fakeHub{}
	fwb := &fakeWriteback{}
	wb := writeback.NewWithClient(q,
		func(ctx context.Context, repoName string, issueNumber int, label string) error {
			fwb.labelCalls = append(fwb.labelCalls, label)
			return nil
		},
		func(ctx context.Context, repoName string, issueNumber int, body string) error {
			fwb.commentCalls = append(fwb.commentCalls, body)
			return nil
		},
		func(ctx context.Context, repoName string, issueNumber int, body string) error {
			fwb.closeCalls = append(fwb.closeCalls, body)
			return nil
		},
	)
	s := &Syncer{
		q:         q,
		hub:       hub,
		interval:  time.Hour,
		wb:        wb,
		getPRHead: getPRHead,
	}
	return s, q, hub, fwb
}

// newTestWorkflow seeds a minimal workflow with a single non-terminal label
// and returns (workflowID, labelName).
func newTestWorkflow(t *testing.T, q *gen.Queries) (string, string) {
	t.Helper()
	ctx := context.Background()
	wfID := uuid.NewString()
	if _, err := q.CreateWorkflow(ctx, gen.CreateWorkflowParams{ID: wfID, Name: "Sync", Description: ""}); err != nil {
		t.Fatalf("create workflow: %v", err)
	}
	if _, err := q.CreateWorkflowLabel(ctx, gen.CreateWorkflowLabelParams{
		ID: uuid.NewString(), WorkflowID: wfID, Name: "work", Color: "#000", SortOrder: 0, AgentIgnore: 0, IsTerminal: 0,
	}); err != nil {
		t.Fatalf("create label: %v", err)
	}
	return wfID, "work"
}

// newTestRepo seeds a repo row pointing at the given local path with the
// given remote URL (may be nil for a non-GitHub / no-remote repo).
func newTestRepo(t *testing.T, q *gen.Queries, wfID, path string, remoteURL *string) string {
	t.Helper()
	return newTestRepoWithWriteback(t, q, wfID, path, remoteURL, false)
}

// newTestRepoWithWriteback is like newTestRepo but lets the test opt the repo
// into issue write-back.
func newTestRepoWithWriteback(t *testing.T, q *gen.Queries, wfID, path string, remoteURL *string, writebackEnabled bool) string {
	t.Helper()
	ctx := context.Background()
	repoID := uuid.NewString()
	wb := int64(0)
	if writebackEnabled {
		wb = 1
	}
	if _, err := q.CreateRepo(ctx, gen.CreateRepoParams{
		ID:                    repoID,
		Name:                  "widgets",
		Path:                  path,
		RemoteUrl:             remoteURL,
		WorkflowID:            &wfID,
		IssueSyncEnabled:      0,
		IssueSyncLabel:        "",
		IssueWritebackEnabled: wb,
	}); err != nil {
		t.Fatalf("create repo: %v", err)
	}
	return repoID
}

// newTestTask seeds a task with the given branch/worktree/git state/pr url.
func newTestTask(t *testing.T, q *gen.Queries, repoID, wfID, label, branch, worktreePath, gitState, prURL string) gen.Task {
	t.Helper()
	ctx := context.Background()
	taskID := uuid.NewString()
	_, err := q.CreateTask(ctx, gen.CreateTaskParams{
		ID:          taskID,
		Title:       "Test task",
		Description: "",
		Type:        "feature",
		Label:       label,
		RepoID:      repoID,
		WorkflowID:  wfID,
		Attachments: "[]",
		Priority:    0,
	})
	if err != nil {
		t.Fatalf("create task: %v", err)
	}
	if err := q.SetTaskWorktree(ctx, gen.SetTaskWorktreeParams{
		Branch:       branch,
		WorktreePath: worktreePath,
		BaseRef:      "main",
		ID:           taskID,
	}); err != nil {
		t.Fatalf("set task worktree: %v", err)
	}
	if gitState != "" || prURL != "" {
		if _, err := q.SetTaskPR(ctx, gen.SetTaskPRParams{
			GitState: gitState,
			PrUrl:    prURL,
			ID:       taskID,
		}); err != nil {
			t.Fatalf("set task pr: %v", err)
		}
	}
	task, err := q.GetTask(ctx, taskID)
	if err != nil {
		t.Fatalf("get task: %v", err)
	}
	return task
}

// newSourcedTestTask is like newTestTask but creates the task as if imported
// from GitHub (source="github", source_ref set), so write-back hooks apply.
func newSourcedTestTask(t *testing.T, q *gen.Queries, repoID, wfID, label, branch, worktreePath, gitState, prURL, sourceRef string) gen.Task {
	t.Helper()
	ctx := context.Background()
	taskID := uuid.NewString()
	_, err := q.CreateSourcedTask(ctx, gen.CreateSourcedTaskParams{
		ID:          taskID,
		Title:       "Test task",
		Description: "",
		Type:        "feature",
		Label:       label,
		RepoID:      repoID,
		WorkflowID:  wfID,
		Attachments: "[]",
		Source:      "github",
		SourceRef:   sourceRef,
	})
	if err != nil {
		t.Fatalf("create sourced task: %v", err)
	}
	if err := q.SetTaskWorktree(ctx, gen.SetTaskWorktreeParams{
		Branch:       branch,
		WorktreePath: worktreePath,
		BaseRef:      "main",
		ID:           taskID,
	}); err != nil {
		t.Fatalf("set task worktree: %v", err)
	}
	if gitState != "" || prURL != "" {
		if _, err := q.SetTaskPR(ctx, gen.SetTaskPRParams{
			GitState: gitState,
			PrUrl:    prURL,
			ID:       taskID,
		}); err != nil {
			t.Fatalf("set task pr: %v", err)
		}
	}
	task, err := q.GetTask(ctx, taskID)
	if err != nil {
		t.Fatalf("get task: %v", err)
	}
	return task
}

func ghURL() *string {
	u := "https://github.com/acme/widgets"
	return &u
}

func TestSyncTask_MergedTriggersCleanup(t *testing.T) {
	ctx := context.Background()
	repoPath := initRepo(t)
	branch := "feature-branch"
	wtPath := filepath.Join(t.TempDir(), "wt")
	gitWorktreeAdd(t, repoPath, branch, wtPath)

	getPRHead := func(ctx context.Context, repo repoInfo, branch string) (forge.PRHead, error) {
		return fakePRHead("pr_merged", "https://github.com/acme/widgets/pull/1", 1), nil
	}
	s, q, hub := newTestSyncer(t, getPRHead)
	wfID, label := newTestWorkflow(t, q)
	repoID := newTestRepo(t, q, wfID, repoPath, ghURL())
	task := newTestTask(t, q, repoID, wfID, label, branch, wtPath, "pr_open", "")

	_ = s.syncTask(ctx, task, repoInfo{ghName: "acme/widgets", path: repoPath})

	updated, err := q.GetTask(ctx, task.ID)
	if err != nil {
		t.Fatalf("get task: %v", err)
	}
	if updated.GitState != "pr_merged" {
		t.Errorf("git_state = %q, want pr_merged", updated.GitState)
	}
	if updated.PrUrl != "https://github.com/acme/widgets/pull/1" {
		t.Errorf("pr_url = %q, want the merged PR url", updated.PrUrl)
	}

	// git_state_changed, then task.updated once the cleanup removed the worktree.
	if len(hub.calls) != 2 {
		t.Fatalf("expected 2 publish calls, got %d", len(hub.calls))
	}
	if hub.calls[0].eventType != "task.git_state_changed" {
		t.Errorf("event type = %q, want task.git_state_changed", hub.calls[0].eventType)
	}
	if hub.calls[0].payload["git_state"] != "pr_merged" {
		t.Errorf("payload git_state = %v, want pr_merged", hub.calls[0].payload["git_state"])
	}

	if _, err := os.Stat(wtPath); !os.IsNotExist(err) {
		t.Errorf("expected worktree dir to be removed, stat err = %v", err)
	}
	if branchExists(t, repoPath, branch) {
		t.Errorf("expected local branch %q to be deleted", branch)
	}
}

func TestSyncTask_ClosedWithoutMerge_NoCleanup(t *testing.T) {
	ctx := context.Background()
	repoPath := initRepo(t)
	branch := "feature-branch"
	wtPath := filepath.Join(t.TempDir(), "wt")
	gitWorktreeAdd(t, repoPath, branch, wtPath)

	getPRHead := func(ctx context.Context, repo repoInfo, branch string) (forge.PRHead, error) {
		return fakePRHead("pr_closed", "https://github.com/acme/widgets/pull/2", 2), nil
	}
	s, q, hub := newTestSyncer(t, getPRHead)
	wfID, label := newTestWorkflow(t, q)
	repoID := newTestRepo(t, q, wfID, repoPath, ghURL())
	task := newTestTask(t, q, repoID, wfID, label, branch, wtPath, "pr_open", "")

	_ = s.syncTask(ctx, task, repoInfo{ghName: "acme/widgets", path: repoPath})

	updated, err := q.GetTask(ctx, task.ID)
	if err != nil {
		t.Fatalf("get task: %v", err)
	}
	if updated.GitState != "pr_closed" {
		t.Errorf("git_state = %q, want pr_closed", updated.GitState)
	}
	if len(hub.calls) != 1 {
		t.Fatalf("expected 1 publish call, got %d", len(hub.calls))
	}

	if _, err := os.Stat(wtPath); err != nil {
		t.Errorf("expected worktree dir to still exist, stat err = %v", err)
	}
	if !branchExists(t, repoPath, branch) {
		t.Errorf("expected local branch %q to still exist", branch)
	}
}

func TestSyncTask_NoStateChange_NoOp(t *testing.T) {
	ctx := context.Background()
	repoPath := initRepo(t)
	branch := "feature-branch"
	wtPath := filepath.Join(t.TempDir(), "wt")
	gitWorktreeAdd(t, repoPath, branch, wtPath)

	getPRHead := func(ctx context.Context, repo repoInfo, branch string) (forge.PRHead, error) {
		return fakePRHead("pr_open", "https://github.com/acme/widgets/pull/3", 3), nil
	}
	s, q, hub := newTestSyncer(t, getPRHead)
	wfID, label := newTestWorkflow(t, q)
	repoID := newTestRepo(t, q, wfID, repoPath, ghURL())
	task := newTestTask(t, q, repoID, wfID, label, branch, wtPath, "pr_open", "https://github.com/acme/widgets/pull/3")

	_ = s.syncTask(ctx, task, repoInfo{ghName: "acme/widgets", path: repoPath})

	if len(hub.calls) != 0 {
		t.Fatalf("expected no publish calls on no-op sync, got %d", len(hub.calls))
	}
	if _, err := os.Stat(wtPath); err != nil {
		t.Errorf("expected worktree dir to still exist, stat err = %v", err)
	}
	if !branchExists(t, repoPath, branch) {
		t.Errorf("expected local branch %q to still exist", branch)
	}
}

func TestSyncTask_PreservesExistingPRURLOnRegression(t *testing.T) {
	ctx := context.Background()
	repoPath := initRepo(t)
	branch := "feature-branch"
	wtPath := filepath.Join(t.TempDir(), "wt")
	gitWorktreeAdd(t, repoPath, branch, wtPath)

	getPRHead := func(ctx context.Context, repo repoInfo, branch string) (forge.PRHead, error) {
		return fakePRHead("pushed", "", 0), nil
	}
	s, q, _ := newTestSyncer(t, getPRHead)
	wfID, label := newTestWorkflow(t, q)
	repoID := newTestRepo(t, q, wfID, repoPath, ghURL())
	task := newTestTask(t, q, repoID, wfID, label, branch, wtPath, "pr_open", "https://github.com/acme/widgets/pull/4")

	_ = s.syncTask(ctx, task, repoInfo{ghName: "acme/widgets", path: repoPath})

	updated, err := q.GetTask(ctx, task.ID)
	if err != nil {
		t.Fatalf("get task: %v", err)
	}
	if updated.GitState != "pushed" {
		t.Errorf("git_state = %q, want pushed", updated.GitState)
	}
	if updated.PrUrl != "https://github.com/acme/widgets/pull/4" {
		t.Errorf("pr_url = %q, want the previously-stored url to be preserved", updated.PrUrl)
	}
}

func TestCleanupMergedBranch_NoWorktreePath(t *testing.T) {
	ctx := context.Background()
	repoPath := initRepo(t)
	branch := "feature-branch"
	wtPath := filepath.Join(t.TempDir(), "wt")
	gitWorktreeAdd(t, repoPath, branch, wtPath)
	// Simulate the worktree already having been removed by the workflow
	// engine (e.g. via git worktree remove), leaving only the branch.
	if out, err := exec.Command("git", "-C", repoPath, "worktree", "remove", "--force", wtPath).CombinedOutput(); err != nil {
		t.Fatalf("pre-remove worktree: %v: %s", err, out)
	}

	s, q, _ := newTestSyncer(t, nil)
	wfID, label := newTestWorkflow(t, q)
	repoID := newTestRepo(t, q, wfID, repoPath, ghURL())
	task := newTestTask(t, q, repoID, wfID, label, branch, "", "pr_open", "")

	s.tryMergedCleanup(ctx, task.ID, repoPath, "")

	if branchExists(t, repoPath, branch) {
		t.Errorf("expected local branch %q to be deleted", branch)
	}
}

// TestCleanupMergedBranch_ClearsWorktreePath verifies tryMergedCleanup
// clears the task's worktree_path once it has removed the worktree, so a
// later side effect (the workflow engine's OnTerminal, or a retry of it)
// never trusts a stale path that no longer points at a real directory. This
// is the fix for "Branch push failed" on an already-merged task: previously
// worktree_path was left set after cleanup, and OnTerminal's push attempt
// from that now-missing directory failed.
func TestCleanupMergedBranch_ClearsWorktreePath(t *testing.T) {
	ctx := context.Background()
	repoPath := initRepo(t)
	branch := "feature-branch"
	wtPath := filepath.Join(t.TempDir(), "wt")
	gitWorktreeAdd(t, repoPath, branch, wtPath)

	s, q, _ := newTestSyncer(t, nil)
	wfID, label := newTestWorkflow(t, q)
	repoID := newTestRepo(t, q, wfID, repoPath, ghURL())
	task := newTestTask(t, q, repoID, wfID, label, branch, wtPath, "pr_open", "")

	s.tryMergedCleanup(ctx, task.ID, repoPath, "")

	if _, err := os.Stat(wtPath); !os.IsNotExist(err) {
		t.Errorf("expected worktree dir to be removed, stat err = %v", err)
	}
	updated, err := q.GetTask(ctx, task.ID)
	if err != nil {
		t.Fatalf("get task: %v", err)
	}
	if updated.WorktreePath != "" {
		t.Errorf("worktree_path = %q, want cleared after cleanup", updated.WorktreePath)
	}
}

func TestSweep_SkipsNonGitHubRepo(t *testing.T) {
	ctx := context.Background()
	repoPath := initRepo(t)
	branch := "feature-branch"
	wtPath := filepath.Join(t.TempDir(), "wt")
	gitWorktreeAdd(t, repoPath, branch, wtPath)

	getPRHead := func(ctx context.Context, repo repoInfo, branch string) (forge.PRHead, error) {
		t.Fatalf("getPRHead should not be called for a non-GitHub repo")
		return forge.PRHead{}, nil
	}
	s, q, hub := newTestSyncer(t, getPRHead)
	wfID, label := newTestWorkflow(t, q)
	// No remote URL at all -> not a GitHub repo.
	repoID := newTestRepo(t, q, wfID, repoPath, nil)
	newTestTask(t, q, repoID, wfID, label, branch, wtPath, "", "")

	s.sweep(ctx)

	if len(hub.calls) != 0 {
		t.Fatalf("expected no publish calls, got %d", len(hub.calls))
	}
}

// TestSweep_BackoffSkipsRepoAfterFailure asserts sweep's integration with
// the per-repo backoff mechanism (see backoff.go, #340): a repo whose
// getPRHead call fails on one sweep is skipped entirely (no forge calls at
// all) on the very next sweep, rather than being hammered again identically.
func TestSweep_BackoffSkipsRepoAfterFailure(t *testing.T) {
	ctx := context.Background()
	repoPath := initRepo(t)
	branch := "feature-branch"
	wtPath := filepath.Join(t.TempDir(), "wt")
	gitWorktreeAdd(t, repoPath, branch, wtPath)

	calls := 0
	getPRHead := func(ctx context.Context, repo repoInfo, branch string) (forge.PRHead, error) {
		calls++
		return forge.PRHead{}, errTestForgeFailure
	}
	s, q, _ := newTestSyncer(t, getPRHead)
	s.interval = 30 * time.Second
	wfID, label := newTestWorkflow(t, q)
	repoID := newTestRepo(t, q, wfID, repoPath, ghURL())
	newTestTask(t, q, repoID, wfID, label, branch, wtPath, "", "")

	s.sweep(ctx)
	if calls != 1 {
		t.Fatalf("expected 1 getPRHead call on first (failing) sweep, got %d", calls)
	}

	// Second sweep, immediately after: the repo should now be in backoff and
	// skipped entirely.
	s.sweep(ctx)
	if calls != 1 {
		t.Fatalf("expected getPRHead not to be called again while repo is in backoff, got %d total calls", calls)
	}
}

// TestSweep_BackoffClearsOnSuccess asserts a repo that recovers (a
// successful sweep once its backoff window has elapsed) has its backoff
// state fully cleared, so it's polled normally again rather than staying
// throttled or ramping back down gradually.
func TestSweep_BackoffClearsOnSuccess(t *testing.T) {
	ctx := context.Background()
	repoPath := initRepo(t)
	branch := "feature-branch"
	wtPath := filepath.Join(t.TempDir(), "wt")
	gitWorktreeAdd(t, repoPath, branch, wtPath)

	s, q, _ := newTestSyncer(t, func(ctx context.Context, repo repoInfo, branch string) (forge.PRHead, error) {
		return forge.PRHead{}, nil
	})
	s.interval = 30 * time.Second
	wfID, label := newTestWorkflow(t, q)
	repoID := newTestRepo(t, q, wfID, repoPath, ghURL())
	newTestTask(t, q, repoID, wfID, label, branch, wtPath, "", "")

	// Record a failure whose backoff window has already elapsed (relative
	// to "now"), so the very next sweep both reaches syncTask (isn't skipped
	// by backoffActive) and can observe/clear the backoff on success.
	past := time.Now().Add(-time.Hour)
	s.recordForgeFailure(repoID, past)
	if s.backoffActive(repoID, time.Now()) {
		t.Fatal("expected backoff window (relative to a past failure) to have already elapsed")
	}

	s.sweep(ctx)

	if s.backoffActive(repoID, time.Now()) {
		t.Error("expected backoff to be cleared after a successful sweep")
	}
	failures, _ := s.backoffStatus(repoID, time.Now())
	if failures != 0 {
		t.Errorf("failures = %d, want 0 after a successful sweep clears backoff state", failures)
	}
}

func TestSyncTask_Writeback_PROpened(t *testing.T) {
	ctx := context.Background()
	repoPath := initRepo(t)
	branch := "feature-branch"
	wtPath := filepath.Join(t.TempDir(), "wt")
	gitWorktreeAdd(t, repoPath, branch, wtPath)

	getPRHead := func(ctx context.Context, repo repoInfo, branch string) (forge.PRHead, error) {
		return fakePRHead("pr_open", "https://github.com/acme/widgets/pull/9", 9), nil
	}
	s, q, _, fwb := newTestSyncerWithWriteback(t, getPRHead)
	wfID, label := newTestWorkflow(t, q)
	repoID := newTestRepoWithWriteback(t, q, wfID, repoPath, ghURL(), true)
	task := newSourcedTestTask(t, q, repoID, wfID, label, branch, wtPath, "pushed", "", "acme/widgets#9")
	repo := s.resolveRepoInfo(ctx, repoID)

	_ = s.syncTask(ctx, task, repo)

	if len(fwb.commentCalls) != 1 {
		t.Fatalf("expected 1 PR-opened comment call, got %d: %v", len(fwb.commentCalls), fwb.commentCalls)
	}
	updated, err := q.GetTask(ctx, task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if updated.WritebackPrCommented == 0 {
		t.Error("expected writeback_pr_commented to be set")
	}
}

func TestSyncTask_Writeback_PRMerged(t *testing.T) {
	ctx := context.Background()
	repoPath := initRepo(t)
	branch := "feature-branch"
	wtPath := filepath.Join(t.TempDir(), "wt")
	gitWorktreeAdd(t, repoPath, branch, wtPath)

	getPRHead := func(ctx context.Context, repo repoInfo, branch string) (forge.PRHead, error) {
		return fakePRHead("pr_merged", "https://github.com/acme/widgets/pull/9", 9), nil
	}
	s, q, _, fwb := newTestSyncerWithWriteback(t, getPRHead)
	wfID, label := newTestWorkflow(t, q)
	repoID := newTestRepoWithWriteback(t, q, wfID, repoPath, ghURL(), true)
	task := newSourcedTestTask(t, q, repoID, wfID, label, branch, wtPath, "pr_open", "https://github.com/acme/widgets/pull/9", "acme/widgets#9")
	repo := s.resolveRepoInfo(ctx, repoID)

	_ = s.syncTask(ctx, task, repo)

	if len(fwb.closeCalls) != 1 {
		t.Fatalf("expected 1 close-with-comment call, got %d: %v", len(fwb.closeCalls), fwb.closeCalls)
	}
	// The PR-opened comment flag should also already be set at this point
	// since the task had a PR URL before merging (it would have been marked on
	// an earlier sweep); OnPROpened is a no-op here because PrUrl was already
	// present when this sourced task was created, without going through
	// OnPROpened — so double check the important flag, writeback_closed.
	updated, err := q.GetTask(ctx, task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if updated.WritebackClosed == 0 {
		t.Error("expected writeback_closed to be set")
	}
}

func TestSyncTask_Writeback_DisabledRepo_NoOp(t *testing.T) {
	ctx := context.Background()
	repoPath := initRepo(t)
	branch := "feature-branch"
	wtPath := filepath.Join(t.TempDir(), "wt")
	gitWorktreeAdd(t, repoPath, branch, wtPath)

	getPRHead := func(ctx context.Context, repo repoInfo, branch string) (forge.PRHead, error) {
		return fakePRHead("pr_open", "https://github.com/acme/widgets/pull/9", 9), nil
	}
	s, q, _, fwb := newTestSyncerWithWriteback(t, getPRHead)
	wfID, label := newTestWorkflow(t, q)
	// Write-back NOT enabled on this repo.
	repoID := newTestRepoWithWriteback(t, q, wfID, repoPath, ghURL(), false)
	task := newSourcedTestTask(t, q, repoID, wfID, label, branch, wtPath, "pushed", "", "acme/widgets#9")
	repo := s.resolveRepoInfo(ctx, repoID)

	_ = s.syncTask(ctx, task, repo)

	if len(fwb.commentCalls) != 0 {
		t.Fatalf("expected no writeback calls when repo has writeback disabled, got %v", fwb.commentCalls)
	}
}

// TestNew_WiresRealGHClient verifies New returns a fully-wired Syncer (as
// opposed to the newTestSyncer* helpers above, which construct one manually
// with fakes) — the real construction path used by main.
func TestNew_WiresRealGHClient(t *testing.T) {
	f, err := os.CreateTemp("", "ghsync-new-*.db")
	if err != nil {
		t.Fatal(err)
	}
	_ = f.Close()
	t.Cleanup(func() { _ = os.Remove(f.Name()) })

	db, err := storage.Open(f.Name())
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	hub := &fakeHub{}
	s := New(db.SQL(), hub, 5*time.Minute, nil)
	if s == nil {
		t.Fatal("expected New to return a non-nil Syncer")
	}
	if s.interval != 5*time.Minute {
		t.Errorf("expected interval 5m, got %v", s.interval)
	}
	if s.q == nil || s.hub == nil || s.wb == nil {
		t.Error("expected New to wire queries, hub, and writeback")
	}
	if s.getPRHead == nil || s.getReviews == nil || s.getReviewComments == nil || s.getFailedChecks == nil {
		t.Error("expected New to wire all real ghclient functions")
	}
}

// TestRun_SweepsOnTickerAndStopsOnCancel verifies Run invokes sweep on each
// tick (observed here via a fake getPRHead that signals on a channel) and
// returns promptly once its context is cancelled.
func TestRun_SweepsOnTickerAndStopsOnCancel(t *testing.T) {
	repoPath := initRepo(t)
	branch := "feature-branch"
	wtPath := filepath.Join(t.TempDir(), "wt")
	gitWorktreeAdd(t, repoPath, branch, wtPath)

	swept := make(chan struct{}, 1)
	getPRHead := func(ctx context.Context, repo repoInfo, branch string) (forge.PRHead, error) {
		select {
		case swept <- struct{}{}:
		default:
		}
		return forge.PRHead{}, nil
	}
	s, q, _ := newTestSyncer(t, getPRHead)
	s.interval = 10 * time.Millisecond
	wfID, label := newTestWorkflow(t, q)
	repoID := newTestRepo(t, q, wfID, repoPath, ghURL())
	newTestTask(t, q, repoID, wfID, label, branch, wtPath, "", "")

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		s.Run(ctx)
		close(done)
	}()

	select {
	case <-swept:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for Run to sweep at least once")
	}

	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for Run to return after cancel")
	}
}

func TestSyncTask_MergedClearsPushAndPRSideEffects(t *testing.T) {
	ctx := context.Background()
	repoPath := initRepo(t)
	getPRHead := func(ctx context.Context, repo repoInfo, branch string) (forge.PRHead, error) {
		return fakePRHead("pr_merged", "https://github.com/acme/widgets/pull/1", 1), nil
	}
	s, q, _ := newTestSyncer(t, getPRHead)
	wfID, label := newTestWorkflow(t, q)
	repoID := newTestRepo(t, q, wfID, repoPath, ghURL())
	task := newTestTask(t, q, repoID, wfID, label, "feature-branch", "", "pr_open", "")

	for _, kind := range []string{"terminal", "create_pr", "leave_not_ready"} {
		if err := q.EnqueueTaskSideEffect(ctx, gen.EnqueueTaskSideEffectParams{ID: uuid.NewString(), TaskID: task.ID, Kind: kind}); err != nil {
			t.Fatal(err)
		}
	}
	rows, _ := q.ListDueTaskSideEffects(ctx, gen.ListDueTaskSideEffectsParams{NextAt: time.Now().Add(time.Hour), Limit: 10})
	msg := "boom"
	for _, r := range rows {
		if r.Kind == "create_pr" {
			if err := q.FailTaskSideEffect(ctx, gen.FailTaskSideEffectParams{ID: r.ID, Attempts: 8, LastError: &msg}); err != nil {
				t.Fatal(err)
			}
		}
	}

	_ = s.syncTask(ctx, task, repoInfo{ghName: "acme/widgets", path: repoPath})

	left, err := q.ListDueTaskSideEffects(ctx, gen.ListDueTaskSideEffectsParams{NextAt: time.Now().Add(time.Hour), Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	if len(left) != 1 || left[0].Kind != "leave_not_ready" {
		t.Fatalf("expected only the write-back effect to remain pending, got %+v", left)
	}
	failed, err := q.ListTaskSideEffectsForTasks(ctx, []string{task.ID})
	if err != nil {
		t.Fatal(err)
	}
	if len(failed) != 1 {
		t.Fatalf("expected 1 remaining row, got %+v", failed)
	}
}

// A foreign subtask (different repo from its parent, ADR 0041) mirrors its PR
// state into merge_status; a home subtask and a top-level task are untouched.
func TestSyncTask_ForeignChildMergeStatus(t *testing.T) {
	ctx := context.Background()
	getPRHead := func(ctx context.Context, repo repoInfo, branch string) (forge.PRHead, error) {
		return fakePRHead("pr_merged", "https://github.com/acme/widgets/pull/1", 1), nil
	}
	s, q, _ := newTestSyncer(t, getPRHead)
	wfID, label := newTestWorkflow(t, q)
	repoA := newTestRepo(t, q, wfID, initRepo(t), ghURL())
	repoB := newTestRepo(t, q, wfID, initRepo(t), ghURL())
	parent := newTestTask(t, q, repoA, wfID, label, "", "", "", "")

	mkChild := func(repoID string) gen.Task {
		id := uuid.NewString()
		if _, err := q.CreateSubtask(ctx, gen.CreateSubtaskParams{ID: id, Title: "c", Type: "feature", Label: label, RepoID: repoID, WorkflowID: wfID, ParentTaskID: &parent.ID}); err != nil {
			t.Fatal(err)
		}
		if err := q.SetTaskWorktree(ctx, gen.SetTaskWorktreeParams{Branch: "br-" + id[:8], BaseRef: "main", ID: id}); err != nil {
			t.Fatal(err)
		}
		if _, err := q.SetTaskPR(ctx, gen.SetTaskPRParams{GitState: "pr_open", ID: id}); err != nil {
			t.Fatal(err)
		}
		tk, _ := q.GetTask(ctx, id)
		return tk
	}
	foreign, home := mkChild(repoB), mkChild(repoA)
	top := newTestTask(t, q, repoA, wfID, label, "top-br", "", "pr_open", "")

	var hookCalls []string
	s.OnForeignChildPRChange = func(_ context.Context, parentID string) { hookCalls = append(hookCalls, parentID) }
	for _, tk := range []gen.Task{foreign, home, top} {
		_ = s.syncTask(ctx, tk, repoInfo{ghName: "acme/widgets", path: t.TempDir()})
	}
	if len(hookCalls) != 1 || hookCalls[0] != parent.ID {
		t.Errorf("OnForeignChildPRChange calls = %v, want exactly [%s]", hookCalls, parent.ID)
	}
	want := map[string]string{foreign.ID: "merged", home.ID: "", top.ID: ""}
	for id, ms := range want {
		got, _ := q.GetTask(ctx, id)
		if got.GitState != "pr_merged" {
			t.Fatalf("%s git_state=%q", id, got.GitState)
		}
		if got.MergeStatus != ms {
			t.Errorf("%s merge_status=%q want %q", id, got.MergeStatus, ms)
		}
	}
}

// --- per-repo vs per-task back-off ---

type testAPIErr struct {
	status int
	at     time.Time
}

func (e testAPIErr) Error() string      { return "test api error" }
func (e testAPIErr) HTTPStatus() int    { return e.status }
func (e testAPIErr) RateLimited() bool  { return e.status == 429 }
func (e testAPIErr) RetryAt() time.Time { return e.at }

// branchForge is a getPRHead fake keyed by branch with per-branch call counts.
type branchForge struct {
	results map[string]func() (forge.PRHead, error)
	calls   map[string]int
}

func newBranchForge() *branchForge {
	return &branchForge{results: map[string]func() (forge.PRHead, error){}, calls: map[string]int{}}
}

func (b *branchForge) get(ctx context.Context, repo repoInfo, branch string) (forge.PRHead, error) {
	b.calls[branch]++
	if f, ok := b.results[branch]; ok {
		return f()
	}
	return forge.PRHead{}, errTestForgeFailure
}

func (b *branchForge) total() int {
	n := 0
	for _, c := range b.calls {
		n += c
	}
	return n
}

func (b *branchForge) ok(branch, state string) {
	b.results[branch] = func() (forge.PRHead, error) {
		return fakePRHead(state, "https://github.com/acme/widgets/pull/1", 0), nil
	}
}

func (b *branchForge) fail(branch string, err error) {
	b.results[branch] = func() (forge.PRHead, error) { return forge.PRHead{}, err }
}

func gitState(t *testing.T, q *gen.Queries, id string) string {
	t.Helper()
	task, err := q.GetTask(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	return task.GitState
}

func TestSweep_OneTaskFails_OthersStillUpdate(t *testing.T) {
	// Whichever position the failing task has in the newest-first order, the
	// other tasks update, the repo is not backed off, and the failing task
	// waits on its own.
	for _, failing := range []string{"b1", "b2", "b3"} {
		t.Run(failing, func(t *testing.T) {
			ctx := context.Background()
			bf := newBranchForge()
			s, q, _ := newTestSyncer(t, bf.get)
			s.interval = 30 * time.Second
			wfID, label := newTestWorkflow(t, q)
			repoID := newTestRepo(t, q, wfID, initRepo(t), ghURL())
			ids := map[string]string{}
			for _, br := range []string{"b1", "b2", "b3"} {
				ids[br] = newTestTask(t, q, repoID, wfID, label, br, "", "pushed", "").ID
				bf.ok(br, "pr_merged")
			}
			bf.fail(failing, errTestForgeFailure)

			s.sweep(ctx)

			for br, id := range ids {
				got := gitState(t, q, id)
				if br == failing && got == "pr_merged" {
					t.Errorf("%s: failing task updated", br)
				}
				if br != failing && got != "pr_merged" {
					t.Errorf("%s: git_state = %q, want pr_merged", br, got)
				}
			}
			if s.backoffActive(repoID, time.Now()) {
				t.Error("repo must not be backed off when only one task fails")
			}
			if !s.taskBackoffActive(ids[failing], time.Now()) {
				t.Error("failing task should be in its own back-off")
			}
			before := bf.calls[failing]
			s.sweep(ctx)
			if bf.calls[failing] != before {
				t.Error("failing task polled again during its own wait")
			}
		})
	}
}

func TestSweep_AllTasksFail_RepoBacksOff(t *testing.T) {
	ctx := context.Background()
	bf := newBranchForge()
	s, q, _ := newTestSyncer(t, bf.get)
	s.interval = 30 * time.Second
	wfID, label := newTestWorkflow(t, q)
	repoID := newTestRepo(t, q, wfID, initRepo(t), ghURL())
	for _, br := range []string{"b1", "b2", "b3"} {
		newTestTask(t, q, repoID, wfID, label, br, "", "pushed", "")
	}
	s.sweep(ctx)
	if bf.total() != 3 {
		t.Fatalf("calls = %d, want 3 (all tasks visited)", bf.total())
	}
	if !s.backoffActive(repoID, time.Now()) {
		t.Fatal("repo should be backed off when every task failed")
	}
	s.sweep(ctx)
	if bf.total() != 3 {
		t.Fatalf("calls = %d after second sweep, want 3", bf.total())
	}
}

func TestSweep_RateLimitStopsRepoImmediately_OtherReposUnaffected(t *testing.T) {
	ctx := context.Background()
	bf := newBranchForge()
	s, q, _ := newTestSyncer(t, bf.get)
	s.interval = 30 * time.Second
	wfID, label := newTestWorkflow(t, q)
	repoA := newTestRepo(t, q, wfID, initRepo(t), ghURL())
	repoB := newTestRepo(t, q, wfID, initRepo(t), ghURL())
	reset := time.Now().Add(20 * time.Minute)
	for _, br := range []string{"a1", "a2", "a3"} {
		newTestTask(t, q, repoA, wfID, label, br, "", "pushed", "")
		bf.fail(br, testAPIErr{status: 429, at: reset})
	}
	tb := newTestTask(t, q, repoB, wfID, label, "bb", "", "pushed", "")
	bf.ok("bb", "pr_merged")

	s.sweep(ctx)

	if n := bf.calls["a1"] + bf.calls["a2"] + bf.calls["a3"]; n != 1 {
		t.Fatalf("repo A calls = %d, want 1", n)
	}
	n, remaining := s.backoffStatus(repoA, time.Now())
	if n != 1 || remaining < 19*time.Minute {
		t.Fatalf("repo A backoff failures=%d remaining=%v, want >=19m", n, remaining)
	}
	if s.backoffActive(repoB, time.Now()) {
		t.Error("repo B must not be backed off")
	}
	if gitState(t, q, tb.ID) != "pr_merged" {
		t.Error("repo B task not synced")
	}
}

func TestSweep_FailingTaskRecovers(t *testing.T) {
	ctx := context.Background()
	bf := newBranchForge()
	s, q, _ := newTestSyncer(t, bf.get)
	s.interval = 30 * time.Second
	wfID, label := newTestWorkflow(t, q)
	repoID := newTestRepo(t, q, wfID, initRepo(t), ghURL())
	task := newTestTask(t, q, repoID, wfID, label, "b1", "", "pushed", "")
	bf.ok("b1", "pr_merged")
	s.recordTaskFailure(task.ID, time.Now().Add(-time.Hour))

	s.sweep(ctx)

	if s.taskBackoffActive(task.ID, time.Now()) {
		t.Error("task back-off still active")
	}
	if n, _ := s.taskBackoffStatus(task.ID, time.Now()); n != 0 {
		t.Errorf("failures = %d, want cleared", n)
	}
	if gitState(t, q, task.ID) != "pr_merged" {
		t.Error("state not updated")
	}
}

func TestRefreshTask_DuringTaskBackoff(t *testing.T) {
	bf := newBranchForge()
	s, q, _ := newTestSyncer(t, bf.get)
	s.interval = 30 * time.Second
	wfID, label := newTestWorkflow(t, q)
	repoID := newTestRepo(t, q, wfID, initRepo(t), ghURL())
	task := newTestTask(t, q, repoID, wfID, label, "b1", "", "pushed", "")
	s.recordTaskFailure(task.ID, time.Now())
	if !s.taskBackoffActive(task.ID, time.Now()) {
		t.Fatal("setup: task should be in back-off")
	}

	// Task-only failure: still calls the forge, grows task wait, no repo back-off.
	s.refreshTask(task.ID)
	if bf.calls["b1"] != 1 {
		t.Fatalf("refresh calls = %d, want 1 despite task back-off", bf.calls["b1"])
	}
	if s.backoffActive(repoID, time.Now()) {
		t.Error("task-only refresh failure must not back off the repo")
	}
	if n, _ := s.taskBackoffStatus(task.ID, time.Now()); n != 2 {
		t.Errorf("task failures = %d, want 2", n)
	}

	// Success clears the task's back-off.
	bf.ok("b1", "pr_merged")
	s.refreshTask(task.ID)
	if s.taskBackoffActive(task.ID, time.Now()) {
		t.Error("task back-off should clear on refresh success")
	}
}
