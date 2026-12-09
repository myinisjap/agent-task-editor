package design

import (
	"context"
	"log/slog"

	"github.com/myinisjap/agent-task-editor/backend/internal/storage/gen"
)

// PruneRevisions implements design revision retention (spec §4.3, last
// bullet; see docs/backup.md). For every design task, the newest `keep`
// revisions are left alone. In older revisions, artifacts whose kind is not
// 'markdown' are deleted and the revision's total_bytes recomputed; the
// revision row and its proposed tasks stay. Revisions referenced by
// design_approvals, design_references or tasks.design_revision_id are never
// touched (the approved revision is always in design_approvals).
//
// tasks.yaml has kind 'text' so it is pruned too; its parsed content lives on
// in design_proposed_tasks. keep <= 0 disables pruning. The operation is
// idempotent. It returns the number of revisions trimmed and artifacts deleted.
func PruneRevisions(ctx context.Context, q *gen.Queries, keep int, batch int64) (revisions, artifacts int64, err error) {
	if keep <= 0 {
		return 0, 0, nil
	}
	if batch <= 0 {
		batch = 50
	}
	cursor := ""
	for {
		ids, err := q.ListPrunableDesignRevisions(ctx, gen.ListPrunableDesignRevisionsParams{
			Cursor: cursor, Keep: int64(keep), Lim: batch,
		})
		if err != nil {
			return revisions, artifacts, err
		}
		for _, id := range ids {
			if err := ctx.Err(); err != nil {
				return revisions, artifacts, err
			}
			cursor = id
			n, err := q.DeleteNonMarkdownDesignArtifacts(ctx, id)
			if err != nil {
				slog.Error("design retention: deleting artifacts failed", "revision_id", id, "err", err)
				continue
			}
			revisions++
			artifacts += n
			if err := q.RecomputeDesignRevisionBytes(ctx, id); err != nil {
				slog.Error("design retention: recomputing total_bytes failed", "revision_id", id, "err", err)
			}
		}
		if int64(len(ids)) < batch {
			return revisions, artifacts, nil
		}
	}
}
