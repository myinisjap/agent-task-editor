package agent

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"log/slog"

	"github.com/myinisjap/agent-task-editor/backend/internal/design"
	"github.com/myinisjap/agent-task-editor/backend/internal/storage/gen"
)

// designSeed is the work needed to commit an approved design onto the first
// created task's branch (save mode first_task, spec §7.3 item 3).
type designSeed struct {
	approvalID string
	dir        string
	message    string
	files      []design.SaveFile
}

// prepareDesignSeed does the DB reads (before the repo git lock is taken). It
// returns nil when t is not the first task of a first_task approval that is
// still waiting for its worktree. Best-effort: errors only log.
func (d *Dispatcher) prepareDesignSeed(ctx context.Context, t gen.Task, repo gen.Repo, log *slog.Logger) *designSeed {
	if t.DesignTaskID == nil || *t.DesignTaskID == "" {
		return nil
	}
	ap, err := d.q.GetDesignApprovalForTask(ctx, *t.DesignTaskID)
	if err != nil {
		if err != sql.ErrNoRows {
			log.Warn("design seed: load approval", "err", err)
		}
		return nil
	}
	if ap.SaveToRepo != 1 || ap.SaveStatus != design.SaveStatusWaitingTask {
		return nil
	}
	var ids []string
	if json.Unmarshal([]byte(ap.CreatedTaskIds), &ids) != nil || len(ids) == 0 || ids[0] != t.ID {
		return nil
	}
	dt, err := d.q.GetTask(ctx, *t.DesignTaskID)
	if err != nil || dt.RepoID != repo.ID {
		return nil
	}
	rev, err := d.q.GetDesignRevision(ctx, ap.RevisionID)
	if err != nil {
		d.failDesignSeed(ctx, ap.ID, err, log)
		return nil
	}
	arts, err := d.q.ListDesignArtifacts(ctx, rev.ID)
	if err != nil {
		d.failDesignSeed(ctx, ap.ID, err, log)
		return nil
	}
	files := make([]design.SaveFile, 0, len(arts))
	for _, a := range arts {
		full, err := d.q.GetDesignArtifact(ctx, gen.GetDesignArtifactParams{RevisionID: rev.ID, Path: a.Path})
		if err != nil {
			d.failDesignSeed(ctx, ap.ID, err, log)
			return nil
		}
		files = append(files, design.SaveFile{Path: a.Path, Content: full.Content})
	}
	return &designSeed{
		approvalID: ap.ID, dir: ap.SavePath, files: files,
		message: fmt.Sprintf("Add approved design: %s (rev %d)", dt.Title, rev.Number),
	}
}

// applyDesignSeed commits the files in the new worktree and records the
// outcome. Call under the repo git lock. It never fails the run.
func (d *Dispatcher) applyDesignSeed(ctx context.Context, s *designSeed, repo gen.Repo, wtPath string, log *slog.Logger) {
	if s == nil {
		return
	}
	targets, err := design.TargetPaths(s.dir, s.files)
	if err == nil {
		// The base may have moved since approval.
		err = design.CheckOverwrite(ctx, wtPath, "HEAD", s.dir, targets)
	}
	if err == nil {
		_, err = design.CommitFilesInWorktree(ctx, wtPath, repo.Path, s.dir, s.message, "", "", s.files)
		if err == design.ErrNothingToSave {
			err = nil
		}
	}
	if err != nil {
		d.failDesignSeed(ctx, s.approvalID, err, log)
		return
	}
	if d.db == nil {
		return
	}
	if _, err := d.db.ExecContext(ctx,
		`UPDATE design_approvals SET save_status = ?, save_error = '' WHERE id = ? AND save_status = ?`,
		design.SaveStatusCommitted, s.approvalID, design.SaveStatusWaitingTask); err != nil {
		log.Warn("design seed: record committed", "err", err)
	}
}

func (d *Dispatcher) failDesignSeed(ctx context.Context, approvalID string, cause error, log *slog.Logger) {
	log.Warn("design seed: commit failed", "approval_id", approvalID, "err", cause)
	if d.db == nil {
		return
	}
	if _, err := d.db.ExecContext(ctx,
		`UPDATE design_approvals SET save_status = 'failed', save_error = ? WHERE id = ? AND save_status = ?`,
		design.SanitizeGitError(cause.Error()), approvalID, design.SaveStatusWaitingTask); err != nil {
		log.Warn("design seed: record failure", "err", err)
	}
}
