package agent

import (
	"github.com/myinisjap/agent-task-editor/backend/internal/gitcmd"

	"context"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

// worktreeDir is the subdirectory under a repo where per-task worktrees live.
const worktreeDir = ".ate-worktrees"

// safeIDSegment matches a task/session id safe to use as a single path segment:
// no separators, no "..", no shell-meaningful characters. IDs are UUIDs, so
// this is a defense-in-depth check against path traversal / injection.
var safeIDSegment = regexp.MustCompile(`^[A-Za-z0-9._-]+$`)

// repoGitLocks serializes ref-mutating git operations within a single repo.
// Git worktrees share one object/ref store, so concurrent commits, merges,
// branch deletes, and worktree adds/removes across sibling worktrees can race on
// the ref lock ("cannot lock ref 'HEAD'…"). Call sites that take the repo's
// lock around their git writes, so those operations never overlap:
//   - the pool's safety-net commit / push (pool.go)
//   - the subtask coordinator's merge-back / branch teardown (subtasks.go)
//   - the dispatcher's worktree provisioning — `git fetch --prune` + `git
//     worktree add -b` (dispatcher.go's worktreeSetup, run from the pool worker)
//   - OnTaskTerminal (task_terminal.go), wired as cmd/server/main.go's
//     engine.OnTerminal — branch push + worktree teardown for non-subtask tasks
//   - the worktree sweeper's reclaim pass — `git worktree remove --force` and
//     `git worktree prune` (internal/worktreesweep/sweeper.go)
//
// The mutex is a plain sync.Mutex and is NOT reentrant. It is always taken at
// the call site around the git operation(s), never inside the shared helpers
// themselves (provisionWorktree, provisionWorktreeFrom, RemoveWorktree,
// PushBranch) — the subtask coordinator already holds the lock across calls
// into those helpers, so locking inside them would self-deadlock. See issue
// #344.
var (
	repoGitLockMu sync.Mutex
	repoGitLocks  = map[string]*sync.Mutex{}
)

// fetchSkipWindow is how long a successful fetch suppresses further fetches.
const fetchSkipWindow = 30 * time.Second

var (
	lastFetchMu sync.Mutex
	lastFetch   = map[string]time.Time{}
)

func recentlyFetched(repoPath string, now time.Time) bool {
	lastFetchMu.Lock()
	defer lastFetchMu.Unlock()
	t, ok := lastFetch[repoPath]
	return ok && now.Sub(t) < fetchSkipWindow
}

func markFetched(repoPath string, now time.Time) {
	lastFetchMu.Lock()
	defer lastFetchMu.Unlock()
	lastFetch[repoPath] = now
}

// RepoGitLock returns the per-repo git mutex, creating it on first use. Keyed by
// the repo's main-clone path. An empty path returns a throwaway lock (callers
// without a known repo path still get correct, if uncontended, behavior).
func RepoGitLock(repoPath string) *sync.Mutex {
	if repoPath == "" {
		return &sync.Mutex{}
	}
	repoGitLockMu.Lock()
	defer repoGitLockMu.Unlock()
	l := repoGitLocks[repoPath]
	if l == nil {
		l = &sync.Mutex{}
		repoGitLocks[repoPath] = l
	}
	return l
}

var slugRe = regexp.MustCompile(`[^a-z0-9]+`)

// branchName builds a concise, [a-z0-9-]-only branch name from a task's title
// and ID, e.g. "ate-fix-log-3f9a1c2b".
func branchName(taskID, title string) string {
	slug := slugRe.ReplaceAllString(strings.ToLower(title), "-")
	slug = strings.Trim(slug, "-")
	if len(slug) > 7 {
		slug = strings.Trim(slug[:7], "-")
	}
	if slug == "" {
		slug = "task"
	}
	short := taskID
	if len(short) > 8 {
		short = short[:8]
	}
	return fmt.Sprintf("ate-%s-%s", slug, short)
}

// provisionWorktree ensures a worktree + branch exist for the task and returns
// the worktree path, branch name, and the base ref it forked from. Idempotent:
// if the worktree already exists on disk it is returned as-is.
func provisionWorktree(ctx context.Context, repoPath, taskID, title string) (wtPath, branch, baseRef string, err error) {
	return provisionWorktreeFrom(ctx, repoPath, taskID, title, "")
}

// ProvisionChatWorktree exposes provisionWorktree for the chat terminal, which
// cuts one worktree per session (keyed by session id) so its interactive CLI
// runs isolated from the base checkout, edits persisting across reconnects.
func ProvisionChatWorktree(ctx context.Context, repoPath, sessionID, title string) (wtPath, branch, baseRef string, err error) {
	return provisionWorktree(ctx, repoPath, sessionID, title)
}

// provisionWorktreeFrom is provisionWorktree with an explicit base ref. When
// baseOverride is non-empty the new branch is cut from it (used to branch a
// subtask off its parent's branch); otherwise the repo's default branch is used.
func provisionWorktreeFrom(ctx context.Context, repoPath, taskID, title, baseOverride string) (wtPath, branch, baseRef string, err error) {
	// taskID becomes a path segment (and a git branch name), so reject anything
	// that isn't a single safe segment to close path traversal. In practice IDs
	// are server-generated UUIDs, so this only ever fires on a caller bug.
	if !safeIDSegment.MatchString(taskID) || taskID == "." || taskID == ".." {
		return "", "", "", fmt.Errorf("invalid task/session id %q", taskID)
	}
	branch = branchName(taskID, title)
	wtPath = filepath.Join(repoPath, worktreeDir, taskID)

	if fi, statErr := os.Stat(wtPath); statErr == nil && fi.IsDir() {
		base := baseOverride
		if base == "" {
			base, _ = defaultBaseRef(ctx, repoPath)
		}
		return wtPath, branch, base, nil
	}

	// Fetch latest before branching so the task starts from current main.
	// Best-effort: if there's no remote or no connectivity, proceed with local state.
	// Skipped when this repo was fetched successfully moments ago (default-base
	// tasks only; subtasks with baseOverride keep fetching as before).
	if baseOverride != "" || !recentlyFetched(repoPath, time.Now()) {
		if _, ferr := git(ctx, repoPath, "fetch", "--prune"); ferr == nil {
			markFetched(repoPath, time.Now())
		}
	}

	if baseOverride != "" {
		baseRef = baseOverride
	} else {
		baseRef, err = defaultBaseRef(ctx, repoPath)
		if err != nil {
			return "", "", "", err
		}
	}

	// Keep the worktrees dir out of the main tree's untracked listing.
	excludeWorktreeDir(repoPath)

	// Create the worktree. If the branch already exists (e.g. a previous worktree
	// was pruned but the branch kept), add without -b.
	if out, addErr := git(ctx, repoPath, "worktree", "add", "-b", branch, wtPath, baseRef); addErr != nil {
		if !strings.Contains(string(out), "already exists") {
			return "", "", "", fmt.Errorf("git worktree add: %w: %s", addErr, strings.TrimSpace(string(out)))
		}
		if out2, addErr2 := git(ctx, repoPath, "worktree", "add", wtPath, branch); addErr2 != nil {
			return "", "", "", fmt.Errorf("git worktree add (existing branch): %w: %s", addErr2, strings.TrimSpace(string(out2)))
		}
	}
	return wtPath, branch, baseRef, nil
}

// defaultBaseRef returns the repo's default branch ref, preferring origin/HEAD,
// then origin/main, falling back to the current HEAD.
func defaultBaseRef(ctx context.Context, repoPath string) (string, error) {
	if out, err := git(ctx, repoPath, "symbolic-ref", "--short", "refs/remotes/origin/HEAD"); err == nil {
		if ref := strings.TrimSpace(string(out)); ref != "" {
			return ref, nil
		}
	}
	if _, err := git(ctx, repoPath, "rev-parse", "--verify", "origin/main"); err == nil {
		return "origin/main", nil
	}
	out, err := git(ctx, repoPath, "rev-parse", "--abbrev-ref", "HEAD")
	if err != nil {
		return "", fmt.Errorf("resolve default branch: %w: %s", err, strings.TrimSpace(string(out)))
	}
	return strings.TrimSpace(string(out)), nil
}

// commitIfDirty stages and commits any uncommitted changes in the worktree.
// No-op (nil) when the tree is clean. This is the safety-net: agents may commit
// their own work, but anything left dirty is captured here.
func commitIfDirty(ctx context.Context, wtPath, msg, gitName, gitEmail string) error {
	_ = gitcmd.EnsureExcluded(ctx, wtPath, "/"+attachmentsDir+"/")
	tracked := attachmentsTrackedInHEAD(ctx, wtPath)
	st, err := statusPorcelain(ctx, wtPath)
	if err != nil {
		return fmt.Errorf("git status: %w: %s", err, strings.TrimSpace(st))
	}
	if strings.TrimSpace(st) == "" {
		return nil
	}
	if out, err := git(ctx, wtPath, "add", "-A"); err != nil {
		return fmt.Errorf("git add: %w: %s", err, strings.TrimSpace(string(out)))
	}
	if !tracked {
		if out, err := git(ctx, wtPath, "rm", "-r", "--cached", "--quiet", "--ignore-unmatch", "--", attachmentsDir); err != nil {
			return fmt.Errorf("git rm --cached: %w: %s", err, strings.TrimSpace(string(out)))
		}
	}
	if _, err := git(ctx, wtPath, "diff", "--cached", "--quiet"); err == nil {
		return nil
	}
	if out, err := git(ctx, wtPath, "-c", "user.name="+gitName, "-c", "user.email="+gitEmail, "commit", "-m", msg); err != nil {
		return fmt.Errorf("git commit: %w: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

// diffAgainstBase returns the diff of the task's branch against its merge-base
// with baseRef — i.e. exactly this task's accumulated changes.
func diffAgainstBase(ctx context.Context, wtPath, baseRef, branch string) (string, error) {
	mb, err := git(ctx, wtPath, "merge-base", baseRef, branch)
	if err != nil {
		// No merge-base (e.g. base ref gone): fall back to diffing against baseRef directly.
		out, derr := git(ctx, wtPath, "diff", baseRef, branch, "--")
		if derr != nil {
			return "", fmt.Errorf("git diff: %w: %s", derr, strings.TrimSpace(string(out)))
		}
		return string(out), nil
	}
	base := strings.TrimSpace(string(mb))
	out, err := git(ctx, wtPath, "diff", base, branch, "--")
	if err != nil {
		return "", fmt.Errorf("git diff: %w: %s", err, strings.TrimSpace(string(out)))
	}
	return string(out), nil
}

// PushBranch pushes the task's branch to origin. Caller should only invoke this
// when the repo has a remote configured.
func PushBranch(ctx context.Context, wtPath, branch string) error {
	if out, err := git(ctx, wtPath, "push", "-u", "origin", branch); err != nil {
		return fmt.Errorf("git push: %w: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

// MergeBranch merges branch into the current branch of the worktree at wtPath
// as a plain merge commit (--no-ff, keeping per-child commits in history). It
// reports conflicted=true (and leaves the tree clean via `git merge --abort`)
// when the merge hits conflicts, so the caller can flag the child and hand the
// resolution to the parent's agent. A non-conflict error is returned as err.
func MergeBranch(ctx context.Context, wtPath, branch, msg, gitName, gitEmail string) (conflicted bool, files []string, err error) {
	out, mErr := git(ctx, wtPath,
		"-c", "user.name="+gitName, "-c", "user.email="+gitEmail,
		"merge", "--no-ff", "-m", msg, branch)
	if mErr == nil {
		return false, nil, nil
	}
	// A merge that leaves conflict markers reports the conflicting paths via
	// `git diff --name-only --diff-filter=U`. If there are none, the failure was
	// something else (bad ref, etc.) — surface it as a real error.
	confOut, _ := git(ctx, wtPath, "diff", "--name-only", "--diff-filter=U")
	conflicts := strings.Fields(strings.TrimSpace(string(confOut)))
	if len(conflicts) == 0 {
		return false, nil, fmt.Errorf("git merge: %w: %s", mErr, strings.TrimSpace(string(out)))
	}
	// Abort so the parent's worktree is left clean for the resolution run.
	_, _ = git(ctx, wtPath, "merge", "--abort")
	return true, conflicts, nil
}

// RemoveWorktree tears down the task's worktree directory. The branch is kept.
// If wtPath no longer exists on disk — e.g. ghsync's tryMergedCleanup (or a
// crash, or a manual rm) already removed it — this is a no-op that just prunes
// git's stale worktree administration entry instead of failing; there is
// nothing left to remove, and `git worktree remove` would otherwise error with
// "cannot change to '<path>': No such file or directory" (see issue
// "Branch push failed" / git state pr_merged).
func RemoveWorktree(ctx context.Context, repoPath, wtPath string) error {
	if wtPath == "" {
		return nil
	}
	if !gitcmd.DirExists(wtPath) {
		_, _ = git(ctx, repoPath, "worktree", "prune")
		return nil
	}
	if out, err := git(ctx, repoPath, "worktree", "remove", "--force", wtPath); err != nil {
		return fmt.Errorf("git worktree remove: %w: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

// DeleteLocalBranch removes the task's local branch from the main clone at
// repoPath. Intended to be called once a task's PR has been confirmed merged
// on GitHub — at that point the branch's work is preserved upstream and the
// branch is no longer needed for local review. Only the local branch is
// deleted; any remote branch (e.g. on origin) is left untouched.
//
// Safe to call even if the branch doesn't exist (treated as success), so
// callers don't need to track whether cleanup already ran.
func DeleteLocalBranch(ctx context.Context, repoPath, branch string) error {
	if branch == "" {
		return nil
	}
	out, err := git(ctx, repoPath, "branch", "-D", branch)
	if err != nil {
		if strings.Contains(string(out), "not found") {
			return nil // already gone — fine
		}
		return fmt.Errorf("git branch -D: %w: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

// WorktreeDirty reports whether the worktree at wtPath has uncommitted
// changes, untracked files included (git status --porcelain). A directory
// that no longer exists is not dirty.
func WorktreeDirty(ctx context.Context, wtPath string) (bool, error) {
	if wtPath == "" || !gitcmd.DirExists(wtPath) {
		return false, nil
	}
	out, err := git(ctx, wtPath, "status", "--porcelain")
	if err != nil {
		return false, fmt.Errorf("git status: %w: %s", err, strings.TrimSpace(string(out)))
	}
	return len(strings.TrimSpace(string(out))) > 0, nil
}

// UnpushedCommitCount counts commits on the local branch that exist nowhere
// else: not on any remote-tracking ref and (when mergedHeadSHA is a known
// commit) not part of the merged PR head. A squash-merged task's branch tip
// equals the PR head, so it counts 0 even after the remote branch is pruned;
// only commits made after the PR head and never pushed count. A missing
// branch counts 0.
func UnpushedCommitCount(ctx context.Context, repoPath, branch, mergedHeadSHA string) (int, error) {
	if branch == "" {
		return 0, nil
	}
	ref := "refs/heads/" + branch
	if _, err := git(ctx, repoPath, "rev-parse", "--verify", "--quiet", ref); err != nil {
		return 0, nil // branch doesn't exist
	}
	args := []string{"rev-list", "--count", ref, "--not", "--remotes"}
	if mergedHeadSHA != "" {
		if _, err := git(ctx, repoPath, "cat-file", "-e", mergedHeadSHA+"^{commit}"); err == nil {
			args = append(args, mergedHeadSHA)
		}
	}
	// Commits already on the default base are safe too.
	if base, err := defaultBaseRef(ctx, repoPath); err == nil && base != "" {
		args = append(args, base)
	}
	out, err := git(ctx, repoPath, args...)
	if err != nil {
		return 0, fmt.Errorf("git rev-list: %w: %s", err, strings.TrimSpace(string(out)))
	}
	n, err := strconv.Atoi(strings.TrimSpace(string(out)))
	if err != nil {
		return 0, fmt.Errorf("parse rev-list count %q: %w", out, err)
	}
	return n, nil
}

// excludeWorktreeDir appends the worktree dir to the repo's .git/info/exclude so
// it never shows up as untracked in the main working tree. Best-effort.
func excludeWorktreeDir(repoPath string) {
	_ = gitcmd.EnsureExcluded(context.Background(), repoPath, worktreeDir+"/")
}

// attachmentsDir is where task image attachments are copied inside a worktree.
const attachmentsDir = ".task_attachments"

// attachmentsPathspecExclude hides the attachments dir from status.
const attachmentsPathspecExclude = ":(exclude)" + attachmentsDir

// attachmentsTrackedInHEAD reports whether the repo itself tracks the folder.
func attachmentsTrackedInHEAD(ctx context.Context, wtPath string) bool {
	out, err := git(ctx, wtPath, "ls-tree", "-r", "--name-only", "HEAD", "--", attachmentsDir)
	return err == nil && strings.TrimSpace(string(out)) != ""
}

// statusPorcelain returns porcelain status, ignoring the attachments dir unless
// the repo tracks it.
func statusPorcelain(ctx context.Context, wtPath string) (string, error) {
	args := []string{"status", "--porcelain"}
	if !attachmentsTrackedInHEAD(ctx, wtPath) {
		args = append(args, "--", ".", attachmentsPathspecExclude)
	}
	out, err := git(ctx, wtPath, args...)
	return string(out), err
}

// gitTimeout bounds each individual git invocation made through git() below.
// Without a bound, a stalled remote or a credential prompt can hang a git
// call indefinitely, which in turn blocks dispatch (tasks are dispatched
// serially). Set from config at startup via SetGitTimeout; defaults to 120s
// so it's still safe if a caller forgets to configure it explicitly.
var gitTimeout = 120 * time.Second

// gitRunner is the seam that actually executes git. It's a package-level var
// so tests can swap it out to simulate a hung/slow git call without shelling
// out to a real process. Defaults to runGit.
var gitRunner = runGit

// SetGitTimeout configures the bound applied to every git invocation made by
// this package. Ignored if d <= 0 (keeps the existing/default value).
func SetGitTimeout(d time.Duration) {
	if d > 0 {
		gitTimeout = d
	}
}

// git runs a git command in dir, bounded by gitTimeout, and returns combined
// output. If the command doesn't complete within the timeout, the error is
// wrapped as *ErrTransient so callers (and the pool's retry policy) treat it
// as a transient infrastructure problem rather than a genuine task failure,
// and the repo/args/elapsed time are logged so the culprit is obvious.
func git(ctx context.Context, dir string, args ...string) ([]byte, error) {
	cctx, cancel := context.WithTimeout(ctx, gitTimeout)
	defer cancel()

	start := time.Now()
	out, err := gitRunner(cctx, dir, args...)
	if err != nil && cctx.Err() == context.DeadlineExceeded {
		elapsed := time.Since(start)
		slog.Error("git command timed out", "dir", dir, "args", args, "elapsed", elapsed, "timeout", gitTimeout)
		return out, &ErrTransient{Cause: fmt.Errorf("git %s timed out after %s: %w", strings.Join(args, " "), elapsed, err)}
	}
	return out, err
}

// runGit is the real gitRunner implementation: it shells out to the git
// binary. GIT_TERMINAL_PROMPT and related credential-helper env vars are
// suppressed so an interactive auth prompt fails fast instead of blocking on
// stdin forever.
func runGit(ctx context.Context, dir string, args ...string) ([]byte, error) {
	return gitcmd.CombinedNoPrompt(ctx, dir, args...)
}

// changedFilesAgainstBase lists the files the task's branch changed relative to
// its merge-base with baseRef (falls back to baseRef when there is no merge-base).
func changedFilesAgainstBase(ctx context.Context, wtPath, baseRef, branch string) ([]string, error) {
	from := baseRef
	if mb, err := git(ctx, wtPath, "merge-base", baseRef, branch); err == nil {
		from = strings.TrimSpace(string(mb))
	}
	out, err := git(ctx, wtPath, "diff", "--name-only", from, branch, "--")
	if err != nil {
		return nil, fmt.Errorf("git diff --name-only: %w: %s", err, strings.TrimSpace(string(out)))
	}
	var files []string
	for _, l := range strings.Split(string(out), "\n") {
		if l = strings.TrimSpace(l); l != "" {
			files = append(files, l)
		}
	}
	return files, nil
}

// DefaultBaseRef is defaultBaseRef for packages outside agent (the repo map
// generator checks out the repo's default branch the same way tasks branch
// from it).
func DefaultBaseRef(ctx context.Context, repoPath string) (string, error) {
	return defaultBaseRef(ctx, repoPath)
}

// provisionPRWorktree checks out the head of pull request prNumber into a
// worktree on a local, never-pushed branch "pr-review-<N>-<id8>" (deliberately
// without the "ate-" prefix). The PR head is fetched via refs/pull/<N>/head,
// which GitHub and Gitea both expose, and the base is "origin/<baseRef>".
// Called on every (re-)review so the worktree is reset to the current head.
func provisionPRWorktree(ctx context.Context, repoPath, taskID string, prNumber int, baseRef string) (wtPath, branch, base, headSHA string, err error) {
	if !safeIDSegment.MatchString(taskID) || taskID == "." || taskID == ".." {
		return "", "", "", "", fmt.Errorf("invalid task id %q", taskID)
	}
	if prNumber <= 0 {
		return "", "", "", "", fmt.Errorf("invalid PR number %d", prNumber)
	}
	short := taskID
	if len(short) > 8 {
		short = short[:8]
	}
	branch = fmt.Sprintf("pr-review-%d-%s", prNumber, short)
	wtPath = filepath.Join(repoPath, worktreeDir, taskID)
	holdRef := "refs/ate-pr/" + taskID

	if out, ferr := git(ctx, repoPath, "fetch", "origin", fmt.Sprintf("+refs/pull/%d/head:%s", prNumber, holdRef)); ferr != nil {
		return "", "", "", "", fmt.Errorf("fetch PR head: %w: %s", ferr, strings.TrimSpace(string(out)))
	}
	base = defaultBaseFallback(ctx, repoPath, baseRef)
	if baseRef != "" {
		// Best-effort: refresh the base branch; fall back to whatever is local.
		_, _ = git(ctx, repoPath, "fetch", "origin", baseRef)
	}
	excludeWorktreeDir(repoPath)

	if fi, statErr := os.Stat(wtPath); statErr == nil && fi.IsDir() {
		if out, e := git(ctx, wtPath, "checkout", "-f", "-B", branch, holdRef); e != nil {
			return "", "", "", "", fmt.Errorf("git checkout PR head: %w: %s", e, strings.TrimSpace(string(out)))
		}
		_, _ = git(ctx, wtPath, "reset", "--hard", holdRef)
	} else if out, e := git(ctx, repoPath, "worktree", "add", "-f", "-B", branch, wtPath, holdRef); e != nil {
		return "", "", "", "", fmt.Errorf("git worktree add: %w: %s", e, strings.TrimSpace(string(out)))
	}
	if out, e := git(ctx, wtPath, "rev-parse", "HEAD"); e == nil {
		headSHA = strings.TrimSpace(string(out))
	}
	return wtPath, branch, base, headSHA, nil
}

// defaultBaseFallback resolves "origin/<baseRef>" when it exists, else the
// repo's default base ref.
func defaultBaseFallback(ctx context.Context, repoPath, baseRef string) string {
	if baseRef != "" {
		cand := "origin/" + baseRef
		if _, err := git(ctx, repoPath, "rev-parse", "--verify", cand); err == nil {
			return cand
		}
	}
	b, _ := defaultBaseRef(ctx, repoPath)
	return b
}

// scratchActive tracks ids of live scratch (verify "Try it") worktrees so the
// worktree sweeper never reclaims one mid-run.
var scratchActive sync.Map

// ScratchWorktreeActive reports whether id is a live scratch worktree.
func ScratchWorktreeActive(id string) bool {
	_, ok := scratchActive.Load(id)
	return ok
}

// provisionScratchWorktree creates a throwaway detached worktree of the
// repo's default branch at <repo>/.ate-worktrees/<id> and marks id active.
// The caller must hold RepoGitLock(repoPath) and must call
// releaseScratchWorktree when done.
func provisionScratchWorktree(ctx context.Context, repoPath, id string) (wtPath, baseRef string, err error) {
	if !safeIDSegment.MatchString(id) || id == "." || id == ".." {
		return "", "", fmt.Errorf("invalid scratch id %q", id)
	}
	wtPath = filepath.Join(repoPath, worktreeDir, id)
	if !recentlyFetched(repoPath, time.Now()) {
		if _, ferr := git(ctx, repoPath, "fetch", "--prune"); ferr == nil {
			markFetched(repoPath, time.Now())
		}
	}
	baseRef, err = defaultBaseRef(ctx, repoPath)
	if err != nil {
		return "", "", err
	}
	excludeWorktreeDir(repoPath)
	scratchActive.Store(id, struct{}{})
	if out, addErr := git(ctx, repoPath, "worktree", "add", "--detach", wtPath, baseRef); addErr != nil {
		scratchActive.Delete(id)
		return "", "", fmt.Errorf("git worktree add: %w: %s", addErr, strings.TrimSpace(string(out)))
	}
	return wtPath, baseRef, nil
}

// releaseScratchWorktree removes the scratch worktree and unregisters id.
func releaseScratchWorktree(repoPath, id, wtPath string) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	lock := RepoGitLock(repoPath)
	lock.Lock()
	defer lock.Unlock()
	if wtPath != "" {
		if err := RemoveWorktree(ctx, repoPath, wtPath); err != nil {
			_ = os.RemoveAll(wtPath)
		}
		_, _ = git(ctx, repoPath, "worktree", "prune")
	}
	scratchActive.Delete(id)
}

// ChatWorktreeAteFiles are paths ate itself writes into a chat worktree; they
// don't count as the user's work.
var ChatWorktreeAteFiles = []string{".agents/mcp_config.json"}

// WorktreeWork summarises what deleting a worktree would lose.
type WorktreeWork struct {
	Branch          string   `json:"branch"`
	ModifiedCount   int      `json:"modified_count"`
	UntrackedCount  int      `json:"untracked_count"`
	UnpushedCommits int      `json:"unpushed_commits"`
	Files           []string `json:"files"`
	CommitSubjects  []string `json:"commit_subjects"`
	CheckError      string   `json:"check_error,omitempty"`
}

// AtRisk reports whether deleting the worktree could lose work. A failed check
// counts as at risk.
func (w WorktreeWork) AtRisk() bool {
	return w.CheckError != "" || w.ModifiedCount+w.UntrackedCount+w.UnpushedCommits > 0
}

// ChatWorktreeWork inspects a chat worktree for uncommitted changes (tracked or
// untracked, not ignored, excluding the ignore paths) and commits on HEAD that
// exist on no other branch or remote. A missing folder is clean; a git failure
// sets CheckError.
func ChatWorktreeWork(ctx context.Context, wtPath string, ignore []string) WorktreeWork {
	w := WorktreeWork{Files: []string{}, CommitSubjects: []string{}}
	if wtPath == "" || !gitcmd.DirExists(wtPath) {
		return w
	}
	fail := func(what string, out []byte, err error) WorktreeWork {
		w.CheckError = fmt.Sprintf("could not check worktree: %s: %v: %s", what, err, strings.TrimSpace(string(out)))
		return w
	}
	if out, err := git(ctx, wtPath, "symbolic-ref", "--quiet", "--short", "HEAD"); err == nil {
		w.Branch = strings.TrimSpace(string(out))
	}
	out, err := git(ctx, wtPath, "status", "--porcelain=v1", "-z", "--untracked-files=all")
	if err != nil {
		return fail("git status", out, err)
	}
	ign := map[string]bool{}
	for _, p := range ignore {
		ign[p] = true
	}
	recs := strings.Split(string(out), "\x00")
	for i := 0; i < len(recs); i++ {
		r := recs[i]
		if len(r) < 4 {
			continue
		}
		code, path := r[:2], r[3:]
		if code[0] == 'R' || code[0] == 'C' || code[1] == 'R' || code[1] == 'C' {
			i++ // skip origin path
		}
		if ign[path] {
			continue
		}
		if code == "??" {
			w.UntrackedCount++
		} else {
			w.ModifiedCount++
		}
		if len(w.Files) < 10 {
			w.Files = append(w.Files, path)
		}
	}
	args := []string{"HEAD", "--not"}
	if w.Branch != "" {
		args = append(args, "--exclude="+w.Branch)
	}
	args = append(args, "--branches", "--remotes")
	cnt, err := git(ctx, wtPath, append([]string{"rev-list", "--count"}, args...)...)
	if err != nil {
		return fail("git rev-list", cnt, err)
	}
	n, err := strconv.Atoi(strings.TrimSpace(string(cnt)))
	if err != nil {
		return fail("parse count", cnt, err)
	}
	w.UnpushedCommits = n
	if n > 0 {
		lg, err := git(ctx, wtPath, append([]string{"log", "--format=%s", "-n5"}, args...)...)
		if err != nil {
			return fail("git log", lg, err)
		}
		for _, l := range strings.Split(strings.TrimSpace(string(lg)), "\n") {
			if l != "" {
				w.CommitSubjects = append(w.CommitSubjects, l)
			}
		}
	}
	return w
}
