package repomap

import (
	"context"
	"os"
	"sort"
	"strconv"
	"strings"

	"github.com/myinisjap/agent-task-editor/backend/internal/agent"
	"github.com/myinisjap/agent-task-editor/backend/internal/gitcmd"
)

// BranchInfo is the default branch's current tip.
type BranchInfo struct {
	Ref string
	SHA string
}

// DefaultBranch resolves the repo's default branch ref and its commit SHA.
func DefaultBranch(ctx context.Context, repoPath string) (BranchInfo, error) {
	ref, sha, err := agent.DefaultBranchSHA(ctx, repoPath)
	if err != nil {
		return BranchInfo{}, err
	}
	return BranchInfo{Ref: ref, SHA: sha}, nil
}

// CommitsBehind counts commits on ref that are not in sha. -1 means unknown
// (sha is not a commit of this repo any more).
func CommitsBehind(ctx context.Context, repoPath, sha, ref string) int {
	if !gitcmd.IsValidRef(sha) || !gitcmd.IsValidRef(ref) {
		return -1
	}
	out, err := gitcmd.Output(ctx, repoPath, "rev-list", "--count", sha+".."+ref)
	if err != nil {
		return -1
	}
	n, err := strconv.Atoi(strings.TrimSpace(string(out)))
	if err != nil {
		return -1
	}
	return n
}

// topLevel lists the top-level entry names of a commit's tree.
func topLevel(ctx context.Context, repoPath, rev string) ([]string, error) {
	out, err := gitcmd.Output(ctx, repoPath, "ls-tree", "--name-only", rev)
	if err != nil {
		return nil, err
	}
	var names []string
	for _, l := range strings.Split(string(out), "\n") {
		if l = strings.TrimSpace(l); l != "" {
			names = append(names, l)
		}
	}
	sort.Strings(names)
	return names, nil
}

// LayoutChanged reports whether the set of top-level files and directories
// differs between sha and ref. Unknown (error) counts as changed.
func LayoutChanged(ctx context.Context, repoPath, sha, ref string) bool {
	if !gitcmd.IsValidRef(sha) || !gitcmd.IsValidRef(ref) {
		return true
	}
	a, err1 := topLevel(ctx, repoPath, sha)
	b, err2 := topLevel(ctx, repoPath, ref)
	if err1 != nil || err2 != nil {
		return true
	}
	return strings.Join(a, "\x00") != strings.Join(b, "\x00")
}

// Checkout is a scratch detached worktree of one commit, made read-only on
// disk. The implementation lives in the agent package (design runs reuse it;
// repomap imports agent, so the helper cannot live here).
type Checkout = agent.ScratchCheckout

// NewCheckout adds a detached worktree of sha under a fresh temp dir. The
// repo's own worktree dir and branches are untouched; nothing is pushed.
func NewCheckout(ctx context.Context, repoPath, sha string) (*Checkout, error) {
	return agent.NewScratchCheckout(ctx, repoPath, sha, agent.ScratchOptions{})
}

// ExistingDocs returns the top-level doc files (AGENTS.md, CLAUDE.md, README*)
// present in the checkout; the map points to them instead of restating them.
func ExistingDocs(dir string) []string {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var docs []string
	for _, e := range entries {
		n := e.Name()
		up := strings.ToUpper(n)
		if e.IsDir() {
			continue
		}
		if up == "AGENTS.MD" || up == "CLAUDE.MD" || up == "README" || strings.HasPrefix(up, "README.") {
			docs = append(docs, n)
		}
	}
	sort.Strings(docs)
	return docs
}

// AddDocPointers appends a pointer line to the Overview page naming the
// repo's existing docs (deterministic, independent of what the model wrote).
func AddDocPointers(pages []Page, docs []string) []Page {
	if len(docs) == 0 {
		return pages
	}
	quoted := make([]string, len(docs))
	for i, d := range docs {
		quoted[i] = "`" + d + "`"
	}
	line := "\n\n**Existing docs (read these; this map does not restate them):** " + strings.Join(quoted, ", ")
	for i := range pages {
		if pages[i].Slug == "overview" && !strings.Contains(pages[i].Body, "Existing docs (read these") {
			body := truncate(pages[i].Body, MaxPageChars-len([]rune(line)))
			pages[i].Body = body + line
		}
	}
	return pages
}

func dirExists(p string) bool { return gitcmd.DirExists(p) }

func runsAsRoot() bool { return os.Geteuid() == 0 }

// fetch refreshes remote refs, best effort (no remote or no network is fine).
func fetch(ctx context.Context, repoPath string) {
	lock := agent.RepoGitLock(repoPath)
	lock.Lock()
	defer lock.Unlock()
	_, _ = gitcmd.CombinedNoPrompt(ctx, repoPath, "fetch", "--prune")
}
