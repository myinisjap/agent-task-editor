package agent

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/myinisjap/agent-task-editor/backend/internal/agent/runtime"
	"github.com/myinisjap/agent-task-editor/backend/internal/storage/gen"
)

type fakeVerifier struct {
	mu      sync.Mutex
	req     VerifyRequest
	res     VerifyResult
	block   chan struct{}
	started chan struct{}
	panicky bool
	dirSeen bool
}

func (f *fakeVerifier) Verify(ctx context.Context, req VerifyRequest) VerifyResult {
	f.mu.Lock()
	f.req = req
	_, err := os.Stat(req.Dir)
	f.dirSeen = err == nil
	f.mu.Unlock()
	if f.started != nil {
		f.started <- struct{}{}
	}
	if f.block != nil {
		<-f.block
	}
	if f.panicky {
		panic("boom")
	}
	return f.res
}

func waitTry(t *testing.T, r *VerifyTryRunner, repoID string) VerifyTryState {
	t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	for time.Now().Before(deadline) {
		if st, ok := r.Get(repoID); ok && st.Status != VerifyTryRunning {
			return st
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("try did not finish")
	return VerifyTryState{}
}

// assertCleaned checks the scratch worktree is gone and the repo is untouched.
func assertCleaned(t *testing.T, repoPath, id string) {
	t.Helper()
	// The runner removes the worktree in a deferred step after publishing the
	// final state, so wait on the real signal (id unregistered).
	deadline := time.Now().Add(10 * time.Second)
	for ScratchWorktreeActive(id) && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if ScratchWorktreeActive(id) {
		t.Fatal("scratch still active")
	}
	if _, err := os.Stat(repoPath + "/.ate-worktrees/" + id); !os.IsNotExist(err) {
		t.Errorf("worktree dir remains: %v", err)
	}
	out, _ := exec.Command("git", "-C", repoPath, "worktree", "list", "--porcelain").CombinedOutput()
	if n := strings.Count(string(out), "worktree "); n != 1 {
		t.Errorf("worktree list has %d entries:\n%s", n, out)
	}
	br, _ := exec.Command("git", "-C", repoPath, "branch", "--list").CombinedOutput()
	if strings.Contains(string(br), "verify-try") || strings.TrimSpace(string(br)) != "* main" {
		t.Errorf("unexpected branches: %s", br)
	}
}

func newTry(v Verifier) *VerifyTryRunner {
	r := NewVerifyTryRunner(context.Background(), v)
	r.prep = func(context.Context, []runtime.Pin, string) error { return nil }
	return r
}

func TestVerifyTry_CleansUpAfterOutcomes(t *testing.T) {
	zero, one := 0, 1
	cases := []struct {
		name   string
		v      *fakeVerifier
		prep   error
		status string
	}{
		{"pass", &fakeVerifier{res: VerifyResult{Status: VerifyPass, ExitCode: &zero, Output: "ok"}}, nil, VerifyPass},
		{"fail", &fakeVerifier{res: VerifyResult{Status: VerifyFail, ExitCode: &one, Output: "bad"}}, nil, VerifyFail},
		{"timeout", &fakeVerifier{res: VerifyResult{Status: VerifyTimeout}}, nil, VerifyTimeout},
		{"panic", &fakeVerifier{panicky: true}, nil, VerifyError},
		{"prep error", &fakeVerifier{}, errors.New("mise broke"), VerifyError},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			repo := initRepo(t)
			r := newTry(c.v)
			repoRow := gen.Repo{ID: "r1", Path: repo}
			if c.prep != nil {
				repoRow.RuntimeLanguages = `[{"id":"go","version":"1.22"}]`
				r.prep = func(context.Context, []runtime.Pin, string) error { return c.prep }
			}
			st, err := r.Start(repoRow, "true", time.Minute)
			if err != nil {
				t.Fatal(err)
			}
			got := waitTry(t, r, "r1")
			if got.Status != c.status {
				t.Errorf("status = %s (%s), want %s", got.Status, got.OutputTail, c.status)
			}
			if c.name == "timeout" && !got.TimedOut {
				t.Error("timed_out not set")
			}
			assertCleaned(t, repo, st.ID)
		})
	}
}

func TestVerifyTry_ConcurrencyGuard(t *testing.T) {
	v := &fakeVerifier{block: make(chan struct{}), started: make(chan struct{}, 4), res: VerifyResult{Status: VerifyPass}}
	r := newTry(v)
	repoA, repoB := initRepo(t), initRepo(t)
	if _, err := r.Start(gen.Repo{ID: "a", Path: repoA}, "true", time.Minute); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Start(gen.Repo{ID: "a", Path: repoA}, "true", time.Minute); !errors.Is(err, ErrVerifyTryRunning) {
		t.Fatalf("second start err = %v", err)
	}
	<-v.started
	if !v.dirSeen {
		t.Error("worktree dir missing while verifying")
	}
	if _, err := r.Start(gen.Repo{ID: "b", Path: repoB}, "true", time.Minute); err != nil {
		t.Fatalf("different repo: %v", err)
	}
	<-v.started
	close(v.block)
	waitTry(t, r, "a")
	waitTry(t, r, "b")
	if _, err := r.Start(gen.Repo{ID: "a", Path: repoA}, "true", time.Minute); err != nil {
		t.Fatalf("start after finish: %v", err)
	}
	waitTry(t, r, "a")
}

func TestVerifyTry_RequestAndTail(t *testing.T) {
	var lines []string
	for i := 0; i < 250; i++ {
		lines = append(lines, "line")
	}
	zero := 0
	v := &fakeVerifier{res: VerifyResult{Status: VerifyPass, ExitCode: &zero, Output: strings.Join(lines, "\n")}}
	r := newTry(v)
	var prepDir string
	r.prep = func(_ context.Context, pins []runtime.Pin, dir string) error { prepDir = dir; return nil }
	repo := initRepo(t)
	st, _ := r.Start(gen.Repo{ID: "r", Path: repo, RuntimeLanguages: `[{"id":"go","version":"1.22"}]`}, "make test", 30*time.Second)
	got := waitTry(t, r, "r")
	if v.req.MaxOutputBytes != VerifyTryMaxOutputBytes || v.req.Command != "make test" || v.req.Timeout != 30*time.Second {
		t.Errorf("req = %+v", v.req)
	}
	if v.req.Runtime == nil || len(v.req.Runtime.Pins) != 1 || prepDir != v.req.Dir {
		t.Errorf("runtime = %+v prepDir=%q", v.req.Runtime, prepDir)
	}
	if !strings.HasSuffix(v.req.Dir, st.ID) {
		t.Errorf("dir = %s", v.req.Dir)
	}
	if n := len(strings.Split(got.OutputTail, "\n")); n != VerifyTryMaxLines || !got.Truncated {
		t.Errorf("tail lines = %d truncated=%v", n, got.Truncated)
	}
	assertCleaned(t, repo, st.ID)
}
