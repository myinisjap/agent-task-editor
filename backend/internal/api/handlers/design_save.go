package handlers

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/myinisjap/agent-task-editor/backend/internal/agent"
	"github.com/myinisjap/agent-task-editor/backend/internal/design"
	"github.com/myinisjap/agent-task-editor/backend/internal/forge"
	"github.com/myinisjap/agent-task-editor/backend/internal/gitcmd"
	"github.com/myinisjap/agent-task-editor/backend/internal/storage/gen"
	"github.com/myinisjap/agent-task-editor/backend/internal/workflow"
)

// Save-to-repo (spec §7.3 item 3, §8): after the approve transaction commits,
// a background job commits the revision's files to design/<slug> in a
// throwaway worktree, pushes and opens a docs PR through the forge.
//
// It deliberately does not use prflow.CreateForTask: that writes pr_url and
// git_state onto the task and runs issue write-back, none of which applies to
// a design task. Status "merged" is not set yet: nothing watches the docs PR.
// The save_* columns are updated with raw SQL because storage is out of scope
// for this change; a sqlc query would be cleaner.

const designSaveTimeout = 5 * time.Minute

type designSaveBody struct {
	Enabled bool   `json:"enabled"`
	Path    string `json:"path"`
	Mode    string `json:"mode"`
}

type saveSpec struct {
	path   string
	repo   gen.Repo
	slug   string
	branch string
	mode   string
}

// prepareDesignSave validates the save request synchronously: mode, forge
// remote, path and overwrite check against the current default branch.
func (h *TasksHandler) prepareDesignSave(ctx context.Context, task gen.Task, wf gen.Workflow, rev gen.DesignRevision, s designSaveBody, planned []design.PlannedTask) (*saveSpec, error) {
	mode := design.SaveModeOwnPR
	switch s.Mode {
	case "", design.SaveModeOwnPR:
	case design.SaveModeFirstTask:
		mode = design.SaveModeFirstTask
		if err := design.SingleRepo(task.RepoID, planned); err != nil {
			return nil, failf(http.StatusBadRequest, "saving with the first task's PR needs exactly one repo (every task in the design's repo, no related repos)")
		}
	default:
		return nil, failf(http.StatusBadRequest, "unknown save mode %q", s.Mode)
	}
	repo, err := h.q.GetRepo(ctx, task.RepoID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, failf(http.StatusBadRequest, "design task has no repo to save to")
		}
		return nil, err
	}
	if mode == design.SaveModeOwnPR {
		if repo.RemoteUrl == nil {
			return nil, failf(http.StatusBadRequest, "repo has no supported forge remote")
		}
		if _, _, ok := forge.ForRemote(*repo.RemoteUrl); !ok {
			return nil, failf(http.StatusBadRequest, "repo has no supported forge remote")
		}
	}
	slug := design.Slug(task.Title, task.ID)
	p := s.Path
	if strings.TrimSpace(p) == "" {
		p = design.RenderSavePath(wf.DesignSavePath, slug, time.Now())
	}
	p, err = design.CleanSavePath(p)
	if err != nil {
		return nil, failf(http.StatusBadRequest, "%s", err.Error())
	}
	files, err := h.designSaveFiles(ctx, rev.ID, false)
	if err != nil {
		return nil, err
	}
	targets, err := design.TargetPaths(p, files)
	if err != nil {
		return nil, failf(http.StatusBadRequest, "%s", err.Error())
	}
	_, sha, err := agent.DefaultBranchSHA(ctx, repo.Path)
	if err != nil {
		return nil, failf(http.StatusBadRequest, "cannot resolve the repo's default branch: %s", design.SanitizeGitError(err.Error()))
	}
	if err := design.CheckOverwrite(ctx, repo.Path, sha, p, targets); err != nil {
		if errors.Is(err, design.ErrInvalidSave) {
			return nil, failf(http.StatusBadRequest, "%s", err.Error())
		}
		return nil, err
	}
	return &saveSpec{path: p, repo: repo, slug: slug, branch: "design/" + slug, mode: mode}, nil
}

// designSaveFiles lists a revision's artifacts (with content when asked).
func (h *TasksHandler) designSaveFiles(ctx context.Context, revID string, content bool) ([]design.SaveFile, error) {
	arts, err := h.q.ListDesignArtifacts(ctx, revID)
	if err != nil {
		return nil, err
	}
	out := make([]design.SaveFile, 0, len(arts))
	for _, a := range arts {
		f := design.SaveFile{Path: a.Path}
		if content {
			full, err := h.q.GetDesignArtifact(ctx, gen.GetDesignArtifactParams{RevisionID: revID, Path: a.Path})
			if err != nil {
				return nil, err
			}
			f.Content = full.Content
		}
		out = append(out, f)
	}
	return out, nil
}

// startDesignSave runs the save in the background unless one is in flight.
func (h *TasksHandler) startDesignSave(taskID, approvalID string) {
	if _, loaded := h.designSaving.LoadOrStore(approvalID, struct{}{}); loaded {
		return
	}
	h.designSaveWG.Add(1)
	go func() {
		defer h.designSaveWG.Done()
		defer h.designSaving.Delete(approvalID)
		ctx, cancel := context.WithTimeout(context.Background(), designSaveTimeout)
		defer cancel()
		var prURL string
		var err error
		func() {
			defer func() {
				if r := recover(); r != nil {
					err = fmt.Errorf("panic: %v", r)
				}
			}()
			fn := h.designSaveFn
			if fn == nil {
				fn = h.runDesignSave
			}
			prURL, err = fn(ctx, taskID, approvalID)
		}()
		status, msg := "pr_open", ""
		if err != nil {
			status, msg, prURL = "failed", design.SanitizeGitError(err.Error()), ""
			slog.Warn("design save failed", "task", taskID, "approval", approvalID, "err", msg)
		}
		// The job context may have expired; the result must still be recorded.
		wctx, wcancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		defer wcancel()
		if werr := h.setDesignSaveResult(wctx, approvalID, status, prURL, msg); werr != nil {
			slog.Error("design save: record result", "approval", approvalID, "err", werr)
		}
	}()
}

func (h *TasksHandler) setDesignSaveResult(ctx context.Context, id, status, prURL, errMsg string) error {
	if h.db == nil {
		return errors.New("database not configured")
	}
	_, err := h.db.ExecContext(ctx,
		`UPDATE design_approvals SET save_status = ?, save_pr_url = ?, save_error = ? WHERE id = ?`,
		status, prURL, errMsg, id)
	return err
}

// claimDesignSave flips the approval to pending; false when already pr_open/merged.
func (h *TasksHandler) claimDesignSave(ctx context.Context, id, path string) (bool, error) {
	if h.db == nil {
		return false, errors.New("database not configured")
	}
	res, err := h.db.ExecContext(ctx,
		`UPDATE design_approvals SET save_to_repo = 1, save_path = ?, save_status = 'pending', save_error = '', save_pr_url = ''
		 WHERE id = ? AND save_status IN ('none', 'failed', 'pending')`, path, id)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

// runDesignSave is the real job: commit, push, open the PR. Returns the PR URL.
func (h *TasksHandler) runDesignSave(ctx context.Context, taskID, approvalID string) (string, error) {
	apps, err := h.q.ListDesignApprovals(ctx, taskID)
	if err != nil {
		return "", err
	}
	var ap *gen.DesignApproval
	for i := range apps {
		if apps[i].ID == approvalID {
			ap = &apps[i]
		}
	}
	if ap == nil {
		return "", errors.New("approval not found")
	}
	task, err := h.q.GetTask(ctx, taskID)
	if err != nil {
		return "", err
	}
	rev, err := h.q.GetDesignRevision(ctx, ap.RevisionID)
	if err != nil {
		return "", err
	}
	repo, err := h.q.GetRepo(ctx, task.RepoID)
	if err != nil {
		return "", err
	}
	if repo.RemoteUrl == nil {
		return "", errors.New("repo has no remote_url")
	}
	f, repoName, ok := forge.ForRemote(*repo.RemoteUrl)
	if !ok {
		return "", errors.New("repo remote is not a supported forge URL")
	}
	dir, err := design.CleanSavePath(ap.SavePath)
	if err != nil {
		return "", err
	}
	files, err := h.designSaveFiles(ctx, rev.ID, true)
	if err != nil {
		return "", err
	}
	targets, err := design.TargetPaths(dir, files)
	if err != nil {
		return "", err
	}

	lock := agent.RepoGitLock(repo.Path)
	lock.Lock()
	_, _ = gitcmd.CombinedNoPrompt(ctx, repo.Path, "fetch", "origin") // best effort
	lock.Unlock()
	baseRef, sha, err := agent.DefaultBranchSHA(ctx, repo.Path)
	if err != nil {
		return "", err
	}
	if err := design.CheckOverwrite(ctx, repo.Path, sha, dir, targets); err != nil {
		return "", err
	}
	slug := design.Slug(task.Title, task.ID)
	branch := "design/" + slug
	_, err = design.CommitToBranch(ctx, design.CommitInput{
		RepoPath: repo.Path, BaseSHA: sha, Branch: branch, Dir: dir, Files: files, Lock: lock,
		Message: fmt.Sprintf("docs(design): %s\n\nApproved design from ate task %s, revision %d.", task.Title, task.ID, rev.Number),
	})
	if err != nil && !errors.Is(err, design.ErrNothingToSave) {
		return "", err
	}
	// ErrNothingToSave: the default branch already holds these files. The
	// branch still points at base, so there is no PR to open.
	if errors.Is(err, design.ErrNothingToSave) {
		return "", errors.New("the design files are already on the default branch; nothing to save")
	}
	if err := design.PushBranch(ctx, repo.Path, branch); err != nil {
		return "", err
	}
	_, prURL, err := f.CreatePR(ctx, repoName, branch, strings.TrimPrefix(baseRef, "origin/"),
		"Design: "+task.Title, design.PRBody(task.ID, task.Title, rev.Number, targets))
	if err != nil {
		return "", fmt.Errorf("create PR: %w", err)
	}
	return prURL, nil
}

type designSaveRetryBody struct {
	Path string `json:"path"`
}

// RetryDesignSave implements POST /tasks/{id}/design/save: (re)run the save
// for an approved design. An optional path overrides the stored one; it also
// turns saving on for an approval made without it.
func (h *TasksHandler) RetryDesignSave(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	var body designSaveRetryBody
	if r.ContentLength != 0 {
		if err := decode(r, &body); err != nil {
			Err(w, http.StatusBadRequest, "invalid request body")
			return
		}
	}
	task, ok := h.designTask(w, r)
	if !ok {
		return
	}
	wf, err := h.q.GetWorkflow(ctx, task.WorkflowID)
	if err != nil {
		Err(w, http.StatusInternalServerError, "failed to load workflow")
		return
	}
	if wf.Kind != workflow.KindDesign {
		Err(w, http.StatusBadRequest, "task is not in a design workflow")
		return
	}
	ap, err := h.q.GetDesignApprovalForTask(ctx, task.ID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			Err(w, http.StatusNotFound, "design not approved")
		} else {
			Err(w, http.StatusInternalServerError, "failed to load approval")
		}
		return
	}
	if ap.SaveStatus == "pr_open" || ap.SaveStatus == "merged" {
		Err(w, http.StatusConflict, "design already saved (docs PR "+ap.SaveStatus+")")
		return
	}
	if _, busy := h.designSaving.Load(ap.ID); busy {
		Err(w, http.StatusConflict, "a save is already in progress")
		return
	}
	rev, err := h.q.GetDesignRevision(ctx, ap.RevisionID)
	if err != nil {
		Err(w, http.StatusInternalServerError, "failed to load revision")
		return
	}
	p := strings.TrimSpace(body.Path)
	if p == "" && ap.SaveToRepo != 0 {
		p = ap.SavePath
	}
	spec, err := h.prepareDesignSave(ctx, task, wf, rev, designSaveBody{Enabled: true, Path: p}, nil)
	if err != nil {
		var af *approveFail
		if errors.As(err, &af) {
			Err(w, af.status, af.msg)
			return
		}
		slog.Error("design save retry", "task", task.ID, "err", err)
		Err(w, http.StatusInternalServerError, "failed to prepare save")
		return
	}
	claimed, err := h.claimDesignSave(ctx, ap.ID, spec.path)
	if err != nil {
		Err(w, http.StatusInternalServerError, "failed to start save")
		return
	}
	if !claimed {
		Err(w, http.StatusConflict, "design already saved")
		return
	}
	h.startDesignSave(task.ID, ap.ID)
	cur, err := h.q.GetDesignApprovalForTask(ctx, task.ID)
	if err != nil {
		Err(w, http.StatusInternalServerError, "failed to load approval")
		return
	}
	JSON(w, http.StatusAccepted, toApprovalJSON(cur))
}
