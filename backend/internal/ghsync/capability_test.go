package ghsync

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/myinisjap/agent-task-editor/backend/internal/automerge"
	"github.com/myinisjap/agent-task-editor/backend/internal/forge"
	"github.com/myinisjap/agent-task-editor/backend/internal/storage/gen"
)

type limitedAPIErr struct{ testAPIErr }

func (limitedAPIErr) RateLimited() bool { return true }

// capSetup builds a repo with tasks t1 (oldest) .. t3 (newest). t3 and t2 have
// open PRs; t1's PR is merged.
func capSetup(t *testing.T) (*Syncer, *gen.Queries, string, map[string]gen.Task, *map[string]int) {
	t.Helper()
	heads := map[string]forge.PRHead{}
	calls := map[string]int{}
	s, q, _ := newTestSyncer(t, func(_ context.Context, _ repoInfo, br string) (forge.PRHead, error) {
		calls[br]++
		return heads[br], nil
	})
	s.interval = 30 * time.Second
	wfID, label := newTestWorkflow(t, q)
	repoID := newTestRepo(t, q, wfID, initRepo(t), ghURL())
	tasks := map[string]gen.Task{}
	for i, br := range []string{"t1", "t2", "t3"} {
		tasks[br] = newTestTask(t, q, repoID, wfID, label, br, "", "pr_open", "")
		st := "pr_open"
		if br == "t1" {
			st = "pr_merged"
		}
		heads[br] = forge.PRHead{Number: i + 1, HeadSHA: "sha" + br, State: st, UpdatedAt: "2024-01-01T00:00:00Z"}
	}
	return s, q, repoID, tasks, &calls
}

func assertCapOK(t *testing.T, s *Syncer, q *gen.Queries, repoID string, tasks map[string]gen.Task) {
	t.Helper()
	if gitState(t, q, tasks["t1"].ID) != "pr_merged" {
		t.Error("oldest task not updated to pr_merged")
	}
	if s.backoffActive(repoID, time.Now()) {
		t.Error("repo must not be backed off")
	}
	for br, tk := range tasks {
		if s.taskBackoffActive(tk.ID, time.Now()) {
			t.Errorf("%s: task back-off active", br)
		}
	}
}

func TestSweep_ChecksForbidden_OlderTasksStillUpdate(t *testing.T) {
	ctx := context.Background()
	s, q, repoID, tasks, _ := capSetup(t)
	n := 0
	s.getFailedChecks = func(context.Context, repoInfo, int) ([]forge.Check, error) {
		n++
		return nil, testAPIErr{status: 403}
	}
	s.sweep(ctx)
	assertCapOK(t, s, q, repoID, tasks)
	if n != 1 {
		t.Fatalf("failed-checks calls = %d, want 1", n)
	}
	s.sweep(ctx)
	if n != 1 {
		t.Fatalf("failed-checks calls = %d after 2nd sweep, want 1 (cached)", n)
	}
}

func TestSweep_ReviewsForbidden_OlderTasksStillUpdate(t *testing.T) {
	ctx := context.Background()
	s, q, repoID, tasks, _ := capSetup(t)
	n := 0
	s.getReviews = func(context.Context, repoInfo, int) ([]forge.Review, error) {
		n++
		return nil, testAPIErr{status: 403}
	}
	s.sweep(ctx)
	assertCapOK(t, s, q, repoID, tasks)
	if n != 1 {
		t.Fatalf("reviews calls = %d, want 1", n)
	}
}

func TestSweep_PRHeadForbidden_StopsRepo(t *testing.T) {
	ctx := context.Background()
	bf := newBranchForge()
	s, q, _ := newTestSyncer(t, bf.get)
	s.interval = 30 * time.Second
	wfID, label := newTestWorkflow(t, q)
	repoID := newTestRepo(t, q, wfID, initRepo(t), ghURL())
	for _, br := range []string{"b1", "b2", "b3"} {
		newTestTask(t, q, repoID, wfID, label, br, "", "pushed", "")
		bf.fail(br, testAPIErr{status: 403})
	}
	s.sweep(ctx)
	if bf.total() != 1 {
		t.Fatalf("calls = %d, want 1", bf.total())
	}
	if !s.backoffActive(repoID, time.Now()) {
		t.Fatal("repo should be backed off")
	}
}

func TestSweep_ChecksUnauthorizedOrRateLimited_StopsRepo(t *testing.T) {
	for name, e := range map[string]error{
		"401":         testAPIErr{status: 401},
		"429":         testAPIErr{status: 429, at: time.Now().Add(time.Hour)},
		"403 limited": limitedAPIErr{testAPIErr{status: 403, at: time.Now().Add(time.Hour)}},
	} {
		t.Run(name, func(t *testing.T) {
			s, q, repoID, tasks, calls := capSetup(t)
			s.getFailedChecks = func(context.Context, repoInfo, int) ([]forge.Check, error) { return nil, e }
			s.sweep(context.Background())
			// created_at is second-resolution, so the visit order of the tied
			// tasks is arbitrary. The first visited task fails in checks; the
			// repo then stops, so exactly one basic lookup runs and at most
			// one task (the first visited) is updated.
			if total := (*calls)["t1"] + (*calls)["t2"] + (*calls)["t3"]; total != 1 {
				t.Errorf("head calls = %d, want 1", total)
			}
			merged := 0
			for _, tk := range tasks {
				if gitState(t, q, tk.ID) == "pr_merged" {
					merged++
				}
			}
			if merged > 1 {
				t.Errorf("%d tasks updated, want at most the first visited one", merged)
			}
			if !s.backoffActive(repoID, time.Now()) {
				t.Error("repo should be backed off")
			}
		})
	}
}

func TestSweep_PermissionComesBack(t *testing.T) {
	ctx := context.Background()
	s, q, repoID, tasks, _ := capSetup(t)
	n := 0
	s.getFailedChecks = func(context.Context, repoInfo, int) ([]forge.Check, error) {
		n++
		return []forge.Check{{Name: "ci", Bucket: "fail"}}, nil
	}
	ri := repoInfo{ghName: "acme/widgets", repo: mustGetRepo(t, q, repoID)}
	s.recordCapabilityDenied(ri, capChecks, testAPIErr{status: 403}, time.Now().Add(-2*capabilityRetryAfter))
	s.sweep(ctx)
	if n == 0 {
		t.Fatal("call not retried after expiry")
	}
	if s.capabilityDenied(repoID, capChecks, time.Now()) {
		t.Fatal("denial not cleared")
	}
	st, err := q.GetTaskPRReviewState(ctx, tasks["t3"].ID)
	if err != nil || st.LastFailedCheckSha == nil {
		t.Fatalf("failed check not ingested: %+v %v", st, err)
	}
}

func TestSyncTask_AutoMergeHeldWhileChecksUnreadable(t *testing.T) {
	ctx := context.Background()
	head := forge.PRHead{Number: 1, HeadSHA: "sha1", BaseRef: "main", Mergeable: forge.MergeableClean, State: "pr_open", URL: "https://github.com/acme/widgets/pull/1"}
	s, q, _ := newTestSyncerFull(t,
		func(context.Context, repoInfo, string) (forge.PRHead, error) { return head, nil },
		func(context.Context, repoInfo, int) ([]forge.Review, error) { return nil, nil },
		func(context.Context, repoInfo, int) ([]forge.PRReviewComment, error) { return nil, nil },
		func(context.Context, repoInfo, int) ([]forge.Check, error) { return nil, nil },
		true)
	calls := 0
	s.getChecks = func(context.Context, repoInfo, int) ([]forge.Check, error) {
		calls++
		return nil, testAPIErr{status: 403}
	}
	wfID, label := mustCreateSimpleWorkflow(t, q)
	repoID := uuid.NewString()
	if _, err := q.CreateRepo(ctx, gen.CreateRepoParams{
		ID: repoID, Name: "widgets", Path: t.TempDir(), RemoteUrl: ghURL(), WorkflowID: &wfID,
		AutoMergeMode: "when_green", AutoMergeMethod: "squash",
	}); err != nil {
		t.Fatal(err)
	}
	task := newTestTask(t, q, repoID, wfID, label, "feature-branch", "", "pr_open", "https://github.com/acme/widgets/pull/1")
	ri := repoInfo{ghName: "acme/widgets", repo: mustGetRepo(t, q, repoID)}
	for i := 0; i < 3; i++ {
		if err := s.syncTask(ctx, task, ri); err != nil {
			t.Fatalf("syncTask err = %v", err)
		}
		row, err := q.GetTaskAutoMerge(ctx, task.ID)
		if err != nil || row.State != automerge.StateWaiting || row.Reason != automerge.ReasonChecksUnreadable {
			t.Fatalf("row=%+v err=%v", row, err)
		}
	}
	if calls != 1 {
		t.Fatalf("getChecks calls = %d, want 1 (cached)", calls)
	}
	n, _ := q.CountTaskSideEffectsOfKind(ctx, gen.CountTaskSideEffectsOfKindParams{TaskID: task.ID, Kind: "auto_merge"})
	if n != 0 {
		t.Fatalf("merge queued: %d", n)
	}
}
