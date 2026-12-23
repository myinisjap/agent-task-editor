package gitcmd

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestEnsureExcludedLinkedWorktree(t *testing.T) {
	ctx := context.Background()
	repo := t.TempDir()
	run := func(dir string, args ...string) {
		if out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("%v: %s", err, out)
		}
	}
	run(repo, "init", "-b", "main")
	run(repo, "-c", "user.name=a", "-c", "user.email=a@b", "commit", "--allow-empty", "-m", "i")
	wt := filepath.Join(t.TempDir(), "wt")
	run(repo, "worktree", "add", "-b", "f", wt)
	ex := filepath.Join(repo, ".git", "info", "exclude")
	if err := os.WriteFile(ex, []byte("keep"), 0o644); err != nil { // no trailing newline
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		if err := EnsureExcluded(ctx, wt, "/.task_attachments/"); err != nil {
			t.Fatal(err)
		}
	}
	b, _ := os.ReadFile(ex)
	if string(b) != "keep\n/.task_attachments/\n" {
		t.Fatalf("got %q", b)
	}
	_ = os.MkdirAll(filepath.Join(wt, ".task_attachments"), 0o755)
	_ = os.WriteFile(filepath.Join(wt, ".task_attachments", "a"), nil, 0o644)
	out, _ := exec.Command("git", "-C", wt, "status", "--porcelain").Output()
	if strings.Contains(string(out), "task_attachments") {
		t.Fatalf("not ignored: %s", out)
	}
}
