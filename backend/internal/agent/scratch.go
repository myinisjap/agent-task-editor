package agent

import (
	"context"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/myinisjap/agent-task-editor/backend/internal/gitcmd"
)

// DefaultBranchSHA resolves the repo's default branch ref and its commit SHA.
func DefaultBranchSHA(ctx context.Context, repoPath string) (ref, sha string, err error) {
	ref, err = DefaultBaseRef(ctx, repoPath)
	if err != nil {
		return "", "", err
	}
	if !gitcmd.IsValidRef(ref) {
		return "", "", fmt.Errorf("unsafe default branch ref %q", ref)
	}
	out, err := gitcmd.Output(ctx, repoPath, "rev-parse", "--verify", ref+"^{commit}")
	if err != nil {
		return "", "", fmt.Errorf("resolve %s: %w", ref, err)
	}
	return ref, strings.TrimSpace(string(out)), nil
}

// ScratchOptions tunes NewScratchCheckout.
type ScratchOptions struct {
	// Parent, when non-empty, is an existing directory the checkout is created
	// in (at Parent/Name). Close then removes only the checkout, not Parent.
	// Empty means a fresh temp root owned (and removed) by the checkout.
	Parent string
	// Name is the checkout dir name under Parent (default "repo").
	Name string
	// BeforeReadOnly runs after the worktree is added and before it is made
	// read-only (copy attachments, materialize skills, ...).
	BeforeReadOnly func(dir string) error
}

// ScratchCheckout is a scratch detached worktree of one commit, made
// read-only on disk so even a run as the same OS user cannot modify it.
type ScratchCheckout struct {
	Dir      string
	repoPath string
	ownsRoot bool
}

// NewScratchCheckout adds a detached worktree of sha. The repo's own worktree
// dir and branches are untouched; nothing is pushed.
func NewScratchCheckout(ctx context.Context, repoPath, sha string, opts ScratchOptions) (*ScratchCheckout, error) {
	if !gitcmd.IsValidRef(sha) {
		return nil, fmt.Errorf("invalid sha %q", sha)
	}
	name := opts.Name
	if name == "" {
		name = "repo"
	}
	root := opts.Parent
	owns := false
	if root == "" {
		var err error
		root, err = os.MkdirTemp("", "ate-repomap-")
		if err != nil {
			return nil, err
		}
		owns = true
	}
	dir := filepath.Join(root, name)
	cleanup := func() {
		if owns {
			_ = os.RemoveAll(root)
		} else {
			_ = os.RemoveAll(dir)
		}
	}
	lock := RepoGitLock(repoPath)
	lock.Lock()
	out, err := gitcmd.Combined(ctx, repoPath, "worktree", "add", "--detach", dir, sha)
	lock.Unlock()
	if err != nil {
		cleanup()
		return nil, fmt.Errorf("git worktree add: %w: %s", err, strings.TrimSpace(string(out)))
	}
	c := &ScratchCheckout{Dir: dir, repoPath: repoPath, ownsRoot: owns}
	if owns {
		if err := os.Chmod(root, 0o755); err != nil {
			c.Close()
			return nil, err
		}
	}
	if opts.BeforeReadOnly != nil {
		if err := opts.BeforeReadOnly(dir); err != nil {
			c.Close()
			return nil, err
		}
	}
	makeReadOnly(dir)
	return c, nil
}

// Close removes the checkout and its git admin entry. Idempotent.
func (c *ScratchCheckout) Close() {
	if c == nil || c.Dir == "" {
		return
	}
	makeWritable(c.Dir)
	ctx := context.Background()
	lock := RepoGitLock(c.repoPath)
	lock.Lock()
	_ = gitcmd.Run(ctx, c.repoPath, "worktree", "remove", "--force", c.Dir)
	_ = gitcmd.Run(ctx, c.repoPath, "worktree", "prune")
	lock.Unlock()
	if c.ownsRoot {
		_ = os.RemoveAll(filepath.Dir(c.Dir))
	} else {
		_ = os.RemoveAll(c.Dir)
	}
	c.Dir = ""
}

func makeReadOnly(dir string) {
	_ = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.Type()&fs.ModeSymlink != 0 {
			return nil
		}
		if info, ierr := d.Info(); ierr == nil {
			_ = os.Chmod(p, info.Mode().Perm()&^0o222)
		}
		return nil
	})
}

func makeWritable(dir string) {
	// Directories first (top-down) so their children become reachable.
	_ = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if d != nil && d.Type()&fs.ModeSymlink == 0 {
			if info, ierr := d.Info(); ierr == nil {
				_ = os.Chmod(p, info.Mode().Perm()|0o200)
			}
		}
		return nil
	})
}

// IsReadOnly reports whether the checkout root rejects new files (used by
// tests and as a post-condition before a run). Always true when running as
// root, which ignores permission bits... callers must not rely on it there.
func (c *ScratchCheckout) IsReadOnly() bool {
	f, err := os.CreateTemp(c.Dir, ".probe-")
	if err == nil {
		name := f.Name()
		_ = f.Close()
		_ = os.Remove(name)
		return false
	}
	return true
}
