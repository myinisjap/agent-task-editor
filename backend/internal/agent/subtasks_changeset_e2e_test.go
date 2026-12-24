package agent

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/myinisjap/agent-task-editor/backend/internal/storage/gen"
)

// changeSetEnv is the New Task change-set shape: a parent in repo A that never
// ran (no branch, no worktree) and is blocked by children. The workflow lets
// the parent's "assemble" label be dispatched (integration run) and its
// success lands on "verify", a create_pr label.
type changeSetEnv struct {
	h        *subtaskHarness
	wfID     string
	repoAID  string
	repoBID  string
	repoB    string
	parentID string

	mu  sync.Mutex
	prs []gen.Task // tasks OnCreatePR ran for
}

func (e *changeSetEnv) prTasks() []gen.Task {
	e.mu.Lock()
	defer e.mu.Unlock()
	return append([]gen.Task(nil), e.prs...)
}

func newChangeSetEnv(t *testing.T) *changeSetEnv {
	t.Helper()
	h := newSubtaskHarness(t)
	ctx := context.Background()
	e := &changeSetEnv{h: h, wfID: uuid.NewString(), repoAID: uuid.NewString(), repoBID: uuid.NewString()}

	if _, err := h.q.CreateWorkflow(ctx, gen.CreateWorkflowParams{ID: e.wfID, Name: "ChangeSet"}); err != nil {
		t.Fatal(err)
	}
	for i, l := range []struct {
		name         string
		ignore, term int64
		pr           int64
	}{{"gate", 1, 0, 0}, {"work", 0, 0, 0}, {"done", 0, 1, 0}, {"assemble", 0, 0, 0}, {"verify", 0, 0, 1}} {
		if _, err := h.q.CreateWorkflowLabel(ctx, gen.CreateWorkflowLabelParams{
			ID: uuid.NewString(), WorkflowID: e.wfID, Name: l.name, Color: "#000", SortOrder: int64(i),
			AgentIgnore: l.ignore, IsTerminal: l.term, CreatePr: l.pr,
		}); err != nil {
			t.Fatal(err)
		}
	}
	sp := func(s string) *string { return &s }
	for _, tr := range [][2]string{{"work", "done"}, {"assemble", "verify"}} {
		if _, err := h.q.CreateWorkflowTransition(ctx, gen.CreateWorkflowTransitionParams{
			ID: uuid.NewString(), WorkflowID: e.wfID, FromLabel: tr[0], ToLabel: tr[1], TriggerType: "agent", Path: sp("success"),
		}); err != nil {
			t.Fatal(err)
		}
	}

	e.repoB = initRepo(t)
	bare := filepath.Join(t.TempDir(), "origin.git")
	gitIn(t, e.repoB, "clone", "--bare", e.repoB, bare)
	gitIn(t, e.repoB, "remote", "add", "origin", bare)
	gitIn(t, e.repoB, "fetch", "origin")
	gitIn(t, e.repoB, "remote", "set-head", "origin", "main")
	if _, err := h.q.CreateRepo(ctx, gen.CreateRepoParams{ID: e.repoAID, Name: "a", Path: h.repo, WorkflowID: &e.wfID}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.q.CreateRepo(ctx, gen.CreateRepoParams{ID: e.repoBID, Name: "b", Path: e.repoB, WorkflowID: &e.wfID, RemoteUrl: &bare}); err != nil {
		t.Fatal(err)
	}
	pc, err := h.q.CreateProviderConfig(ctx, gen.CreateProviderConfigParams{ID: uuid.NewString(), Name: "fake-provider", Provider: "fake", Model: "none", Env: `{}`})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.q.CreateAgentConfig(ctx, gen.CreateAgentConfigParams{
		ID: uuid.NewString(), Name: "fake", ProviderConfigID: pc.ID, Labels: `["work","assemble"]`, MaxRetries: 1, RetryBackoffSecs: 1,
	}); err != nil {
		t.Fatal(err)
	}

	// Foreign child: stub the PR opener. Parent PR: stub the create_pr hook.
	h.coord.OpenPR = func(ctx context.Context, task gen.Task, _ gen.Repo) (string, error) {
		if _, err := h.q.SetTaskPR(ctx, gen.SetTaskPRParams{GitState: "pr_open", PrUrl: "https://example.invalid/pr/b", ID: task.ID}); err != nil {
			return "", err
		}
		return "pr_open", nil
	}
	h.engine.SideEffectBackoff = func(int) time.Duration { return 0 }
	h.engine.OnCreatePR = func(ctx context.Context, task gen.Task) error {
		e.mu.Lock()
		e.prs = append(e.prs, task)
		e.mu.Unlock()
		_, err := h.q.SetTaskPR(ctx, gen.SetTaskPRParams{GitState: "pr_open", PrUrl: "https://example.invalid/pr/a", ID: task.ID})
		return err
	}

	e.parentID = uuid.NewString()
	if _, err := h.q.CreateTask(ctx, gen.CreateTaskParams{ID: e.parentID, Title: "parent", WorkflowID: e.wfID, RepoID: e.repoAID, Label: "gate", Attachments: "[]"}); err != nil {
		t.Fatal(err)
	}
	return e
}

// child adds a blocking child in repoID on the "work" label.
func (e *changeSetEnv) child(t *testing.T, repoID, title string) string {
	t.Helper()
	ctx := context.Background()
	cid := uuid.NewString()
	if _, err := e.h.q.CreateSubtask(ctx, gen.CreateSubtaskParams{
		ID: cid, Title: title, Type: "feature", Label: "work", RepoID: repoID, WorkflowID: e.wfID, ParentTaskID: &e.parentID,
	}); err != nil {
		t.Fatal(err)
	}
	if err := e.h.q.CreateTaskDependency(ctx, gen.CreateTaskDependencyParams{TaskID: e.parentID, DependsOnTaskID: cid}); err != nil {
		t.Fatal(err)
	}
	return cid
}

// release moves the parent from the gate to "assemble", where it waits for its children.
func (e *changeSetEnv) release(t *testing.T) {
	t.Helper()
	if _, err := e.h.q.UpdateTaskLabel(context.Background(), gen.UpdateTaskLabelParams{Label: "assemble", ID: e.parentID}); err != nil {
		t.Fatal(err)
	}
}

// requireParentRanAndOpenedPR waits for the parent to run on wantBranch and
// reach its create_pr label, and returns the final task.
func (e *changeSetEnv) requireParentRanAndOpenedPR(t *testing.T, wantBranch string) gen.Task {
	t.Helper()
	p := pollT(t, e.h.q, e.parentID, func(tk gen.Task) bool { return tk.Label == "verify" && tk.GitState == "pr_open" }, "parent runs and gets its PR")
	if p.Branch != wantBranch {
		t.Fatalf("parent branch changed: %q -> %q", wantBranch, p.Branch)
	}
	prs := e.prTasks()
	if len(prs) != 1 || prs[0].ID != e.parentID || prs[0].Branch != wantBranch {
		t.Fatalf("create_pr calls = %+v, want exactly one for the parent on %q", prs, wantBranch)
	}
	if !sliceHas(lsTree(t, e.h.repo, wantBranch), "file-"+short8(e.parentID)+".txt") {
		t.Fatalf("parent's own run did not commit on branch %q", wantBranch)
	}
	return p
}

// TestE2E_ChangeSetHomeChildWithoutParentBranch: a change-set parent that never
// ran, with two children in its own repo and one in another. The first home
// merge provisions the parent's branch, both home children land on it, the
// foreign child is not merged into A, and the parent then runs on that branch
// and gets its PR.
func TestE2E_ChangeSetHomeChildWithoutParentBranch(t *testing.T) {
	e := newChangeSetEnv(t)
	ctx := context.Background()
	home1, home2 := e.child(t, e.repoAID, "home one"), e.child(t, e.repoAID, "home two")
	foreign := e.child(t, e.repoBID, "foreign")
	e.release(t)

	for _, id := range []string{home1, home2} {
		pollT(t, e.h.q, id, func(tk gen.Task) bool { return tk.MergeStatus == "merged" }, "home child merged")
	}
	pollT(t, e.h.q, foreign, func(tk gen.Task) bool { return tk.MergeStatus == "pr_open" }, "foreign child pr_open")

	p := pollT(t, e.h.q, e.parentID, func(tk gen.Task) bool { return tk.Branch != "" }, "parent provisioned")
	branch := p.Branch
	p = e.requireParentRanAndOpenedPR(t, branch)
	if p.WorktreePath == "" {
		t.Fatal("parent worktree path not recorded")
	}
	files := lsTree(t, e.h.repo, branch)
	for _, id := range []string{home1, home2} {
		if !sliceHas(files, "file-"+short8(id)+".txt") {
			t.Fatalf("home child %s missing from parent branch: %v", id, files)
		}
		c, _ := e.h.q.GetTask(ctx, id)
		if br, _ := exec.Command("git", "-C", e.h.repo, "branch", "--list", c.Branch).CombinedOutput(); strings.TrimSpace(string(br)) != "" {
			t.Fatalf("home child branch should be deleted: %s", br)
		}
	}
	if sliceHas(files, "file-"+short8(foreign)+".txt") {
		t.Fatal("foreign child's work leaked into the parent branch")
	}
}

// TestE2E_ChangeSetHomeChildConflict: two home children edit the same file.
// The second merge-back conflicts and takes the conflict route; the parent's
// integration run resolves it, then the parent gets its PR.
func TestE2E_ChangeSetHomeChildConflict(t *testing.T) {
	e := newChangeSetEnv(t)
	e.h.setFileName(func(string) string { return "clash.txt" })
	home1, home2 := e.child(t, e.repoAID, "home one"), e.child(t, e.repoAID, "home two")
	e.release(t)

	p := pollT(t, e.h.q, e.parentID, func(tk gen.Task) bool { return tk.Branch != "" }, "parent provisioned")
	e.requireParentRanAndOpenedPRClash(t, p.Branch)
	// AfterParentRun marks the resolved child merged after the parent's
	// transition, so it may lag the PR; poll instead of reading once.
	for _, id := range []string{home1, home2} {
		pollT(t, e.h.q, id, func(tk gen.Task) bool { return tk.MergeStatus == "merged" }, "child merged (one via the resolution run)")
	}
}

// requireParentRanAndOpenedPRClash is requireParentRanAndOpenedPR for runs where
// every agent writes the same file name.
func (e *changeSetEnv) requireParentRanAndOpenedPRClash(t *testing.T, wantBranch string) {
	t.Helper()
	p := pollT(t, e.h.q, e.parentID, func(tk gen.Task) bool { return tk.Label == "verify" && tk.GitState == "pr_open" }, "parent resolves the conflict and gets its PR")
	if p.Branch != wantBranch {
		t.Fatalf("parent branch changed: %q -> %q", wantBranch, p.Branch)
	}
	if prs := e.prTasks(); len(prs) != 1 || prs[0].Branch != wantBranch {
		t.Fatalf("create_pr calls = %+v", prs)
	}
}

// TestE2E_ChangeSetMergeFailureShowsInNeedsYou: provisioning the parent's
// worktree is impossible, so the child's terminal effect fails and is parked
// as a failed side effect with its reason (what Needs you lists). The child
// stays pending and the parent stays blocked. After the obstruction is removed,
// Retry lands the work and the parent runs and gets its PR.
func TestE2E_ChangeSetMergeFailureShowsInNeedsYou(t *testing.T) {
	e := newChangeSetEnv(t)
	ctx := context.Background()
	obstruction := filepath.Join(e.h.repo, worktreeDir, e.parentID)
	if err := os.MkdirAll(filepath.Dir(obstruction), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(obstruction, []byte("in the way"), 0o644); err != nil {
		t.Fatal(err)
	}
	home := e.child(t, e.repoAID, "home")
	e.release(t)

	deadline := time.Now().Add(20 * time.Second)
	var failed bool
	for time.Now().Before(deadline) && !failed {
		rows, err := e.h.q.ListTaskSideEffectsForTasks(ctx, []string{home})
		if err != nil {
			t.Fatal(err)
		}
		for _, r := range rows {
			if r.Kind == "terminal" && r.Status == "failed" {
				if r.LastError == nil || !strings.Contains(*r.LastError, "provision parent worktree") {
					t.Fatalf("failed effect has no reason: %+v", r)
				}
				failed = true
			}
		}
		// The outbox worker polls every 5s; with zero backoff each retry is due at
		// once, so run the due effects directly (the documented synchronous entry,
		// safe next to the worker: effects are claimed) instead of waiting out eight ticks.
		e.h.engine.DrainSideEffects(ctx)
		time.Sleep(10 * time.Millisecond)
	}
	if !failed {
		t.Fatal("terminal side effect never parked as failed")
	}
	c, _ := e.h.q.GetTask(ctx, home)
	if c.MergeStatus != "pending" {
		t.Fatalf("child merge_status=%q, want pending", c.MergeStatus)
	}
	if p, _ := e.h.q.GetTask(ctx, e.parentID); p.Label != "assemble" || p.Branch != "" {
		t.Fatalf("parent should still be blocked: label=%q branch=%q", p.Label, p.Branch)
	}

	if err := os.Remove(obstruction); err != nil {
		t.Fatal(err)
	}
	if n, err := e.h.engine.RetrySideEffects(ctx, home); err != nil || n != 1 {
		t.Fatalf("retry: n=%d err=%v", n, err)
	}
	pollT(t, e.h.q, home, func(tk gen.Task) bool { return tk.MergeStatus == "merged" }, "child merged after retry")
	p := pollT(t, e.h.q, e.parentID, func(tk gen.Task) bool { return tk.Branch != "" }, "parent provisioned")
	e.requireParentRanAndOpenedPR(t, p.Branch)
}

// TestE2E_ChangeSetStuckParentRecoversOnStart: the state the old code left
// behind (child terminal, merge_status ”, terminal effect gone, parent without
// a branch) is requeued by RecoverStuckMerges, as on server start; the parent
// then gets its branch, runs and opens its PR.
func TestE2E_ChangeSetStuckParentRecoversOnStart(t *testing.T) {
	e := newChangeSetEnv(t)
	ctx := context.Background()
	h := e.h

	// Hand-built finished child: terminal label, branch with committed work.
	cid := e.child(t, e.repoAID, "stuck home")
	// Park the child on the gate first so the dispatcher leaves it alone while
	// the worktree is built, then drop it on the terminal label with no effect.
	if _, err := h.q.UpdateTaskLabel(ctx, gen.UpdateTaskLabelParams{Label: "gate", ID: cid}); err != nil {
		t.Fatal(err)
	}
	wt, br, base, err := provisionWorktree(ctx, h.repo, cid, "stuck home")
	if err != nil {
		t.Fatal(err)
	}
	if err := h.q.SetTaskWorktree(ctx, gen.SetTaskWorktreeParams{Branch: br, WorktreePath: wt, BaseRef: base, ID: cid}); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wt, "stuck.txt"), []byte("old work\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitIn(t, wt, "add", "-A")
	gitIn(t, wt, "-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "-m", "old work")
	if _, err := h.q.UpdateTaskLabel(ctx, gen.UpdateTaskLabelParams{Label: "done", ID: cid}); err != nil {
		t.Fatal(err)
	}
	e.release(t)

	// Nothing merges it on its own: the effect was never queued.
	time.Sleep(200 * time.Millisecond)
	if c, _ := h.q.GetTask(ctx, cid); c.MergeStatus != "" {
		t.Fatalf("child merge_status=%q, want '' (stuck)", c.MergeStatus)
	}
	if n := h.coord.RecoverStuckMerges(ctx); n != 1 {
		t.Fatalf("recovered %d, want 1", n)
	}
	pollT(t, h.q, cid, func(tk gen.Task) bool { return tk.MergeStatus == "merged" }, "stuck child merged")
	p := pollT(t, h.q, e.parentID, func(tk gen.Task) bool { return tk.Branch != "" }, "parent provisioned")
	e.requireParentRanAndOpenedPR(t, p.Branch)
	if !sliceHas(lsTree(t, h.repo, p.Branch), "stuck.txt") {
		t.Fatal("recovered child's work missing from parent branch")
	}
}
