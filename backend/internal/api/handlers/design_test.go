package handlers_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/myinisjap/agent-task-editor/backend/internal/api/handlers"
	"github.com/myinisjap/agent-task-editor/backend/internal/storage/gen"
	"github.com/myinisjap/agent-task-editor/backend/internal/workflow"
)

type designFixture struct {
	r      http.Handler
	q      *gen.Queries
	taskID string
	rev    map[int64]string
	wfID   string
	repoID string
}

func addRev(t *testing.T, q *gen.Queries, taskID string, n int64, files map[string]string) string {
	t.Helper()
	ctx := context.Background()
	id := uuid.NewString()
	if _, err := q.CreateDesignRevision(ctx, gen.CreateDesignRevisionParams{ID: id, TaskID: taskID, Number: n, Summary: "s", CreatedAt: "2025-01-01T00:00:00Z"}); err != nil {
		t.Fatal(err)
	}
	for p, c := range files {
		kind := "text"
		switch {
		case strings.HasSuffix(p, ".md"):
			kind = "markdown"
		case strings.HasSuffix(p, ".html"):
			kind = "html"
		case strings.HasSuffix(p, ".png"), strings.HasSuffix(p, ".svg"):
			kind = "image"
		}
		sum := sha256.Sum256([]byte(c))
		if err := q.CreateDesignArtifact(ctx, gen.CreateDesignArtifactParams{ID: uuid.NewString(), RevisionID: id, Path: p, Kind: kind, Content: []byte(c), Size: int64(len(c)), Sha256: hex.EncodeToString(sum[:])}); err != nil {
			t.Fatal(err)
		}
	}
	return id
}

func newDesignFixture(t *testing.T) *designFixture {
	t.Helper()
	db := openTestDB(t)
	q := gen.New(db.SQL())
	ctx := context.Background()
	wfs, _ := q.ListWorkflows(ctx)
	wfID := wfs[0].ID
	repoID := uuid.NewString()
	if _, err := q.CreateRepo(ctx, gen.CreateRepoParams{ID: repoID, Name: "r", Path: t.TempDir(), WorkflowID: &wfID}); err != nil {
		t.Fatal(err)
	}
	h := handlers.NewTasksHandler(q, workflow.New(db.SQL(), noopPub{}), t.TempDir(), &fakeCanceller{found: map[string]bool{}}, nil, nil)
	r := chi.NewRouter()
	r.Get("/tasks/{id}/design", h.GetDesign)
	r.Get("/tasks/{id}/design/revisions", h.ListDesignRevisions)
	r.Get("/tasks/{id}/design/revisions/{n}", h.GetDesignRevision)
	r.Get("/tasks/{id}/design/revisions/{n}/files/*", h.GetDesignFile)
	r.Get("/tasks/{id}/design/diff", h.DesignDiff)
	f := &designFixture{r: r, q: q, rev: map[int64]string{}, wfID: wfID, repoID: repoID}
	f.taskID = f.newTask(t)
	return f
}

func (f *designFixture) newTask(t *testing.T) string {
	id := uuid.NewString()
	if _, err := f.q.CreateTask(context.Background(), gen.CreateTaskParams{ID: id, Title: "d", WorkflowID: f.wfID, RepoID: f.repoID, Label: "work"}); err != nil {
		t.Fatal(err)
	}
	return id
}

func (f *designFixture) get(url string) *httptest.ResponseRecorder {
	req := httptest.NewRequest("GET", url, nil)
	w := httptest.NewRecorder()
	f.r.ServeHTTP(w, req)
	return w
}

func (f *designFixture) seed(t *testing.T) {
	f.rev[1] = addRev(t, f.q, f.taskID, 1, map[string]string{"spec.md": "# one\n", "mockups/a.html": "<p>a</p>", "img.png": "PNG"})
	f.rev[2] = addRev(t, f.q, f.taskID, 2, map[string]string{"spec.md": "# two\n", "mockups/a.html": "<p>a</p>", "new.md": "hello\n", "logo.svg": "<svg onload=x/>"})
	if err := f.q.CreateDesignProposedTask(context.Background(), gen.CreateDesignProposedTaskParams{
		ID: uuid.NewString(), RevisionID: f.rev[2], Ordinal: 1, Title: "t", Type: "task", Phase: "p1",
		RelatedRepoIds: `["r1"]`, DependsOn: `[]`, FileScope: `["a"]`, ArtifactRefs: `[]`}); err != nil {
		t.Fatal(err)
	}
}

func TestDesignView(t *testing.T) {
	f := newDesignFixture(t)
	if w := f.get("/tasks/" + f.taskID + "/design"); w.Code != 404 || !strings.Contains(w.Body.String(), "no design revisions") {
		t.Fatalf("empty: %d %s", w.Code, w.Body)
	}
	if w := f.get("/tasks/nope/design"); w.Code != 404 || !strings.Contains(w.Body.String(), "task not found") {
		t.Fatalf("unknown: %d %s", w.Code, w.Body)
	}
	f.seed(t)
	w := f.get("/tasks/" + f.taskID + "/design")
	if w.Code != 200 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	var v struct {
		Revision      struct{ Number int }
		RevisionCount int    `json:"revision_count"`
		Prev          *int64 `json:"previous_revision_number"`
		Artifacts     []struct{ Path, Change string }
		RemovedPaths  []string `json:"removed_paths"`
		ProposedTasks []struct {
			RelatedRepoIDs []string `json:"related_repo_ids"`
			DependsOn      []int64  `json:"depends_on"`
		} `json:"proposed_tasks"`
		Approval *json.RawMessage
	}
	if err := json.Unmarshal(w.Body.Bytes(), &v); err != nil {
		t.Fatal(err)
	}
	if v.Revision.Number != 2 || v.RevisionCount != 2 || v.Prev == nil || *v.Prev != 1 {
		t.Fatalf("bad view %+v", v)
	}
	got := map[string]string{}
	for _, a := range v.Artifacts {
		got[a.Path] = a.Change
	}
	if got["spec.md"] != "changed" || got["mockups/a.html"] != "unchanged" || got["new.md"] != "new" {
		t.Fatalf("changes %v", got)
	}
	if len(v.RemovedPaths) != 1 || v.RemovedPaths[0] != "img.png" {
		t.Fatalf("removed %v", v.RemovedPaths)
	}
	if len(v.ProposedTasks) != 1 || v.ProposedTasks[0].RelatedRepoIDs[0] != "r1" || v.ProposedTasks[0].DependsOn == nil {
		t.Fatalf("pt %+v", v.ProposedTasks)
	}
	if v.Approval != nil && string(*v.Approval) != "null" {
		t.Fatalf("approval %s", *v.Approval)
	}
	if !strings.Contains(w.Body.String(), `"approval":null`) {
		t.Fatalf("approval should be null: %s", w.Body)
	}

	if _, err := f.q.CreateDesignApproval(context.Background(), gen.CreateDesignApprovalParams{
		ID: uuid.NewString(), TaskID: f.taskID, RevisionID: f.rev[2], ActorID: "u", TargetWorkflowID: f.wfID,
		TargetLabel: "work", CreatedTaskIds: `["x","y"]`, CreatedAt: "2025-01-02T00:00:00Z"}); err != nil {
		t.Fatal(err)
	}
	w = f.get("/tasks/" + f.taskID + "/design")
	if !strings.Contains(w.Body.String(), `"created_task_ids":["x","y"]`) {
		t.Fatalf("approval missing: %s", w.Body)
	}
	if w = f.get("/tasks/" + f.taskID + "/design/revisions/1"); strings.Contains(w.Body.String(), `"created_task_ids"`) {
		t.Fatalf("rev1 must not show approval: %s", w.Body)
	}
}

func TestDesignRevisions(t *testing.T) {
	f := newDesignFixture(t)
	if w := f.get("/tasks/" + f.taskID + "/design/revisions"); w.Code != 200 || strings.TrimSpace(w.Body.String()) != "[]" {
		t.Fatalf("empty: %d %s", w.Code, w.Body)
	}
	f.seed(t)
	var list []struct {
		Number            int
		ArtifactCount     int `json:"artifact_count"`
		ProposedTaskCount int `json:"proposed_task_count"`
	}
	w := f.get("/tasks/" + f.taskID + "/design/revisions")
	_ = json.Unmarshal(w.Body.Bytes(), &list)
	if len(list) != 2 || list[0].Number != 1 || list[0].ArtifactCount != 3 || list[1].ArtifactCount != 4 || list[1].ProposedTaskCount != 1 {
		t.Fatalf("%s", w.Body)
	}
	w = f.get("/tasks/" + f.taskID + "/design/revisions/1")
	if w.Code != 200 || strings.Contains(w.Body.String(), `"change":"changed"`) || !strings.Contains(w.Body.String(), `"previous_revision_number":null`) {
		t.Fatalf("rev1 %d %s", w.Code, w.Body)
	}
	for u, code := range map[string]int{"abc": 400, "0": 400, "9": 404} {
		if w := f.get("/tasks/" + f.taskID + "/design/revisions/" + u); w.Code != code {
			t.Errorf("%s: %d", u, w.Code)
		}
	}
}

func TestDesignFileHeaders(t *testing.T) {
	f := newDesignFixture(t)
	f.seed(t)
	base := "/tasks/" + f.taskID + "/design/revisions/2/files/"
	cases := []struct{ p, ct, disp string }{
		{"mockups/a.html", "text/html", "inline"},
		{"logo.svg", "image/svg+xml", "attachment"},
		{"new.md", "text/markdown", "attachment"},
	}
	for _, c := range cases {
		w := f.get(base + c.p)
		if w.Code != 200 {
			t.Fatalf("%s: %d %s", c.p, w.Code, w.Body)
		}
		h := w.Header()
		if h.Get("Content-Security-Policy") != handlers.DesignFileCSP || !strings.Contains(handlers.DesignFileCSP, "sandbox allow-scripts") {
			t.Errorf("%s csp %q", c.p, h.Get("Content-Security-Policy"))
		}
		if h.Get("X-Content-Type-Options") != "nosniff" {
			t.Errorf("%s nosniff", c.p)
		}
		if !strings.HasPrefix(h.Get("Content-Type"), c.ct) {
			t.Errorf("%s ct %q", c.p, h.Get("Content-Type"))
		}
		d := h.Get("Content-Disposition")
		if (c.disp == "inline" && d != "inline") || (c.disp == "attachment" && !strings.HasPrefix(d, "attachment")) {
			t.Errorf("%s disp %q", c.p, d)
		}
	}
	if w := f.get(base + "mockups/a.html"); w.Body.String() != "<p>a</p>" {
		t.Errorf("body %q", w.Body)
	}
	// png from rev 1
	w := f.get("/tasks/" + f.taskID + "/design/revisions/1/files/img.png")
	if w.Code != 200 || w.Header().Get("Content-Type") != "image/png" || !strings.HasPrefix(w.Header().Get("Content-Disposition"), "attachment") {
		t.Errorf("png %d %v", w.Code, w.Header())
	}
	if w := f.get(base + "missing.md"); w.Code != 404 {
		t.Errorf("missing %d", w.Code)
	}
}

func TestDesignFileTraversal(t *testing.T) {
	f := newDesignFixture(t)
	f.seed(t)
	other := f.newTask(t)
	addRev(t, f.q, other, 1, map[string]string{"secret.md": "x"})
	base := "/tasks/" + f.taskID + "/design/revisions/2/files/"
	for _, p := range []string{"../spec.md", "a/../../spec.md", "%2e%2e/spec.md", "..%2fspec.md", "%5c..%5cspec.md",
		".env", "/etc/passwd", "", "mockups/../spec.md", "%2e%2e%2fspec.md", "secret.md", "a%00b"} {
		req := httptest.NewRequest("GET", base+"x", nil)
		req.URL.Path = base + p
		req.URL.RawPath = base + p
		w := httptest.NewRecorder()
		f.r.ServeHTTP(w, req)
		if w.Code == 200 || strings.Contains(w.Body.String(), "# two") || strings.Contains(w.Body.String(), `"x"`) && w.Code == 200 {
			t.Errorf("%q leaked: %d %s", p, w.Code, w.Body)
		}
		if w.Code != 400 && w.Code != 404 {
			t.Errorf("%q: unexpected %d", p, w.Code)
		}
		if w.Header().Get("Content-Security-Policy") != "" && w.Code != 200 {
			t.Errorf("%q: error carries file headers", p)
		}
	}
}

func TestDesignDiff(t *testing.T) {
	f := newDesignFixture(t)
	f.seed(t)
	u := "/tasks/" + f.taskID + "/design/diff"
	w := f.get(u + "?from=1&to=2")
	if w.Code != 200 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	var body struct {
		From, To int
		Diff     string
	}
	_ = json.Unmarshal(w.Body.Bytes(), &body)
	d := body.Diff
	for _, s := range []string{"diff --git a/spec.md b/spec.md", "--- a/spec.md", "+++ b/spec.md", "--- /dev/null", "+++ b/new.md", "-# one", "+# two"} {
		if !strings.Contains(d, s) {
			t.Errorf("missing %q in:\n%s", s, d)
		}
	}
	if strings.Contains(d, "img.png") || strings.Contains(d, "logo.svg") {
		t.Errorf("image in diff:\n%s", d)
	}
	if strings.Contains(d, "mockups/a.html") {
		t.Errorf("unchanged file in diff")
	}
	w = f.get(u + "?from=2&to=2")
	_ = json.Unmarshal(w.Body.Bytes(), &body)
	if w.Code != 200 || body.Diff != "" {
		t.Errorf("same: %d %q", w.Code, body.Diff)
	}
	for q, code := range map[string]int{"": 400, "?from=1": 400, "?from=a&to=1": 400, "?from=0&to=1": 400, "?from=1&to=9": 404} {
		if w := f.get(u + q); w.Code != code {
			t.Errorf("%q: %d", q, w.Code)
		}
	}
}
