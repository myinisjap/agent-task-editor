package prflow

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/myinisjap/agent-task-editor/backend/internal/storage/gen"
)

func TestBuildBody(t *testing.T) {
	task := gen.Task{
		Title:       "Fix login redirect",
		Description: "Users land on a blank page after login.",
		AgentNotes:  "Reordered the redirect guard.",
	}
	body := BuildBody(task, []string{"Fix redirect order", "Add regression test"})

	for _, want := range []string{
		"Users land on a blank page",
		"### What changed",
		"Reordered the redirect guard.",
		"### Commits",
		"- Fix redirect order",
		"- Add regression test",
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("body missing %q:\n%s", want, body)
		}
	}

	// Empty sections are omitted, not rendered as empty headers.
	bare := BuildBody(gen.Task{Title: "x"}, nil)
	if strings.Contains(bare, "### What changed") || strings.Contains(bare, "### Commits") {
		t.Fatalf("bare body should omit empty sections:\n%q", bare)
	}
}

type fakeStore struct{ called bool }

func (f *fakeStore) GetTask(context.Context, string) (gen.Task, error) {
	return gen.Task{}, errors.New("unused")
}
func (f *fakeStore) GetRepo(context.Context, string) (gen.Repo, error) {
	return gen.Repo{}, errors.New("unused")
}
func (f *fakeStore) ListSubtasks(context.Context, *string) ([]gen.Task, error) { return nil, nil }
func (f *fakeStore) ListWorkflowDependencyEdges(context.Context, string) ([]gen.ListWorkflowDependencyEdgesRow, error) {
	return nil, nil
}

func (f *fakeStore) SetTaskPR(_ context.Context, _ gen.SetTaskPRParams) (gen.Task, error) {
	f.called = true
	return gen.Task{}, nil
}

func TestCreateForTask_Preconditions(t *testing.T) {
	remote := "https://example.invalid/not/a/forge"
	cases := []struct {
		name string
		task gen.Task
		repo gen.Repo
	}{
		{"no branch", gen.Task{}, gen.Repo{}},
		{"review-only PR task", gen.Task{Branch: "pr-review-1-x", Source: "github_pr"}, gen.Repo{RemoteUrl: &remote}},
		{"no remote", gen.Task{Branch: "b"}, gen.Repo{}},
		{"unsupported forge", gen.Task{Branch: "b"}, gen.Repo{RemoteUrl: &remote}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			store := &fakeStore{}
			_, _, err := New(store, nil).CreateForTask(context.Background(), tc.task, tc.repo)
			if err == nil {
				t.Fatal("expected error")
			}
			if !IsPrecondition(err) || IsUpstream(err) {
				t.Errorf("expected precondition error, got %v", err)
			}
			if store.called {
				t.Error("store must not be touched on a precondition failure")
			}
		})
	}
}

func TestGitDir(t *testing.T) {
	dir := t.TempDir()
	repo := gen.Repo{Path: "/repo/main"}

	if got := GitDir(gen.Task{WorktreePath: dir}, repo); got != dir {
		t.Errorf("existing worktree: got %q, want %q", got, dir)
	}
	if got := GitDir(gen.Task{WorktreePath: filepath.Join(dir, "gone")}, repo); got != repo.Path {
		t.Errorf("missing worktree: got %q, want repo path", got)
	}
	if got := GitDir(gen.Task{}, repo); got != repo.Path {
		t.Errorf("no worktree: got %q, want repo path", got)
	}
	file := filepath.Join(dir, "f.txt")
	if err := os.WriteFile(file, []byte("x"), 0o644); err != nil {
		t.Fatalf("write file: %v", err)
	}
	if got := GitDir(gen.Task{WorktreePath: file}, repo); got != repo.Path {
		t.Errorf("plain file worktree: got %q, want repo path", got)
	}
}

func TestBranchCommits_InvalidRefs(t *testing.T) {
	if got := BranchCommits(context.Background(), t.TempDir(), "--no-index", "main"); got != nil {
		t.Errorf("invalid base ref: got %v, want nil", got)
	}
	if got := BranchCommits(context.Background(), t.TempDir(), "main", "a..b"); got != nil {
		t.Errorf("invalid branch: got %v, want nil", got)
	}
}

func TestOutboxDisposition(t *testing.T) {
	remote := "https://example.invalid/not/a/forge"
	empty := ""
	cases := []struct {
		name       string
		task       gen.Task
		repo       gen.Repo
		skip, perm bool
	}{
		{"no branch", gen.Task{}, gen.Repo{}, true, false},
		{"review-only", gen.Task{Branch: "b", Source: "github_pr"}, gen.Repo{RemoteUrl: &remote}, true, false},
		{"nil remote", gen.Task{Branch: "b"}, gen.Repo{}, true, false},
		{"empty remote", gen.Task{Branch: "b"}, gen.Repo{RemoteUrl: &empty}, true, false},
		{"unsupported forge", gen.Task{Branch: "b"}, gen.Repo{RemoteUrl: &remote}, false, true},
	}
	for _, tc := range cases {
		_, _, err := New(&fakeStore{}, nil).CreateForTask(context.Background(), tc.task, tc.repo)
		skip, perm := OutboxDisposition(err)
		if skip != tc.skip || perm != tc.perm {
			t.Errorf("%s: skip=%v perm=%v, want %v/%v (err %v)", tc.name, skip, perm, tc.skip, tc.perm, err)
		}
		if !IsPrecondition(err) {
			t.Errorf("%s: must stay a precondition for the HTTP endpoint", tc.name)
		}
	}
	if skip, perm := OutboxDisposition(errors.New("push rejected")); skip || perm {
		t.Error("transient errors must be retried")
	}
	if skip, perm := OutboxDisposition(nil); skip || perm {
		t.Error("nil is neither")
	}
}

func TestCommitsAhead(t *testing.T) {
	dir := t.TempDir()
	run := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@t", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@t")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	run("init", "-q", "-b", "main")
	run("commit", "-q", "--allow-empty", "-m", "base")
	run("branch", "feat")
	ctx := context.Background()
	if n, err := CommitsAhead(ctx, dir, "main", "feat"); err != nil || n != 0 {
		t.Fatalf("n=%d err=%v", n, err)
	}
	run("checkout", "-q", "feat")
	run("commit", "-q", "--allow-empty", "-m", "work")
	if n, err := CommitsAhead(ctx, dir, "main", "feat"); err != nil || n != 1 {
		t.Fatalf("n=%d err=%v", n, err)
	}
	if _, err := CommitsAhead(ctx, dir, "--bad", "feat"); err == nil {
		t.Fatal("invalid ref must error")
	}
}
