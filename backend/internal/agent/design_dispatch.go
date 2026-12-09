package agent

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/myinisjap/agent-task-editor/backend/internal/agentuser"
	"github.com/myinisjap/agent-task-editor/backend/internal/gitcmd"
	"github.com/myinisjap/agent-task-editor/backend/internal/storage/gen"
	"github.com/myinisjap/agent-task-editor/backend/internal/workflow"
)

// isDesignWorkflow reports whether the workflow is kind=design. A lookup
// error is logged and treated as a build workflow.
func (d *Dispatcher) isDesignWorkflow(ctx context.Context, workflowID string) bool {
	wf, err := d.q.GetWorkflow(ctx, workflowID)
	if err != nil {
		slog.Warn("dispatcher: load workflow kind", "component", "dispatcher", "workflow_id", workflowID, "err", err)
		return false
	}
	return wf.Kind == workflow.KindDesign
}

// loadDesignIndex returns the task's latest design revision id and file index,
// or ("", nil) when it has none. Cheap DB reads, safe in the sweep.
func (d *Dispatcher) loadDesignIndex(ctx context.Context, taskID string) (string, *DesignIndex) {
	rev, err := d.q.GetLatestDesignRevision(ctx, taskID)
	if err != nil {
		if !errors.Is(err, sql.ErrNoRows) {
			slog.Warn("dispatcher: latest design revision", "component", "dispatcher", "task_id", taskID, "err", err)
		}
		return "", nil
	}
	rows, err := d.q.ListDesignArtifacts(ctx, rev.ID)
	if err != nil {
		slog.Warn("dispatcher: list design artifacts", "component", "dispatcher", "task_id", taskID, "err", err)
		return "", nil
	}
	idx := &DesignIndex{Number: rev.Number}
	for _, a := range rows {
		idx.Files = append(idx.Files, DesignFile{Path: a.Path, Kind: a.Kind, Size: a.Size})
	}
	return rev.ID, idx
}

var unsafeDirChars = regexp.MustCompile(`[^A-Za-z0-9._-]+`)

func designDirName(name string, n int) string {
	s := strings.Trim(unsafeDirChars.ReplaceAllString(name, "_"), "._")
	if s == "" {
		s = "repo"
	}
	return fmt.Sprintf("repo-%d-%s", n, s)
}

// designSetup returns the closure the pool worker runs (see Pool.setupDesign)
// to build a design run's scratch environment. It runs `git fetch`, so it
// must never run in the sweep.
func (d *Dispatcher) designSetup(t gen.Task, repo gen.Repo, attachmentAbsPaths []string, provider, agentID, revisionID string, related []string, log *slog.Logger) func(context.Context) (*DesignRun, error) {
	return func(ctx context.Context) (run *DesignRun, err error) {
		root, err := os.MkdirTemp("", "ate-design-")
		if err != nil {
			return nil, err
		}
		dr := &DesignRun{Root: root, MainName: repo.Name}
		defer func() {
			if err != nil {
				dr.Close()
			}
		}()
		if err = os.Chmod(root, 0o755); err != nil {
			return nil, err
		}
		dr.OutDir = filepath.Join(root, "out")
		if err = os.Mkdir(dr.OutDir, 0o755); err != nil {
			return nil, err
		}
		if err = agentuser.ShareDir(dr.OutDir, true); err != nil {
			return nil, err
		}

		fetchBestEffort(ctx, repo.Path)
		_, sha, err := DefaultBranchSHA(ctx, repo.Path)
		if err != nil {
			return nil, fmt.Errorf("resolve default branch: %w", err)
		}
		dr.BaseSHA = sha
		main, err := NewScratchCheckout(ctx, repo.Path, sha, ScratchOptions{
			Parent: root,
			Name:   "repo",
			BeforeReadOnly: func(dir string) error {
				if len(attachmentAbsPaths) > 0 {
					if aerr := copyAttachmentsToWorktree(dir, attachmentAbsPaths); aerr != nil {
						log.Warn("dispatcher: copy attachments to design checkout", "err", aerr)
					}
				}
				d.materializeSkills(ctx, dir, provider, agentID, repo.ID, log)
				return nil
			},
		})
		if err != nil {
			return nil, err
		}
		dr.Checkouts = append(dr.Checkouts, main)
		dr.MainDir = main.Dir
		dr.KitFiles = append(dr.KitFiles, designKitFiles(repo.Name, main.Dir, repo.DesignKitPaths)...)

		for i, id := range related {
			rr, rerr := d.q.GetRepo(ctx, id)
			if rerr != nil || rr.ID == repo.ID {
				continue
			}
			fetchBestEffort(ctx, rr.Path)
			_, rsha, rerr := DefaultBranchSHA(ctx, rr.Path)
			if rerr != nil {
				log.Warn("dispatcher: design related repo default branch", "repo_id", id, "err", rerr)
				continue
			}
			co, rerr := NewScratchCheckout(ctx, rr.Path, rsha, ScratchOptions{Parent: root, Name: designDirName(rr.Name, i+1)})
			if rerr != nil {
				log.Warn("dispatcher: design related repo checkout", "repo_id", id, "err", rerr)
				continue
			}
			dr.Checkouts = append(dr.Checkouts, co)
			dr.Related = append(dr.Related, DesignCheckout{RepoName: rr.Name, Dir: co.Dir})
			dr.KitFiles = append(dr.KitFiles, designKitFiles(rr.Name, co.Dir, rr.DesignKitPaths)...)
		}

		if revisionID != "" {
			if err = d.prefillDesignOut(ctx, revisionID, dr.OutDir, log); err != nil {
				return nil, err
			}
		}
		return dr, nil
	}
}

func fetchBestEffort(ctx context.Context, repoPath string) {
	lock := RepoGitLock(repoPath)
	lock.Lock()
	defer lock.Unlock()
	_, _ = gitcmd.CombinedNoPrompt(ctx, repoPath, "fetch", "--prune")
}

// prefillDesignOut writes the revision's artifacts into out so the agent
// edits rather than rewrites. Paths are re-validated defensively.
func (d *Dispatcher) prefillDesignOut(ctx context.Context, revisionID, out string, log *slog.Logger) error {
	rows, err := d.q.ListDesignArtifacts(ctx, revisionID)
	if err != nil {
		return fmt.Errorf("list design artifacts: %w", err)
	}
	for _, row := range rows {
		if !filepath.IsLocal(row.Path) || filepath.IsAbs(row.Path) || strings.Contains(row.Path, "\\") {
			log.Warn("dispatcher: skip unsafe design artifact path", "path", row.Path)
			continue
		}
		art, err := d.q.GetDesignArtifact(ctx, gen.GetDesignArtifactParams{RevisionID: revisionID, Path: row.Path})
		if err != nil {
			return fmt.Errorf("load design artifact %s: %w", row.Path, err)
		}
		dst := filepath.Join(out, filepath.FromSlash(row.Path))
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			return err
		}
		// Share every dir between out and the file so the agent user can use it.
		for dir := filepath.Dir(dst); dir != out && strings.HasPrefix(dir, out); dir = filepath.Dir(dir) {
			if err := agentuser.ShareDir(dir, true); err != nil {
				return err
			}
		}
		if err := os.WriteFile(dst, art.Content, agentuser.SharedFileMode()); err != nil {
			return err
		}
	}
	return nil
}
