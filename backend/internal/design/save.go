package design

// Save-to-repo helpers (spec §4.1, §7.3 item 3): path validation, overwrite
// checks and the git plumbing that commits an approved revision to a
// design/<slug> branch. Orchestration (default branch lookup, forge PR) lives
// in the api handlers because agent/prflow import this package.

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/myinisjap/agent-task-editor/backend/internal/gitcmd"
	"github.com/myinisjap/agent-task-editor/backend/internal/intake"
	"github.com/myinisjap/agent-task-editor/backend/internal/workflow"
)

var (
	// ErrInvalidSave marks a save path/target the user must fix (HTTP 400).
	ErrInvalidSave = errors.New("invalid design save")
	// ErrNothingToSave means the branch already holds identical files.
	ErrNothingToSave = errors.New("nothing to commit")
)

func invalidf(format string, a ...any) error {
	return fmt.Errorf("%w: %s", ErrInvalidSave, fmt.Sprintf(format, a...))
}

var nonSlug = regexp.MustCompile(`[^a-z0-9]+`)

// Slug turns a task title into a branch/path-safe slug (max 50 chars).
func Slug(title, taskID string) string {
	s := strings.Trim(nonSlug.ReplaceAllString(strings.ToLower(title), "-"), "-")
	if len(s) > 50 {
		s = strings.Trim(s[:50], "-")
	}
	if s == "" {
		id := strings.Map(func(r rune) rune {
			if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' {
				return r
			}
			return -1
		}, strings.ToLower(taskID))
		if len(id) > 8 {
			id = id[:8]
		}
		return "design-" + id
	}
	return s
}

var singleBrace = regexp.MustCompile(`(^|[^{])\{(slug|date)\}`)

// RenderSavePath renders the design_save_path template. It accepts the
// single-brace form ({slug}, {date}) and routes through the intake safe
// renderer; unknown placeholders stay literal.
func RenderSavePath(tmpl, slug string, now time.Time) string {
	if strings.TrimSpace(tmpl) == "" {
		tmpl = workflow.DefaultDesignSavePath
	}
	// Applied twice so adjacent placeholders ("{slug}{date}") both convert.
	for i := 0; i < 2; i++ {
		tmpl = singleBrace.ReplaceAllString(tmpl, "${1}{{${2}}}")
	}
	return intake.Render(tmpl, map[string]any{"slug": slug, "date": now.UTC().Format("2006-01-02")}, 512)
}

// CleanSavePath validates a repo-relative directory and returns it cleaned,
// without a trailing slash.
func CleanSavePath(p string) (string, error) {
	p = strings.TrimSpace(p)
	switch {
	case p == "":
		return "", invalidf("path is empty")
	case len(p) > 255:
		return "", invalidf("path is longer than 255 characters")
	case strings.HasPrefix(p, "/") || (len(p) >= 2 && p[1] == ':'):
		return "", invalidf("path must be relative to the repo")
	case strings.Contains(p, `\`):
		return "", invalidf("path must use forward slashes")
	}
	for _, r := range p {
		if r < 0x20 || r == 0x7f {
			return "", invalidf("path contains control characters")
		}
	}
	for _, seg := range strings.Split(p, "/") {
		if seg == ".." {
			return "", invalidf("path must not contain '..'")
		}
		if strings.EqualFold(seg, ".git") {
			return "", invalidf("path must not contain .git")
		}
	}
	c := path.Clean(p)
	if c == "." {
		return "", invalidf("path must not be the repo root")
	}
	if !filepath.IsLocal(filepath.FromSlash(c)) {
		return "", invalidf("path must stay inside the repo")
	}
	return c, nil
}

// SaveFile is one artifact to write under the save directory.
type SaveFile struct {
	Path    string
	Content []byte
}

// TargetPaths joins each artifact path under dir (repo-relative, slashes).
func TargetPaths(dir string, files []SaveFile) ([]string, error) {
	out := make([]string, 0, len(files))
	for _, f := range files {
		if !filepath.IsLocal(filepath.FromSlash(f.Path)) || strings.Contains(f.Path, `\`) {
			return nil, invalidf("unsafe artifact path %q", f.Path)
		}
		out = append(out, path.Join(dir, f.Path))
	}
	return out, nil
}

func isDesignFile(p string) bool {
	if path.Base(p) == TasksFile {
		return true
	}
	ext := strings.ToLower(path.Ext(p))
	for _, e := range AllowedExts {
		if e == ext {
			return true
		}
	}
	return false
}

func objType(ctx context.Context, repoPath, sha, p string) string {
	out, err := gitcmd.Output(ctx, repoPath, "cat-file", "-t", sha+":"+p)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

// CheckOverwrite fails with ErrInvalidSave when saving would clobber a file
// that is not a design file at commit sha (dir itself being a file, or a
// target being a directory or a non-design blob).
func CheckOverwrite(ctx context.Context, repoPath, sha, dir string, targets []string) error {
	if !gitcmd.IsValidRef(sha) {
		return invalidf("unsafe base ref")
	}
	if objType(ctx, repoPath, sha, dir) == "blob" {
		return invalidf("path %s is an existing file", dir)
	}
	// A parent of dir being a file would also make the write fail.
	for p := path.Dir(dir); p != "." && p != "/"; p = path.Dir(p) {
		if objType(ctx, repoPath, sha, p) == "blob" {
			return invalidf("path %s is an existing file", p)
		}
	}
	for _, t := range targets {
		switch objType(ctx, repoPath, sha, t) {
		case "":
		case "blob":
			if !isDesignFile(t) {
				return invalidf("would overwrite non-design file %s", t)
			}
		default:
			return invalidf("would overwrite directory %s", t)
		}
	}
	return nil
}

// CommitInput describes one branch commit.
type CommitInput struct {
	RepoPath, BaseSHA, Branch, Dir, Message string
	GitName, GitEmail                       string
	Files                                   []SaveFile
	Lock                                    sync.Locker // guards worktree add/remove; may be nil
}

type nopLocker struct{}

func (nopLocker) Lock()   {}
func (nopLocker) Unlock() {}

func gitConfig(ctx context.Context, repo, key string) string {
	out, err := gitcmd.Output(ctx, repo, "config", key)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

// CommitToBranch writes the files to Branch (created/reset from BaseSHA) in a
// throwaway writable worktree and commits them. Returns the commit sha, or
// ErrNothingToSave when the files already match BaseSHA.
func CommitToBranch(ctx context.Context, in CommitInput) (string, error) {
	if !gitcmd.IsValidRef(in.Branch) || !gitcmd.IsValidRef(in.BaseSHA) {
		return "", invalidf("unsafe branch or base ref")
	}
	var lock sync.Locker = nopLocker{}
	if in.Lock != nil {
		lock = in.Lock
	}
	tmp, err := os.MkdirTemp("", "ate-design-save-")
	if err != nil {
		return "", err
	}
	wt := filepath.Join(tmp, "repo")
	lock.Lock()
	out, err := gitcmd.Combined(ctx, in.RepoPath, "worktree", "add", "-B", in.Branch, wt, in.BaseSHA)
	lock.Unlock()
	if err != nil {
		_ = os.RemoveAll(tmp)
		return "", fmt.Errorf("git worktree add: %v: %s", err, strings.TrimSpace(string(out)))
	}
	defer func() {
		lock.Lock()
		_, _ = gitcmd.Combined(context.WithoutCancel(ctx), in.RepoPath, "worktree", "remove", "--force", wt)
		lock.Unlock()
		_ = os.RemoveAll(tmp)
	}()

	return CommitFilesInWorktree(ctx, wt, in.RepoPath, in.Dir, in.Message, in.GitName, in.GitEmail, in.Files)
}

// CommitFilesInWorktree writes files under dir in the worktree wtDir, stages
// dir and commits. Returns the new HEAD sha, or ErrNothingToSave when the
// files already match. repoPath is only used for git identity fallback.
func CommitFilesInWorktree(ctx context.Context, wt, repoPath, dir, message, gitName, gitEmail string, files []SaveFile) (string, error) {
	for _, f := range files {
		dst := filepath.Join(wt, filepath.FromSlash(dir), filepath.FromSlash(f.Path))
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			return "", err
		}
		if err := os.WriteFile(dst, f.Content, 0o644); err != nil {
			return "", err
		}
	}
	if out, err := gitcmd.Combined(ctx, wt, "add", "--", dir); err != nil {
		return "", fmt.Errorf("git add: %v: %s", err, strings.TrimSpace(string(out)))
	}
	if err := gitcmd.Run(ctx, wt, "diff", "--cached", "--quiet"); err == nil {
		return "", ErrNothingToSave
	}
	name, email := gitName, gitEmail
	if name == "" {
		name = gitConfig(ctx, repoPath, "user.name")
	}
	if email == "" {
		email = gitConfig(ctx, repoPath, "user.email")
	}
	if name == "" {
		name = "Agent Task Editor"
	}
	if email == "" {
		email = "ate@localhost"
	}
	if out, err := gitcmd.Combined(ctx, wt, "-c", "user.name="+name, "-c", "user.email="+email,
		"commit", "-m", message); err != nil {
		return "", fmt.Errorf("git commit: %v: %s", err, strings.TrimSpace(string(out)))
	}
	out, err := gitcmd.Output(ctx, wt, "rev-parse", "HEAD")
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(out)), nil
}

// Save modes and save_status values stored on design_approvals.
const (
	SaveModeOwnPR     = "own_pr"
	SaveModeFirstTask = "first_task"

	SaveStatusWaitingTask = "waiting_task"
	SaveStatusCommitted   = "committed"
)

// SingleRepo checks the first_task rule: at least one task, and every task
// is on designRepoID with no related repos.
func SingleRepo(designRepoID string, planned []PlannedTask) error {
	if designRepoID == "" || len(planned) == 0 {
		return invalidf("saving with the first task's PR needs exactly one repo")
	}
	for _, t := range planned {
		if t.RepoID != designRepoID || len(t.RelatedRepoIDs) > 0 {
			return invalidf("saving with the first task's PR needs exactly one repo")
		}
	}
	return nil
}

// PushBranch pushes the ate-owned branch to origin. force-with-lease lets a
// retry replace a partial earlier attempt.
func PushBranch(ctx context.Context, repoPath, branch string) error {
	if !gitcmd.IsValidRef(branch) {
		return invalidf("unsafe branch")
	}
	out, err := gitcmd.CombinedNoPrompt(ctx, repoPath, "push", "--force-with-lease", "-u", "origin", branch+":"+branch)
	if err != nil {
		return fmt.Errorf("git push: %v: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

var credURL = regexp.MustCompile(`(https?://)[^/@\s]+@`)

// SanitizeGitError redacts URL credentials and caps the length; use it for
// every stored save_error.
func SanitizeGitError(s string) string {
	s = strings.TrimSpace(credURL.ReplaceAllString(s, "${1}***@"))
	if len(s) > 500 {
		s = strings.ToValidUTF8(s[:500], "") + "…"
	}
	return s
}

// PRBody is the docs PR description.
func PRBody(taskID, title string, rev int64, files []string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Approved design **%s** from ate task `%s`, revision %d.\n\nFiles:\n", title, taskID, rev)
	for _, f := range files {
		fmt.Fprintf(&b, "- `%s`\n", f)
	}
	return b.String()
}
