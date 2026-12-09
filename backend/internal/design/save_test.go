package design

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

func TestCleanSavePath(t *testing.T) {
	bad := []string{"../x", "/abs", "a/../../b", ".git/x", "a/.GIT/x", `a\b`, "", ".", "C:/x", "a\x00b", strings.Repeat("a", 256)}
	for _, p := range bad {
		if _, err := CleanSavePath(p); !errors.Is(err, ErrInvalidSave) {
			t.Errorf("%q: want ErrInvalidSave, got %v", p, err)
		}
	}
	got, err := CleanSavePath(" docs/designs/foo/ ")
	if err != nil || got != "docs/designs/foo" {
		t.Fatalf("got %q %v", got, err)
	}
}

func TestSlugAndRender(t *testing.T) {
	if g := Slug("Hello, Wörld! Design", "x"); g != "hello-w-rld-design" {
		t.Errorf("slug %q", g)
	}
	if g := Slug("日本語", "ABCD-1234-zzzz"); g != "design-abcd1234" {
		t.Errorf("fallback %q", g)
	}
	if g := Slug(strings.Repeat("ab ", 40), "x"); len(g) > 50 || strings.HasSuffix(g, "-") {
		t.Errorf("long %q", g)
	}
	now := time.Date(2025, 3, 4, 0, 0, 0, 0, time.UTC)
	cases := map[string]string{
		"":                "docs/designs/s/",
		"d/{slug}/{date}": "d/s/2025-03-04",
		"d/{{slug}}":      "d/s",
		"d/{slug}{date}":  "d/s2025-03-04",
		"d/{x}/{slug}":    "d/{x}/s",
	}
	for in, want := range cases {
		if got := RenderSavePath(in, "s", now); got != want {
			t.Errorf("%q: got %q want %q", in, got, want)
		}
	}
}

func git(t *testing.T, dir string, args ...string) string {
	t.Helper()
	c := exec.Command("git", append([]string{"-C", dir}, args...)...)
	c.Env = append(os.Environ(), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@t", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@t")
	out, err := c.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v %s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func TestSaveGit(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	ctx := context.Background()
	root := t.TempDir()
	bare := filepath.Join(root, "bare.git")
	repo := filepath.Join(root, "repo")
	git(t, root, "init", "--bare", bare)
	git(t, root, "init", repo)
	_ = os.MkdirAll(filepath.Join(repo, "docs/designs/foo"), 0o755)
	_ = os.WriteFile(filepath.Join(repo, "docs/designs/foo/spec.md"), []byte("old"), 0o644)
	_ = os.WriteFile(filepath.Join(repo, "README.md"), []byte("r"), 0o644)
	_ = os.WriteFile(filepath.Join(repo, "notes"), []byte("n"), 0o644)
	git(t, repo, "add", ".")
	git(t, repo, "commit", "-m", "init")
	git(t, repo, "remote", "add", "origin", bare)
	sha := git(t, repo, "rev-parse", "HEAD")

	files := []SaveFile{{Path: "spec.md", Content: []byte("new")}, {Path: "img/a.png", Content: []byte("x")}}
	tg, err := TargetPaths("docs/designs/foo", files)
	if err != nil {
		t.Fatal(err)
	}
	if err := CheckOverwrite(ctx, repo, sha, "docs/designs/foo", tg); err != nil {
		t.Fatalf("spec.md overwrite should be ok: %v", err)
	}
	if err := CheckOverwrite(ctx, repo, sha, "docs/x", []string{"notes"}); !errors.Is(err, ErrInvalidSave) {
		t.Errorf("README: %v", err)
	}
	if err := CheckOverwrite(ctx, repo, sha, "notes", nil); !errors.Is(err, ErrInvalidSave) {
		t.Errorf("dir is file: %v", err)
	}
	if err := CheckOverwrite(ctx, repo, sha, "notes/sub", nil); !errors.Is(err, ErrInvalidSave) {
		t.Errorf("parent is file: %v", err)
	}
	if _, err := TargetPaths("d", []SaveFile{{Path: "../x"}}); !errors.Is(err, ErrInvalidSave) {
		t.Errorf("unsafe artifact: %v", err)
	}

	in := CommitInput{RepoPath: repo, BaseSHA: sha, Branch: "design/foo", Dir: "docs/designs/foo",
		Message: "docs(design): foo", Files: files}
	c1, err := CommitToBranch(ctx, in)
	if err != nil || c1 == "" {
		t.Fatalf("commit: %v", err)
	}
	if got := git(t, repo, "show", "design/foo:docs/designs/foo/spec.md"); got != "new" {
		t.Errorf("content %q", got)
	}
	if err := PushBranch(ctx, repo, "design/foo"); err != nil {
		t.Fatal(err)
	}
	if git(t, bare, "rev-parse", "design/foo") != c1 {
		t.Error("push did not land")
	}
	// Retry: the branch is reset from base and recommitted; pushing again works.
	c2, err := CommitToBranch(ctx, in)
	if err != nil {
		t.Fatalf("recommit: %v", err)
	}
	if err := PushBranch(ctx, repo, "design/foo"); err != nil {
		t.Fatalf("repush %s: %v", c2, err)
	}
	// Identical content on top of a base that already has it.
	git(t, repo, "checkout", "-q", "-b", "other", "design/foo")
	in.BaseSHA = git(t, repo, "rev-parse", "HEAD")
	if _, err := CommitToBranch(ctx, CommitInput{RepoPath: repo, BaseSHA: in.BaseSHA, Branch: "design/bar",
		Dir: in.Dir, Message: "m", Files: files}); !errors.Is(err, ErrNothingToSave) {
		t.Errorf("want ErrNothingToSave, got %v", err)
	}
	if wl := git(t, repo, "worktree", "list"); strings.Count(wl, "\n") != 0 {
		t.Errorf("worktree leaked:\n%s", wl)
	}
}

func TestSanitizeGitError(t *testing.T) {
	g := SanitizeGitError("fatal: https://user:tok@github.com/o/r.git denied")
	if strings.Contains(g, "tok") || !strings.Contains(g, "https://***@github.com") {
		t.Errorf("%q", g)
	}
	if len(SanitizeGitError(strings.Repeat("x", 900))) > 510 {
		t.Error("not capped")
	}
}

func TestSingleRepo(t *testing.T) {
	ok := []PlannedTask{{RepoID: "r"}, {RepoID: "r"}}
	if err := SingleRepo("r", ok); err != nil {
		t.Fatal(err)
	}
	for name, p := range map[string][]PlannedTask{
		"other":   {{RepoID: "r"}, {RepoID: "x"}},
		"related": {{RepoID: "r", RelatedRepoIDs: []string{"x"}}},
		"empty":   nil,
	} {
		if err := SingleRepo("r", p); !errors.Is(err, ErrInvalidSave) {
			t.Errorf("%s: err = %v", name, err)
		}
	}
}

func TestCommitFilesInWorktree(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	for _, a := range [][]string{{"init", "-b", "main"}, {"config", "user.email", "t@e.com"}, {"config", "user.name", "t"}, {"commit", "--allow-empty", "-m", "i"}} {
		if out, err := exec.Command("git", append([]string{"-C", dir}, a...)...).CombinedOutput(); err != nil {
			t.Fatalf("%v: %s", err, out)
		}
	}
	files := []SaveFile{{Path: "spec.md", Content: []byte("x")}}
	sha, err := CommitFilesInWorktree(ctx, dir, dir, "docs/d", "msg", "", "", files)
	if err != nil || sha == "" {
		t.Fatalf("sha=%q err=%v", sha, err)
	}
	if _, err := CommitFilesInWorktree(ctx, dir, dir, "docs/d", "msg", "", "", files); !errors.Is(err, ErrNothingToSave) {
		t.Fatalf("second call err = %v", err)
	}
}
