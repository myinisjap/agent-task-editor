package agent

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func attGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v: %s", args, err, out)
	}
	return string(out)
}

func linkedWT(t *testing.T) (repo, wt string) {
	repo = initRepo(t)
	wt = filepath.Join(t.TempDir(), "wt")
	attGit(t, repo, "worktree", "add", "-b", "feat", wt)
	return
}

func mkImg(t *testing.T) string {
	p := filepath.Join(t.TempDir(), "x.png")
	if err := os.WriteFile(p, []byte("png"), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestAttachmentsNotCommitted(t *testing.T) {
	ctx := context.Background()
	repo, wt := linkedWT(t)
	if err := copyAttachmentsToWorktree(ctx, wt, []string{mkImg(t)}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(wt, attachmentsDir, "x.png")); err != nil {
		t.Fatal(err)
	}
	ex, _ := os.ReadFile(filepath.Join(repo, ".git", "info", "exclude"))
	if !strings.Contains(string(ex), "/.task_attachments/") {
		t.Fatalf("exclude missing: %s", ex)
	}
	_ = os.WriteFile(filepath.Join(wt, "code.go"), []byte("package x\n"), 0o644)
	attGit(t, wt, "add", "-A")
	if s := attGit(t, wt, "diff", "--cached", "--name-only"); strings.Contains(s, attachmentsDir) {
		t.Fatalf("staged: %s", s)
	}
	if err := commitIfDirty(ctx, wt, "m", "n", "n@e.com"); err != nil {
		t.Fatal(err)
	}
	if s := attGit(t, wt, "show", "--name-only", "--format=", "HEAD"); strings.TrimSpace(s) != "code.go" {
		t.Fatalf("commit files: %q", s)
	}
	d, err := diffAgainstBase(ctx, wt, "main", "feat")
	if err != nil || strings.Contains(d, attachmentsDir) {
		t.Fatalf("diff: %v %s", err, d)
	}
}

func TestAttachmentsOnlyAndForceAddedAndLeftover(t *testing.T) {
	ctx := context.Background()
	_, wt := linkedWT(t)
	// leftover dir, no exclude written yet
	_ = os.MkdirAll(filepath.Join(wt, attachmentsDir), 0o755)
	_ = os.WriteFile(filepath.Join(wt, attachmentsDir, "x.png"), []byte("p"), 0o644)
	head := attGit(t, wt, "rev-parse", "HEAD")
	if err := commitIfDirty(ctx, wt, "m", "n", "n@e.com"); err != nil {
		t.Fatal(err)
	}
	if attGit(t, wt, "rev-parse", "HEAD") != head {
		t.Fatal("unexpected commit")
	}
	if clean, err := worktreeClean(ctx, wt); err != nil || !clean {
		t.Fatalf("clean=%v err=%v", clean, err)
	}
	// force add + code change
	attGit(t, wt, "add", "-f", attachmentsDir+"/x.png")
	_ = os.WriteFile(filepath.Join(wt, "a.go"), []byte("package a\n"), 0o644)
	if err := commitIfDirty(ctx, wt, "m", "n", "n@e.com"); err != nil {
		t.Fatal(err)
	}
	if s := attGit(t, wt, "show", "--name-only", "--format=", "HEAD"); strings.TrimSpace(s) != "a.go" {
		t.Fatalf("commit files: %q", s)
	}
	if _, err := os.Stat(filepath.Join(wt, attachmentsDir, "x.png")); err != nil {
		t.Fatal("file removed from disk")
	}
}

func TestAttachmentsTrackedByRepoLeftAlone(t *testing.T) {
	ctx := context.Background()
	repo := initRepo(t)
	_ = os.MkdirAll(filepath.Join(repo, attachmentsDir), 0o755)
	_ = os.WriteFile(filepath.Join(repo, attachmentsDir, "keep.txt"), []byte("a"), 0o644)
	attGit(t, repo, "add", "-A")
	attGit(t, repo, "commit", "-m", "track")
	wt := filepath.Join(t.TempDir(), "wt")
	attGit(t, repo, "worktree", "add", "-b", "feat", wt)
	_ = os.WriteFile(filepath.Join(wt, attachmentsDir, "keep.txt"), []byte("b"), 0o644)
	if err := commitIfDirty(ctx, wt, "m", "n", "n@e.com"); err != nil {
		t.Fatal(err)
	}
	if s := attGit(t, wt, "show", "--name-only", "--format=", "HEAD"); !strings.Contains(s, "keep.txt") {
		t.Fatalf("modification not committed: %q", s)
	}
	if _, err := os.Stat(filepath.Join(wt, attachmentsDir, "keep.txt")); err != nil {
		t.Fatal(err)
	}
}
