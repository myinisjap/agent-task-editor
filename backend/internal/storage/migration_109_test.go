package storage

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/myinisjap/agent-task-editor/backend/internal/storage/gen"
)

func TestMigration109_DesignComments(t *testing.T) {
	e := newM106Env(t)
	ctx := context.Background()
	tk := e.task(t)

	plain, err := e.q.CreateTaskReviewComment(ctx, gen.CreateTaskReviewCommentParams{
		ID: uuid.NewString(), TaskID: tk.ID, FilePath: "a.go", Side: "new", StartLine: 1, EndLine: 1, Body: "x",
	})
	if err != nil {
		t.Fatal(err)
	}
	if plain.DesignRevisionID != nil || plain.ArtifactPath != nil {
		t.Fatalf("non-design comment should have NULL design columns: %+v", plain)
	}

	rev, artifact := "rev-1", "mock.html"
	c, err := e.q.CreateTaskReviewComment(ctx, gen.CreateTaskReviewCommentParams{
		ID: uuid.NewString(), TaskID: tk.ID, FilePath: artifact, Side: "new", Body: "whole",
		DesignRevisionID: &rev, ArtifactPath: &artifact,
	})
	if err != nil {
		t.Fatal(err)
	}
	got, err := e.q.GetTaskReviewComment(ctx, gen.GetTaskReviewCommentParams{ID: c.ID, TaskID: tk.ID})
	if err != nil {
		t.Fatal(err)
	}
	if got.DesignRevisionID == nil || *got.DesignRevisionID != rev || got.ArtifactPath == nil || *got.ArtifactPath != artifact || got.StartLine != 0 {
		t.Fatalf("round trip = %+v", got)
	}
}
