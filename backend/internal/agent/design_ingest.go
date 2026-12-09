package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/myinisjap/agent-task-editor/backend/internal/design"
	"github.com/myinisjap/agent-task-editor/backend/internal/storage/gen"
)

// ingestDesign validates job.Input.DesignOutDir and stores it as a new design
// revision (artifacts + proposed tasks) in one transaction. Nothing is written
// when validation fails.
func (p *Pool) ingestDesign(ctx context.Context, job Job, dr *DesignRun, summary string) (gen.DesignRevision, error) {
	var zero gen.DesignRevision
	taskID := job.Input.Task.ID
	task, err := p.q.GetTask(ctx, taskID)
	if err != nil {
		return zero, fmt.Errorf("load task: %w", err)
	}
	main, err := p.q.GetRepo(ctx, task.RepoID)
	if err != nil {
		return zero, fmt.Errorf("load repo: %w", err)
	}
	ids, err := p.q.ListTaskRelatedRepos(ctx, taskID)
	if err != nil {
		return zero, fmt.Errorf("load related repos: %w", err)
	}
	var related []design.Repo
	for _, id := range ids {
		r, err := p.q.GetRepo(ctx, id)
		if err != nil {
			return zero, fmt.Errorf("load related repo: %w", err)
		}
		related = append(related, design.Repo{ID: r.ID, Name: r.Name})
	}
	set := design.NewRepoSet(design.Repo{ID: main.ID, Name: main.Name}, related)
	rev, err := design.Prepare(job.Input.DesignOutDir, set, design.DefaultLimits())
	if err != nil {
		return zero, err
	}

	tx, err := p.db.BeginTx(ctx, nil)
	if err != nil {
		return zero, err
	}
	defer func() { _ = tx.Rollback() }()
	tq := p.q.WithTx(tx)
	num, err := tq.NextDesignRevisionNumber(ctx, taskID)
	if err != nil {
		return zero, err
	}
	runID := job.RunID
	row, err := tq.CreateDesignRevision(ctx, gen.CreateDesignRevisionParams{
		ID: uuid.NewString(), TaskID: taskID, RunID: &runID, Number: num, Summary: summary,
		BaseSha: dr.BaseSHA, TotalBytes: rev.TotalBytes, CreatedAt: time.Now().UTC().Format(time.RFC3339),
	})
	if err != nil {
		return zero, err
	}
	for _, a := range rev.Artifacts {
		if err := tq.CreateDesignArtifact(ctx, gen.CreateDesignArtifactParams{
			ID: uuid.NewString(), RevisionID: row.ID, Path: a.Path, Kind: a.Kind, Content: a.Content, Size: a.Size, Sha256: a.SHA256,
		}); err != nil {
			return zero, err
		}
	}
	for _, t := range rev.Tasks {
		if err := tq.CreateDesignProposedTask(ctx, gen.CreateDesignProposedTaskParams{
			ID: uuid.NewString(), RevisionID: row.ID, Ordinal: t.Ordinal, Title: t.Title, Description: t.Description,
			Type: t.Type, RepoID: t.RepoID, RelatedRepoIds: jsonArr(t.RelatedRepoIDs), DependsOn: jsonArr(t.DependsOn),
			FileScope: jsonArr(t.FileScope), ArtifactRefs: jsonArr(t.ArtifactRefs), Phase: t.Phase,
		}); err != nil {
			return zero, err
		}
	}
	if err := tx.Commit(); err != nil {
		return zero, err
	}
	return row, nil
}

func jsonArr[T any](v []T) string {
	if len(v) == 0 {
		return "[]"
	}
	b, _ := json.Marshal(v)
	return string(b)
}
