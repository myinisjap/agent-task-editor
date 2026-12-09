package agent

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func gitOut(t *testing.T, dir string, args ...string) string {
	t.Helper()
	out, err := gitRunner(context.Background(), dir, args...)
	if err != nil {
		t.Fatalf("git %v: %v: %s", args, err, out)
	}
	return string(out)
}

func TestScratchCheckout_TempRoot(t *testing.T) {
	repo := initRepo(t)
	_, sha, err := DefaultBranchSHA(context.Background(), repo)
	if err != nil {
		t.Fatal(err)
	}
	co, err := NewScratchCheckout(context.Background(), repo, sha, ScratchOptions{})
	if err != nil {
		t.Fatal(err)
	}
	dir := co.Dir
	if os.Geteuid() != 0 && !co.IsReadOnly() {
		t.Error("checkout accepts new files")
	}
	co.Close()
	co.Close() // idempotent
	if _, err := os.Stat(filepath.Dir(dir)); !os.IsNotExist(err) {
		t.Errorf("owned temp root left behind: %v", err)
	}
	if out := gitOut(t, repo, "worktree", "list"); strings.Count(out, "\n") != 1 {
		t.Errorf("worktree entry left behind:\n%s", out)
	}
}

func TestScratchCheckout_ParentAndHook(t *testing.T) {
	repo := initRepo(t)
	_, sha, _ := DefaultBranchSHA(context.Background(), repo)
	parent := t.TempDir()
	branches := gitOut(t, repo, "branch")
	co, err := NewScratchCheckout(context.Background(), repo, sha, ScratchOptions{
		Parent: parent, Name: "main",
		BeforeReadOnly: func(dir string) error {
			return os.WriteFile(filepath.Join(dir, "extra.txt"), []byte("x"), 0o644)
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if co.Dir != filepath.Join(parent, "main") {
		t.Errorf("dir = %s", co.Dir)
	}
	if _, err := os.Stat(filepath.Join(co.Dir, "extra.txt")); err != nil {
		t.Errorf("hook file missing: %v", err)
	}
	if os.Geteuid() != 0 {
		if !co.IsReadOnly() {
			t.Error("checkout accepts new files")
		}
		if err := os.WriteFile(filepath.Join(co.Dir, "extra.txt"), []byte("y"), 0o644); err == nil {
			t.Error("hook-written file still writable after read-only")
		}
	}
	if got := gitOut(t, repo, "branch"); got != branches {
		t.Errorf("branches changed: %q -> %q", branches, got)
	}
	co.Close()
	if _, err := os.Stat(parent); err != nil {
		t.Errorf("parent removed: %v", err)
	}
	if _, err := os.Stat(co.Dir); err == nil {
		t.Error("checkout dir left behind")
	}
	if out := gitOut(t, repo, "worktree", "list"); strings.Count(out, "\n") != 1 {
		t.Errorf("worktree entry left behind:\n%s", out)
	}
}

func TestScratchCheckout_HookErrorCleansUp(t *testing.T) {
	repo := initRepo(t)
	_, sha, _ := DefaultBranchSHA(context.Background(), repo)
	parent := t.TempDir()
	_, err := NewScratchCheckout(context.Background(), repo, sha, ScratchOptions{
		Parent: parent, BeforeReadOnly: func(string) error { return os.ErrInvalid },
	})
	if err == nil {
		t.Fatal("want error")
	}
	if ents, _ := os.ReadDir(parent); len(ents) != 0 {
		t.Errorf("parent not empty: %v", ents)
	}
	if out := gitOut(t, repo, "worktree", "list"); strings.Count(out, "\n") != 1 {
		t.Errorf("worktree entry left behind:\n%s", out)
	}
}
